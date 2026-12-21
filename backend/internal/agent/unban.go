package agent

import (
	"context"
	"net/netip"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// unban lets the addresses the panel named in again: their CrowdSec
// decisions, the guard bans and the full bans go. Block lists stay: an
// address on a list is dropped for being on it. It returns the addresses
// it took, so the panel stops asking.
func (a *Agent) unban(ctx context.Context, ips []string) []string {
	if len(ips) == 0 || a.cfg.Mode != nodeproto.ModeManage {
		return nil
	}
	if len(ips) > nodeproto.MaxUnban {
		ips = ips[:nodeproto.MaxUnban]
	}
	var done []string
	for _, raw := range ips {
		addr, err := netip.ParseAddr(strings.TrimSpace(raw))
		if err != nil {
			done = append(done, raw) // nothing to do with it; do not ask again
			continue
		}
		ip := addr.Unmap().String()
		v6 := strings.Contains(ip, ":")
		if installed() {
			// "No decision" is an error to cscli and fine here.
			_, _ = runCmd(ctx, 30*time.Second, "cscli", "decisions", "delete", "--ip", ip)
		}
		for id, d := range a.cs.active {
			if d.Value == ip {
				delete(a.cs.active, id)
			}
		}
		if !a.guard.off && a.guard.table != "" {
			set := "ban4"
			if v6 {
				set = "ban6"
			}
			_, _ = runCmd(ctx, 10*time.Second, "nft", "delete", "element", a.guard.family, a.guard.table, set, "{ "+ip+" }")
		}
		_, _ = runCmd(ctx, 10*time.Second, "nft", "delete", "element", csFullFamily, csFullTable, fullSet(ip), "{ "+ip+" }")
		a.log.Info("адрес разбанен по команде панели", "ip", ip)
		done = append(done, raw)
	}
	// The panel gets the guard sets anew at the next sync.
	a.guard.polledAt, a.guard.lastFull = time.Time{}, time.Time{}
	return done
}
