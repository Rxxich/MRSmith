package telemetry

import (
	"maps"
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
	// each address keeps the moment it was last connected, so on the map it
	// ages by itself and not with the whole window
	w.From, w.At = n.Add(-10*time.Minute), n.Add(-5*time.Minute)
	w.Peers = []nodeproto.OutPeer{{IP: "7.7.7.7", Port: 443, N: 1, S: 60}, {IP: "6.6.6.6", Port: 443, N: 1}}
	s.AddOut("nodeC", []nodeproto.OutWindow{w})
	last := map[string]time.Duration{}
	s.EachOut(n.Add(-15*time.Minute), n, "nodeC", func(_ string, at time.Time, p nodeproto.OutPeer) { last[p.IP] = n.Sub(at) })
	if last["7.7.7.7"] != 9*time.Minute || last["6.6.6.6"] != 5*time.Minute {
		t.Fatalf("last seen: %v", last)
	}
	s.AddXray("nodeC", []nodeproto.XrayWindow{{From: w.From, Conns: []nodeproto.XrayConn{{User: "1", IP: "5.5.5.5", N: 2, S: 30}, {User: "1", IP: "4.4.4.4", N: 2}}}})
	sums := map[string]int{}
	s.EachClient(n.Add(-15*time.Minute), n, "nodeC", func(c ClientSum) { last[c.IP], sums[c.Node+c.User+c.IP] = n.Sub(c.Last), c.N })
	if last["5.5.5.5"] != 9*time.Minute+30*time.Second || last["4.4.4.4"] != 5*time.Minute {
		t.Fatalf("clients last seen: %v", last)
	}
	// the next window: one sum for both; who left before the period is not in it
	s.AddXray("nodeC", []nodeproto.XrayWindow{{From: w.From.Add(5 * time.Minute), Conns: []nodeproto.XrayConn{{User: "1", IP: "5.5.5.5", N: 3, S: 60}, {User: "2", IP: "5.5.5.5", N: 1, S: 60}}}})
	clear(sums)
	s.EachClient(n.Add(-9*time.Minute), n, "nodeC", func(c ClientSum) { last[c.IP], sums[c.Node+c.User+c.IP] = n.Sub(c.Last), c.N })
	if want := map[string]int{"nodeC15.5.5.5": 3, "nodeC25.5.5.5": 1, "nodeC14.4.4.4": 2}; !maps.Equal(sums, want) || last["5.5.5.5"] != 4*time.Minute {
		t.Fatalf("sums of clients: %v, last %v", sums, last)
	}
	if err := s.ForgetNode("nodeA"); err != nil {
		t.Fatal(err)
	}
	read(n.Add(-15*time.Minute), "nodeA")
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
