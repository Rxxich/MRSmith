package agent

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// With the "SSH only" scope a CrowdSec ban closes the SSH ports and
// nothing else: mobile carriers keep thousands of users behind one address.
// Some bans are no such accident: an HTTP flood (thousands of requests
// nginx already refused) and a ban an admin made by hand. Those close every
// port, ping included, through an own table the agent keeps in step with
// the decisions.

const (
	csFullFamily = "inet"
	csFullTable  = "mrsmith_csfull"
)

// fullBan says whether a decision closes every port even with the SSH scope.
func fullBan(d nodeproto.Decision) bool {
	if d.Type != "ban" || !strings.EqualFold(d.Scope, "ip") {
		return false
	}
	return d.Origin == "cscli" || d.Scenario == csFloodName
}

// sshScoped: CrowdSec bans only on the SSH ports.
func sshScoped() bool { return exists(rooted(csScopeNFT)) }

// banPorts is what a decision closes on this server.
func banPorts(d nodeproto.Decision) string {
	if !sshScoped() || fullBan(d) {
		return "all"
	}
	return "ssh"
}

const csFullConf = `table inet mrsmith_csfull {
    set full4 { type ipv4_addr; flags timeout; }
    set full6 { type ipv6_addr; flags timeout; }
    chain input {
        type filter hook input priority -11; policy accept;
        ip saddr @full4 counter drop
        ip6 saddr @full6 counter drop
    }
}
`

// syncFull puts the full bans into the own table and takes out the ones
// that ended or were lifted. Without the SSH scope the bouncer closes
// every port itself and the table goes.
func (c *crowdsec) syncFull(ctx context.Context) {
	if !c.manage || !c.started {
		return
	}
	want := map[string]time.Time{}
	if sshScoped() {
		for _, d := range c.active {
			if !fullBan(d) {
				continue
			}
			a, err := netip.ParseAddr(d.Value)
			if err != nil {
				continue
			}
			if u, ok := want[a.String()]; !ok || d.Until.After(u) {
				want[a.String()] = d.Until
			}
		}
	}
	_, err := runCmd(ctx, 10*time.Second, "nft", "list", "table", csFullFamily, csFullTable)
	have := err == nil
	if len(want) == 0 {
		if have {
			_, _ = runCmd(ctx, 10*time.Second, "nft", "delete", "table", csFullFamily, csFullTable)
		}
		return
	}
	if !have {
		if err := nftScript(ctx, csFullConf); err != nil {
			c.log.Warn("таблица полных банов CrowdSec не создана", "err", err)
			return
		}
	}
	now := c.now()
	cur := map[string]bool{}
	for _, set := range []string{"full4", "full6"} {
		raw, err := runCmd(ctx, 10*time.Second, "nft", "-j", "list", "set", csFullFamily, csFullTable, set)
		if err != nil {
			continue
		}
		for _, e := range parseSetElems([]byte(raw), now) {
			cur[e.IP] = true
		}
	}
	for ip, until := range want {
		left := int(until.Sub(now).Seconds())
		if cur[ip] || left < 1 {
			continue
		}
		_, _ = runCmd(ctx, 10*time.Second, "nft", "add", "element", csFullFamily, csFullTable, fullSet(ip), fmt.Sprintf("{ %s timeout %ds }", ip, left))
	}
	for ip := range cur {
		if _, ok := want[ip]; !ok {
			_, _ = runCmd(ctx, 10*time.Second, "nft", "delete", "element", csFullFamily, csFullTable, fullSet(ip), "{ "+ip+" }")
		}
	}
}

func fullSet(ip string) string {
	if strings.Contains(ip, ":") {
		return "full6"
	}
	return "full4"
}

// nftScript loads nft commands from a temporary file.
func nftScript(ctx context.Context, script string) error {
	tmp, err := os.CreateTemp("", "mrsmith-csfull-*.nft")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, werr := tmp.WriteString(script)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return werr
	}
	_, err = runCmd(ctx, 30*time.Second, "nft", "-f", tmp.Name())
	return err
}
