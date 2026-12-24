package telemetry

import (
	"fmt"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// Which address of a client went to a site: told by new agents, worked out
// for old ones where there is one address, and left open where there are more.
func TestClientAddresses(t *testing.T) {
	s, now := open(t)
	at := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	c := func(ip string, n int) nodeproto.XrayConn { return nodeproto.XrayConn{User: "1", IP: ip, N: n} }
	s.AddXray("n", []nodeproto.XrayWindow{
		{From: at(30), Conns: []nodeproto.XrayConn{c("1.1.1.1", 5), c("2.2.2.2", 7)}, // a new agent
			Dests: []nodeproto.XrayDest{{User: "1", IP: "1.1.1.1", Host: "x.com", N: 5}, {User: "1", IP: "2.2.2.2", Host: "y.com", N: 7}}},
		{From: at(20), Conns: []nodeproto.XrayConn{c("3.3.3.3", 2)}, // an old one, one address
			Dests: []nodeproto.XrayDest{{User: "1", Host: "x.com", N: 2}}},
		{From: at(10), Conns: []nodeproto.XrayConn{c("1.1.1.1", 1), c("4.4.4.4", 1)}, // an old one, two
			Dests: []nodeproto.XrayDest{{User: "1", Host: "x.com", N: 2}}},
	})
	base := XrayQuery{From: now.Add(-time.Hour), To: *now}
	d, err := s.Dest(DestQuery{XrayQuery: base, Kind: DestSite}, "x.com")
	if err != nil || len(d.UserList) != 1 {
		t.Fatalf("%+v %v", d, err)
	}
	u := d.UserList[0]
	if u.Conns != 9 || u.Unsure != 2 || len(u.Addrs) != 2 || u.Addrs[0].IP != "1.1.1.1" || u.Addrs[0].Conns != 5 || u.Addrs[1].IP != "3.3.3.3" {
		t.Errorf("who went to x.com: %+v", u)
	}
	q := base
	q.IP = "2.2.2.2"
	if rep, _ := s.QueryDests(DestQuery{XrayQuery: q, Kind: DestSite}); rep.Total != 1 || rep.Rows[0].Key != "y.com" {
		t.Errorf("where 2.2.2.2 went: %+v", rep.Rows)
	}
	q = base
	q.Host = "y.com"
	rep, _ := s.QueryXray(q)
	if rep.Conns != 7 || rep.IPs != 1 || len(rep.Clients) != 1 || len(rep.Clients[0].Addrs) != 1 || rep.Clients[0].Addrs[0].Conns != 7 {
		t.Errorf("clients of y.com: %+v", rep)
	}
	if rep, _ = s.QueryXray(base); rep.Conns != 16 || rep.IPs != 4 || rep.Clients[0].Addrs[0].IP != "1.1.1.1" && rep.Clients[0].Addrs[0].IP != "4.4.4.4" {
		t.Errorf("all: %+v", rep.Clients)
	}
}

// Bans read together keep their places, and those of clients are marked.
func TestDecisionsOrderAndClients(t *testing.T) {
	s, now := open(t)
	var ds []nodeproto.Decision
	for i := range 40 {
		ds = append(ds, nodeproto.Decision{ID: int64(i + 1), Value: fmt.Sprintf("6.6.6.%d", i), Until: now.Add(time.Hour)})
	}
	s.SetDecisions("a", ds)
	var es []nodeproto.GuardEntry
	for i := range 40 {
		es = append(es, nodeproto.GuardEntry{Kind: nodeproto.GuardBan, IP: fmt.Sprintf("7.7.7.%d", i), First: *now, Until: now.Add(time.Hour)})
	}
	if err := s.SetGuard("b", &nodeproto.GuardReport{Full: true, Entries: es}); err != nil {
		t.Fatal(err)
	}
	order := func() (out string) {
		r, err := s.Decisions(DecisionQuery{Limit: 100})
		if err != nil || len(r.Items) != 80 {
			t.Fatalf("%d bans, %v", len(r.Items), err)
		}
		for _, d := range r.Items {
			out += d.Value + " "
		}
		return out
	}
	was := order()
	for range 20 {
		if order() != was {
			t.Fatal("the bans change places")
		}
	}
	// A client from another node, two days ago and one too long ago.
	s.AddXray("c", []nodeproto.XrayWindow{{From: now.Add(-48 * time.Hour), Conns: []nodeproto.XrayConn{{User: "5", IP: "7.7.7.7", N: 1}}}, {From: now.Add(-9 * 24 * time.Hour), Conns: []nodeproto.XrayConn{{User: "6", IP: "6.6.6.6", N: 1}}}})
	r, err := s.Decisions(DecisionQuery{OnlyClients: true})
	if err != nil || r.Clients != 1 || r.Total != 1 || r.Items[0].Value != "7.7.7.7" || r.Items[0].Client.User != "5" || r.Items[0].Client.Node != "c" {
		t.Fatalf("clients: %+v %v", r, err)
	}
	// It leads among the bans in force, whatever its place by time.
	if r, err = s.Decisions(DecisionQuery{}); err != nil || r.Total < 2 || r.Items[0].Value != "7.7.7.7" {
		t.Fatalf("the ban of a client is not first: %+v %v", r, err)
	}
}
