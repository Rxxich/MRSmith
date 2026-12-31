package telemetry

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func open(t *testing.T) (*Store, *time.Time) {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "t.db"), 7)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	return s, &now
}

func TestXrayQuery(t *testing.T) {
	s, now := open(t)
	w1 := nodeproto.XrayWindow{From: now.Add(-10 * time.Minute),
		Conns:   []nodeproto.XrayConn{{User: "101", IP: "1.1.1.1", N: 5}, {User: "102", IP: "2.2.2.2", N: 3}},
		Dests:   []nodeproto.XrayDest{{User: "101", Host: "www.x.com", N: 4}, {User: "101", Host: "google.com", N: 1}, {User: "102", Host: "api.telegram.org", N: 3}},
		Rejects: []nodeproto.XrayConn{{IP: "6.6.6.6", N: 9}}}
	w2 := nodeproto.XrayWindow{From: now.Add(-5 * time.Minute),
		Conns: []nodeproto.XrayConn{{User: "101", IP: "1.1.1.9", N: 2}},
		Dests: []nodeproto.XrayDest{{User: "101", Host: "x.com", N: 2}}}
	if err := s.AddXray("nodeA", []nodeproto.XrayWindow{w1, w2}); err != nil {
		t.Fatal(err)
	}
	// a repeat replaces, not doubles
	s.AddXray("nodeA", []nodeproto.XrayWindow{w2})
	s.AddXray("nodeB", []nodeproto.XrayWindow{{From: now.Add(-5 * time.Minute), Conns: []nodeproto.XrayConn{{User: "103", IP: "3.3.3.3", N: 1}}, Dests: []nodeproto.XrayDest{{User: "103", Host: "x.com", N: 1}}}})

	all, err := s.QueryXray(XrayQuery{From: now.Add(-time.Hour), To: *now})
	if err != nil {
		t.Fatal(err)
	}
	if all.Conns != 11 || all.Users != 3 || all.Rejected != 9 || len(all.Timeline) != 2 || all.Clients[0].User != "101" || all.Clients[0].Conns != 7 || all.Clients[0].IPs != 2 {
		t.Fatalf("all: %+v", all)
	}

	// a client on two nodes counts once, at the one it uses more
	s.AddXray("nodeB", []nodeproto.XrayWindow{{From: now.Add(-10 * time.Minute), Conns: []nodeproto.XrayConn{{User: "101", IP: "1.1.1.1", N: 6}, {User: "102", IP: "2.2.2.2", N: 4}}}})
	if h, err := s.Homes(now.Add(-time.Hour), *now); err != nil || !slices.Equal(h, []Count{{"nodeB", 2}, {"nodeA", 1}}) {
		t.Fatalf("homes: %+v %v", h, err)
	}
	s.AddXray("nodeB", []nodeproto.XrayWindow{{From: now.Add(-10 * time.Minute)}})

	// who went to x.com: the name and its subdomains, on both nodes
	x, _ := s.QueryXray(XrayQuery{From: now.Add(-time.Hour), To: *now, Host: "x.com"})
	if len(x.Clients) != 2 || x.Conns != 7 {
		t.Fatalf("host: %+v", x)
	}
	d, _ := s.QueryDests(DestQuery{XrayQuery: XrayQuery{From: now.Add(-time.Hour), To: *now, Host: "x.com"}, Kind: DestSite})
	if len(d.Rows) != 1 || d.Rows[0].Key != "x.com" || d.Rows[0].Conns != 7 || d.Rows[0].Names != 2 {
		t.Fatalf("other sites leak into a host query: %+v", d)
	}

	// one user: their sites and addresses
	u, _ := s.QueryXray(XrayQuery{From: now.Add(-time.Hour), To: *now, User: "101"})
	if len(u.Clients) != 1 || u.Clients[0].Hosts != 3 || len(u.Clients[0].Addrs) != 2 {
		t.Fatalf("user: %+v", u)
	}

	// one node
	b, _ := s.QueryXray(XrayQuery{Node: "nodeB", From: now.Add(-time.Hour), To: *now})
	if b.Conns != 1 || b.Clients[0].User != "103" {
		t.Fatalf("node: %+v", b)
	}

	// old days go away
	*now = now.Add(9 * 24 * time.Hour)
	s.Prune()
	old, _ := s.QueryXray(XrayQuery{From: now.Add(-30 * 24 * time.Hour), To: *now})
	if old.Conns != 0 {
		t.Fatalf("pruned data still there: %+v", old)
	}
}

func TestDecisions(t *testing.T) {
	s, now := open(t)
	d1 := nodeproto.Decision{ID: 1, Value: "6.6.6.6", Scope: "Ip", Type: "ban", Origin: "crowdsec", Scenario: "crowdsecurity/ssh-bf", Until: now.Add(4 * time.Hour)}
	d2 := nodeproto.Decision{ID: 2, Value: "7.7.7.7", Scope: "Ip", Type: "ban", Origin: "cscli", Scenario: "manual", Until: now.Add(time.Hour)}
	s.SetDecisions("nodeA", []nodeproto.Decision{d1, d2})
	s.SetDecisions("nodeB", []nodeproto.Decision{{ID: 1, Value: "6.6.6.6", Scenario: "crowdsecurity/ssh-bf", Until: now.Add(time.Hour)}})
	r, _ := s.Decisions(DecisionQuery{})
	if r.Active != 3 || r.Scenarios[0].Name != "crowdsecurity/ssh-bf" || r.Scenarios[0].Count != 2 {
		t.Fatalf("active: %+v", r)
	}
	// d2 lifted on nodeA
	*now = now.Add(10 * time.Minute)
	s.SetDecisions("nodeA", []nodeproto.Decision{d1})
	r, _ = s.Decisions(DecisionQuery{})
	if r.Active != 2 {
		t.Fatalf("after unban: %+v", r)
	}
	h, _ := s.Decisions(DecisionQuery{Since: now.Add(-time.Hour)})
	if h.Total != 3 || h.Active != 2 {
		t.Fatalf("history: %+v", h)
	}
	if f, _ := s.Decisions(DecisionQuery{Text: "7.7.7", Since: now.Add(-time.Hour)}); f.Total != 1 {
		t.Fatalf("search: %+v", f)
	}
	s.ForgetNode("nodeA")
	if r, _ := s.Decisions(DecisionQuery{Since: now.Add(-time.Hour)}); r.Total != 1 {
		t.Fatalf("after forget: %+v", r)
	}
}
