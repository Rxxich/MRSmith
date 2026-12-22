package agent

import (
	"bytes"
	"context"
	"encoding/hex"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"mrsmith/internal/nodeproto"
)

// Where the server connects to: a look at the socket table every few
// seconds, so nothing has to watch every packet. A closed connection often
// leaves the table at once (the peer resets it, so there is no TIME_WAIT):
// one shorter than the pause between looks may be missed.

const (
	outEvery = 5 * time.Second
	// With many thousands of connections a look takes time: the pause grows
	// to keep it under half a percent of one core.
	outEveryMax = time.Minute
	outShare    = 200
	// Connections remembered within a window, to count each once.
	maxOutSeen = 200_000
	// Finished windows kept while the panel is away.
	maxOutDone = 12
)

type outConn struct {
	local uint16
	peer  netip.AddrPort
}

type outbound struct {
	now   func() time.Time
	panel string // host of the panel: talking to it is not the node's work

	mu     sync.Mutex
	from   time.Time
	at     time.Time
	seen   map[outConn]int // second of the window it was last open
	done   []nodeproto.OutWindow
	skip   map[netip.Addr]bool
	skipAt time.Time
}

func newOutbound(panel string, now func() time.Time) *outbound {
	o := &outbound{now: now}
	if u, err := url.Parse(panel); err == nil {
		o.panel = u.Hostname()
	}
	return o
}

func (o *outbound) run(ctx context.Context) {
	for {
		pause := outPause(o.look(ctx))
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

func outPause(took time.Duration) time.Duration {
	return min(max(took*outShare, outEvery), outEveryMax)
}

// look adds the connections open now and says how long reading them took.
func (o *outbound) look(ctx context.Context) time.Duration {
	now := o.now().UTC()
	if o.skip == nil || now.Sub(o.skipAt) > 10*time.Minute {
		skip := map[netip.Addr]bool{}
		for _, a := range publicAddrs() {
			if ip, err := netip.ParseAddr(a); err == nil {
				skip[ip] = true
			}
		}
		lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		ips, _ := net.DefaultResolver.LookupNetIP(lctx, "ip", o.panel)
		cancel()
		for _, ip := range ips {
			skip[ip.Unmap()] = true
		}
		o.skip, o.skipAt = skip, now
	}
	start := time.Now()
	conns := outgoing(readProc("/proc/net/tcp"), readProc("/proc/net/tcp6"), o.skip)
	took := time.Since(start)

	o.mu.Lock()
	defer o.mu.Unlock()
	if from := now.Truncate(nodeproto.OutWindowLen); !from.Equal(o.from) {
		if w := o.window(); w != nil {
			o.done = append(o.done, *w)
			if over := len(o.done) - maxOutDone; over > 0 {
				o.done = slices.Clone(o.done[over:])
			}
		}
		o.from, o.seen = from, map[outConn]int{}
	}
	o.at = now
	for _, c := range conns {
		if _, ok := o.seen[c]; !ok && len(o.seen) >= maxOutSeen {
			continue
		}
		o.seen[c] = nodeproto.SecOf(o.from, now)
	}
	return took
}

// window sums up what was seen in the current window.
func (o *outbound) window() *nodeproto.OutWindow {
	if len(o.seen) == 0 {
		return nil
	}
	type sum struct {
		n     int
		last  int
		ports map[uint16]int
	}
	by := map[netip.Addr]*sum{}
	for c, sec := range o.seen {
		s := by[c.peer.Addr()]
		if s == nil {
			s = &sum{ports: map[uint16]int{}}
			by[c.peer.Addr()] = s
		}
		s.n++
		s.last = max(s.last, sec)
		s.ports[c.peer.Port()]++
	}
	w := &nodeproto.OutWindow{From: o.from, At: o.at, Peers: make([]nodeproto.OutPeer, 0, len(by))}
	for ip, s := range by {
		p, best := uint16(0), 0
		for port, n := range s.ports {
			if n > best || n == best && port < p {
				p, best = port, n
			}
		}
		w.Peers = append(w.Peers, nodeproto.OutPeer{IP: ip.String(), Port: int(p), N: s.n, S: s.last})
	}
	slices.SortFunc(w.Peers, func(a, b nodeproto.OutPeer) int {
		if a.N != b.N {
			return b.N - a.N
		}
		return strings.Compare(a.IP, b.IP)
	})
	if over := len(w.Peers) - nodeproto.MaxOutPeers; over > 0 {
		w.Peers, w.More = w.Peers[:nodeproto.MaxOutPeers], over
	}
	return w
}

// report is what the panel should hear: finished windows and the current one.
func (o *outbound) report() []nodeproto.OutWindow {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := slices.Clone(o.done)
	if w := o.window(); w != nil {
		out = append(out, *w)
	}
	return out
}

// sent drops the finished windows the panel has got.
func (o *outbound) sent(ws []nodeproto.OutWindow) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.done = slices.DeleteFunc(o.done, func(d nodeproto.OutWindow) bool {
		return slices.ContainsFunc(ws, func(w nodeproto.OutWindow) bool { return w.From.Equal(d.From) && w.At.Equal(d.At) })
	})
}

// outgoing picks the connections this server opened to the internet: their
// local port is not one it listens on.
func outgoing(tcp, tcp6 []byte, skip map[netip.Addr]bool) []outConn {
	type row struct {
		outConn
		state string
	}
	var rows []row
	listen := map[uint16]bool{}
	for _, raw := range [][]byte{tcp, tcp6} {
		for i, line := range bytes.Split(raw, []byte("\n")) {
			f := bytes.Fields(line)
			if i == 0 || len(f) < 4 {
				continue
			}
			local, ok1 := hexAddrPort(string(f[1]))
			peer, ok2 := hexAddrPort(string(f[2]))
			if !ok1 || !ok2 {
				continue
			}
			state := string(f[3])
			switch state {
			case "0A":
				listen[local.Port()] = true
			case "02", "03", "07": // still being opened, or closed
			default:
				rows = append(rows, row{outConn{local.Port(), peer}, state})
			}
		}
	}
	var out []outConn
	for _, r := range rows {
		if a := r.peer.Addr(); !listen[r.local] && publicPeer(a) && !skip[a] {
			out = append(out, r.outConn)
		}
	}
	return out
}

// hexAddrPort reads "0100007F:0016" of /proc/net/tcp: the address in 32-bit
// words, each with its bytes reversed (all servers here are little-endian).
func hexAddrPort(s string) (netip.AddrPort, bool) {
	h, p, ok := strings.Cut(s, ":")
	if !ok {
		return netip.AddrPort{}, false
	}
	port, err := strconv.ParseUint(p, 16, 16)
	if err != nil {
		return netip.AddrPort{}, false
	}
	b, err := hex.DecodeString(h)
	if err != nil || len(b) != 4 && len(b) != 16 {
		return netip.AddrPort{}, false
	}
	for i := 0; i < len(b); i += 4 {
		slices.Reverse(b[i : i+4])
	}
	a, _ := netip.AddrFromSlice(b)
	return netip.AddrPortFrom(a.Unmap(), uint16(port)), true
}
