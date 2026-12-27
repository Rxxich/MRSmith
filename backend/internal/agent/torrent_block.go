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
	// ownBefore: a place he went to so long before all that is his own.
	ownBefore = 2 * time.Minute

	wearyKeep = 25 * time.Minute // less than the timeout of the set wary
	maxClean  = 20_000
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
	for who, r := range t.reached() {
		was, had := t.crowds[who]
		need, least := crowd, uint64(crowdBytes)
		if _, ok := t.proved[who]; ok { // over UDP: a connection is enough
			need, least = crowd/2, 1
		}
		places := r.places
		if had { // only what he still does
			places = nil
			for _, k := range r.places {
				if x, ok := t.visitOf(k, who); ok && now.Sub(x.at) <= crowdKeep {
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
			continue
		}
		var fed []netip.AddrPort
		for k, n := range t.fed[who] {
			if n >= least {
				fed = append(fed, k)
			}
		}
		fedNets, _ := spread(fed)
		if fedNets < crowdFed {
			if ports >= need/2 && now.Sub(r.last) < torrentPoll {
				t.hurry = true
			}
			continue
		}
		t.crowds[who] = crowdSeen{since: now, at: now, mixed: ports >= need/2}
	}
	maps.DeleteFunc(t.crowds, func(_ string, c crowdSeen) bool { return now.Sub(c.at) > crowdKeep })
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
// one he used long before the torrent; the caller holds mu.
func (t *torrents) peerOf(k netip.AddrPort, who string) bool {
	c, ok := t.crowds[who]
	if !ok || !c.mixed {
		return false
	}
	x, ok := t.visitOf(k, who)
	return !ok || x.since.After(c.since.Add(-ownBefore))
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
}

func newTold() told {
	return told{map[netip.AddrPort]time.Time{}, map[netip.AddrPort]time.Time{}, map[netip.AddrPort]bool{}}
}

// setOrder adds places to a set, or deletes them; "flush" empties it.
type setOrder struct {
	verb, set string
	places    []netip.AddrPort
}

func (o setOrder) String() string {
	if o.verb == "flush" {
		return fmt.Sprintf("flush set %[1]s %[2]s4\nflush set %[1]s %[2]s6\n", nodeproto.TorrentTable, o.set)
	}
	return placeLines(o.verb, o.set, o.places)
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
		out = append(out, setOrder{verb: "flush", set: "clean"})
	}
	next := told{maps.Clone(t.told.wary), maps.Clone(t.told.bad), map[netip.AddrPort]bool{}}
	old := func(_ netip.AddrPort, at time.Time) bool { return now.Sub(at) > wearyKeep }
	maps.DeleteFunc(next.wary, old)
	maps.DeleteFunc(next.bad, old)
	t.crowded(now)
	var wary, bad, clean, gone []netip.AddrPort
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
				continue
			}
			if _, had := next.wary[k]; !had {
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
	for k := range next.clean {
		if !t.told.clean[k] {
			clean = append(clean, k)
		}
	}
	for k := range t.told.clean {
		if !next.clean[k] {
			gone = append(gone, k)
		}
	}
	t.moved = false
	for _, o := range []setOrder{{"delete", "clean", gone}, {"add", "clean", clean}, {"add", "wary", wary}, {"add", "bad", bad}} {
		if len(o.places) > 0 {
			out = append(out, o)
		}
	}
	return out, next
}

// placeLines writes what to do with places of a set.
func placeLines(verb, set string, places []netip.AddrPort) string {
	var b strings.Builder
	for _, v := range []string{"4", "6"} {
		var list []string
		for _, k := range places {
			if k.Addr().Is4() == (v == "4") {
				list = append(list, fmt.Sprintf("%s . %d", k.Addr(), k.Port()))
			}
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

// carry is what a new table is given of the old one, so that connections it
// did not see begin are cut as well; the caller holds mu.
func (t *torrents) carry() string {
	var peers []netip.AddrPort
	seen := map[netip.AddrPort]bool{}
	for f := range t.last.conns {
		if !seen[f.peer] {
			seen[f.peer] = true
			peers = append(peers, f.peer)
		}
	}
	var b strings.Builder
	b.WriteString(placeLines("add", "peers", peers))
	ports := map[uint16]bool{}
	for _, m := range t.last.mates {
		v := "6"
		if m.peer.Addr().Is4() {
			v = "4"
		}
		fmt.Fprintf(&b, "add element %s mates%s { %s . %d . %d timeout 20m }\n", nodeproto.TorrentTable, v, m.peer.Addr(), m.peer.Port(), m.port)
		if !ports[m.port] {
			ports[m.port] = true
			fmt.Fprintf(&b, "add element %s live { %d timeout 20m }\n", nodeproto.TorrentTable, m.port)
		}
	}
	return b.String()
}
