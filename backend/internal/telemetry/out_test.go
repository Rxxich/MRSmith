package telemetry

import (
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func TestOut(t *testing.T) {
	s, now := open(t)
	n := *now
	w := nodeproto.OutWindow{From: n.Add(-5 * time.Minute), At: n.Add(-4 * time.Minute),
		Peers: []nodeproto.OutPeer{{IP: "8.8.8.8", Port: 443, N: 3}, {IP: "bad", N: 1}, {IP: "::ffff:1.1.1.1", Port: 53, N: 1}}}
	if err := s.AddOut("nodeA", []nodeproto.OutWindow{w}); err != nil {
		t.Fatal(err)
	}
	// the window grows and comes again
	w.At = n.Add(-1 * time.Minute)
	w.Peers = []nodeproto.OutPeer{{IP: "8.8.8.8", Port: 443, N: 7}}
	s.AddOut("nodeA", []nodeproto.OutWindow{w})
	s.AddOut("nodeA", []nodeproto.OutWindow{w})
	s.AddOut("nodeB", []nodeproto.OutWindow{{From: n.Add(-48 * time.Hour), At: n.Add(-48 * time.Hour), Peers: []nodeproto.OutPeer{{IP: "9.9.9.9", Port: 443, N: 1}}}})

	got := map[string]int{}
	read := func(from time.Time, node string) {
		clear(got)
		if err := s.EachOut(from, n, node, func(node string, at time.Time, p nodeproto.OutPeer) { got[node+"|"+p.IP] += p.N }); err != nil {
			t.Fatal(err)
		}
	}
	read(n.Add(-15*time.Minute), "")
	if len(got) != 1 || got["nodeA|8.8.8.8"] != 7 {
		t.Fatalf("live: %v", got)
	}
	read(n.Add(-72*time.Hour), "nodeB")
	if len(got) != 1 || got["nodeB|9.9.9.9"] != 1 {
		t.Fatalf("nodeB: %v", got)
	}
	hist := map[string]HistRow{}
	s.EachHistory(n.Add(-24*time.Hour), n, "nodeA", func(_, kind, ip string, r HistRow) { hist[kind+"|"+ip] = r })
	if len(hist) != 2 || hist["out|8.8.8.8"].N != 7 || hist["out|8.8.8.8"].Label != "443" || hist["out|1.1.1.1"].N != 1 {
		t.Fatalf("history: %+v", hist)
	}
	if err := s.ForgetNode("nodeA"); err != nil {
		t.Fatal(err)
	}
	read(n.Add(-15*time.Minute), "")
	if len(got) != 0 {
		t.Fatalf("after the node is gone: %v", got)
	}
	*now = n.Add(9 * 24 * time.Hour)
	if err := s.Prune(); err != nil {
		t.Fatal(err)
	}
	read(n.Add(-72*time.Hour), "")
	if len(got) != 0 {
		t.Fatalf("after prune: %v", got)
	}
}
