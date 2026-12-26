package telemetry

import (
	"errors"
	"net/netip"
	"time"

	"mrsmith/internal/nodeproto"
)

// A node is a server that may be broken into. What it sends is cut to what an
// agent can really send, and nothing it sends may fill the panel's disk.
const (
	maxXrayWindows = 80 // an agent keeps six hours of them while the panel is away
	maxXrayConns   = 20_000
	maxXrayDests   = 50_000
	maxDecisions   = 20_000
	maxErrText     = 1000
	maxTimes       = 100_000_000 // connections in one row

	// MinFree is what must stay free on the panel's disk for the reports of
	// nodes to be saved: sign-ins, rule sets and backups live there too.
	MinFree    = 512 << 20
	roomLooked = 30 * time.Second
)

// ErrNoRoom: the disk is nearly full, the report was not saved.
var ErrNoRoom = errors.New("на диске панели почти не осталось места, отчёт ноды не записан")

// room looks at the disk now and then.
func (s *Store) room() error {
	if _, low := s.LowDisk(); low {
		return ErrNoRoom
	}
	return nil
}

// LowDisk says how much is free on the panel's disk and whether that is too
// little to save the reports of nodes.
func (s *Store) LowDisk() (free uint64, low bool) {
	s.roomMu.Lock()
	defer s.roomMu.Unlock()
	if now := s.now(); s.roomAt.IsZero() || now.Sub(s.roomAt) >= roomLooked || now.Before(s.roomAt) {
		n, ok := s.free()
		s.roomAt, s.roomFree, s.roomLow = now, n, ok && n < MinFree
	}
	return s.roomFree, s.roomLow
}

func cleanConns(in []nodeproto.XrayConn) []nodeproto.XrayConn {
	out := in[:0]
	for _, c := range in {
		a, err := netip.ParseAddr(c.IP)
		if err != nil || c.N < 1 || c.N > maxTimes || len(out) == maxXrayConns {
			continue
		}
		c.IP, c.User, c.S = a.Unmap().String(), clip(c.User, 100), min(max(c.S, 0), int(windowLen/time.Second))
		out = append(out, c)
	}
	return out
}

// CleanXray cuts the windows of a node to a sane size. They begin at round
// five minutes, so a day has no more of them than fit in it.
func CleanXray(ws []nodeproto.XrayWindow) []nodeproto.XrayWindow {
	ws = ws[:min(len(ws), maxXrayWindows)]
	for i := range ws {
		w := &ws[i]
		w.From, w.Dropped = w.From.UTC().Truncate(windowLen), max(w.Dropped, 0)
		w.Conns, w.Rejects = cleanConns(w.Conns), cleanConns(w.Rejects)
		out := w.Dests[:0]
		for _, d := range w.Dests {
			if d.IP != "" {
				a, err := netip.ParseAddr(d.IP)
				if err != nil {
					continue
				}
				d.IP = a.Unmap().String()
			}
			if d.Host = clip(d.Host, 255); d.Host == "" || d.N < 1 || d.N > maxTimes || len(out) == maxXrayDests {
				continue
			}
			if d.Port < 0 || d.Port > 65535 {
				d.Port = 0
			}
			d.User, d.Out, d.S = clip(d.User, 100), clip(d.Out, 100), min(max(d.S, 0), int(windowLen/time.Second))
			out = append(out, d)
		}
		w.Dests = out
	}
	return ws
}

func cleanDecisions(in []nodeproto.Decision) []nodeproto.Decision {
	out := make([]nodeproto.Decision, 0, min(len(in), maxDecisions))
	for _, d := range in {
		// A ban of a country or a network operator is no address.
		if v, ok := validSource(d.Value); ok {
			d.Value = v
		} else if d.Value = clip(d.Value, 100); d.Value == "" {
			continue
		}
		d.Scope, d.Type, d.Origin = clip(d.Scope, 20), clip(d.Type, 20), clip(d.Origin, 100)
		d.Scenario, d.Ports = clip(d.Scenario, 200), clip(d.Ports, 20)
		if out = append(out, d); len(out) == maxDecisions {
			break
		}
	}
	return out
}
