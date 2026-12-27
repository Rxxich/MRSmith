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
// Xray log says whose it was. A watch refuses nothing, blocking is told of in
// torrent_block.go.
//
// Once Xray closes a port, the kernel gives it to the next stream, most often
// another client's site or game. So a port stays a torrent for a minute only,
// which every answer and every packet to a uTP peer begins anew, and what it
// sends to sites and DNS (ports below 1024) never counts.
//
// Of a UDP stream Xray logs only the first address, the moment it opens the
// port, however many follow. So the kernel keeps the first address of a port
// and when that was, and the line of the same moment tells the client. Of TCP
// every address has its line, but Xray tries a dead one five times, each from
// a new port: only connections somebody answered count.
//
// TCP to high ports that are no peers' is counted apart. What a connection had
// before its peer was known is added to the torrent. Where Xray refuses the UDP
// of torrents, their peers come from a tracker and nothing in the encrypted TCP
// can be read. Such a torrent is told by how the client behaves (crowded).
// What is left of a client who has a torrent is shown as not proved.
//
// A connection that was open before the table shows no start. An open torrent
// still asks for one block after another. For an encrypted one the end of the
// log tells who opened it (torrent_past.go).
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

// torrentSet is how the table is made.
type torrentSet struct {
	tcp   bool  // look for the start of a torrent in TCP: kernels before 5.16 cannot
	block bool  // cut the peers off
	ports []int // ports of peers that stay
}

// renderTorrent is the table. Every packet looks a port up once: the kernel
// adds the bytes to it with each lookup.
func renderTorrent(set torrentSet) string {
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	t := nodeproto.TorrentTable
	w("table %s {}", t)
	w("delete table %s", t)
	w("table %s {", t)
	w("    counter c_all {}")
	w("    counter c_web {}")
	// live says which ports are torrents, tsock counts their bytes: apart,
	// because to keep an element of tsock alive is to count the packet again.
	w("    set live { type inet_service; size 16384; flags dynamic,timeout; timeout 1m; }")
	w("    set tsock { type inet_service; size 16384; flags dynamic,timeout; timeout 1m; counter; }")
	w("    set begun { type inet_service; size 16384; flags dynamic,timeout; timeout 1m; }")
	fam := []struct{ v, typ, ip string }{{"4", "ipv4_addr", "ip"}, {"6", "ipv6_addr", "ip6"}}
	for _, f := range fam {
		place := f.typ + " . inet_service"
		flow := place + " . inet_service"
		w("    set asked%s { type %s; size 65536; flags dynamic,timeout; timeout 10s; }", f.v, flow)
		w("    set first%s { type %s; size 16384; flags dynamic,timeout; timeout 5m; }", f.v, flow)
		w("    set mates%s { type %s; size 16384; flags dynamic,timeout; timeout 5m; }", f.v, flow)
		w("    set hello%s { type %s; size 4096; flags dynamic,timeout; timeout 2m; }", f.v, flow)
		w("    set peers%s { type %s; size 65536; flags dynamic,timeout; timeout 20m; }", f.v, place)
		w("    set tcps%s { type %s; size 16384; flags dynamic,timeout; timeout 3m; counter; }", f.v, flow)
		w("    set rest%s { type %s; size 16384; flags dynamic,timeout; timeout 3m; counter; }", f.v, flow)
		w("    set coded%s { type %s; size 65536; flags dynamic,timeout; timeout 20m; }", f.v, place)
		if set.block {
			w("    set bad%s { type %s; size 65536; flags dynamic,timeout; timeout 20m; }", f.v, place)
			w("    set wary%s { type %s; size 65536; flags timeout; timeout 30m; }", f.v, place) // waryLife
			w("    set stale%s { type %s; size 16384; flags timeout; timeout 10m; }", f.v, flow)
			w("    set clean%s { type %s; size 65536; }", f.v, place)
			w("    set own%s { type %s; size 16384; }", f.v, place)
			w("    set cutu%s { type %s; size 16384; flags dynamic,timeout; timeout 5m; }", f.v, flow)
			w("    set cutt%s { type %s; size 16384; flags dynamic,timeout; timeout 5m; }", f.v, flow)
		}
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
	ask := "ask"
	if set.block {
		ask = "refuse"
	}
	// d1:ad2:id20: — a DHT question; d1:ad2:bsi1e2:id20: — the very first one
	// of qBittorrent, the one Xray logs; uTP: a new connection, bare or with the
	// extension bits of uTorrent; the last one is the hello to a UDP tracker.
	w(`    chain out_udp {
        udp dport >= 1024 @th,64,96 0x64313a6164323a696432303a jump %[1]s
        udp dport >= 1024 @th,64,96 0x64313a6164323a6273693165 jump %[1]s
        udp dport >= 1024 udp length 28 @th,64,16 0x4100 @th,128,32 0x0 jump %[1]s
        udp dport >= 1024 udp length 38 @th,64,16 0x4102 @th,128,32 0x0 jump %[1]s
        udp length 24 @th,64,64 0x41727101980 jump %[1]s
        udp dport 443 counter name c_web return
        udp dport < 1024 return
        udp sport @live jump known
    }`, ask)
	// d1:rd2:id20: — a DHT answer; many clients put the address of the asker
	// before it (d2:ip6: or d2:ip18:). Then uTP and the tracker.
	w(`    chain in_udp {
        @th,64,96 0x64313a7264323a696432303a jump answer
        @th,64,56 0x64323a6970363a @th,168,88 0x313a7264323a696432303a jump answer
        @th,64,64 0x64323a697031383a @th,272,88 0x313a7264323a696432303a jump answer
        udp length 28 @th,64,16 0x2100 jump linked
        udp length 24 @th,64,32 0x0 jump answer
        udp sport 443 counter name c_web return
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
	each("ask", "update @asked%s { IP daddr . udp dport . udp sport }", "jump note")
	// note keeps whom a port asked first.
	each("note", "udp sport @begun update @begun { udp sport } return", "add @begun { udp sport }",
		"update @first%s { IP daddr . udp dport . udp sport }")
	known := []string{"update @tsock { udp sport }",
		"IP daddr . udp dport . udp sport @asked%[1]s update @peers%[1]s { IP daddr . udp dport }",
		"IP daddr . udp dport . udp sport @mates%[1]s update @mates%[1]s { IP daddr . udp dport . udp sport } update @peers%[1]s { IP daddr . udp dport } update @live { udp sport }"}
	if set.block {
		known = append([]string{"IP daddr . udp dport . udp sport @mates%s jump refuse"}, known...)
	}
	each("known", known...)
	each("answer", "IP saddr . udp sport . udp dport @asked%s update @live { udp dport }")
	// A uTP connection: with this peer there is an exchange, not a mere question.
	each("linked", "IP saddr . udp sport . udp dport @asked%[1]s update @live { udp dport } update @mates%[1]s { IP saddr . udp sport . udp dport }")

	// \x13BitTorrent prot, and the question for a block of 16 KB, which who
	// downloads sends all the time. Sites need not be looked through for it.
	hello, block := "@ih,0,128 0x13426974546f7272656e742070726f74", "@ih,0,40 0x0000000d06 @ih,104,32 0x00004000"
	const known2bad = "IP daddr . tcp dport @wary%[1]s IP daddr . tcp dport @coded%[1]s jump guilty"
	var out, fresh []string
	if set.block {
		out = append(out, "tcp flags & (syn | rst) == syn jump fresh")
		fresh = []string{"IP daddr . tcp dport @peers%s jump cut", "tcp dport < 1024 return", "IP daddr . tcp dport @bad%s jump guess", known2bad}
	}
	out = append(out, "tcp flags & (syn | rst) != 0x0 return")
	if set.tcp {
		out = append(out, hello+" jump spoke")
	}
	if set.block {
		out = append(out, "IP daddr . tcp dport @peers%s jump cut")
	}
	// A long download may ask nothing over UDP: the peer stays one meanwhile.
	out = append(out, "IP daddr . tcp dport @peers%[1]s update @peers%[1]s { IP daddr . tcp dport } update @tcps%[1]s { IP daddr . tcp dport . tcp sport } return",
		"tcp dport { 80, 443 } counter name c_web return", "tcp dport < 1024 return")
	if set.tcp {
		out = append(out, block+" jump spoke")
	}
	if set.block {
		out = append(out, "IP daddr . tcp dport @bad%s jump guess", "IP daddr . tcp dport . tcp sport @stale%s jump guess")
	}
	// The first two packets after the one that opens a connection: the last
	// step of the handshake and what the client says first.
	out = append(out, "ct original packets 2-3 jump start")
	if set.block { // whichever comes last: the word of the agent or the start
		out = append(out, known2bad)
	}
	each("out_tcp", append(out, "update @rest%s { IP daddr . tcp dport . tcp sport }")...)
	if set.block {
		each("fresh", fresh...)
	}
	each("start", startLines()...)
	each("secret", "update @coded%s { IP daddr . tcp dport }")
	// A set that is full ends its rule: the verdict has one of its own.
	spoke := []string{"update @hello%s { IP daddr . tcp dport . tcp sport }", "update @peers%s { IP daddr . tcp dport }"}
	if set.block {
		spoke = append(spoke, "jump cut")
		each("guilty", "update @bad%s { IP daddr . tcp dport }", "jump guess")
		// Not proved: a program of his own is let through.
		each("guess", "IP daddr . tcp dport @own%s return", "jump cut")
	}
	each("spoke", spoke...)
	each("heard", "update @hello%s { IP saddr . tcp sport . tcp dport }", "update @peers%s { IP saddr . tcp sport }")

	in := []string{"tcp flags & (syn | rst) != 0x0 return"}
	if set.tcp {
		in = append(in, hello+" jump heard")
	}
	in = append(in, "IP saddr . tcp sport @peers%[1]s update @tcps%[1]s { IP saddr . tcp sport . tcp dport } return",
		"tcp sport { 80, 443 } counter name c_web return", "tcp sport < 1024 return")
	if set.tcp {
		in = append(in, block+" jump heard")
	}
	each("in_tcp", append(in, "update @rest%s { IP saddr . tcp sport . tcp dport }")...)
	if set.block {
		// A place other clients use as well is a server, whoever else goes there.
		refuse, cut := []string{"IP daddr . udp dport @clean%s goto ask"}, []string{"tcp dport " + portSet(chatPorts, set.ports) + " return", "IP daddr . tcp dport @clean%s return"}
		if len(set.ports) > 0 {
			refuse = append([]string{"udp dport " + portSet(set.ports) + " goto ask"}, refuse...)
		}
		each("refuse", append(refuse, "udp dport >= 1024 update @peers%s { IP daddr . udp dport }", "update @cutu%s { IP daddr . udp dport . udp sport }", "jump note", "drop")...)
		each("cut", append(cut, "update @cutt%s { IP daddr . tcp dport . tcp sport }", "reject with tcp reset")...)
	}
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
	web    uint64
	ports  map[uint16]uint64 // UDP port of the node → bytes
	firsts map[uint16]torrentFirst
	mates  []torrentFlow // uTP connections
	hellos []torrentFlow
	conns  map[torrentFlow]uint64 // TCP to peers → bytes
	rest   map[torrentFlow]uint64 // other TCP to high ports
	coded  map[netip.AddrPort]bool
	// Whom blocking cut off, and how long ago: over UDP and TCP.
	cutUDP map[torrentFlow]time.Duration
	cutTCP map[torrentFlow]time.Duration
	// Only a new table asks for these (heritage).
	peers, wary, bad []netip.AddrPort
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
	who   xrayWho
	since time.Time
	at    time.Time
	busy  time.Time // when a connection he has there last had data
	peer  bool      // the kernel was told it is a peer of his
	near  bool      // he first went there soon after signs of a torrent
	own   bool      // he goes there again and again: a program of his, no peer
	tries int       // how often within a minute
	from  time.Time // when that minute began
}

// again counts how often he goes there. A torrent goes to a peer once or
// twice, a program that is cut off tries on and on.
func (x *went) again(at time.Time) {
	if d := at.Sub(x.from); d < 0 || d >= time.Minute {
		x.from, x.tries = at, 0
	}
	x.tries++
	x.own = x.own || x.tries >= ownTries
}

// used is when he last had to do with the place.
func (x went) used() time.Time {
	if x.busy.After(x.at) {
		return x.busy
	}
	return x.at
}

// torrentPlace is a client and a peer of his.
type torrentPlace struct {
	who  xrayWho
	peer netip.AddrPort
}

type torrentAcc struct {
	from    time.Time
	watched time.Duration
	all     uint64
	web     uint64
	ports   map[uint16]uint64
	portWho map[uint16]xrayWho
	mates   map[torrentFlow]xrayWho
	gone    []torrentGone
	conns   map[torrentFlow]uint64
	rest    map[torrentFlow]uint64
	coded   map[netip.AddrPort]bool
	// cut are peers a client was cut off from; true: over UDP, that is proof.
	cut map[torrentPlace]bool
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
	// script gives nft a list of commands.
	script func(ctx context.Context, script string) error
	// direct tells the kernel the same without nft; script is for when it fails.
	direct func([]setOrder) error

	table   sync.Mutex // one at a time asks or changes the table
	checked bool       // a table left by the agent before was looked for
	retryAt time.Time
	want    string // what the table was made for
	pollAt  time.Time
	cost    time.Duration // of the last reading

	mu     sync.Mutex
	st     nodeproto.TorrentStatus
	went   map[netip.AddrPort][]went // over TCP
	udp    []udpLine
	owner  map[uint16]torrentOwner
	whose  map[torrentFlow]xrayWho                 // of the TCP connections
	met    map[string]map[netip.AddrPort]time.Time // client → peers he went to
	proved map[string]time.Time
	crowds map[string]crowdSeen
	fed    map[string]map[netip.AddrPort]uint64 // client → bytes with places nothing is known of
	roams  map[string]*roamer
	// dark are the open connections that began as an encrypted torrent does,
	// and those that were there before the table: how they began is not known.
	dark    map[torrentFlow]bool
	darkAt  time.Time     // when the latter were listed
	telling time.Duration // it took to tell the kernel the last time
	hurry   bool          // somebody may have a torrent: look sooner
	moved   bool          // there is news for the kernel
	told    told
	anew    bool // the kernel took nothing the last time
	last    torrentRead
	readAt  time.Time
	cur     *torrentAcc
	split   time.Time // when a window ended before its five minutes did
	ready   []nodeproto.TorrentWindow
}

func newTorrents(a *Agent) *torrents {
	t := &torrents{a: a, now: a.now, nft: runNft, script: nftScript, direct: tellSets}
	t.st.Block = true
	t.clear()
	return t
}

// clear forgets what was seen; the caller holds mu.
func (t *torrents) clear() {
	t.went, t.udp, t.owner = map[netip.AddrPort][]went{}, nil, map[uint16]torrentOwner{}
	t.whose, t.met, t.proved = map[torrentFlow]xrayWho{}, map[string]map[netip.AddrPort]time.Time{}, map[string]time.Time{}
	t.crowds, t.fed, t.told = map[string]crowdSeen{}, map[string]map[netip.AddrPort]uint64{}, newTold()
	t.roams, t.dark = map[string]*roamer{}, map[torrentFlow]bool{}
	t.anew = false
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
	t.st = nodeproto.TorrentStatus{Block: true, Error: err.Error()}
}

// handle brings the table to what the panel wants (nil: no word on it).
func (t *torrents) handle(ctx context.Context, sp *nodeproto.TorrentSpec) {
	if sp == nil {
		return
	}
	t.table.Lock()
	defer t.table.Unlock()
	if sp.Mode != nodeproto.TorrentWatch && sp.Mode != nodeproto.TorrentBlock {
		t.off(ctx)
		return
	}
	if t.a.cfg.Mode != nodeproto.ModeManage {
		t.fail(errors.New("агент в режиме «только наблюдать»: таблицу в nftables ставить нельзя"))
		return
	}
	set := torrentSet{block: sp.Mode == nodeproto.TorrentBlock}
	if set.block {
		for _, p := range sp.Ports {
			if p > 0 && p < 1<<16 && len(set.ports) < nodeproto.MaxTorrentFree {
				set.ports = append(set.ports, p)
			}
		}
	}
	want, on := sp.Mode+" "+portSet(set.ports), t.on()
	if on && t.want == want || t.now().Before(t.retryAt) {
		return
	}
	was := t.heritage(ctx)
	noTCP, err := t.load(ctx, set, carry(was, set.block))
	if err != nil {
		t.retryAt = t.now().Add(torrentRetry)
		if !on { // or the table before goes on
			t.fail(err)
		}
		t.a.log.Warn("таблица для торрентов не поставлена", "режим", sp.Mode, "err", err)
		return
	}
	t.checked, t.want = true, want
	t.mu.Lock()
	if on { // who has a torrent is known, only the counters begin anew
		t.closeLocked()
		t.last, t.readAt, t.told, t.moved, t.anew = torrentRead{coded: was.coded}, t.now(), newTold(), true, false
	} else {
		t.clear()
		t.last.coded, t.dark, t.darkAt = was.coded, openFlows(), t.now()
	}
	t.st = nodeproto.TorrentStatus{Mode: sp.Mode, Block: true, NoTCP: noTCP}
	t.mu.Unlock()
	t.pollAt = t.now().Add(torrentHurry - torrentPoll) // what goes on already is to be known soon
	if !on {
		t.recall(rooted(t.a.xrayLogDir() + "/access.log"))
	}
	t.a.log.Info("торренты", "режим", sp.Mode, "tcp", !noTCP)
}

// load puts the table in anew: its counters start from zero.
func (t *torrents) load(ctx context.Context, set torrentSet, more string) (noTCP bool, err error) {
	if _, ok := lookPath("nft"); !ok {
		return false, errors.New("nftables не установлен")
	}
	defer os.Remove(rooted(torrentFile))
	for _, set.tcp = range []bool{true, false} {
		if err = putFile(torrentFile, []byte(renderTorrent(set)+more), 0o600); err != nil {
			return false, err
		}
		if _, err = runCmd(ctx, 30*time.Second, "nft", "-f", rooted(torrentFile)); err == nil {
			return !set.tcp, nil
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
	t.st = nodeproto.TorrentStatus{Block: true}
}

// blockedOut: such an outbound lets nothing through (telemetry.Blocked).
var blockedOut = regexp.MustCompile(`(?i)block|black|reject|deny`)

// visit hears of a line of the Xray log.
func (t *torrents) visit(l xrayLine, at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.note(l, at, nil)
}

// note keeps where a client went. Of TCP only bare addresses count: torrents
// have no names to go to. A messenger has ports of its own. What is long ago
// matters only for the places with a connection open; the caller holds mu.
func (t *torrents) note(l xrayLine, at time.Time, open map[netip.AddrPort]bool) {
	if !l.Accepted || l.UDP && (l.Port == 53 || l.Port == 443) || !l.UDP && (l.Port < 1024 || slices.Contains(chatPorts, l.Port)) {
		return
	}
	a, err := netip.ParseAddr(l.Host)
	if err != nil && !l.UDP {
		return
	}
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
	t.roam(who.name(), k, at)
	if t.now().Sub(at) > wentKeep && !open[k] {
		return
	}
	list, ok := t.went[k]
	if !ok && len(t.went) >= maxWent {
		return
	}
	for i := range list {
		if x := &list[i]; x.who == who { // the end of the log may be read after a newer line
			if at.Before(x.since) {
				x.since = at
			}
			if at.After(x.at) {
				x.at = at
			}
			x.again(at)
			t.moved = true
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
	t.went[k], t.moved = append(list, went{who: who, since: at, at: at, near: t.lately(who.name(), at), tries: 1, from: at}), true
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
	if t.cur != nil && !t.cur.from.Truncate(torrentWindow).Equal(from) {
		t.closeLocked()
	}
	if t.cur == nil {
		if t.split.After(from) { // a second one with the same start would take the place of the first
			from = t.split
		}
		t.cur = &torrentAcc{from: from, ports: map[uint16]uint64{}, portWho: map[uint16]xrayWho{}, mates: map[torrentFlow]xrayWho{},
			conns: map[torrentFlow]uint64{}, rest: map[torrentFlow]uint64{}, coded: map[netip.AddrPort]bool{}, cut: map[torrentPlace]bool{}}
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

// ownerOf says whose a UDP port is; the caller holds mu.
func (t *torrents) ownerOf(port uint16, r torrentRead, now time.Time) (torrentOwner, bool) {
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
	return o, ok
}

// meet notes that a client went to a peer; who goes to several has a torrent.
func (t *torrents) meet(who string, peer netip.AddrPort, now time.Time) {
	m := t.met[who]
	if m == nil {
		m = map[netip.AddrPort]time.Time{}
		t.met[who] = m
	}
	if m[peer] = now; len(m) >= swarm {
		t.proved[who] = now
	}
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
	w.web += grown(r.web, t.last.web)

	for port, n := range r.ports {
		o, ok := t.ownerOf(port, r, now)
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
		if ok && (!seen || n != before) {
			t.meet(who.name(), f.peer, now)
			t.busy(f.peer, who, now)
		}
	}
	// The sets keep a cut for longer than a reading: count the new ones.
	fresh := func(ago time.Duration) bool { return now.Add(-ago).After(t.readAt.Add(-time.Second)) }
	for f, ago := range r.cutUDP {
		if !fresh(ago) {
			continue
		}
		o, ok := t.ownerOf(f.port, r, now)
		if ok {
			o.seen = now
			t.owner[f.port], t.proved[o.who.name()] = o, now
		}
		w.cut[torrentPlace{o.who, f.peer}] = true
	}
	for f, ago := range r.cutTCP {
		if !fresh(ago) {
			continue
		}
		who, ok := t.find(f.peer, now)
		if ok && !r.coded[f.peer] {
			t.meet(who.name(), f.peer, now)
		}
		p := torrentPlace{who, f.peer}
		w.cut[p] = w.cut[p]
	}
	for _, h := range r.hellos {
		if who, ok := t.whose[h]; ok {
			t.proved[who.name()] = now
		}
	}
	for f, n := range r.rest {
		d := grown(n, t.last.rest[f])
		if d > 0 {
			w.rest[f] += d
		}
		if _, ok := t.whose[f]; !ok {
			if who, ok := t.find(f.peer, now); ok {
				t.whose[f] = who
			}
		}
		if who, ok := t.whose[f]; ok && d > 0 {
			t.busy(f.peer, who, now)
		}
		if r.coded[f.peer] { // the kernel forgets it after a while
			t.dark[f] = true
		}
		if who, ok := t.whose[f]; ok && t.dark[f] {
			w.coded[f.peer] = true
			m := t.fed[who.name()]
			if m == nil {
				m = map[netip.AddrPort]uint64{}
				t.fed[who.name()] = m
			}
			m[f.peer] = max(m[f.peer], n)
		}
	}
	if now.Sub(t.darkAt) > oldKeep { // those left are the ones with data
		maps.DeleteFunc(t.dark, func(f torrentFlow, _ bool) bool { _, open := r.rest[f]; return !open })
	}
	for f := range t.whose {
		_, open := r.conns[f]
		_, used := w.conns[f]
		_, open2 := r.rest[f]
		_, used2 := w.rest[f]
		if !open && !used && !open2 && !used2 {
			delete(t.whose, f)
		}
	}
	for k, list := range t.went {
		if list = slices.DeleteFunc(list, func(x went) bool { return now.Sub(x.used()) > wentKeep }); len(list) == 0 {
			delete(t.went, k)
		} else {
			t.went[k] = list
		}
	}
	for who, m := range t.fed {
		maps.DeleteFunc(m, func(k netip.AddrPort, _ uint64) bool { _, ok := t.visitOf(k, who); return !ok })
		if len(m) == 0 {
			delete(t.fed, who)
		}
	}
	t.crowded(now)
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
	t.last, t.readAt, t.moved = r, now, true
}

// closeLocked finishes the window; the caller holds mu.
func (t *torrents) closeLocked() {
	c := t.cur
	t.cur = nil
	if c == nil || c.watched < time.Second {
		return
	}
	if now := t.now(); now.Truncate(torrentWindow).Equal(c.from.Truncate(torrentWindow)) {
		t.split = now.Truncate(time.Second)
	}
	w := nodeproto.TorrentWindow{From: c.from.UTC(), Secs: int(min(c.watched, torrentWindow) / time.Second), All: c.all, Web: c.web, Block: t.st.Mode == nodeproto.TorrentBlock}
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
	others, hit := map[torrentPlace]int{}, map[torrentPlace]bool{}
	mates := map[torrentPlace]struct{}{}
	has := func(who xrayWho) bool { // a torrent
		_, ok := t.proved[who.name()]
		return ok || t.crowds[who.name()].mixed
	}
	// What went to a peer before it was known to be one.
	known := map[netip.AddrPort]bool{}
	for f := range c.conns {
		known[f.peer] = true
	}
	for f, n := range c.rest {
		if known[f.peer] {
			c.conns[f] += n
			delete(c.rest, f)
			continue
		}
		who, ok := t.whose[f]
		if !ok || !c.coded[f.peer] || !t.peerOf(f.peer, who.name()) {
			continue
		}
		u := user(who)
		u.Conns++
		u.TCP += n
		u.Guess += n
		w.TCP += n
		mates[torrentPlace{who, f.peer}] = struct{}{}
		delete(c.rest, f)
	}
	for f, who := range c.mates {
		mates[torrentPlace{who, f.peer}] = struct{}{}
	}
	for f, n := range c.conns {
		who, known := t.whose[f]
		if known && !has(who) {
			others[torrentPlace{who, f.peer}]++
			continue
		}
		u := user(who)
		u.Conns++
		u.TCP += n
		w.TCP += n
		if known {
			mates[torrentPlace{who, f.peer}] = struct{}{}
		}
	}
	for p, sure := range c.cut {
		if p.who != (xrayWho{}) && !sure && !has(p.who) {
			others[p]++
			hit[p] = true
			continue
		}
		user(p.who).Cut++
		w.Cut++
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
	unsure := map[torrentPlace]struct{}{}
	for f, n := range c.rest {
		w.Rest += n
		who, ok := t.whose[f]
		if !ok {
			continue
		}
		if _, many := t.crowds[who.name()]; !has(who) && !many {
			continue
		}
		u := user(who)
		u.MaybeTCP += n
		p := torrentPlace{who, f.peer}
		if _, had := unsure[p]; !had {
			unsure[p] = struct{}{}
			u.Maybe++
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
		w.Others = append(w.Others, nodeproto.TorrentOther{User: p.who.user, IP: p.who.ip, Host: p.peer.Addr().String(), Port: int(p.peer.Port()), N: n, Cut: hit[p]})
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
	if t.cur != nil && t.now().Sub(t.cur.from.Truncate(torrentWindow)) >= torrentWindow {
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
	ask := [][2]string{{"counter", "c_all"}, {"counter", "c_web"}, {"set", "tsock"}}
	for _, v := range []string{"4", "6"} {
		for _, set := range []string{"first", "mates", "hello", "tcps", "rest", "coded"} {
			ask = append(ask, [2]string{"set", set + v})
		}
		if strings.HasPrefix(t.want, nodeproto.TorrentBlock) {
			ask = append(ask, [2]string{"set", "cutu" + v}, [2]string{"set", "cutt" + v})
		}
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
	r := torrentRead{ports: map[uint16]uint64{}, firsts: map[uint16]torrentFirst{}, conns: map[torrentFlow]uint64{}, rest: map[torrentFlow]uint64{},
		coded: map[netip.AddrPort]bool{}, cutUDP: map[torrentFlow]time.Duration{}, cutTCP: map[torrentFlow]time.Duration{}}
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
					Name  string `json:"name"`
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
			if o.Counter != nil && o.Counter.Name == "c_all" {
				r.all = o.Counter.Bytes
			} else if o.Counter != nil {
				r.web = o.Counter.Bytes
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
				ago := portKeep - time.Duration(e.Elem.Expires)*time.Second // of first, cutu and cutt
				switch strings.TrimRight(o.Set.Name, "46") {
				case "first":
					// A port that began again: the later one.
					if was, ok := r.firsts[f.port]; !ok || ago < was.ago {
						r.firsts[f.port] = torrentFirst{f.peer, ago}
					}
				case "mates":
					r.mates = append(r.mates, f)
				case "hello":
					r.hellos = append(r.hellos, f)
				case "tcps":
					r.conns[f] = e.Elem.Counter.Bytes
				case "rest":
					r.rest[f] = e.Elem.Counter.Bytes
				case "coded":
					r.coded[f.peer] = true
				case "peers":
					r.peers = append(r.peers, f.peer)
				case "wary":
					r.wary = append(r.wary, f.peer)
				case "bad":
					r.bad = append(r.bad, f.peer)
				case "cutu":
					r.cutUDP[f] = ago
				case "cutt":
					r.cutTCP[f] = ago
				}
			}
		}
	}
}

// flowOf reads {"concat": ["1.2.3.4", 6881, 40000]}; a place has no third part.
func flowOf(raw json.RawMessage) (f torrentFlow, ok bool) {
	var v struct {
		Concat []json.RawMessage `json:"concat"`
	}
	if json.Unmarshal(raw, &v) != nil || len(v.Concat) < 2 || len(v.Concat) > 3 {
		return f, false
	}
	var a netip.Addr
	var port uint16
	if json.Unmarshal(v.Concat[0], &a) != nil || json.Unmarshal(v.Concat[1], &port) != nil || len(v.Concat) == 3 && json.Unmarshal(v.Concat[2], &f.port) != nil {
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
	t.pollAt = at
	r, err := t.read(ctx)
	if err == nil {
		t.account(r, at)
		t.cost = t.now().Sub(at)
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

// due says whether to read the table now: often while blocking and somebody
// may just have begun a torrent, but on a busy node no more than a twentieth
// of the time.
func (t *torrents) due() bool {
	t.table.Lock()
	ago, rest := t.now().Sub(t.pollAt), max(torrentHurry, 20*t.cost)
	t.table.Unlock()
	t.mu.Lock()
	defer t.mu.Unlock()
	return ago >= torrentPoll || t.hurry && t.st.Mode == nodeproto.TorrentBlock && ago >= rest
}

// pace is how often to read the Xray log and to tell the kernel what is in it:
// every new peer goes on until then.
func (t *torrents) pace() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.st.Mode != nodeproto.TorrentBlock || len(t.crowds) == 0 && !t.hurry {
		return torrentQuick
	}
	return min(torrentQuick, max(torrentChase*time.Duration(1+len(t.went)/5000), 20*t.telling))
}

func (t *torrents) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(t.pace()):
			if t.due() {
				t.poll(ctx)
			}
			t.enforce(ctx)
		}
	}
}
