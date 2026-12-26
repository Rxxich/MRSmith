package agent

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"mrsmith/internal/nodeproto"
)

// The torrent watch. All clients leave a node by its one address, but Xray
// opens a port of its own for every UDP stream, so the port tells one
// client's game from another's torrent. A port counts as a torrent when it
// asked a peer in the language of torrents (DHT, uTP, a UDP tracker) and that
// peer answered in kind: a game server does not, and an answer nobody asked
// for proves nothing. The addresses such a port asks are the peers; TCP to
// them, encrypted as it may be, is a torrent too. The kernel counts, the
// Xray log says whose it was. Nothing is refused.
//
// Once Xray closes a port, the kernel gives it to the next stream, most often
// another client's site or game. So a port stays a torrent for a minute only,
// which every answer and every packet to a uTP peer begins anew, and what it
// sends to sites and DNS (ports below 1024) never counts.
//
// Of a UDP stream Xray logs only the first address, the moment it opens the
// port, however many follow. So the kernel keeps the first address of a port
// and when that was, and the line of the same moment tells the client. Of TCP
// every connection has its line.
//
// The signs are those of nDPI (bittorrent.c), checked against its samples.
// Its guesses by port number and by neighbouring ports are left out: behind
// one address they hit other clients.
const (
	torrentFile   = "/etc/mrsmith-agent/torrent.nft"
	torrentPoll   = 30 * time.Second
	torrentRetry  = 5 * time.Minute
	torrentWindow = 5 * time.Minute
	// wentKeep: as long as a peer stays in the table.
	wentKeep = 20 * time.Minute
	maxWent  = 50_000
	// portKeep: Xray closes a UDP stream that was idle for so long.
	portKeep = 5 * time.Minute
	// swarm: a client who goes to so many peers over TCP is one of them.
	swarm = 3
	// provedKeep: a client stays a torrent user this long after the last proof.
	provedKeep = 30 * time.Minute
)

// renderTorrent is the table. Every packet looks a port up once: the kernel
// adds the bytes to it with each lookup. tcp: look for the start of a torrent
// inside TCP, which kernels before 5.16 cannot.
func renderTorrent(tcp bool) string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	t := nodeproto.TorrentTable
	w("table %s {}", t)
	w("delete table %s", t)
	w("table %s {", t)
	w("    counter c_all {}")
	// live says which ports are torrents, tsock counts their bytes: apart,
	// because to keep an element of tsock alive is to count the packet again.
	w("    set live { type inet_service; size 16384; flags dynamic,timeout; timeout 1m; }")
	w("    set tsock { type inet_service; size 16384; flags dynamic,timeout; timeout 1m; counter; }")
	w("    set begun { type inet_service; size 16384; flags dynamic,timeout; timeout 1m; }")
	fam := []struct{ v, typ, ip string }{{"4", "ipv4_addr", "ip"}, {"6", "ipv6_addr", "ip6"}}
	for _, f := range fam {
		flow := f.typ + " . inet_service . inet_service"
		w("    set asked%s { type %s; size 65536; flags dynamic,timeout; timeout 10s; }", f.v, flow)
		w("    set first%s { type %s; size 4096; flags dynamic,timeout; timeout 5m; }", f.v, flow)
		w("    set mates%s { type %s; size 16384; flags dynamic,timeout; timeout 5m; }", f.v, flow)
		w("    set hello%s { type %s; size 4096; flags dynamic,timeout; timeout 2m; }", f.v, flow)
		w("    set peers%s { type %s . inet_service; size 65536; flags dynamic,timeout; timeout 20m; }", f.v, f.typ)
		w("    set tcps%s { type %s; size 16384; flags dynamic,timeout; timeout 3m; counter; }", f.v, flow)
	}
	w(`
    chain out {
        type filter hook output priority -4; policy accept;
        oifname "lo" accept
        ct direction original counter name c_all
        meta l4proto udp jump out_udp
        meta l4proto tcp ct direction original jump out_tcp
    }

    chain in {
        type filter hook input priority -4; policy accept;
        iifname "lo" accept
        ct direction reply counter name c_all
        meta l4proto udp jump in_udp
        meta l4proto tcp ct direction reply jump in_tcp
    }
`)
	// d1:ad2:id20: — a DHT question; uTP: a new connection, bare or with the
	// extension bits of uTorrent; the last one is the hello to a UDP tracker.
	w(`    chain out_udp {
        udp dport >= 1024 @th,64,96 0x64313a6164323a696432303a jump ask
        udp dport >= 1024 udp length 28 @th,64,16 0x4100 @th,128,32 0x0 jump ask
        udp dport >= 1024 udp length 38 @th,64,16 0x4102 @th,128,32 0x0 jump ask
        udp length 24 @th,64,64 0x41727101980 jump ask
        udp dport < 1024 return
        udp sport @live jump known
    }`)
	// d1:rd2:id20: — a DHT answer; many clients put the address of the asker
	// before it (d2:ip6: or d2:ip18:). Then uTP and the tracker.
	w(`    chain in_udp {
        @th,64,96 0x64313a7264323a696432303a jump answer
        @th,64,56 0x64323a6970363a @th,168,88 0x313a7264323a696432303a jump answer
        @th,64,64 0x64323a697031383a @th,272,88 0x313a7264323a696432303a jump answer
        udp length 28 @th,64,16 0x2100 jump linked
        udp length 24 @th,64,32 0x0 jump answer
        udp sport < 1024 return
        udp dport @live update @tsock { udp dport }
    }`)
	each := func(name string, lines ...string) {
		w("    chain %s {", name)
		for _, line := range lines {
			if !strings.Contains(line, "IP") {
				w("        " + line)
				continue
			}
			for _, f := range fam {
				w("        "+strings.ReplaceAll(line, "IP", f.ip), f.v)
			}
		}
		w("    }")
	}
	w("    chain ask {")
	for _, f := range fam {
		w("        update @asked%s { %s daddr . udp dport . udp sport }", f.v, f.ip)
	}
	w("        udp sport @begun update @begun { udp sport } return")
	w("        add @begun { udp sport }")
	for _, f := range fam {
		w("        update @first%s { %s daddr . udp dport . udp sport }", f.v, f.ip)
	}
	w("    }")
	each("known", "update @tsock { udp sport }",
		"IP daddr . udp dport . udp sport @asked%[1]s update @peers%[1]s { IP daddr . udp dport }",
		"IP daddr . udp dport . udp sport @mates%[1]s update @mates%[1]s { IP daddr . udp dport . udp sport } update @peers%[1]s { IP daddr . udp dport } update @live { udp sport }")
	each("answer", "IP saddr . udp sport . udp dport @asked%s update @live { udp dport }")
	// A uTP connection: with this peer there is an exchange, not a mere question.
	each("linked", "IP saddr . udp sport . udp dport @asked%[1]s update @live { udp dport } update @mates%[1]s { IP saddr . udp sport . udp dport }")
	const hello = "0x13426974546f7272656e742070726f74" // \x13BitTorrent prot
	w("    chain out_tcp {")
	for _, f := range fam {
		if tcp {
			w("        @ih,0,128 %s update @hello%s { %s daddr . tcp dport . tcp sport } update @peers%[2]s { %[3]s daddr . tcp dport }", hello, f.v, f.ip)
		}
		w("        %s daddr . tcp dport @peers%s update @tcps%[2]s { %[1]s daddr . tcp dport . tcp sport }", f.ip, f.v)
	}
	w("    }")
	w("    chain in_tcp {")
	for _, f := range fam {
		if tcp {
			w("        @ih,0,128 %s update @hello%s { %s saddr . tcp sport . tcp dport } update @peers%[2]s { %[3]s saddr . tcp sport }", hello, f.v, f.ip)
		}
		w("        %s saddr . tcp sport @peers%s update @tcps%[2]s { %[1]s saddr . tcp sport . tcp dport }", f.ip, f.v)
	}
	w("    }")
	w("}")
	return b.String()
}

// torrentFlow is a peer and the port of the node that talks to it.
type torrentFlow struct {
	peer netip.AddrPort
	port uint16
}

// torrentRead is the table at one moment.
type torrentRead struct {
	all    uint64
	ports  map[uint16]uint64 // UDP port of the node → bytes
	firsts map[uint16]torrentFirst
	mates  []torrentFlow // uTP connections
	hellos []torrentFlow
	conns  map[torrentFlow]uint64
}

// torrentFirst is whom a UDP port of the node asked first, and how long ago.
type torrentFirst struct {
	peer netip.AddrPort
	ago  time.Duration // up to a second less
}

// xrayWho is a client as the Xray log names it.
type xrayWho struct{ user, ip string }

// name is the client whatever address he comes from.
func (w xrayWho) name() string { return cmp.Or(w.user, w.ip) }

// torrentOwner is whose a port was when it was last seen among the torrents.
type torrentOwner struct {
	who   xrayWho
	began time.Time // when the stream did
	seen  time.Time
}

// udpLine is a line of the log about a UDP stream.
type udpLine struct {
	at   time.Time
	who  xrayWho
	addr netip.Addr // not valid: the line has a name
	port uint16
}

type went struct {
	who xrayWho
	at  time.Time
}

type torrentAcc struct {
	from    time.Time
	watched time.Duration
	all     uint64
	ports   map[uint16]uint64
	portWho map[uint16]xrayWho
	mates   map[torrentFlow]xrayWho
	gone    []torrentGone
	conns   map[torrentFlow]uint64
	fresh   map[xrayWho]int // connections to peers first seen in this window
	bare    map[xrayWho]int // TCP connections to bare addresses on high ports
}

// torrentGone is what a client had on a port that another one has now.
type torrentGone struct {
	who   xrayWho
	bytes uint64
}

type torrents struct {
	a   *Agent
	now func() time.Time
	nft func(ctx context.Context, args ...string) ([]byte, error)

	table   sync.Mutex // one at a time asks or changes the table
	checked bool       // a table left by the agent before was looked for
	retryAt time.Time

	mu     sync.Mutex
	st     nodeproto.TorrentStatus
	went   map[netip.AddrPort][]went // over TCP
	udp    []udpLine
	owner  map[uint16]torrentOwner
	whose  map[torrentFlow]xrayWho                 // of the TCP connections to peers
	met    map[string]map[netip.AddrPort]time.Time // client → peers he went to
	proved map[string]time.Time
	last   torrentRead
	readAt time.Time
	cur    *torrentAcc
	ready  []nodeproto.TorrentWindow
}

func newTorrents(a *Agent) *torrents {
	t := &torrents{a: a, now: a.now, nft: runNft}
	t.clear()
	return t
}

// clear forgets what was seen; the caller holds mu.
func (t *torrents) clear() {
	t.went, t.udp, t.owner = map[netip.AddrPort][]went{}, nil, map[uint16]torrentOwner{}
	t.whose, t.met, t.proved = map[torrentFlow]xrayWho{}, map[string]map[netip.AddrPort]time.Time{}, map[string]time.Time{}
	t.last, t.readAt = torrentRead{}, t.now()
}

func (t *torrents) status() *nodeproto.TorrentStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	st := t.st
	return &st
}

func (t *torrents) on() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.st.Mode != ""
}

func (t *torrents) fail(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.st = nodeproto.TorrentStatus{Error: err.Error()}
}

// handle brings the watch to what the panel wants (nil: no word on it).
func (t *torrents) handle(ctx context.Context, sp *nodeproto.TorrentSpec) {
	if sp == nil {
		return
	}
	t.table.Lock()
	defer t.table.Unlock()
	if sp.Mode != nodeproto.TorrentWatch {
		t.off(ctx)
		return
	}
	if t.a.cfg.Mode != nodeproto.ModeManage {
		t.fail(errors.New("агент в режиме «только наблюдать»: таблицу в nftables ставить нельзя"))
		return
	}
	if t.on() || t.now().Before(t.retryAt) {
		return
	}
	noTCP, err := t.load(ctx)
	if err != nil {
		t.retryAt = t.now().Add(torrentRetry)
		t.fail(err)
		t.a.log.Warn("наблюдение за торрентами не включено", "err", err)
		return
	}
	t.checked = true
	t.mu.Lock()
	t.clear()
	t.st = nodeproto.TorrentStatus{Mode: nodeproto.TorrentWatch, NoTCP: noTCP}
	t.mu.Unlock()
	t.a.log.Info("наблюдение за торрентами включено", "tcp", !noTCP)
}

// load puts the table in anew: its counters start from zero.
func (t *torrents) load(ctx context.Context) (noTCP bool, err error) {
	if _, ok := lookPath("nft"); !ok {
		return false, errors.New("nftables не установлен")
	}
	defer os.Remove(rooted(torrentFile))
	for _, tcp := range []bool{true, false} {
		if err = putFile(torrentFile, []byte(renderTorrent(tcp)), 0o600); err != nil {
			return false, err
		}
		if _, err = runCmd(ctx, 30*time.Second, "nft", "-f", rooted(torrentFile)); err == nil {
			return !tcp, nil
		}
	}
	return false, fmt.Errorf("таблица не загрузилась: %v", err)
}

// off takes the table away; the caller holds table.
func (t *torrents) off(ctx context.Context) {
	if !t.on() && t.checked {
		t.mu.Lock()
		t.st.Error = ""
		t.mu.Unlock()
		return
	}
	f, n, _ := strings.Cut(nodeproto.TorrentTable, " ")
	have, err := hasTable(ctx, f, n)
	if have {
		_, err = runCmd(ctx, 15*time.Second, "nft", "delete", "table", f, n)
	}
	if err != nil && have {
		t.a.log.Warn("таблица наблюдения за торрентами не снята", "err", err)
		return
	}
	t.checked, t.retryAt = true, time.Time{}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closeLocked()
	t.clear()
	t.st = nodeproto.TorrentStatus{}
}

// blockedOut: such an outbound lets nothing through (telemetry.Blocked).
var blockedOut = regexp.MustCompile(`(?i)block|black|reject|deny`)

// visit notes a line of the Xray log. Of TCP only bare addresses count:
// torrents have no names to go to.
func (t *torrents) visit(l xrayLine, at time.Time) {
	if !l.Accepted || l.UDP && (l.Port == 53 || l.Port == 443) || !l.UDP && l.Port < 1024 {
		return
	}
	a, err := netip.ParseAddr(l.Host)
	if err != nil && !l.UDP {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.st.Mode == "" || blockedOut.MatchString(l.Out) {
		return
	}
	// The line these were cut from must not stay in memory with them.
	who := xrayWho{strings.Clone(l.User), strings.Clone(l.IP)}
	if l.UDP {
		if len(t.udp) < maxWent {
			t.udp = append(t.udp, udpLine{at, who, a.Unmap(), uint16(l.Port)})
		}
		return
	}
	k := netip.AddrPortFrom(a.Unmap(), uint16(l.Port))
	list, ok := t.went[k]
	if !ok && len(t.went) >= maxWent {
		return
	}
	t.window(t.now()).bare[who]++
	for i := range list {
		if list[i].who == who {
			list[i].at = at
			return
		}
	}
	if len(list) >= 4 { // the one who was there longest ago gives way
		old := 0
		for i := range list {
			if list[i].at.Before(list[old].at) {
				old = i
			}
		}
		list = slices.Delete(list, old, old+1)
	}
	t.went[k] = append(list, went{who, at})
}

// find says who went there. Two clients at one address: only the one who came
// just now, and only if he is alone in that. A guess would blame the wrong one.
func (t *torrents) find(k netip.AddrPort, now time.Time) (xrayWho, bool) {
	list := t.went[k]
	if len(list) == 1 {
		return list[0].who, true
	}
	n, who := 0, xrayWho{}
	for _, w := range list {
		if now.Sub(w.at) <= torrentPoll+10*time.Second {
			n, who = n+1, w.who
		}
	}
	return who, n == 1
}

// opened says whose stream began at the moment the port did, to the same
// address, or to a name and the same port: a torrent looks for its first
// peers by names (router.bittorrent.com:6881).
func (t *torrents) opened(f torrentFirst, now time.Time) (xrayWho, bool) {
	began := now.Add(time.Second/2 - f.ago)
	var by [2]struct {
		who xrayWho
		n   int
	}
	for _, l := range t.udp {
		// The port opens after its line: a name takes a while to look up.
		if d := began.Sub(l.at); l.port != f.peer.Port() || d < -1500*time.Millisecond || d > 3*time.Second {
			continue
		}
		c := &by[0]
		if !l.addr.IsValid() {
			c = &by[1]
		} else if l.addr != f.peer.Addr() {
			continue
		}
		if c.n == 0 || c.who.name() != l.who.name() {
			c.who, c.n = l.who, c.n+1
		}
	}
	for _, c := range by {
		if c.n > 0 {
			return c.who, c.n == 1 // two at one moment: nobody is blamed
		}
	}
	return xrayWho{}, false
}

// window is the one at hand; the caller holds mu.
func (t *torrents) window(now time.Time) *torrentAcc {
	from := now.Truncate(torrentWindow)
	if t.cur != nil && !t.cur.from.Equal(from) {
		t.closeLocked()
	}
	if t.cur == nil {
		t.cur = &torrentAcc{from: from, ports: map[uint16]uint64{}, portWho: map[uint16]xrayWho{}, mates: map[torrentFlow]xrayWho{},
			conns: map[torrentFlow]uint64{}, fresh: map[xrayWho]int{}, bare: map[xrayWho]int{}}
	}
	return t.cur
}

// grown is how much a counter went up; one that is less than before started anew.
func grown(now, before uint64) uint64 {
	if now < before {
		return now
	}
	return now - before
}

// account adds one reading of the table to the window.
func (t *torrents) account(r torrentRead, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.st.Mode == "" {
		return
	}
	w := t.window(now)
	w.watched += min(max(now.Sub(t.readAt), 0), 2*torrentPoll)
	w.all += grown(r.all, t.last.all)

	for port, n := range r.ports {
		o, ok := t.owner[port]
		// It began anew: another stream if the log has a line for it. If not,
		// the same one after a pause, or nobody knows whose.
		if f, seen := r.firsts[port]; seen && (!ok || now.Add(-f.ago).Sub(o.began) > 2*time.Second) {
			if who, found := t.opened(f, now); found {
				o, ok = torrentOwner{who: who, began: now.Add(-f.ago)}, true
			} else if ok && o.seen.Before(t.readAt) {
				ok = false
				delete(t.owner, port)
			}
		}
		if was, had := w.portWho[port]; had && (!ok || was.name() != o.who.name()) {
			w.gone = append(w.gone, torrentGone{was, w.ports[port]})
			delete(w.portWho, port)
			delete(w.ports, port)
		}
		w.ports[port] += grown(n, t.last.ports[port])
		if ok {
			o.seen = now
			t.owner[port], w.portWho[port], t.proved[o.who.name()] = o, o.who, now
		}
	}
	maps.DeleteFunc(t.owner, func(_ uint16, o torrentOwner) bool { return now.Sub(o.seen) > portKeep })
	for _, f := range r.mates {
		if who, ok := w.portWho[f.port]; ok {
			if _, had := w.mates[f]; !had { // it outlives the stream it was seen in
				w.mates[f] = who
			}
		}
	}
	for f, n := range r.conns {
		before, seen := t.last.conns[f]
		if d := grown(n, before); d > 0 {
			w.conns[f] += d
		}
		who, ok := t.whose[f]
		if !ok {
			if who, ok = t.find(f.peer, now); ok {
				t.whose[f] = who
			}
		}
		if ok && !seen {
			w.fresh[who]++
		}
		if ok && (!seen || n != before) {
			m := t.met[who.name()]
			if m == nil {
				m = map[netip.AddrPort]time.Time{}
				t.met[who.name()] = m
			}
			if m[f.peer] = now; len(m) >= swarm {
				t.proved[who.name()] = now
			}
		}
	}
	for _, h := range r.hellos {
		if who, ok := t.whose[h]; ok {
			t.proved[who.name()] = now
		}
	}
	for f := range t.whose {
		_, open := r.conns[f]
		_, used := w.conns[f]
		if !open && !used {
			delete(t.whose, f)
		}
	}
	for k, list := range t.went {
		if list = slices.DeleteFunc(list, func(x went) bool { return now.Sub(x.at) > wentKeep }); len(list) == 0 {
			delete(t.went, k)
		} else {
			t.went[k] = list
		}
	}
	t.udp = slices.DeleteFunc(t.udp, func(l udpLine) bool { return now.Sub(l.at) > portKeep+torrentPoll })
	for who, m := range t.met {
		maps.DeleteFunc(m, func(_ netip.AddrPort, at time.Time) bool { return now.Sub(at) > wentKeep })
		if len(m) == 0 {
			delete(t.met, who)
		}
	}
	for who, at := range t.proved {
		if now.Sub(at) > provedKeep {
			delete(t.proved, who)
		}
	}
	t.last, t.readAt = r, now
}

// closeLocked finishes the window; the caller holds mu.
func (t *torrents) closeLocked() {
	c := t.cur
	t.cur = nil
	if c == nil || c.watched < time.Second {
		return
	}
	w := nodeproto.TorrentWindow{From: c.from.UTC(), Secs: int(min(c.watched, torrentWindow) / time.Second), All: c.all}
	users := map[xrayWho]*nodeproto.TorrentUser{}
	user := func(who xrayWho) *nodeproto.TorrentUser {
		u := users[who]
		if u == nil {
			u = &nodeproto.TorrentUser{User: who.user, IP: who.ip}
			users[who] = u
		}
		return u
	}
	for port, n := range c.ports {
		c.gone = append(c.gone, torrentGone{c.portWho[port], n})
	}
	for _, g := range c.gone {
		if g.bytes == 0 {
			continue
		}
		u := user(g.who)
		u.Ports++
		u.UDP += g.bytes
		w.UDP += g.bytes
	}
	type place struct {
		who  xrayWho
		peer netip.AddrPort
	}
	others := map[place]int{}
	mates := map[place]struct{}{}
	for f, who := range c.mates {
		mates[place{who, f.peer}] = struct{}{}
	}
	for f, n := range c.conns {
		who, known := t.whose[f]
		if _, ok := t.proved[who.name()]; known && !ok {
			others[place{who, f.peer}]++
			continue
		}
		u := user(who)
		u.Conns++
		u.TCP += n
		w.TCP += n
		if known {
			mates[place{who, f.peer}] = struct{}{}
		}
	}
	ports := map[xrayWho]map[int]int{}
	for m := range mates {
		if ports[m.who] == nil {
			ports[m.who] = map[int]int{}
		}
		ports[m.who][int(m.peer.Port())]++
		user(m.who).Peers++
	}
	for who, l := range ports {
		user(who).Swarm = topPorts(l)
	}
	for who, n := range c.bare {
		if _, ok := t.proved[who.name()]; ok && n > c.fresh[who] {
			user(who).Maybe = n - c.fresh[who]
		}
	}
	for _, u := range users {
		w.Users = append(w.Users, *u)
	}
	sort.Slice(w.Users, func(i, j int) bool {
		a, b := w.Users[i], w.Users[j]
		if a.UDP+a.TCP != b.UDP+b.TCP {
			return a.UDP+a.TCP > b.UDP+b.TCP
		}
		return a.User+"|"+a.IP < b.User+"|"+b.IP
	})
	w.Users = w.Users[:min(len(w.Users), nodeproto.MaxTorrentUsers)]
	for p, n := range others {
		w.Others = append(w.Others, nodeproto.TorrentOther{User: p.who.user, IP: p.who.ip, Host: p.peer.Addr().String(), Port: int(p.peer.Port()), N: n})
	}
	sort.Slice(w.Others, func(i, j int) bool {
		a, b := w.Others[i], w.Others[j]
		if a.N != b.N {
			return a.N > b.N
		}
		return a.Host+a.User < b.Host+b.User
	})
	w.Others = w.Others[:min(len(w.Others), nodeproto.MaxTorrentOthers)]
	t.ready = append(t.ready, w)
	if over := len(t.ready) - nodeproto.MaxTorrentWindows; over > 0 {
		t.ready = slices.Clone(t.ready[over:])
	}
}

func topPorts(l map[int]int) []nodeproto.TorrentPort {
	var out []nodeproto.TorrentPort
	for p, n := range l {
		out = append(out, nodeproto.TorrentPort{Port: p, N: n})
	}
	slices.SortFunc(out, func(a, b nodeproto.TorrentPort) int { return cmp.Or(b.N-a.N, a.Port-b.Port) })
	return out[:min(len(out), nodeproto.MaxTorrentPorts)]
}

// take hands out the finished windows; putBack returns them when the panel
// did not get them.
func (t *torrents) take() []nodeproto.TorrentWindow {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cur != nil && t.now().Sub(t.cur.from) >= torrentWindow {
		t.closeLocked()
	}
	w := t.ready
	t.ready = nil
	return w
}

func (t *torrents) putBack(w []nodeproto.TorrentWindow) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ready = append(w, t.ready...)
	if over := len(t.ready) - nodeproto.MaxTorrentWindows; over > 0 {
		t.ready = slices.Clone(t.ready[over:])
	}
}

// read asks for the sets one by one: several in one call confuse some
// versions of nft, which then find only the last of them.
func (t *torrents) read(ctx context.Context) (torrentRead, error) {
	f, n, _ := strings.Cut(nodeproto.TorrentTable, " ")
	ask := [][2]string{{"counter", "c_all"}, {"set", "tsock"}}
	for _, v := range []string{"4", "6"} {
		ask = append(ask, [2]string{"set", "first" + v}, [2]string{"set", "mates" + v}, [2]string{"set", "hello" + v}, [2]string{"set", "tcps" + v})
	}
	var all []byte
	for _, a := range ask {
		out, err := t.nft(ctx, "-j", "list", a[0], f, n, a[1])
		if err != nil {
			return torrentRead{}, fmt.Errorf("%s: %w", a[1], err)
		}
		all = append(append(all, out...), '\n')
	}
	return parseTorrent(all)
}

// parseTorrent reads what nft printed: one JSON document for each question.
func parseTorrent(out []byte) (torrentRead, error) {
	r := torrentRead{ports: map[uint16]uint64{}, firsts: map[uint16]torrentFirst{}, conns: map[torrentFlow]uint64{}}
	type elem struct {
		Elem struct {
			Val     json.RawMessage `json:"val"`
			Expires int             `json:"expires"` // whole seconds
			Counter struct {
				Bytes uint64 `json:"bytes"`
			} `json:"counter"`
		} `json:"elem"`
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var doc struct {
			Nftables []struct {
				Counter *struct {
					Bytes uint64 `json:"bytes"`
				} `json:"counter"`
				Set *struct {
					Name string `json:"name"`
					Elem []elem `json:"elem"`
				} `json:"set"`
			} `json:"nftables"`
		}
		if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
			return r, nil
		} else if err != nil {
			return r, fmt.Errorf("ответ nft не разобран: %w", err)
		}
		for _, o := range doc.Nftables {
			if o.Counter != nil {
				r.all = o.Counter.Bytes
			}
			if o.Set == nil {
				continue
			}
			for _, e := range o.Set.Elem {
				if o.Set.Name == "tsock" {
					var port uint16
					if json.Unmarshal(e.Elem.Val, &port) == nil {
						r.ports[port] = e.Elem.Counter.Bytes
					}
					continue
				}
				f, ok := flowOf(e.Elem.Val)
				if !ok {
					continue
				}
				switch strings.TrimRight(o.Set.Name, "46") {
				case "first":
					// A port that began again: the later one.
					ago := portKeep - time.Duration(e.Elem.Expires)*time.Second
					if was, ok := r.firsts[f.port]; !ok || ago < was.ago {
						r.firsts[f.port] = torrentFirst{f.peer, ago}
					}
				case "mates":
					r.mates = append(r.mates, f)
				case "hello":
					r.hellos = append(r.hellos, f)
				case "tcps":
					r.conns[f] = e.Elem.Counter.Bytes
				}
			}
		}
	}
}

// flowOf reads {"concat": ["1.2.3.4", 6881, 40000]}.
func flowOf(raw json.RawMessage) (f torrentFlow, ok bool) {
	var v struct {
		Concat []json.RawMessage `json:"concat"`
	}
	if json.Unmarshal(raw, &v) != nil || len(v.Concat) != 3 {
		return f, false
	}
	var a netip.Addr
	var port uint16
	if json.Unmarshal(v.Concat[0], &a) != nil || json.Unmarshal(v.Concat[1], &port) != nil || json.Unmarshal(v.Concat[2], &f.port) != nil {
		return f, false
	}
	f.peer = netip.AddrPortFrom(a.Unmap(), port)
	return f, true
}

func (t *torrents) poll(ctx context.Context) {
	t.table.Lock()
	defer t.table.Unlock()
	if !t.on() {
		return
	}
	at := t.now()
	r, err := t.read(ctx)
	if err == nil {
		t.account(r, at)
		return
	}
	// Another program emptied nftables: handle puts the table back.
	f, n, _ := strings.Cut(nodeproto.TorrentTable, " ")
	if have, e := hasTable(ctx, f, n); e == nil && !have {
		err = errors.New("таблицу наблюдения убрала другая программа, ставлю заново")
		t.retryAt = t.now().Add(time.Minute)
		t.fail(err)
	}
	t.a.log.Warn("наблюдение за торрентами: таблица не прочитана", "err", err)
}

func (t *torrents) run(ctx context.Context) {
	tick := time.NewTicker(torrentPoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			t.poll(ctx)
		}
	}
}
