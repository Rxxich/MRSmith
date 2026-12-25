package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/nodeproto"
)

// The windows older than a day are put together by the hour, and the answers
// about them stay the same.
func TestRoll(t *testing.T) {
	s, clock := open(t)
	now := time.Date(2026, 12, 25, 15, 20, 0, 0, time.UTC)
	*clock = now
	r := rand.New(rand.NewSource(5))
	from := now.Add(-3 * 24 * time.Hour).Truncate(windowLen)
	// Whoever went somewhere is connected from there; an old agent does not
	// say from where.
	window := func(at time.Time) nodeproto.XrayWindow {
		w := randomWindow(r, at)
		for j := range w.Conns {
			w.Conns[j].IP = fmt.Sprintf("1.2.3.%d", r.Intn(9)+1)
		}
		dests := w.Dests
		w.Dests = nil
		for _, d := range dests {
			if len(w.Conns) > 0 {
				c := w.Conns[r.Intn(len(w.Conns))]
				if d.User, d.IP = c.User, c.IP; r.Intn(4) == 0 {
					d.IP = ""
				}
				w.Dests = append(w.Dests, d)
			}
		}
		return w
	}
	for _, node := range []string{"a", "ab", "b"} {
		var ws []nodeproto.XrayWindow
		for at := from; !at.After(now); at = at.Add(windowLen) {
			ws = append(ws, window(at))
		}
		if err := s.AddXray(node, ws); err != nil {
			t.Fatal(err)
		}
	}
	// One hour as an older panel left it, one that cannot be read.
	put := func(at time.Time, node string, v []byte) {
		t.Helper()
		if err := s.db.Update(func(tx *bolt.Tx) error {
			return tx.Bucket(bXray).Bucket(day(at)).Put(fmt.Appendf(nil, "%d|%s", at.Unix(), node), v)
		}); err != nil {
			t.Fatal(err)
		}
	}
	old := now.Add(-50 * time.Hour).Truncate(time.Hour)
	for i := range 12 {
		w := window(old.Add(time.Duration(i) * windowLen))
		raw, _ := json.Marshal(w)
		put(w.From, "json", raw)
	}
	bad := now.Add(-60 * time.Hour).Truncate(time.Hour)
	put(bad, "bad", []byte{winPacked, 200, 200})

	count := func() (hours, windows int) {
		_ = s.db.View(func(tx *bolt.Tx) error {
			return eachWindow(tx, now.Add(-96*time.Hour), now, "", func(_, v []byte, _ string, start time.Time) error {
				if lengthOf(v) == time.Hour {
					hours++
					if start.Add(time.Hour).After(now.Add(-rollAfter)) {
						t.Errorf("an hour of the last day is rolled: %v", start)
					}
				} else {
					windows++
				}
				return nil
			})
		})
		return hours, windows
	}
	type answers struct {
		week, day, host, node *XrayReport
		sites, addrs, blocked *DestReport
		one                   *DestDetail
		clients               map[string]ClientSum
	}
	ru := func(h string) string {
		if h < "s2" {
			return "x"
		}
		return ""
	}
	ask := func() (a answers) {
		t.Helper()
		week := XrayQuery{From: now.Add(-7 * 24 * time.Hour), To: now, Ru: ru}
		var err error
		get := func(e error) {
			if e != nil {
				err = e
			}
		}
		a.week, err = s.QueryXray(week)
		q := week
		q.From = now.Add(-24 * time.Hour)
		a.day, err = s.QueryXray(q)
		get(err)
		q = week
		q.Host = "s7.example.com"
		a.host, err = s.QueryXray(q)
		get(err)
		q = week
		q.Node, q.User = "ab", "7"
		a.node, err = s.QueryXray(q)
		get(err)
		a.sites, err = s.QueryDests(DestQuery{XrayQuery: week, Kind: DestSite, Limit: 99})
		get(err)
		q = week
		q.OnlyBlocked = true
		a.blocked, err = s.QueryDests(DestQuery{XrayQuery: q, Kind: DestSite, Limit: 99})
		get(err)
		a.one, err = s.Dest(DestQuery{XrayQuery: week, Kind: DestSite, Limit: 99}, "example.com")
		get(err)
		a.clients = map[string]ClientSum{}
		get(s.EachClient(week.From, now, "", func(c ClientSum) { a.clients[c.Node+"|"+c.User+"|"+c.IP] = c }))
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	// What an hour tells less exactly: when a site was visited last and when
	// a client came first.
	rough := func(a answers) answers {
		cut := func(t *time.Time) { *t = t.Add(-time.Second).Truncate(time.Hour) }
		for _, r := range []*XrayReport{a.week, a.host, a.node} {
			for i := range r.Clients {
				cut(&r.Clients[i].First)
			}
		}
		for _, r := range []*DestReport{a.sites, a.blocked} {
			for i := range r.Rows {
				r.Rows[i].First = r.Rows[i].First.Truncate(time.Hour)
				cut(&r.Rows[i].Last)
				r.Rows[i].Spark = nil
			}
		}
		a.one.Row.First = a.one.Row.First.Truncate(time.Hour)
		cut(&a.one.Row.Last)
		a.one.Row.Spark = nil
		for _, l := range [][]DestPart{a.one.Names, a.one.UserList} {
			for i := range l {
				cut(&l[i].Last)
				for j := range l[i].Addrs {
					cut(&l[i].Addrs[j].Last)
				}
			}
		}
		return a
	}
	was := ask()
	_, all := count()
	n, err := s.Roll(context.Background())
	if err != nil || n < 3*40 {
		t.Fatalf("%d hours, %v", n, err)
	}
	hours, left := count()
	// 26 hours and the rest of one, three nodes, and the broken window
	if hours != n || left > 3*12*27+1 || all < 3*12*70 {
		t.Fatalf("%d windows became %d hours and %d windows", all, hours, left)
	}
	is := ask()
	if !reflect.DeepEqual(was.day, is.day) {
		t.Fatal("the last day is told differently")
	}
	was, is = rough(was), rough(is)
	for name, two := range map[string][2]any{
		"week": {was.week, is.week}, "host": {was.host, is.host}, "node": {was.node, is.node}, "sites": {was.sites, is.sites},
		"blocked": {was.blocked, is.blocked}, "one": {was.one, is.one}, "clients": {was.clients, is.clients},
	} {
		if !reflect.DeepEqual(two[0], two[1]) {
			x, _ := json.Marshal(two[0])
			y, _ := json.Marshal(two[1])
			i := 0
			for i < min(len(x), len(y)) && x[i] == y[i] {
				i++
			}
			i = max(0, i-200)
			t.Errorf("%s:\n%.400s\n%.400s", name, x[i:], y[i:])
		}
	}
	if n, err := s.Roll(context.Background()); n != 0 || err != nil {
		t.Fatalf("again: %d hours, %v", n, err)
	}

	// A window that comes late, at the start of an hour that is rolled.
	late := nodeproto.XrayWindow{From: old, Conns: []nodeproto.XrayConn{{User: "late", IP: "5.5.5.5", N: 3, S: 7}}, Dests: []nodeproto.XrayDest{{User: "late", IP: "5.5.5.5", Host: "late.example.com", N: 3}}}
	sum := ask().week.Conns
	if err := s.AddXray("a", []nodeproto.XrayWindow{late}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		a := ask()
		if c := a.clients["a|late|5.5.5.5"]; a.week.Conns != sum+3 || c.N != 3 || !c.Last.Equal(old.Add(7*time.Second)) {
			t.Fatalf("late: %d connections after %d, %+v", a.week.Conns, sum, c)
		}
		if _, err := s.Roll(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if h, l := count(); h != hours || l != left {
		t.Fatalf("after a late one: %d hours and %d windows, not %d and %d", h, l, hours, left)
	}
	if err := s.Prune(); err != nil {
		t.Fatal(err)
	}
}
