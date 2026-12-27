package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func torFlow(peer string, port uint16) torrentFlow {
	return torrentFlow{netip.MustParseAddrPort(peer), port}
}

func testTorrents(t *testing.T, now *time.Time) *torrents {
	t.Helper()
	a := New(&Config{Mode: nodeproto.ModeManage}, slog.New(slog.DiscardHandler))
	a.now = func() time.Time { return *now }
	a.tor = newTorrents(a)
	a.tor.st.Mode = nodeproto.TorrentWatch
	a.tor.direct = func([]setOrder) error { return errors.ErrUnsupported } // never the kernel of who tests
	return a.tor
}

func TestTorrentWatch(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	w := testTorrents(t, &now)
	log := func(line string) {
		l, ok := parseXray("2026/12/26 12:00:01 from " + line)
		if !ok {
			t.Fatalf("not read: %s", line)
		}
		w.visit(l, now)
	}
	// 101 runs a torrent, 202 plays, 303 calls a server that is a peer too,
	// 404 and 505 both asked the same well-known node at one moment, 606
	// asked it before the port was there, 707 found his peers by a name.
	log("9.9.9.6:1 accepted udp:8.8.4.4:6881 [IN >> OUT] email: 606")
	log("9.9.9.6:1 accepted udp:5.5.5.5:6881 [IN >> OUT] email: 606")
	now = now.Add(10 * time.Second)
	log("9.9.9.1:1 accepted udp:5.5.5.5:6881 [IN >> OUT] email: 101")
	log("9.9.9.7:1 accepted udp:router.example:6881 [IN >> OUT] email: 707")
	log("9.9.9.8:1 accepted udp:9.9.9.9:6881 [IN >> BLOCK] email: 808")
	log("9.9.9.1:2 accepted tcp:5.5.5.5:6881 [IN >> OUT] email: 101")
	log("9.9.9.1:3 accepted tcp:7.7.7.7:50001 [IN >> OUT] email: 101")
	log("9.9.9.1:3 accepted tcp:7.7.7.8:443 [IN >> OUT] email: 101")
	log("9.9.9.1:3 accepted tcp:x.com:8443 [IN >> OUT] email: 101")
	log("9.9.9.2:1 accepted udp:4.4.4.4:27015 [IN >> OUT] email: 202")
	log("9.9.9.3:1 accepted tcp:6.6.6.6:9222 [IN >> OUT] email: 303")
	log("9.9.9.4:1 accepted udp:8.8.4.4:6881 [IN >> OUT] email: 404")
	log("9.9.9.5:1 accepted udp:8.8.4.4:6881 [IN >> OUT] email: 505")

	// 101 had 90 bytes with 7.7.7.7 and nothing proves they were a torrent; the
	// first 50 with 5.5.5.5 went before it was a peer. 909 has no torrent.
	log("9.9.9.9:1 accepted tcp:7.7.7.9:9000 [IN >> OUT] email: 909")
	rest := map[torrentFlow]uint64{torFlow("7.7.7.7:50001", 50003): 60, torFlow("7.7.7.7:50001", 50004): 30, torFlow("7.7.7.9:9000", 50005): 11, torFlow("5.5.5.5:6881", 50001): 50}

	// 101 exchanges data with two over uTP, one of them over TCP too.
	mates := []torrentFlow{torFlow("5.5.5.5:6881", 40001), torFlow("5.5.5.6:6881", 40001), torFlow("5.5.5.7:50123", 40001), torFlow("8.8.4.4:6881", 40004)}
	r := torrentRead{all: 10_000, web: 4000, rest: rest, mates: mates, ports: map[uint16]uint64{40001: 1000, 40004: 70, 40007: 7}, conns: map[torrentFlow]uint64{
		torFlow("5.5.5.5:6881", 50001): 300, torFlow("6.6.6.6:9222", 50002): 40,
	}, firsts: map[uint16]torrentFirst{
		40001: {netip.MustParseAddrPort("5.5.5.5:6881"), 30 * time.Second},
		40004: {netip.MustParseAddrPort("8.8.4.4:6881"), 30 * time.Second},
		40007: {netip.MustParseAddrPort("6.7.8.9:6881"), 30 * time.Second},
	}}
	now = now.Add(30 * time.Second)
	w.account(r, now)
	// The first port goes on, its counter grows; then it was closed and
	// opened again by somebody else: the counter starts anew.
	now = now.Add(30 * time.Second)
	r.all, r.ports = 30_000, map[uint16]uint64{40001: 5000, 40004: 70, 40007: 7}
	w.account(r, now)
	if got := w.take(); got != nil {
		t.Fatalf("an open window was handed out: %+v", got)
	}
	now = now.Add(5 * time.Minute)
	got := w.take()
	if len(got) != 1 {
		t.Fatalf("windows: %+v", got)
	}
	g := got[0]
	if g.All != 30_000 || g.Secs != 70 || g.UDP != 5077 || g.TCP != 350 || g.Web != 4000 || g.Rest != 101 {
		t.Errorf("sums: %+v", g)
	}
	want := []nodeproto.TorrentUser{
		{User: "101", IP: "9.9.9.1", Ports: 1, Conns: 1, UDP: 5000, TCP: 350, Maybe: 1, MaybeTCP: 90, Peers: 3, Swarm: []nodeproto.TorrentPort{{Port: 6881, N: 2}, {Port: 50123, N: 1}}},
		{Ports: 1, UDP: 70}, // two clients asked the same node: nobody is blamed
		{User: "707", IP: "9.9.9.7", Ports: 1, UDP: 7},
	}
	if fmt.Sprint(g.Users) != fmt.Sprint(want) {
		t.Errorf("users:\n%+v\nwant\n%+v", g.Users, want)
	}
	if fmt.Sprint(g.Others) != fmt.Sprint([]nodeproto.TorrentOther{{User: "303", IP: "9.9.9.3", Host: "6.6.6.6", Port: 9222, N: 1}}) || g.Others[0].Cut {
		t.Errorf("others: %+v", g.Others)
	}
	w.putBack(got)
	if again := w.take(); len(again) != 1 {
		t.Errorf("windows given back: %+v", again)
	}
}

// Switched inside five minutes: the counts before and after are two windows,
// and neither takes the place of the other.
func TestTorrentSplit(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 1, 0, 0, time.UTC)
	w := testTorrents(t, &now)
	var all uint64
	read := func(ago time.Duration, more uint64) {
		now, all = now.Add(ago), all+more
		w.account(torrentRead{all: all}, now)
		w.last, w.readAt = torrentRead{all: all}, now
	}
	w.readAt = now
	read(30*time.Second, 100)
	for range 2 {
		w.closeLocked()
		w.last, all = torrentRead{}, 0
		read(30*time.Second, 7)
	}
	read(4*time.Minute, 1)
	now = now.Add(5 * time.Minute)
	var got []string
	for _, g := range w.take() {
		got = append(got, fmt.Sprint(g.From.Format("15:04:05"), " ", g.All))
	}
	if want := "[12:00:00 100 12:01:30 7 12:02:00 7 12:05:00 1]"; fmt.Sprint(got) != want {
		t.Errorf("%v, want %s", got, want)
	}
}

// A port that was a torrent goes to another client: the new one is not blamed.
func TestTorrentPortReused(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	w := testTorrents(t, &now)
	see := func(user, to string) {
		l, _ := parseXray("2026/12/26 12:00:01 from 9.9.9.9:1 accepted udp:" + to + " [IN >> OUT] email: " + user)
		w.visit(l, now)
	}
	see("101", "5.5.5.5:6881")
	first := func(peer string) map[uint16]torrentFirst {
		return map[uint16]torrentFirst{40001: {netip.MustParseAddrPort(peer), 30 * time.Second}}
	}
	w.account(torrentRead{ports: map[uint16]uint64{40001: 1000}, firsts: first("5.5.5.5:6881")}, now.Add(30*time.Second))
	w.account(torrentRead{}, now.Add(60*time.Second)) // the port is quiet
	now = now.Add(5 * time.Minute)
	see("202", "5.5.5.6:6881")
	w.account(torrentRead{ports: map[uint16]uint64{40001: 9}, firsts: first("5.5.5.6:6881")}, now.Add(30*time.Second))
	now = now.Add(5 * time.Minute)
	got := w.take()
	if len(got) != 2 || got[0].Users[0].User != "101" || got[1].Users[0].User != "202" || got[1].Users[0].UDP != 9 {
		t.Fatalf("windows: %+v", got)
	}
}

// The same without a quiet time long enough to notice, and a torrent that
// paused: it is still the same client's unless the port began anew.
func TestTorrentPortOwner(t *testing.T) {
	start := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		quiet int    // polls without the port
		began bool   // the port asked anew after a pause
		line  string // whose stream the log says it was
		want  string // whose the last 9 bytes are; the first 1000 are 101's
	}{
		"goes on":                    {want: "101"},
		"paused":                     {quiet: 2, want: "101"},
		"asks again, never gone":     {began: true, want: "101"},
		"another client at once":     {began: true, line: "202", want: "202"},
		"another client after it":    {quiet: 2, began: true, line: "202", want: "202"},
		"began anew, nobody knows":   {quiet: 2, began: true},
		"too long ago to be the one": {quiet: 11},
	} {
		now := start
		w := testTorrents(t, &now)
		see := func(user, to string) {
			l, _ := parseXray("2026/12/26 12:00:01 from 9.9.9.9:1 accepted udp:" + to + " [IN >> OUT] email: " + user)
			w.visit(l, now)
		}
		first := func(peer string) map[uint16]torrentFirst {
			return map[uint16]torrentFirst{40001: {netip.MustParseAddrPort(peer), 30 * time.Second}}
		}
		see("101", "5.5.5.5:6881")
		now = now.Add(torrentPoll)
		w.account(torrentRead{ports: map[uint16]uint64{40001: 1000}, firsts: first("5.5.5.5:6881")}, now)
		for range c.quiet {
			now = now.Add(torrentPoll)
			w.account(torrentRead{}, now)
		}
		if c.line != "" {
			see(c.line, "5.5.5.6:6881")
		}
		now = now.Add(torrentPoll)
		r := torrentRead{ports: map[uint16]uint64{40001: 9}}
		if c.began {
			r.firsts = first("5.5.5.6:6881")
		}
		w.account(r, now)
		now = now.Add(torrentWindow)
		got, want := map[string]uint64{}, map[string]uint64{"101": 1000}
		want[c.want] += 9
		for _, win := range w.take() {
			for _, u := range win.Users {
				got[u.User] += u.UDP
			}
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}

// Whose the UDP is stays unknown, but he goes to one peer after another.
func TestTorrentSwarm(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	w := testTorrents(t, &now)
	r := torrentRead{conns: map[torrentFlow]uint64{}}
	for i := range 4 {
		user, ip := "101", "9.9.9.1"
		if i == 3 {
			user, ip = "303", "9.9.9.3"
		} else if i == 2 {
			ip = "9.9.9.2" // from another address
		}
		peer := fmt.Sprintf("5.5.5.%d:6881", i)
		l, _ := parseXray("2026/12/26 12:00:01 from " + ip + ":1 accepted tcp:" + peer + " [IN >> OUT] email: " + user)
		w.visit(l, now)
		r.conns[torFlow(peer, uint16(50000+i))] = 100
	}
	w.account(r, now.Add(30*time.Second))
	now = now.Add(5 * time.Minute)
	got := w.take()
	if len(got) != 1 || got[0].TCP != 300 || len(got[0].Users) != 2 || len(got[0].Others) != 1 || got[0].Others[0].User != "303" {
		t.Fatalf("windows: %+v", got)
	}
}

// swarmOf is what a client does who has an encrypted torrent: it goes to n
// places, i says which; data went to those the function fed gives bytes for.
func (t *torrents) swarmOf(user string, n int, place func(int) string, fed func(int) uint64, now time.Time) torrentRead {
	r := torrentRead{rest: map[torrentFlow]uint64{}, coded: map[netip.AddrPort]bool{}}
	for i := range n {
		l, _ := parseXray("2026/12/26 12:00:01 from 9.9.9.1:1 accepted tcp:" + place(i) + " [IN >> OUT] email: " + user)
		t.visit(l, now)
		if b := fed(i); b > 0 {
			f := torFlow(place(i), uint16(40000+i))
			r.rest[f], r.coded[f.peer] = b, true
		}
	}
	return r
}

func anyPeer(i int) string { return fmt.Sprintf("5.%d.5.%d:%d", i, i, 6000+i) }

func firstTen(i int) uint64 {
	if i < 10 {
		return 100 << 10
	}
	return 0
}

// Xray refuses the UDP of the torrent and its TCP is encrypted: nothing in it
// can be read, but nobody else exchanges data with so many places in all kinds
// of networks and at all kinds of ports.
func TestTorrentCrowd(t *testing.T) {
	const chat, game, home = "6.6.6.6:5222", "6.6.6.7:7777", "6.6.6.8:9443"
	all := uint64(10 * 100 << 10)
	for name, c := range map[string]struct {
		n              int
		place          func(int) string
		fed            func(int) uint64
		torrent, maybe uint64 // of his; a messenger and a game have 900 each beside it
	}{
		"a torrent":               {crowd, anyPeer, firstTen, all, 900 + 900},
		"too few":                 {crowd - 3, anyPeer, firstTen, 0, 0},
		"one port, as a launcher": {crowd, func(i int) string { return fmt.Sprintf("5.%d.5.%d:27032", i, i) }, firstTen, 0, all + 900 + 900},
		"one network":             {crowd, func(i int) string { return fmt.Sprintf("5.5.5.%d:%d", i, 6000+i) }, firstTen, 0, 0},
		"a list of proxies tried": {2 * crowd, anyPeer, func(i int) uint64 {
			if i == 0 {
				return 50 << 20 // the one he took
			}
			return 3000
		}, 0, 0},
	} {
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		w := testTorrents(t, &now)
		see := func(user, dst string) {
			l, _ := parseXray("2026/12/26 12:00:01 from 9.9.9.1:1 accepted tcp:" + dst + " [IN >> OUT] email: " + user)
			w.visit(l, now)
		}
		// His own server, encrypted too, was there long before the torrent.
		see("101", home)
		now = now.Add(ownBefore + time.Minute)
		see("101", chat)
		see("101", game)
		see("202", "6.6.6.9:9000")
		r := w.swarmOf("101", c.n, c.place, c.fed, now)
		r.rest[torFlow(chat, 50001)], r.rest[torFlow(game, 50002)], r.rest[torFlow(home, 50003)], r.rest[torFlow("6.6.6.9:9000", 50004)] = 900, 900, 900, 50
		r.coded[netip.MustParseAddrPort(chat)], r.coded[netip.MustParseAddrPort(home)] = true, true
		w.account(r, now.Add(torrentPoll))
		now = now.Add(torrentWindow)
		g := w.take()[0]
		var u nodeproto.TorrentUser
		if len(g.Users) > 0 {
			u = g.Users[0]
		}
		if len(g.Users) > 1 || u.TCP != c.torrent || u.Guess != c.torrent || g.TCP != c.torrent || u.MaybeTCP != c.maybe || len(g.Others) != 0 {
			t.Errorf("%s: %+v", name, g)
		}
	}
}

// What blocking tells the kernel: the peers of who has a torrent, never a
// place of his own or one that others use too.
func TestTorrentOrders(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	w := testTorrents(t, &now)
	var sent []string
	fail := false
	w.script = func(_ context.Context, s string) error {
		sent = append(sent, s)
		if fail {
			return errors.New("no such element")
		}
		return nil
	}
	see := func(user, dst string) {
		l, _ := parseXray("2026/12/26 12:00:01 from 9.9.9.1:1 accepted tcp:" + dst + " [IN >> OUT] email: " + user)
		w.visit(l, now)
	}
	next := func() string {
		sent = nil
		w.enforce(context.Background())
		return strings.Join(sent, "")
	}
	see("202", "7.7.7.7:9000")
	if got := next(); got != "" {
		t.Fatalf("a watch gave orders: %s", got)
	}
	w.st.Mode = nodeproto.TorrentBlock
	see("101", "6.6.6.8:9443") // his own
	now = now.Add(ownBefore + time.Minute)
	see("202", anyPeer(3))
	see("303", "[2a00::7]:9000")
	got := next()
	for _, want := range []string{"add element inet mrsmith_torrent clean4 { ", "7.7.7.7 . 9000", "5.3.5.3 . 6003", "clean6 { 2a00::7 . 9000 }"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %s", want, got)
		}
	}
	if got := next(); got != "" {
		t.Errorf("told again: %s", got)
	}
	// A torrent begins. Nothing is known of it until data went to some.
	r := w.swarmOf("101", crowd, anyPeer, firstTen, now)
	if got := next(); strings.Contains(got, "wary") || strings.Contains(got, "bad") || !strings.Contains(got, "delete element inet mrsmith_torrent clean4 { 6.6.6.8 . 9443 }") || !w.hurry {
		t.Errorf("before the proof: %s", got)
	}
	w.account(r, now.Add(torrentPoll))
	got = next()
	wary, bad, _ := strings.Cut(got, "add element inet mrsmith_torrent bad4")
	if strings.Count(wary, " . ") != crowd || strings.Count(bad, " . ") != 10 || strings.Contains(got, "6.6.6.8") || strings.Contains(got, "clean") {
		t.Errorf("the peers: %s", got)
	}
	see("101", "5.200.5.5:7000")
	if got := next(); got != "add element inet mrsmith_torrent wary4 { 5.200.5.5 . 7000 }\n" {
		t.Errorf("one more peer: %s", got)
	}
	// The kernel took nothing: all is told anew, with an empty list first.
	fail = true
	see("202", "7.7.7.8:9000")
	next()
	fail = false
	see("202", "7.7.7.8:9000")
	if got := next(); !strings.HasPrefix(got, "flush set inet mrsmith_torrent clean4\n") || !strings.Contains(got, "7.7.7.7 . 9000") || !strings.Contains(got, "wary4") {
		t.Errorf("not told anew: %s", got)
	}
	// It ended: after a while he is a client as any other.
	for range 6 {
		now = now.Add(torrentWindow)
		w.account(torrentRead{}, now)
	}
	if len(w.crowds) != 0 {
		t.Errorf("a torrent for ever: %+v", w.crowds)
	}
}

// Whom blocking cut off, each peer once, and whom it hit without proof.
func TestTorrentCut(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	w := testTorrents(t, &now)
	w.st.Mode = nodeproto.TorrentBlock
	for _, line := range []string{"udp:5.5.5.5:6881 [IN >> OUT] email: 101", "tcp:5.5.5.5:6881 [IN >> OUT] email: 101", "tcp:6.6.6.6:9000 [IN >> OUT] email: 303"} {
		l, _ := parseXray("2026/12/26 12:00:01 from 9.9.9.1:1 accepted " + line)
		w.visit(l, now)
	}
	r := torrentRead{firsts: map[uint16]torrentFirst{40001: {netip.MustParseAddrPort("5.5.5.5:6881"), 30 * time.Second}},
		cutUDP: map[torrentFlow]time.Duration{torFlow("5.5.5.5:6881", 40001): time.Second, torFlow("5.5.5.6:6881", 40001): time.Second, torFlow("5.5.5.7:6881", 40002): time.Second, torFlow("5.5.5.8:6881", 40001): 4 * time.Minute},
		// Xray tries five times, each from a new port.
		cutTCP: map[torrentFlow]time.Duration{torFlow("5.5.5.5:6881", 50001): time.Second, torFlow("5.5.5.5:6881", 50002): time.Second, torFlow("6.6.6.6:9000", 50003): time.Second}}
	now = now.Add(torrentPoll)
	w.account(r, now)
	now = now.Add(torrentWindow)
	g := w.take()[0]
	if !g.Block || g.Cut != 3 || len(g.Users) != 2 || g.Users[0].Cut+g.Users[1].Cut != 3 || g.Users[0].User != "101" || g.Users[0].Cut != 2 {
		t.Errorf("cut: %+v", g)
	}
	if len(g.Others) != 1 || g.Others[0].User != "303" || g.Others[0].Port != 9000 || !g.Others[0].Cut {
		t.Errorf("hit without proof: %+v", g.Others)
	}
}

func TestTorrentDue(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	w := testTorrents(t, &now)
	for _, c := range []struct {
		mode      string
		hurry     bool
		cost, ago time.Duration
		want      bool
	}{
		{nodeproto.TorrentBlock, true, 0, torrentHurry, true},
		{nodeproto.TorrentBlock, true, 0, torrentHurry - 1, false},
		{nodeproto.TorrentBlock, true, time.Second, 19 * time.Second, false}, // a busy node
		{nodeproto.TorrentBlock, true, time.Second, 20 * time.Second, true},
		{nodeproto.TorrentBlock, true, time.Minute, torrentPoll, true},
		{nodeproto.TorrentBlock, false, 0, 20 * time.Second, false},
		{nodeproto.TorrentWatch, true, 0, 20 * time.Second, false},
		{nodeproto.TorrentWatch, false, 0, torrentPoll, true},
	} {
		w.st.Mode, w.hurry, w.cost, w.pollAt = c.mode, c.hurry, c.cost, now.Add(-c.ago)
		if got := w.due(); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

func TestLineTime(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 3, 5e8, time.UTC)
	for line, want := range map[string]time.Duration{
		"2026/12/26 12:00:01.250000 from": 2250 * time.Millisecond,
		"2026/12/26 14:59:58 from":        5500 * time.Millisecond, // another zone, the hour before
		"2026/12/26 17:45:03.5 from":      0,
		"2026/12/26 12:00:05 from":        0, // a clock that is ahead
		"2026/12/26 11:50:00 from":        0, // an old line
		"rubbish":                         0,
	} {
		if got := now.Sub(lineTime(line, now)); got != want {
			t.Errorf("%s: %s ago, want %s", line, got, want)
		}
	}
}

// The start of a torrent inside TCP proves it without UDP.
func TestTorrentHello(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	w := testTorrents(t, &now)
	l, _ := parseXray("2026/12/26 12:00:01 from 9.9.9.9:1 accepted tcp:[2a00::5]:6881 [IN >> OUT] email: 101")
	w.visit(l, now)
	f := torFlow("[2a00::5]:6881", 50001)
	w.account(torrentRead{conns: map[torrentFlow]uint64{f: 700}, hellos: []torrentFlow{f}}, now.Add(30*time.Second))
	now = now.Add(5 * time.Minute)
	got := w.take()
	if len(got) != 1 || len(got[0].Users) != 1 || got[0].Users[0].TCP != 700 || got[0].Users[0].User != "101" || len(got[0].Others) != 0 {
		t.Fatalf("windows: %+v", got)
	}
}

func TestTorrentTable(t *testing.T) {
	full, old := renderTorrent(torrentSet{tcp: true}), renderTorrent(torrentSet{})
	cuts := renderTorrent(torrentSet{tcp: true, block: true, ports: []int{27032}})
	for _, bad := range []string{"drop", "reject", "%!", "EXTRA"} {
		if strings.Contains(full, bad) {
			t.Errorf("the watch must only count, found %q", bad)
		}
	}
	if strings.Count(full, "@ih,0,40 0x0000000d06") != 2 || !strings.Contains(full, "@ih,0,128") || strings.Contains(old, "@ih") {
		t.Error("TCP signs: with them on new kernels, without on old ones")
	}
	for _, want := range []string{"@ih,0,40 0x0000000d06", "tcp sport @stale4 jump guess", "udp dport { 27032 } goto ask", "5222", "8802, 27032 } return", "reject with tcp reset", "        drop\n", "@coded4 jump guilty"} {
		if !strings.Contains(cuts, want) {
			t.Errorf("blocking has no %q", want)
		}
	}
	// What others use is looked at before anything is refused.
	for _, c := range []struct{ chain, first, then string }{{"chain cut {", "@clean6 return", "reject"}, {"chain refuse {", "@clean6 goto ask", "drop"}} {
		_, body, _ := strings.Cut(cuts, c.chain)
		body, _, _ = strings.Cut(body, "    }\n")
		if i, j := strings.Index(body, c.first), strings.Index(body, c.then); i < 0 || j < i {
			t.Errorf("%s %s", c.chain, body)
		}
	}
	for _, s := range []string{full, old, cuts, renderTorrent(torrentSet{block: true})} {
		if strings.Contains(s, "%!") || strings.Contains(s, "IP ") {
			t.Error("a pattern was not filled in")
		}
		if strings.Count(s, "{") != strings.Count(s, "}") {
			t.Error("braces do not match")
		}
		// One lookup of a port for each packet and direction: every one adds
		// the bytes again.
		if n := strings.Count(s, "update @tsock"); n != 2 || strings.Contains(s, "port @tsock") {
			t.Errorf("the bytes of a port are counted in %d places", n)
		}
		// Xray tries a dead address five times: no connection, nothing to count.
		if n := strings.Count(s, "tcp flags & (syn | rst) != 0x0 return"); n != 2 {
			t.Errorf("tries of connections are passed over in %d places", n)
		}
		// A site or a name server never counts, whatever the port was before.
		for _, dir := range []string{"udp dport < 1024 return\n        udp sport @live", "udp sport < 1024 return\n        udp dport @live"} {
			if !strings.Contains(s, dir) {
				t.Errorf("not in the table: %q", dir)
			}
		}
	}
	if p := os.Getenv("MRSMITH_TORRENT_TABLE"); p != "" { // for a try in a lab
		for name, s := range map[string]string{p: full, p + ".block": cuts, p + ".old": renderTorrent(torrentSet{block: true})} {
			if err := os.WriteFile(name, []byte(s), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestParseTorrent(t *testing.T) {
	out := `{"nftables": [{"metainfo": {"version": "1.1.3"}}, {"counter": {"family": "inet", "name": "c_all", "table": "mrsmith_torrent", "packets": 3, "bytes": 1134640}}]}
{"nftables": [{"metainfo": {}}, {"counter": {"family": "inet", "name": "c_web", "table": "mrsmith_torrent", "packets": 1, "bytes": 77}}]}
{"nftables": [{"metainfo": {}}, {"set": {"name": "rest4", "elem": [{"elem": {"val": {"concat": ["10.9.0.7", 52002, 40000]}, "expires": 9, "counter": {"packets": 2, "bytes": 900}}}]}}]}
{"nftables": [{"metainfo": {}}, {"set": {"name": "tsock", "elem": [{"elem": {"val": 30004, "expires": 179, "counter": {"packets": 402, "bytes": 411424}}}]}}]}
{"nftables": [{"metainfo": {}}, {"set": {"name": "first4", "elem": [{"elem": {"val": {"concat": ["10.9.0.9", 51413, 30004]}, "expires": 40}}, {"elem": {"val": {"concat": ["10.9.0.2", 51413, 30004]}, "expires": 289}}]}}]}
{"nftables": [{"metainfo": {}}, {"set": {"name": "hello6"}}]}
{"nftables": [{"metainfo": {}}, {"set": {"name": "coded4", "elem": [{"elem": {"val": {"concat": ["10.9.0.7", 52002]}, "expires": 9}}]}}]}
{"nftables": [{"metainfo": {}}, {"set": {"name": "cutt4", "elem": [{"elem": {"val": {"concat": ["10.9.0.7", 52002, 40001]}, "expires": 290}}]}}]}
{"nftables": [{"metainfo": {}}, {"set": {"name": "tcps6", "elem": [{"elem": {"val": {"concat": ["fd09::2", 51413, 53270]}, "expires": 179, "counter": {"packets": 28, "bytes": 152032}}}]}}]}
`
	r, err := parseTorrent([]byte(out))
	if err != nil || r.all != 1134640 || r.web != 77 || r.rest[torFlow("10.9.0.7:52002", 40000)] != 900 || r.ports[30004] != 411424 || r.firsts[30004] != (torrentFirst{netip.MustParseAddrPort("10.9.0.2:51413"), 11 * time.Second}) || r.conns[torFlow("[fd09::2]:51413", 53270)] != 152032 ||
		!r.coded[netip.MustParseAddrPort("10.9.0.7:52002")] || r.cutTCP[torFlow("10.9.0.7:52002", 40001)] != 10*time.Second {
		t.Fatalf("%v %+v", err, r)
	}
	if _, err := parseTorrent([]byte("Error: no such table")); err == nil {
		t.Error("an error was read as an answer")
	}
}

// On, off, an old kernel, a table another program took away, and an agent
// that may only look.
func TestTorrentHandle(t *testing.T) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	oldRoot := rootDir
	rootDir = t.TempDir()
	oldRun, oldLook := runCmd, lookPath
	defer func() { runCmd, lookPath, rootDir = oldRun, oldLook, oldRoot }()
	lookPath = func(string) (string, bool) { return "/usr/sbin/nft", true }
	there, oldKernel, table := false, false, ""
	runCmd = func(_ context.Context, _ time.Duration, name string, args ...string) (string, error) {
		switch c := strings.Join(args, " "); {
		case strings.HasPrefix(c, "-f "):
			raw, _ := os.ReadFile(args[1])
			if oldKernel && strings.Contains(string(raw), "@ih") {
				return "", errors.New("syntax error")
			}
			there, table = true, string(raw)
		case c == "list tables":
			if there {
				return "table ip nat\ntable " + nodeproto.TorrentTable + "\n", nil
			}
		case strings.HasPrefix(c, "delete table"):
			there = false
		}
		return "", nil
	}
	w := testTorrents(t, &now)
	w.st = nodeproto.TorrentStatus{}
	ctx, watch := context.Background(), &nodeproto.TorrentSpec{Mode: nodeproto.TorrentWatch}

	there = true // left by the agent before
	w.handle(ctx, nil)
	if !there {
		t.Fatal("touched without a word from the panel")
	}
	w.handle(ctx, &nodeproto.TorrentSpec{})
	if there {
		t.Fatal("the old table stays")
	}
	oldKernel = true
	w.handle(ctx, watch)
	if st := w.status(); !there || st.Mode == "" || !st.NoTCP || st.Error != "" {
		t.Fatalf("old kernel: %+v", st)
	}
	there, oldKernel = false, false
	w.nft = func(context.Context, ...string) ([]byte, error) { return nil, errors.New("No such file or directory") }
	w.poll(ctx)
	if st := w.status(); st.Mode != "" || st.Error == "" {
		t.Fatalf("a table taken away: %+v", st)
	}
	w.handle(ctx, watch)
	if there {
		t.Fatal("put back at once")
	}
	now = now.Add(2 * time.Minute)
	w.handle(ctx, watch)
	if st := w.status(); !there || st.Mode == "" || st.NoTCP || st.Error != "" {
		t.Fatalf("not put back: %+v", st)
	}
	// To blocking and back; what the kernel knows of the peers goes into the
	// new table, whether or not the agent has read it lately.
	inKernel := map[string]string{"peers4": `["5.5.5.5", 6881]`, "coded4": `["5.5.5.6", 7000]`, "wary4": `["5.5.5.7", 7001]`, "bad6": `["2a00::8", 7002]`, "mates6": `["2a00::5", 6881, 40001]`}
	w.nft = func(_ context.Context, args ...string) ([]byte, error) {
		set := args[len(args)-1]
		if inKernel[set] == "" {
			return nil, errors.New("No such file or directory")
		}
		return []byte(`{"nftables": [{"set": {"name": "` + set + `", "elem": [{"elem": {"val": {"concat": ` + inKernel[set] + `}, "expires": 60}}]}}]}`), nil
	}
	block := &nodeproto.TorrentSpec{Mode: nodeproto.TorrentBlock, Ports: []int{27032, 0, 70000}}
	w.handle(ctx, block)
	if st := w.status(); st.Mode != nodeproto.TorrentBlock || !strings.Contains(table, "reject") || !strings.Contains(table, "{ 27032 }") {
		t.Fatalf("blocking: %+v\n%s", st, table)
	}
	for _, want := range []string{"peers4 { 5.5.5.5 . 6881 }", "coded4 { 5.5.5.6 . 7000 }", "wary4 { 5.5.5.7 . 7001 }", "bad6 { 2a00::8 . 7002 }",
		"mates6 { 2a00::5 . 6881 . 40001 timeout 20m }", "live { 40001 timeout 20m }"} {
		if !strings.Contains(table, "add element inet mrsmith_torrent "+want) {
			t.Errorf("the new table does not have %s", want)
		}
	}
	if !w.last.coded[netip.MustParseAddrPort("5.5.5.6:7000")] {
		t.Error("the agent forgot what began as an encrypted torrent")
	}
	table = ""
	if w.handle(ctx, block); table != "" {
		t.Error("the same table was put in again")
	}
	if w.handle(ctx, &nodeproto.TorrentSpec{Mode: nodeproto.TorrentBlock}); strings.Contains(table, "27032") || table == "" {
		t.Error("the ports did not change")
	}
	if w.handle(ctx, watch); strings.Contains(table, "reject") || strings.Contains(table, "wary4 {") || !strings.Contains(table, "peers4 { 5") || w.status().Mode != nodeproto.TorrentWatch {
		t.Error("blocking goes on, or the peers are forgotten")
	}
	w.handle(ctx, &nodeproto.TorrentSpec{})
	if st := w.status(); there || *st != (nodeproto.TorrentStatus{Block: true}) {
		t.Fatalf("not off: %+v", st)
	}
	w.a.cfg.Mode = nodeproto.ModeObserve
	w.handle(ctx, watch)
	if st := w.status(); there || st.Error == "" {
		t.Fatalf("an agent that only looks: %+v", st)
	}
	if raw, _ := json.Marshal(w.status()); !strings.Contains(string(raw), "error") {
		t.Errorf("status: %s", raw)
	}
}
