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
	log("9.9.9.3:1 accepted tcp:6.6.6.6:5222 [IN >> OUT] email: 303")
	log("9.9.9.4:1 accepted udp:8.8.4.4:6881 [IN >> OUT] email: 404")
	log("9.9.9.5:1 accepted udp:8.8.4.4:6881 [IN >> OUT] email: 505")

	// 101 exchanges data with two over uTP, one of them over TCP too.
	mates := []torrentFlow{torFlow("5.5.5.5:6881", 40001), torFlow("5.5.5.6:6881", 40001), torFlow("5.5.5.7:50123", 40001), torFlow("8.8.4.4:6881", 40004)}
	r := torrentRead{all: 10_000, mates: mates, ports: map[uint16]uint64{40001: 1000, 40004: 70, 40007: 7}, conns: map[torrentFlow]uint64{
		torFlow("5.5.5.5:6881", 50001): 300, torFlow("6.6.6.6:5222", 50002): 40,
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
	if g.All != 30_000 || g.Secs != 70 || g.UDP != 5077 || g.TCP != 300 {
		t.Errorf("sums: %+v", g)
	}
	want := []nodeproto.TorrentUser{
		{User: "101", IP: "9.9.9.1", Ports: 1, Conns: 1, UDP: 5000, TCP: 300, Maybe: 1, Peers: 3, Swarm: []nodeproto.TorrentPort{{Port: 6881, N: 2}, {Port: 50123, N: 1}}},
		{Ports: 1, UDP: 70}, // two clients asked the same node: nobody is blamed
		{User: "707", IP: "9.9.9.7", Ports: 1, UDP: 7},
	}
	if fmt.Sprint(g.Users) != fmt.Sprint(want) {
		t.Errorf("users:\n%+v\nwant\n%+v", g.Users, want)
	}
	if fmt.Sprint(g.Others) != fmt.Sprint([]nodeproto.TorrentOther{{User: "303", IP: "9.9.9.3", Host: "6.6.6.6", Port: 5222, N: 1}}) {
		t.Errorf("others: %+v", g.Others)
	}
	w.putBack(got)
	if again := w.take(); len(again) != 1 {
		t.Errorf("windows given back: %+v", again)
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
	full, old := renderTorrent(true), renderTorrent(false)
	for _, bad := range []string{"drop", "reject", "%!", "EXTRA"} {
		if strings.Contains(full, bad) {
			t.Errorf("the watch must only count, found %q", bad)
		}
	}
	if !strings.Contains(full, "@ih,0,128") || strings.Contains(old, "@ih") {
		t.Error("TCP signs: with them on new kernels, without on old ones")
	}
	for _, s := range []string{full, old} {
		if strings.Count(s, "{") != strings.Count(s, "}") {
			t.Error("braces do not match")
		}
		// One lookup of a port for each packet and direction: every one adds
		// the bytes again.
		if n := strings.Count(s, "update @tsock"); n != 2 || strings.Contains(s, "port @tsock") {
			t.Errorf("the bytes of a port are counted in %d places", n)
		}
		// A site or a name server never counts, whatever the port was before.
		for _, dir := range []string{"udp dport < 1024 return\n        udp sport @live", "udp sport < 1024 return\n        udp dport @live"} {
			if !strings.Contains(s, dir) {
				t.Errorf("not in the table: %q", dir)
			}
		}
	}
	if p := os.Getenv("MRSMITH_TORRENT_TABLE"); p != "" { // for a try in a lab
		if err := os.WriteFile(p, []byte(full), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestParseTorrent(t *testing.T) {
	out := `{"nftables": [{"metainfo": {"version": "1.1.3"}}, {"counter": {"family": "inet", "name": "c_all", "table": "mrsmith_torrent", "packets": 3, "bytes": 1134640}}]}
{"nftables": [{"metainfo": {}}, {"set": {"name": "tsock", "elem": [{"elem": {"val": 30004, "expires": 179, "counter": {"packets": 402, "bytes": 411424}}}]}}]}
{"nftables": [{"metainfo": {}}, {"set": {"name": "first4", "elem": [{"elem": {"val": {"concat": ["10.9.0.9", 51413, 30004]}, "expires": 40}}, {"elem": {"val": {"concat": ["10.9.0.2", 51413, 30004]}, "expires": 289}}]}}]}
{"nftables": [{"metainfo": {}}, {"set": {"name": "hello6"}}]}
{"nftables": [{"metainfo": {}}, {"set": {"name": "tcps6", "elem": [{"elem": {"val": {"concat": ["fd09::2", 51413, 53270]}, "expires": 179, "counter": {"packets": 28, "bytes": 152032}}}]}}]}
`
	r, err := parseTorrent([]byte(out))
	if err != nil || r.all != 1134640 || r.ports[30004] != 411424 || r.firsts[30004] != (torrentFirst{netip.MustParseAddrPort("10.9.0.2:51413"), 11 * time.Second}) || r.conns[torFlow("[fd09::2]:51413", 53270)] != 152032 {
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
	there, oldKernel := false, false
	runCmd = func(_ context.Context, _ time.Duration, name string, args ...string) (string, error) {
		switch c := strings.Join(args, " "); {
		case strings.HasPrefix(c, "-f "):
			raw, _ := os.ReadFile(args[1])
			if oldKernel && strings.Contains(string(raw), "@ih") {
				return "", errors.New("syntax error")
			}
			there = true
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
	w.handle(ctx, &nodeproto.TorrentSpec{})
	if st := w.status(); there || *st != (nodeproto.TorrentStatus{}) {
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
