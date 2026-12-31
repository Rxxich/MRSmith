package agent

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"slices"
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
	// maxFullLifted bans are taken out in one round, the rest in the next.
	maxFullLifted = 100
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
	have, err := hasTable(ctx, csFullFamily, csFullTable)
	if err != nil {
		return
	}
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
	add, gone := map[string][]string{}, []string{}
	for ip, until := range want {
		if left := int(until.Sub(now).Seconds()); !cur[ip] && left > 0 {
			add[fullSet(ip)] = append(add[fullSet(ip)], fmt.Sprintf("%s timeout %ds", ip, left))
		}
	}
	for ip := range cur {
		if _, ok := want[ip]; !ok {
			gone = append(gone, ip)
		}
	}
	if script := addElements(csFullFamily, csFullTable, "full4", add["full4"]) + addElements(csFullFamily, csFullTable, "full6", add["full6"]); script != "" {
		if err := nftScript(ctx, script); err != nil {
			c.log.Warn("баны CrowdSec не добавлены в таблицу полных банов", "err", err)
		}
	}
	// One at a time: nft refuses the lot when one has just run out by itself.
	for _, ip := range firstN(gone, maxFullLifted) {
		_, _ = runCmd(ctx, 10*time.Second, "nft", "delete", "element", csFullFamily, csFullTable, fullSet(ip), "{ "+ip+" }")
	}
}

func fullSet(ip string) string {
	if strings.Contains(ip, ":") {
		return "full6"
	}
	return "full4"
}

// addElements are the commands that put elements into a set.
func addElements(family, table, set string, list []string) string {
	var b strings.Builder
	for chunk := range slices.Chunk(list, listChunkSize) {
		fmt.Fprintf(&b, "add element %s %s %s { %s }\n", family, table, set, strings.Join(chunk, ", "))
	}
	return b.String()
}

// hasTable asks nft for the names of its tables: listing a table would print
// every address in it.
func hasTable(ctx context.Context, family, name string) (bool, error) {
	out, err := runCmd(ctx, 10*time.Second, "nft", "list", "tables")
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "table "+family+" "+name {
			return true, nil
		}
	}
	return false, nil
}

// nftScript loads nft commands from a temporary file, all or none.
func nftScript(ctx context.Context, script string) error { return nftLoad(ctx, 30*time.Second, script) }

// nftLoad is nftScript for what may take long.
func nftLoad(ctx context.Context, timeout time.Duration, script string) error {
	tmp, err := os.CreateTemp("", "mrsmith-*.nft")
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
	_, err = runCmd(ctx, timeout, "nft", "-f", tmp.Name())
	return err
}
