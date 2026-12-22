package telemetry

import (
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func TestSiteOf(t *testing.T) {
	for host, want := range map[string]string{
		"rr1.sn-abc.googlevideo.com":           "googlevideo.com",
		"x.com":                                "x.com",
		"www.bbc.co.uk":                        "bbc.co.uk",
		"d1.cloudfront.net":                    "cloudfront.net",
		"s3.dualstack.eu-west-1.amazonaws.com": "amazonaws.com",
		"user.github.io":                       "github.io",
		"localhost":                            "localhost",
		"co.uk":                                "co.uk",
		"a.b.example.xn--p1ai":                 "example.xn--p1ai",
	} {
		if got := SiteOf(host); got != want {
			t.Errorf("%s → %s, want %s", host, got, want)
		}
	}
}

func TestDests(t *testing.T) {
	s, now := open(t)
	from := now.Add(-10 * time.Minute)
	s.AddXray("nodeA", []nodeproto.XrayWindow{{From: from,
		Conns: []nodeproto.XrayConn{{User: "1", IP: "9.9.9.9", N: 20}, {User: "2", IP: "8.8.4.4", N: 5}},
		Dests: []nodeproto.XrayDest{
			{User: "1", Host: "a.googlevideo.com", Port: 443, Out: "DIRECT", N: 6},
			{User: "1", Host: "b.googlevideo.com", Port: 443, Out: "DIRECT", N: 4},
			{User: "2", Host: "b.googlevideo.com", N: 1},
			{User: "2", Host: "x.com", Port: 80, Out: "BLOCK", N: 2},
			{User: "1", Host: "149.154.167.41", Port: 443, N: 7}, {User: "1", Host: "149.154.167.41", Port: 5222, N: 9},
			{User: "2", Host: "149.154.175.50", Port: 443, N: 1},
			{User: "2", Host: "2001:db8::1", Port: 25, N: 1},
		}}})
	info := func(a string) AddrInfo {
		if strings.HasPrefix(a, "149.154.") {
			return AddrInfo{ASN: 62041, Org: "Telegram Messenger Inc", CountryName: "Нидерланды"}
		}
		return AddrInfo{}
	}
	q := func(kind, text string) DestQuery {
		return DestQuery{XrayQuery: XrayQuery{From: now.Add(-time.Hour), To: *now}, Kind: kind, Text: text, Info: info}
	}
	get := func(q DestQuery) *DestReport {
		t.Helper()
		r, err := s.QueryDests(q)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	r := get(q(DestSite, ""))
	if r.Sites != 2 || r.IPs != 3 || r.Nets != 2 || r.Total != 2 || r.Conns != 13 {
		t.Fatalf("counts: %+v", r)
	}
	if g := r.Rows[0]; g.Key != "googlevideo.com" || g.Conns != 11 || g.Users != 2 || g.Names != 2 || len(g.Ports) != 1 || g.Outs[0] != "DIRECT" {
		t.Fatalf("site: %+v", g)
	}
	n := 0
	for _, v := range r.Rows[0].Spark {
		n += v
	}
	if n != 11 {
		t.Fatalf("activity: %v", r.Rows[0].Spark)
	}
	if r := get(q(DestSite, "b.google")); r.Total != 1 || r.Conns != 13 {
		t.Fatalf("search by a subdomain: %+v", r)
	}

	r = get(q(DestIP, ""))
	if r.Total != 3 || r.Rows[0].Key != "149.154.167.41" || r.Rows[0].ASN != 62041 || r.Rows[0].Ports[0] != 5222 {
		t.Fatalf("ips: %+v", r.Rows)
	}
	for _, text := range []string{"telegram", "AS62041", "62041", "нидер", "149.154."} {
		if r := get(q(DestIP, text)); r.Total != 2 {
			t.Fatalf("%q found %d", text, r.Total)
		}
	}

	r = get(q(DestNet, ""))
	if r.Total != 2 || r.Rows[0].Key != "62041" || r.Rows[0].Names != 2 || r.Rows[0].Conns != 17 {
		t.Fatalf("nets: %+v", r.Rows)
	}

	page := q(DestIP, "")
	page.Limit, page.Offset, page.Sort = 1, 1, "name"
	if r := get(page); len(r.Rows) != 1 || r.Rows[0].Key != "149.154.175.50" || r.Total != 3 {
		t.Fatalf("page: %+v", r)
	}

	d, err := s.Dest(q(DestSite, ""), "googlevideo.com")
	if err != nil || len(d.Names) != 2 || d.Names[0].Name != "a.googlevideo.com" || len(d.UserList) != 2 || d.UserList[0].Conns != 10 || d.Row.Conns != 11 {
		t.Fatalf("detail: %+v %v", d, err)
	}
	d, _ = s.Dest(q(DestNet, ""), "62041")
	if len(d.Names) != 2 || d.Row.Org == "" || d.Names[0].ASN != 62041 {
		t.Fatalf("net detail: %+v", d)
	}
	one := q(DestIP, "")
	one.User = "2"
	if r := get(one); r.Total != 2 {
		t.Fatalf("one user's addresses: %+v", r)
	}
}
