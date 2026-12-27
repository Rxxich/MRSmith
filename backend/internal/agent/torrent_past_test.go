package agent

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// A torrent that went on for an hour when blocking was switched on: its
// connections are cut, once each. A server the client had before stays, and so
// does what nobody can be named for.
func TestTorrentPast(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	w := testTorrents(t, &now)
	w.st.Mode = nodeproto.TorrentBlock
	path := filepath.Join(t.TempDir(), "access.log")
	var log strings.Builder
	put := func(ago time.Duration, dst string) { // the clock of Xray is that of Moscow
		fmt.Fprintf(&log, "%s.123456 from 9.9.9.1:1 accepted %s [IN >> OUT] email: 101\n", now.Add(3*time.Hour-ago).Format("2006/01/02 15:04:05"), dst)
	}
	const home, gone, nobody = "6.6.6.8:9443", "6.6.6.9:9443", "6.6.6.10:9443"
	put(3*time.Hour, "tcp:"+home)
	put(2*time.Hour, "tcp:"+gone)
	for i := range 2 * crowd {
		put(time.Hour-time.Duration(i)*time.Second, "tcp:"+anyPeer(i))
	}
	log.WriteString(strings.Repeat("x", 100<<10) + "\n") // a line nobody can read
	put(time.Minute, "udp:5.5.5.5:6881")
	put(0, "tcp:example.com:443")
	if err := os.WriteFile(path, []byte(log.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(path, now, now)

	r := torrentRead{rest: map[torrentFlow]uint64{}, coded: map[netip.AddrPort]bool{}}
	w.dark, w.darkAt = map[torrentFlow]bool{}, now
	for i := range crowd {
		w.dark[torFlow(anyPeer(i), uint16(50000+i))] = true
		r.rest[torFlow(anyPeer(i), uint16(50000+i))] = crowdBytes
	}
	for i, k := range []string{home, nobody} {
		w.dark[torFlow(k, uint16(40000+i))] = true
		r.rest[torFlow(k, uint16(40000+i))] = crowdBytes
	}
	w.recall(path)
	if n := len(w.went); n != crowd+1 || w.went[netip.MustParseAddrPort(gone)] != nil || len(w.udp) != 0 {
		t.Fatalf("%d places of the past are kept", n)
	}
	if x := w.went[netip.MustParseAddrPort(home)]; len(x) != 1 || now.Sub(x[0].since) != 3*time.Hour {
		t.Fatalf("the clock of the log: %+v", x)
	}
	var sent []string
	w.script = func(_ context.Context, s string) error { sent = append(sent, s); return nil }
	next := func() string {
		sent = nil
		w.enforce(context.Background())
		return strings.Join(sent, "")
	}
	now = now.Add(torrentHurry)
	w.account(r, now)
	got := next()
	_, stale, _ := strings.Cut(got, "add element inet mrsmith_torrent stale4 { ")
	if strings.Count(stale, " . ") != 2*crowd || !strings.Contains(stale, "5.3.5.3 . 6003 . 50003") || strings.Contains(got, home[:7]) || strings.Contains(got, nobody[:8]) {
		t.Fatalf("what is cut: %s", got)
	}
	w.moved = true
	if got := next(); got != "" {
		t.Errorf("cut twice: %s", got)
	}
	// What it had counts as a torrent, the rest does not.
	now = now.Add(torrentWindow)
	if g := w.take()[0]; len(g.Users) != 1 || g.Users[0].TCP != crowd*crowdBytes || g.Users[0].MaybeTCP != crowdBytes || g.Rest != 2*crowdBytes {
		t.Errorf("counted: %+v", g)
	}
}

// A place stays a peer however long the torrent goes on, and after a pause.
func TestTorrentLong(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	w := testTorrents(t, &now)
	w.st.Mode = nodeproto.TorrentBlock
	var sent []string
	w.script = func(_ context.Context, s string) error { sent = append(sent, s); return nil }
	next := func() string {
		sent, w.moved = nil, true
		w.enforce(context.Background())
		return strings.Join(sent, "")
	}
	w.account(w.swarmOf("101", crowd, anyPeer, firstTen, now), now.Add(torrentPoll))
	if got := next(); strings.Count(got, "wary4") != 1 || strings.Contains(got, "delete") {
		t.Fatalf("the peers: %s", got)
	}
	began := now
	for now.Sub(began) < 24*time.Minute {
		now = now.Add(time.Minute)
		w.swarmOf("101", crowd, anyPeer, firstTen, now)
		if got := next(); got != "" {
			t.Fatalf("told again after %s: %s", now.Sub(began), got)
		}
	}
	// The kernel drops them after half an hour, and to add them does not help.
	now = now.Add(2 * time.Minute)
	w.swarmOf("101", crowd, anyPeer, firstTen, now)
	got := next()
	wary, _, _ := strings.Cut(got, "add element inet mrsmith_torrent bad4")
	del, add := strings.Index(wary, "delete element inet mrsmith_torrent wary4"), strings.Index(wary, "add element inet mrsmith_torrent wary4")
	if del < 0 || add < del || strings.Count(wary, " . ") != 2*crowd {
		t.Fatalf("not put in anew: %s", got)
	}
	// He is quiet for a while: no torrent. Then he goes on with the same peers.
	for range 3 {
		now = now.Add(4 * time.Minute)
		w.account(torrentRead{}, now)
	}
	if len(w.crowds) != 0 {
		t.Fatalf("still a torrent: %+v", w.crowds)
	}
	w.told = newTold()
	w.account(w.swarmOf("101", crowd, anyPeer, firstTen, now), now.Add(torrentPoll))
	if got := next(); strings.Count(got, " . ") < crowd {
		t.Errorf("his peers are taken for places of his own: %s", got)
	}
}

// Cut off from all it knows, the program asks around over UDP every ten
// minutes. One peer is enough then. After a longer silence it is cut off
// together with the next ones, and what he goes to still later is his own.
func TestTorrentRest(t *testing.T) {
	const one = "5.77.5.5:7000"
	for after, want := range map[time.Duration][2]bool{10 * time.Minute: {true, true}, 20 * time.Minute: {false, true}, 40 * time.Minute: {false, false}} {
		now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
		w := testTorrents(t, &now)
		w.st.Mode = nodeproto.TorrentBlock
		cut := func(n int, place func(int) string) bool {
			w.account(w.swarmOf("101", n, place, firstTen, now), now)
			var got string
			w.script = func(_ context.Context, s string) error { got += s; return nil }
			w.enforce(context.Background())
			_, got, _ = strings.Cut(got, " wary4 { ")
			got, _, _ = strings.Cut(got, "}")
			return strings.Contains(got, "5.77.5.5 . 7000")
		}
		cut(crowd, anyPeer)
		for i := range 4 {
			now = now.Add(10 * time.Minute)
			l, _ := parseXray("2026/12/27 12:00:00 from 9.9.9.1:1 accepted udp:5.5.5.5:6881 [IN >> OUT] email: 101")
			w.visit(l, now)
			f := torFlow("5.5.5.5:6881", uint16(40001+i))
			w.account(torrentRead{cutUDP: map[torrentFlow]time.Duration{f: 0}, firsts: map[uint16]torrentFirst{f.port: {f.peer, 0}}}, now)
		}
		now = now.Add(after)
		w.account(torrentRead{}, now)
		var got [2]bool
		got[0] = cut(1, func(int) string { return one })
		now = now.Add(2 * time.Minute)
		got[1] = cut(crowd, func(i int) string { return fmt.Sprintf("6.%d.5.%d:%d", i, i, 6000+i) }) || got[0]
		if got != want {
			t.Errorf("%s after the last question: cut at once and later %v, want %v", after, got, want)
		}
	}
}

// A program with peers of its own at one port, a wallet for one, is let be. A
// torrent opened beside it is not.
func TestTorrentBeside(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	w := testTorrents(t, &now)
	w.st.Mode = nodeproto.TorrentBlock
	var got string
	w.script = func(_ context.Context, s string) error { got += s; return nil }
	wallet := func(i int) string { return fmt.Sprintf("7.%d.7.%d:8333", i, i) }
	for range 20 {
		w.account(w.swarmOf("101", crowd, wallet, firstTen, now), now)
		w.enforce(context.Background())
		now = now.Add(4 * time.Minute)
	}
	if c, ok := w.crowds["101"]; !ok || c.mixed || got != "" {
		t.Fatalf("the wallet: %+v, %s", c, got)
	}
	w.swarmOf("101", crowd, wallet, firstTen, now)
	w.account(w.swarmOf("101", crowd, anyPeer, firstTen, now), now)
	w.enforce(context.Background())
	if strings.Contains(got, "7.3.7.3 ") || !strings.Contains(got, "5.3.5.3 . 6003") {
		t.Errorf("a torrent beside it: %s", got)
	}
}

// A table that is full does not go over whole: nft would need half a gigabyte.
func TestTorrentCarry(t *testing.T) {
	var r torrentRead
	for i := range maxCarry + 5 {
		r.peers = append(r.peers, netip.AddrPortFrom(netip.AddrFrom4([4]byte{5, byte(i >> 16), byte(i >> 8), byte(i)}), 6881))
	}
	r.wary = r.peers[:3]
	if got := carry(r, true); strings.Count(got, " . 6881") != maxCarry+3 || !strings.Contains(got, " wary4 { 5.0.0.0 . 6881, 5.0.0.1 . 6881, 5.0.0.2 . 6881 }") {
		t.Errorf("%d places", strings.Count(got, " . 6881"))
	}
	if got := carry(r, false); strings.Contains(got, "wary") {
		t.Error("the watch has no such set")
	}
}

// Who downloads for an hour from the same peers and then is blocked: how his
// connections began the kernel has forgotten, the agent has not.
func TestTorrentLater(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	w := testTorrents(t, &now)
	r := w.swarmOf("101", crowd, anyPeer, firstTen, now)
	for i := range 120 {
		now = now.Add(torrentPoll)
		next := torrentRead{rest: map[torrentFlow]uint64{}, coded: map[netip.AddrPort]bool{}}
		for f, n := range r.rest {
			next.rest[f] = n + uint64(i+1)*crowdBytes
		}
		if i < 40 {
			next.coded = r.coded
		}
		w.account(next, now)
	}
	var tcp, guess uint64
	for _, g := range w.take() {
		for _, u := range g.Users {
			tcp, guess = tcp+u.TCP, guess+u.Guess
		}
	}
	if want := uint64(100 * crowd / 2 * crowdBytes); tcp < want || guess != tcp {
		t.Errorf("of an hour %d bytes are told for a torrent, want more than %d", tcp, want)
	}
	w.st.Mode = nodeproto.TorrentBlock
	var got string
	w.script = func(_ context.Context, s string) error { got += s; return nil }
	w.enforce(context.Background())
	if _, stale, _ := strings.Cut(got, "add element inet mrsmith_torrent stale4 { "); strings.Count(stale, " . ") != 2*crowd/2 {
		t.Errorf("what is cut: %s", got)
	}
	now = now.Add(torrentPoll)
	w.account(torrentRead{}, now)
	if _, next := w.orders(now); len(w.told.stale) == 0 || len(next.stale) != 0 {
		t.Errorf("closed, and still kept: %d of %d", len(next.stale), len(w.told.stale))
	}
}

// A program of his own begins beside the torrent: cut off, it tries on and on.
// To a peer of a dozen torrents he goes a dozen times.
func TestTorrentOwn(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	w := testTorrents(t, &now)
	w.st.Mode = nodeproto.TorrentBlock
	w.account(w.swarmOf("101", crowd, anyPeer, firstTen, now), now)
	visit := func(to string, n int, gap time.Duration) string {
		l, _ := parseXray("2026/12/27 12:00:01 from 9.9.9.1:1 accepted tcp:" + to + " [IN >> OUT] email: 101")
		for range n {
			w.visit(l, now)
			now = now.Add(gap)
		}
		var got string
		w.script = func(_ context.Context, s string) error { got += s; return nil }
		w.enforce(context.Background())
		return got
	}
	if got := visit("5.99.5.5:7000", 12, time.Second); !strings.Contains(got, "5.99.5.5 . 7000") || strings.Contains(got, "own4 {") || strings.Contains(got, "clean4 {") {
		t.Errorf("a peer of 12 torrents: %s", got)
	}
	if got := visit("7.7.7.7:9000", ownTries-1, 2*time.Second); !strings.Contains(got, "wary4 { 7.7.7.7 . 9000 }") {
		t.Errorf("he went there for the first time beside the torrent: %s", got)
	}
	if got := visit("7.7.7.7:9000", 1, 0); got != "add element inet mrsmith_torrent own4 { 7.7.7.7 . 9000 }\n" {
		t.Errorf("he goes there again and again: %s", got)
	}
	if w.peerOf(netip.MustParseAddrPort("7.7.7.7:9000"), "101") {
		t.Error("it counts as a torrent on the page")
	}
	now = now.Add(wentKeep + time.Minute)
	w.account(torrentRead{}, now)
	w.moved = true
	if got := visit("5.98.5.5:7000", 1, 0); !strings.Contains(got, "delete element inet mrsmith_torrent own4 { 7.7.7.7 . 9000 }") {
		t.Errorf("he is gone from there for long: %s", got)
	}
}

// When a torrent began: what a client went to before that is his own.
func TestTorrentBegan(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	w := testTorrents(t, &now)
	go1 := func(dst string) {
		l, _ := parseXray("2026/12/27 12:00:01 from 9.9.9.1:1 accepted tcp:" + dst + " [IN >> OUT] email: 101")
		w.visit(l, now)
	}
	for i := range 30 { // his server, again and again, is one place
		go1("6.6.6.8:9443")
		now = now.Add(time.Duration(i) * time.Second)
	}
	if got := w.began("101", nil, now); got != now.Add(-crowdLate) {
		t.Errorf("a torrent out of one place: %s ago", now.Sub(got))
	}
	now = now.Add(time.Minute)
	start := now
	var places []netip.AddrPort
	for i := range crowd {
		now = now.Add(2 * time.Second)
		go1(anyPeer(i))
		places = append(places, netip.MustParseAddrPort(anyPeer(i)))
	}
	if got := w.began("101", places, now); got != start.Add(2*time.Second) {
		t.Errorf("it began %s after the start", got.Sub(start))
	}
	now = now.Add(2 * roamKeep)
	if got := w.began("101", places, now); got != start.Add(2*time.Second) {
		t.Errorf("he has the same peers still, but it began %s after the start", got.Sub(start))
	}
	if got := w.began("101", places[:3], now); got != now.Add(-crowdLate) {
		t.Errorf("a torrent for ever: %s ago", now.Sub(got))
	}
	w.account(torrentRead{}, now)
	if len(w.roams) != 0 {
		t.Error("a client is never forgotten")
	}
}

// The connections of the server to high ports, not those of its clients.
func TestOpenFlows(t *testing.T) {
	old := procRoot
	defer func() { procRoot = old }()
	procRoot = t.TempDir() + "/"
	os.MkdirAll(filepath.Join(procRoot, "proc/net"), 0o755)
	os.WriteFile(filepath.Join(procRoot, "proc/net/tcp"), []byte(`  sl  local_address rem_address   st
   0: 00000000:01BB 00000000:0000 0A
   1: 0100000A:01BB 09090909:C350 01
   2: 0100000A:C351 05050505:1AE1 01
   3: 0100000A:C352 05050505:01BB 01
   4: 0100000A:C353 06060606:1AE1 02
   5: 0100007F:C354 0100007F:1F90 01
`), 0o600)
	got := openFlows()
	if len(got) != 1 || !got[torFlow("5.5.5.5:6881", 0xC351)] {
		t.Errorf("%v", got)
	}
}
