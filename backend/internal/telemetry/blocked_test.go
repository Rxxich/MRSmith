package telemetry

import (
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// Only what went to a blocking outbound stays: of the same site as well,
// with the clients that were blocked and nobody else.
func TestOnlyBlocked(t *testing.T) {
	s, now := open(t)
	from := now.Add(-10 * time.Minute).Truncate(5 * time.Minute)
	err := s.AddXray("n1", []nodeproto.XrayWindow{{From: from,
		Conns: []nodeproto.XrayConn{{User: "1", IP: "1.1.1.1", N: 20}, {User: "2", IP: "2.2.2.2", N: 5}, {User: "3", IP: "3.3.3.3", N: 1}},
		Dests: []nodeproto.XrayDest{
			{User: "1", Host: "a.x.com", Out: "DIRECT", N: 7}, {User: "1", Host: "b.x.com", Out: "BLOCK", N: 2},
			{User: "2", Host: "9.9.9.9", Out: "BLOCK", N: 3}, {User: "2", Host: "y.com", Out: "DIRECT", N: 2},
			{User: "3", Host: "y.com", N: 1}, // an old agent: no outbound
		},
		Rejects: []nodeproto.XrayConn{{IP: "6.6.6.6", N: 4}}}})
	if err != nil {
		t.Fatal(err)
	}
	q := XrayQuery{From: now.Add(-time.Hour), To: *now, OnlyBlocked: true}
	rep, err := s.QueryXray(q)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Conns != 5 || rep.Users != 2 || rep.IPs != 2 || len(rep.TopUsers) != 2 || rep.TopUsers[0].User != "2" || rep.TopUsers[0].Conns != 3 || rep.TopUsers[1].Hosts != 1 {
		t.Fatalf("report: %+v", rep)
	}
	sites, err := s.QueryDests(DestQuery{XrayQuery: q, Kind: DestSite})
	if err != nil {
		t.Fatal(err)
	}
	if sites.Sites != 1 || sites.IPs != 1 || len(sites.Rows) != 1 || sites.Rows[0].Key != "x.com" || sites.Rows[0].Conns != 2 || len(sites.Rows[0].Outs) != 1 || sites.Rows[0].Outs[0] != "BLOCK" {
		t.Fatalf("sites: %+v", sites)
	}
	one, err := s.Dest(DestQuery{XrayQuery: q, Kind: DestSite}, "x.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(one.Names) != 1 || one.Names[0].Name != "b.x.com" || len(one.UserList) != 1 || one.UserList[0].Conns != 2 {
		t.Fatalf("site: %+v", one)
	}
	// together with a client: only what was blocked for them
	q.User = "2"
	if rep, _ := s.QueryXray(q); rep.Conns != 3 || rep.Users != 1 {
		t.Fatalf("of a client: %+v", rep)
	}
	q.User = "3"
	if rep, _ := s.QueryXray(q); rep.Conns != 0 || rep.Users != 0 {
		t.Fatalf("of a client never blocked: %+v", rep)
	}
}
