package telemetry

import (
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

var testDomains = func() Domains {
	list, _ := ParseDomains(RuDefault)
	return NewDomains(list)
}()

func TestRuDefault(t *testing.T) {
	list, skipped := ParseDomains(RuDefault)
	if len(list) < 100 || len(skipped) != 0 || len(list) != strings.Count(RuDefault, "\n") {
		t.Fatalf("%d names, skipped %v", len(list), skipped)
	}
	for host, want := range map[string]string{
		"mail.ru": RuZone, "WWW.Ozon.RU": RuZone, "a.b.su": RuZone, "xn--e1afmkfd.xn--p1ai": RuZone, "x.xn--p1acf": RuZone, "ya.ru.": RuZone,
		"vk.com": RuList, "api.vk.com": RuList, "mc.webvisor.com": RuList, "webvisor.com": "", "notvk.com": "", "vk.com.example.org": "",
		"ru": "", "ru.wikipedia.org": "", "guru.com": "", "example.guru": "", "x.com": "", "5.45.1.1": "", "": "",
	} {
		if got := testDomains.Why(host); got != want {
			t.Errorf("%s: %q, want %q", host, got, want)
		}
	}
}

func TestParseDomains(t *testing.T) {
	list, skipped := ParseDomains(`"domain:ru",
          "geosite:category-ru",
          "domain:Example.COM", example.com  # again
          +.one.example, *.two.example, full:three.example
          пример.рф, regexp:.*x, 5.45.1.1`)
	if want := []string{"ru", "example.com", "one.example", "two.example", "three.example", "xn--e1afmkfd.xn--p1ai"}; !slices.Equal(list, want) {
		t.Errorf("list %v", list)
	}
	if want := []string{"geosite:category-ru", "regexp:.*x", "5.45.1.1"}; !slices.Equal(skipped, want) {
		t.Errorf("skipped %v", skipped)
	}
}

func ruWhy(host string) string {
	if _, err := netip.ParseAddr(host); err != nil {
		return testDomains.Why(host)
	}
	if host == "5.45.1.1" || host == "5.45.1.2" {
		return RuAS
	}
	return ""
}

func ruWindow(from time.Time, dests ...nodeproto.XrayDest) []nodeproto.XrayWindow {
	return []nodeproto.XrayWindow{{From: from, Dests: dests,
		Conns: []nodeproto.XrayConn{{User: "1", IP: "9.9.9.9", N: 20}, {User: "2", IP: "8.8.4.4", N: 5}}}}
}

func TestRuFilter(t *testing.T) {
	s, now := open(t)
	s.AddXray("nodeA", ruWindow(now.Add(-10*time.Minute),
		nodeproto.XrayDest{User: "1", Host: "www.ozon.ru", Out: "DIRECT", N: 3}, nodeproto.XrayDest{User: "1", Host: "x.com", Out: "DIRECT", N: 8},
		nodeproto.XrayDest{User: "2", Host: "mail.ru", Out: "BLOCK", N: 4},
		nodeproto.XrayDest{User: "1", Host: "5.45.1.1", N: 2}, nodeproto.XrayDest{User: "1", Host: "149.154.167.41", N: 7}))
	info := func(a string) AddrInfo {
		if ruWhy(a) != "" {
			return AddrInfo{ASN: 13238, Org: "YANDEX LLC"}
		}
		return AddrInfo{ASN: 62041}
	}
	q := func(kind string, only bool) DestQuery {
		return DestQuery{XrayQuery: XrayQuery{From: now.Add(-time.Hour), To: *now, Ru: ruWhy, OnlyRu: only}, Kind: kind, Info: info}
	}
	all, err := s.QueryDests(q(DestSite, false))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]DestRow{}
	for _, r := range all.Rows {
		got[r.Key] = r
	}
	if len(got) != 3 || got["ozon.ru"].Ru != RuZone || got["ozon.ru"].RuConns != 3 || got["mail.ru"].Ru != RuZone || got["mail.ru"].RuConns != 0 || got["x.com"].Ru != "" {
		t.Fatalf("marks: %+v", got)
	}
	only, _ := s.QueryDests(q(DestNet, true))
	if only.Sites != 2 || only.IPs != 1 || only.Nets != 1 || len(only.Rows) != 1 || only.Rows[0].Key != "13238" || only.Rows[0].Ru != RuAS {
		t.Fatalf("only Russian: %+v", only)
	}
	d, _ := s.Dest(q(DestNet, false), "13238")
	if len(d.Names) != 1 || d.Names[0].Ru != RuAS {
		t.Fatalf("detail: %+v", d)
	}

	rep, err := s.QueryXray(q("", true).XrayQuery)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Conns != 9 || rep.Users != 2 || len(rep.Clients) != 2 || rep.Clients[0].User != "1" || rep.Clients[0].Conns != 5 || rep.Clients[0].Ru != 5 || rep.Clients[1].Ru != 0 {
		t.Fatalf("report: %+v", rep)
	}
	if rep, _ = s.QueryXray(q("", false).XrayQuery); rep.Conns != 25 || rep.Clients[0].Ru != 5 {
		t.Fatalf("report without the filter: %+v", rep)
	}
}

func TestRussianNews(t *testing.T) {
	s, now := open(t)
	calls := 0
	ask := func(seen time.Time, version string) *RuReport {
		t.Helper()
		r, err := s.Russian(RuQuery{From: now.Add(-24 * time.Hour), To: *now, Seen: seen, Version: version, Why: func(h string) string { calls++; return ruWhy(h) }})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	first := now.Add(-20 * time.Minute)
	s.AddXray("nodeA", ruWindow(first, nodeproto.XrayDest{User: "1", Host: "www.ozon.ru", N: 3}, nodeproto.XrayDest{User: "1", Host: "ozon.ru", N: 1},
		nodeproto.XrayDest{User: "2", Host: "mail.ru", Out: "BLOCK", N: 4}, nodeproto.XrayDest{User: "2", Host: "5.45.1.1", N: 2}, nodeproto.XrayDest{User: "2", Host: "x.com", N: 2}))
	r := ask(time.Time{}, "1")
	if r.Conns != 6 || r.Sites != 1 || r.IPs != 1 || r.Users != 2 || len(r.Top) != 2 || r.Top[0].Name != "ozon.ru" || !r.Last.Equal(first.Add(windowLen)) || len(r.Nodes) != 1 {
		t.Fatalf("first: %+v", r)
	}

	// Seen: the same site is no news, another one is; stored windows are not
	// read twice.
	seen := first.Add(windowLen)
	if r = ask(seen, "1"); r.Conns != 0 || len(r.Top) != 0 {
		t.Fatalf("seen: %+v", r)
	}
	s.AddXray("nodeA", ruWindow(now.Add(-10*time.Minute), nodeproto.XrayDest{User: "1", Host: "ozon.ru", N: 9}, nodeproto.XrayDest{User: "1", Host: "5.45.1.2", N: 1}))
	calls = 0
	if r = ask(seen, "1"); r.Conns != 1 || r.IPs != 1 || r.Top[0].Name != "5.45.1.2" || calls != 2 {
		t.Fatalf("news: %+v after %d questions", r, calls)
	}
	// A window sent again with more in it is read again.
	s.AddXray("nodeA", ruWindow(now.Add(-10*time.Minute), nodeproto.XrayDest{User: "1", Host: "5.45.1.2", N: 6}, nodeproto.XrayDest{User: "1", Host: "vk.com", N: 2}))
	if r = ask(seen, "1"); r.Conns != 8 || r.IPs != 1 || r.Sites != 1 || r.Top[0].Conns != 6 {
		t.Fatalf("sent again: %+v", r)
	}
	// Other databases: everything is looked at again, each name once.
	calls = 0
	if ask(seen, "2"); calls != 7 {
		t.Fatalf("%d questions after the databases changed", calls)
	}
	// A day later it is worth a reminder.
	*now = now.Add(24 * time.Hour)
	s.AddXray("nodeA", ruWindow(now.Add(-10*time.Minute), nodeproto.XrayDest{User: "1", Host: "ozon.ru", N: 1}))
	if r = ask(seen, "2"); r.Sites != 1 || r.Top[0].Name != "ozon.ru" {
		t.Fatalf("a day later: %+v", r)
	}
}
