package telemetry

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func visitsOf(t *testing.T, s *Store, q VisitQuery) (out []string) {
	t.Helper()
	rep, err := s.Visits(q, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range rep.Rows {
		out = append(out, fmt.Sprintf("%s-%s %s %s %s/%d %s %d", v.First.Format("15:04:05"), v.Last.Format("15:04:05"), v.User, v.Key, v.IP, v.IPs, strings.Join(v.Nodes, "+"), v.Conns))
	}
	return out
}

func same(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%s:\n%s\nwant\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Who went where and when: what comes without a pause is one visit, whatever
// the address and the node.
func TestVisits(t *testing.T) {
	s, now := open(t)
	*now = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	d := func(user, ip, host string, n, sec int) nodeproto.XrayDest {
		return nodeproto.XrayDest{User: user, IP: ip, Host: host, Port: 443, Out: "DIRECT", N: n, S: sec}
	}
	w := func(m int, l ...nodeproto.XrayDest) []nodeproto.XrayWindow {
		w := nodeproto.XrayWindow{From: at(m), Dests: l}
		for _, x := range l {
			w.Conns = append(w.Conns, nodeproto.XrayConn{User: x.User, IP: x.IP, N: x.N, S: x.S})
		}
		return []nodeproto.XrayWindow{w}
	}
	block := d("102", "3.3.3.3", "ads.example.org", 9, 30)
	block.Out = "BLOCK"
	s.AddXray("a", w(60, d("101", "1.1.1.1", "www.x.com", 1, 10)))
	s.AddXray("a", w(20, d("101", "1.1.1.1", "x.com", 2, 60), d("102", "3.3.3.3", "149.154.167.41", 4, 61)))
	s.AddXray("b", w(15, d("101", "2.2.2.2", "api.x.com", 3, 5)))
	s.AddXray("a", w(5, d("101", "1.1.1.1", "x.com", 4, 100), d("101", "1.1.1.1", "xn--e1afmkfd.xn--p1ai", 1, 7), block))
	q := VisitQuery{XrayQuery: XrayQuery{From: at(120), To: *now}}

	same(t, "all", visitsOf(t, s, q),
		"11:41:00-11:56:40 101 x.com 1.1.1.1/2 a+b 9",
		"11:55:30-11:55:30 102 example.org 3.3.3.3/1 a 9",
		"11:55:05-11:55:05 101 xn--e1afmkfd.xn--p1ai 1.1.1.1/1 a 1",
		"11:41:00-11:41:00 102 149.154.167.41 3.3.3.3/1 a 4",
		"11:00:10-11:00:10 101 x.com 1.1.1.1/1 a 1")
	rep, _ := s.Visits(q, 0, 100)
	if v := rep.Rows; !v[1].Blocked || v[0].Blocked || v[2].Title != "пример.рф" || v[3].Site || !v[0].Site || rep.More {
		t.Errorf("%+v", rep)
	}
	for text, want := range map[string]int{"X.com": 2, "102": 2, "149.154": 1, "2.2.2": 1, "пример": 1, "nothing": 0, "api": 1} {
		q.Text = text
		if got := visitsOf(t, s, q); len(got) != want {
			t.Errorf("%q: %q", text, got)
		}
	}
	q.Text, q.User, q.Host = "", "101", "x.com"
	same(t, "a client at a site", visitsOf(t, s, q), "11:41:00-11:56:40 101 x.com 1.1.1.1/2 a+b 9", "11:00:10-11:00:10 101 x.com 1.1.1.1/1 a 1")
	q.IP, q.Node = "2.2.2.2", "b"
	same(t, "from one address", visitsOf(t, s, q), "11:45:05-11:45:05 101 x.com 2.2.2.2/1 b 3")

	rows, more, err := s.VisitRows(XrayQuery{From: at(19), To: at(3)}, "101", "x.com")
	if err != nil || more != 0 || len(rows) != 3 || rows[0].Host != "x.com" || rows[0].Conns != 4 || rows[1].IP != "2.2.2.2" || rows[1].Node != "b" || rows[2].At != at(19) {
		t.Errorf("%+v %d %v", rows, more, err)
	}
}

// Hours made of windows keep the minute; a visit goes on over them.
func TestVisitsOfOldDays(t *testing.T) {
	s, now := open(t)
	*now = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	day := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	for _, m := range []int{5, 20, 65, 70, 200} {
		x := nodeproto.XrayWindow{From: day.Add(time.Duration(m) * time.Minute), Conns: []nodeproto.XrayConn{{User: "1", IP: "1.1.1.1", N: 1}}}
		x.Dests = []nodeproto.XrayDest{{User: "1", IP: "1.1.1.1", Host: "x.com", N: 1, S: 75}}
		s.AddXray("a", []nodeproto.XrayWindow{x})
	}
	q := VisitQuery{XrayQuery: XrayQuery{From: day.Add(-time.Hour), To: *now}}
	same(t, "before", visitsOf(t, s, q),
		"12:21:15-12:21:15 1 x.com 1.1.1.1/1 a 1", "10:06:15-10:11:15 1 x.com 1.1.1.1/1 a 2",
		"09:21:15-09:21:15 1 x.com 1.1.1.1/1 a 1", "09:06:15-09:06:15 1 x.com 1.1.1.1/1 a 1")
	if n, err := s.Roll(context.Background()); n != 3 || err != nil {
		t.Fatal(n, err)
	}
	same(t, "after", visitsOf(t, s, q), "12:21:00-12:21:00 1 x.com 1.1.1.1/1 a 1", "09:21:00-10:11:00 1 x.com 1.1.1.1/1 a 4")
	if rep, _ := s.Visits(q, 0, 10); !rep.Rows[0].Hourly || rep.Rows[0].Rough {
		t.Errorf("%+v", rep.Rows)
	}
}

// A busy fleet has more visits than anybody reads: the latest are told, and
// those that began long ago are told whole.
func TestVisitsAreBounded(t *testing.T) {
	s, now := open(t)
	*now = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	for i := range 20 {
		x := nodeproto.XrayWindow{From: now.Add(-time.Duration(i+1) * windowLen), Conns: []nodeproto.XrayConn{{User: "1", IP: "1.1.1.1", N: 1}}}
		x.Dests = append(x.Dests, nodeproto.XrayDest{User: "1", IP: "1.1.1.1", Host: "long.org", N: 1, S: 299})
		for j := range 300 {
			x.Dests = append(x.Dests, nodeproto.XrayDest{User: "1", IP: "1.1.1.1", Host: fmt.Sprintf("s%dx%d.org", i, j), N: 1, S: 1 + j/2})
		}
		s.AddXray("a", []nodeproto.XrayWindow{x})
	}
	q := VisitQuery{XrayQuery: XrayQuery{From: now.Add(-3 * time.Hour), To: *now}}
	rep, err := s.Visits(q, 0, 10)
	if err != nil || !rep.More || rep.Total != maxVisits || len(rep.Rows) != 10 || rep.Rows[0].Key != "long.org" || rep.Rows[0].Conns != 20 {
		t.Fatalf("%d of %d, more %v, %+v, %v", len(rep.Rows), rep.Total, rep.More, rep.Rows[0], err)
	}
	q.Host = "s19x7.org" // the earliest of them
	if rep, _ = s.Visits(q, 0, 10); rep.Total != 1 || rep.More {
		t.Fatalf("%+v", rep)
	}
}

// Windows a client is not in are passed over: that must not change an answer.
func TestOneClient(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	s, now := open(t)
	*now = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	var all []nodeproto.XrayWindow
	for i := range 40 {
		w := randomWindow(r, now.Add(-time.Duration(i+1)*windowLen))
		for k := range w.Dests { // the agent counts both from the same lines
			w.Conns = append(w.Conns, nodeproto.XrayConn{User: w.Dests[k].User, IP: w.Dests[k].IP, N: 1, S: w.Dests[k].S})
		}
		all = append(all, w)
	}
	s.AddXray("a", all)
	from := now.Add(-5 * time.Hour)
	for _, c := range []XrayQuery{{User: "7"}, {User: "28"}, {User: "nobody"}, {IP: "9.9.9.9"}, {User: "14", IP: "1.2.3.4"}, {User: "7", Host: "s3.example.com"}} {
		c.From, c.To = from, *now
		type sum struct{ rows, conns int }
		ask := func(skip bool) (got sum) {
			rd := newWinReader()
			rd.times = true
			f := c.filter(rd)
			if (rd.only != nil) != true {
				t.Fatal("nothing would be passed over")
			}
			if !skip {
				rd.only = nil
			}
			if err := s.eachXray(from, *now, "", rd, func(_ string, _, _ time.Time, w *winData) {
				match := f.matcher(w)
				for _, g := range w.groups {
					if !match(g.user, g.ip) {
						continue
					}
					for _, d := range g.dests {
						if f.destOK(d) {
							got.rows, got.conns = got.rows+1, got.conns+int(d.n)+int(d.s)
						}
					}
				}
			}); err != nil {
				t.Fatal(err)
			}
			return got
		}
		if a, b := ask(false), ask(true); a != b || a.rows == 0 && c.User != "nobody" {
			t.Errorf("%+v: %v, passing over %v", c, a, b)
		}
	}
}
