package agent

import (
	"context"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// Blocking of torrents. The connection to a peer is cut, the client is not:
// his sites, games and calls go on.
//
// The kernel does most of it alone. A question in the language of torrents
// over UDP is dropped, and whom it was for is a peer over TCP too. What says
// "BitTorrent protocol" over TCP is reset.
//
// Encrypted TCP to peers that a tracker named has no sign at all. There the
// agent tells the client by how he behaves (crowded) and names the places he
// goes to: wary. That alone cuts nothing. A connection to such a place is
// reset when it also begins as an encrypted torrent does, with 96 to 608 bytes
// that are no TLS, HTTP, SSH or RDP. So a game or a server of his own stays.
//
// Never cut are the ports of messengers, the ports the admin named, and every
// place that a client without a torrent goes to as well: a server, no peer.
// Nor, unless the kernel saw the language of torrents there, a place that the
// client goes to again and again.
//
// Of a connection older than the table nobody saw the start, and the kernel
// forgets the start of one that is open for long. If it is that of a client
// with a torrent and to no place of his own, it is cut, once: stale. The next
// one to the same place is looked at as any other.

const (
	torrentQuick = xrayPoll
	// torrentChase: the same while somebody has an encrypted torrent.
	torrentChase = 250 * time.Millisecond
	// torrentHurry: how often to read the table while somebody may have a torrent.
	torrentHurry = 2 * time.Second

	// crowd: who went to so many bare addresses, in half as many networks and
	// at half as many ports at least, and exchanged data with some of them, has
	// a torrent. To try a list of proxies or servers is not enough.
	crowd = 20
	// crowdFed: with so many of them, in as many networks, it exchanged at
	// least crowdBytes each.
	crowdFed   = 5
	crowdBytes = 64 << 10
	// crowdKeep: once told, he has a torrent while he goes on like that.
	crowdKeep = 5 * time.Minute
	// crowdRest: or so long after the last proof. Cut off from all it knows, his
	// program asks around once in ten minutes, and then finds a peer or two.
	crowdRest = 15 * time.Minute
	// ownBefore: a place he went to so long before the torrent is his own.
	ownBefore = 30 * time.Second
	// ownTries within a minute to one place: a program of his own.
	ownTries = 20
	// crowdLate: how long a torrent goes on before it is told, where nothing
	// shows when it began.
	crowdLate = 90 * time.Second

	// waryLife: as long as the set wary keeps a place. To add it once more does
	// not prolong that: after wearyKeep it is taken out and put in anew.
	waryLife  = 30 * time.Minute
	wearyKeep = 25 * time.Minute
	maxClean  = 20_000
	maxOwn    = 5_000
)

// chatPorts are what messengers, calls and push services use beside 443:
// WhatsApp, Telegram, XMPP, Apple and Google push, Viber, SIP, TURN, Zoom.
var chatPorts = []int{3478, 3479, 4244, 5060, 5061, 5222, 5223, 5228, 5229, 5230, 5242, 5243, 5349, 7985, 8801, 8802}

// portSet writes a set of ports for nft, each once.
func portSet(lists ...[]int) string {
	all := slices.Concat(lists...)
	slices.Sort(all)
	var b strings.Builder
	for i, p := range slices.Compact(all) {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(strconv.Itoa(p))
	}
	return "{ " + b.String() + " }"
}

// startLines look at the first packet with data of a TCP connection. An
// encrypted torrent begins with a key of 96 bytes and up to 512 random ones.
// The header of TCP has 20 bytes, or 32 with timestamps.
func startLines() []string {
	lines := []string{"tcp dport " + portSet(chatPorts) + " return"}
	for _, h := range []int{5, 8} {
		// TLS, "GE"T, "PO"ST, "CO"NNECT, "HT"TP, "SS"H, RDP, an open torrent.
		for _, sign := range []string{"0x1603", "0x4745", "0x504f", "0x434f", "0x4854", "0x5353", "0x0300", "0x1342"} {
			lines = append(lines, fmt.Sprintf("tcp doff %d @th,%d,16 %s return", h, h*32, sign))
		}
	}
	for _, h := range []int{5, 8} {
		lines = append(lines, fmt.Sprintf("tcp doff %d ip length %d-%d jump secret", h, 20+h*4+96, 20+h*4+608),
			fmt.Sprintf("tcp doff %d ip6 length %d-%d jump secret", h, h*4+96, h*4+608))
	}
	return lines
}

// crowdSeen is a client who has a torrent by how he behaves.
type crowdSeen struct {
	since time.Time
	at    time.Time
	mixed bool // peers at all kinds of ports; if not, it may be a launcher
}

// reach is where a client went over TCP lately.
type reach struct {
	places []netip.AddrPort
	last   time.Time
}

// spread says how many networks and ports there are among places.
func spread(places []netip.AddrPort) (nets, ports int) {
	n, p := map[netip.Prefix]bool{}, map[uint16]bool{}
	for _, k := range places {
		bits := 16
		if k.Addr().Is6() {
			bits = 32
		}
		net, _ := k.Addr().Prefix(bits)
		n[net], p[k.Port()] = true, true
	}
	return len(n), len(p)
}

// reached sorts the places by client; the caller holds mu.
func (t *torrents) reached() map[string]*reach {
	out := map[string]*reach{}
	for k, list := range t.went {
		for _, x := range list {
			r := out[x.who.name()]
			if r == nil {
				r = &reach{}
				out[x.who.name()] = r
			}
			r.places = append(r.places, k)
			if x.at.After(r.last) {
				r.last = x.at
			}
		}
	}
	return out
}

// crowded looks who goes to one address after another and exchanges data with
// them; the caller holds mu.
func (t *torrents) crowded(now time.Time) {
	t.hurry = false
	all := t.reached()
	maps.DeleteFunc(t.roams, func(who string, r *roamer) bool { return all[who] == nil && now.Sub(r.seen) > roamKeep })
	for who, r := range all {
		was, had := t.crowds[who]
		need, least, enough := crowd, uint64(crowdBytes), crowdFed
		if _, ok := t.proved[who]; ok { // he has one: a single connection is enough
			need, least, enough = crowd/2, 1, 1
		}
		many := need / 2
		places := r.places
		if had { // only what he still does
			places = nil
			for _, k := range r.places {
				if x, ok := t.visitOf(k, who); ok && now.Sub(x.used()) <= crowdKeep {
					places = append(places, k)
				}
			}
			need = crowd / 2
		}
		if len(places) < need {
			continue
		}
		nets, ports := spread(places)
		if nets < need/2 {
			continue
		}
		if had {
			was.at = now
			t.crowds[who] = was
			if was.mixed || ports < many { // or a torrent was opened beside a launcher
				continue
			}
		}
		var fed []netip.AddrPort
		for k, n := range t.fed[who] {
			if n >= least {
				fed = append(fed, k)
			}
		}
		fedNets, _ := spread(fed)
		if fedNets < enough {
			if ports >= many && now.Sub(r.last) < torrentPoll {
				t.hurry = true
			}
			continue
		}
		t.crowds[who] = crowdSeen{since: t.began(who, places, now), at: now, mixed: ports >= many}
	}
	maps.DeleteFunc(t.crowds, func(who string, c crowdSeen) bool {
		return now.Sub(c.at) > crowdKeep && now.Sub(t.proved[who]) > crowdRest
	})
}

func (t *torrents) visitOf(k netip.AddrPort, who string) (went, bool) {
	for _, x := range t.went[k] {
		if x.who.name() == who {
			return x, true
		}
	}
	return went{}, false
}

// peerOf says whether by his behaviour this place is a peer of a client: not
// one he used before the torrent or goes to all the time; the caller holds mu.
func (t *torrents) peerOf(k netip.AddrPort, who string) bool {
	c, ok := t.crowds[who]
	if !ok || !c.mixed {
		return false
	}
	x, ok := t.visitOf(k, who)
	return !ok || !x.own && (x.peer || x.near || x.since.After(c.since.Add(-ownBefore)))
}

// keepPeer: whatever becomes of his torrent, the place stays a peer of his.
func (t *torrents) keepPeer(k netip.AddrPort, who string) {
	list := t.went[k]
	for i := range list {
		if list[i].who.name() == who {
			list[i].peer = true
		}
	}
}

// innocent: nothing says that the client has a torrent, not even that he may
// be about to begin one; the caller holds mu.
func (t *torrents) innocent(who string, r *reach) bool {
	if _, ok := t.proved[who]; ok {
		return false
	}
	_, ok := t.crowds[who]
	return !ok && len(r.places) < crowd/2
}

// told is what the kernel was told last.
type told struct {
	wary  map[netip.AddrPort]time.Time
	bad   map[netip.AddrPort]time.Time
	clean map[netip.AddrPort]bool
	own   map[netip.AddrPort]bool
	stale map[torrentFlow]bool
}

func newTold() told {
	return told{map[netip.AddrPort]time.Time{}, map[netip.AddrPort]time.Time{}, map[netip.AddrPort]bool{}, map[netip.AddrPort]bool{}, map[torrentFlow]bool{}}
}

// setOrder adds places to a set, or deletes them; "flush" empties it. With
// ports it names connections: the port of the node for each place.
type setOrder struct {
	verb, set string
	places    []netip.AddrPort
	ports     []uint16
}

func (o setOrder) String() string {
	if o.verb == "flush" {
		return fmt.Sprintf("flush set %[1]s %[2]s4\nflush set %[1]s %[2]s6\n", nodeproto.TorrentTable, o.set)
	}
	return placeLines(o.verb, o.set, o.places, o.ports)
}

// orders are the changes since then, and what the kernel knows after them.
func (t *torrents) orders(now time.Time) ([]setOrder, told) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.st.Mode != nodeproto.TorrentBlock || !t.moved {
		return nil, t.told
	}
	var out []setOrder
	if t.anew {
		out = append(out, setOrder{verb: "flush", set: "clean"}, setOrder{verb: "flush", set: "own"}, setOrder{verb: "flush", set: "wary"})
	}
	next := told{maps.Clone(t.told.wary), maps.Clone(t.told.bad), map[netip.AddrPort]bool{}, map[netip.AddrPort]bool{}, maps.Clone(t.told.stale)}
	maps.DeleteFunc(next.wary, func(_ netip.AddrPort, at time.Time) bool { return now.Sub(at) > waryLife+time.Minute })
	maps.DeleteFunc(next.bad, func(_ netip.AddrPort, at time.Time) bool { return now.Sub(at) > wearyKeep })
	maps.DeleteFunc(next.stale, func(f torrentFlow, _ bool) bool { return !t.dark[f] }) // closed since
	t.crowded(now)
	var wary, again, bad, stale []netip.AddrPort
	var ports []uint16
	for who, r := range t.reached() {
		if t.innocent(who, r) {
			for _, k := range r.places {
				if len(next.clean) < maxClean {
					next.clean[k] = true
				}
			}
			continue
		}
		for _, k := range r.places {
			if !t.peerOf(k, who) {
				if x, _ := t.visitOf(k, who); x.own && len(next.own) < maxOwn {
					next.own[k] = true
				}
				continue
			}
			t.keepPeer(k, who)
			at, had := next.wary[k]
			if ago := now.Sub(at); had && ago > wearyKeep && ago < waryLife-time.Minute { // surely still there
				again, had = append(again, k), false
			}
			if !had {
				next.wary[k] = now
				wary = append(wary, k)
			}
			// Its connection was open before he was known.
			if _, had := next.bad[k]; !had && t.last.coded[k] {
				next.bad[k] = now
				bad = append(bad, k)
			}
		}
	}
	for f := range t.dark {
		if _, open := t.last.rest[f]; !open || t.last.coded[f.peer] || next.stale[f] {
			continue
		}
		who, ok := t.whose[f]
		if !ok {
			continue
		}
		if _, known := t.visitOf(f.peer, who.name()); known && t.peerOf(f.peer, who.name()) {
			next.stale[f] = true
			stale, ports = append(stale, f.peer), append(ports, f.port)
		}
	}
	t.moved = false
	for _, o := range []setOrder{{"delete", "clean", missing(t.told.clean, next.clean), nil}, {"add", "clean", missing(next.clean, t.told.clean), nil},
		{"delete", "own", missing(t.told.own, next.own), nil}, {"add", "own", missing(next.own, t.told.own), nil},
		{"delete", "wary", again, nil}, {"add", "wary", wary, nil},
		{"add", "bad", bad, nil}, {"add", "stale", stale, ports}} {
		if len(o.places) > 0 {
			out = append(out, o)
		}
	}
	return out, next
}

// missing are the places of a that b does not have.
func missing(a, b map[netip.AddrPort]bool) []netip.AddrPort {
	var out []netip.AddrPort
	for k := range a {
		if !b[k] {
			out = append(out, k)
		}
	}
	return out
}

// placeLines writes what to do with places of a set, or with connections.
func placeLines(verb, set string, places []netip.AddrPort, ports []uint16) string {
	var b strings.Builder
	for _, v := range []string{"4", "6"} {
		var list []string
		for i, k := range places {
			if k.Addr().Is4() != (v == "4") {
				continue
			}
			s := fmt.Sprintf("%s . %d", k.Addr(), k.Port())
			if ports != nil {
				s += fmt.Sprintf(" . %d", ports[i])
			}
			list = append(list, s)
		}
		if len(list) > 0 {
			fmt.Fprintf(&b, "%s element %s %s%s { %s }\n", verb, nodeproto.TorrentTable, set, v, strings.Join(list, ", "))
		}
	}
	return b.String()
}

// enforce tells the kernel of new places.
func (t *torrents) enforce(ctx context.Context) {
	t.table.Lock()
	defer t.table.Unlock()
	list, next := t.orders(t.now())
	if len(list) == 0 {
		return
	}
	at := time.Now()
	err := t.direct(list)
	if err != nil {
		var script strings.Builder
		for _, o := range list {
			script.WriteString(o.String())
		}
		err = t.script(ctx, script.String())
	}
	took := time.Since(at)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.telling = took
	if err != nil { // what the kernel has is not known: all is told again
		if !t.anew {
			t.a.log.Warn("блокировка торрентов: адреса не переданы ядру", "err", err)
		}
		next = newTold()
	}
	t.told, t.anew = next, err != nil
}
