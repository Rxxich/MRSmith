package telemetry

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/nodeproto"
)

func randomWindow(r *rand.Rand, from time.Time) nodeproto.XrayWindow {
	w := nodeproto.XrayWindow{From: from, Dropped: r.Intn(3)}
	ip := func() string { return []string{"", "1.2.3.4", "2001:db8::1", "9.9.9.9"}[r.Intn(4)] }
	for i := range r.Intn(6) {
		w.Conns = append(w.Conns, nodeproto.XrayConn{User: fmt.Sprint(i * 7), IP: ip(), N: 1 + r.Intn(1000), S: r.Intn(300)})
	}
	for i := range r.Intn(60) {
		w.Dests = append(w.Dests, nodeproto.XrayDest{User: fmt.Sprint(i % 5 * 7), IP: ip(), Host: fmt.Sprintf("s%d.example.com", r.Intn(30)), Port: r.Intn(65536), Out: []string{"", "DIRECT", "BLOCK"}[r.Intn(3)], N: 1 + r.Intn(1e8), S: r.Intn(61) * lastStep})
	}
	for range r.Intn(3) {
		w.Rejects = append(w.Rejects, nodeproto.XrayConn{IP: ip(), N: 1})
	}
	return w
}

// plain is what a reader made of a window, in words again.
func plain(r *winReader, w *winData) (out nodeproto.XrayWindow) {
	conns := func(l []winConn) (out []nodeproto.XrayConn) {
		for _, c := range l {
			out = append(out, nodeproto.XrayConn{User: r.users.list[c.user], IP: r.ips.list[c.ip], N: c.n, S: c.s})
		}
		return out
	}
	out.Conns, out.Rejects, out.Dropped = conns(w.conns), conns(w.rejects), w.dropped
	for _, g := range w.groups {
		for _, d := range g.dests {
			out.Dests = append(out.Dests, nodeproto.XrayDest{User: r.users.list[g.user], IP: r.ips.list[g.ip], Host: r.hosts.list[d.host], Port: int(d.port), Out: r.outs.list[d.out], N: int(d.n), S: int(d.s)})
		}
	}
	sortDests(out.Dests)
	return out
}

func sortDests(l []nodeproto.XrayDest) {
	slices.SortFunc(l, func(a, b nodeproto.XrayDest) int { return cmp.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
}

func TestPackWindow(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	rd, old := newWinReader(), newWinReader() // one reader for all, as in a question
	rd.times, old.times = true, true
	for i := range 300 {
		w := randomWindow(r, time.Unix(int64(i)*300, 0).UTC())
		packed := packWindow(&w)
		raw, _ := json.Marshal(w)
		w.From = time.Time{}
		sortDests(w.Dests)
		for name, c := range map[string]struct {
			r *winReader
			v []byte
		}{"packed": {rd, packed}, "json": {old, raw}} {
			got, err := c.r.read(c.v)
			if err != nil {
				t.Fatalf("%s %d: %v", name, i, err)
			}
			if p := plain(c.r, got); !reflect.DeepEqual(p, w) {
				t.Fatalf("%s %d:\n%+v\n%+v", name, i, p, w)
			}
		}
		// Whatever the disk made of it, reading never breaks the panel.
		for range 20 {
			bad := slices.Clone(packed[:1+r.Intn(len(packed))])
			bad[r.Intn(len(bad))] ^= byte(1 + r.Intn(255))
			broken := newWinReader()
			broken.times = i%2 == 0
			_, _ = broken.read(bad)
		}
	}
	f := winFields{b: []byte{200, 200, 200, 200, 7}}
	if f.table(&rd.users, nil); !f.bad {
		t.Fatal("a table longer than the data is taken")
	}
	rd.noDests = true
	w := randomWindow(r, time.Unix(0, 0))
	w.Dests = append(w.Dests, nodeproto.XrayDest{Host: "x", N: 1})
	if got, err := rd.read(packWindow(&w)); err != nil || len(got.groups) != 0 || len(got.conns) != len(w.Conns) {
		t.Fatalf("without destinations: %+v %v", got, err)
	}
}

// The time is kept in steps, and only who asks for it reads it.
func TestPackedTimes(t *testing.T) {
	for s := range 301 {
		if got := lastSecond(winTimed, lastByte(winTimed, s)); (got == 0) != (s == 0) || s >= lastStep && max(int(got)-s, s-int(got)) > lastStep/2 || got > 300 {
			t.Fatalf("second %d became %d", s, got)
		}
	}
	for s := 1; s <= 3600; s++ {
		if got := lastSecond(winHourTimed, lastByte(winHourTimed, s)); got < 1 || int(got) > s || s-int(got) >= 60 {
			t.Fatalf("second %d of an hour became %d", s, got)
		}
	}
	w := nodeproto.XrayWindow{Dests: []nodeproto.XrayDest{{User: "1", Host: "a.example", N: 2, S: 120}, {User: "1", Host: "b.example", N: 1}}}
	for _, kind := range []byte{winPacked, winHour, winTimed, winHourTimed} {
		r := newWinReader()
		for _, times := range []bool{true, false, true} { // the rows are used again
			r.times = times
			got, err := r.read(packAs(kind, &w))
			if err != nil || len(got.groups) != 1 || len(got.groups[0].dests) != 2 {
				t.Fatalf("kind %d: %+v %v", kind, got, err)
			}
			want := int32(0)
			if timed(kind) {
				want = 120
			}
			if l := got.groups[0].dests; times && (l[0].s != want || l[1].s != 0) {
				t.Fatalf("kind %d: %+v", kind, l)
			}
		}
	}
}

// The logs of an older panel are packed on the way and tell the same, and
// the file gives the room back when it is opened again.
func TestPackOld(t *testing.T) {
	defer func(n int64) { loose = n }(loose)
	loose = 1 << 20
	path := filepath.Join(t.TempDir(), "t.db")
	s, err := Open(path, 7)
	if err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewSource(2))
	now := time.Now().UTC()
	from := now.Add(-30 * time.Hour).Truncate(windowLen)
	put := func(i int, v []byte) {
		t.Helper()
		at := from.Add(time.Duration(i) * windowLen)
		if err := s.db.Update(func(tx *bolt.Tx) error {
			b, err := tx.Bucket(bXray).CreateBucketIfNotExists(day(at))
			if err != nil {
				return err
			}
			return b.Put(fmt.Appendf(nil, "%d|n", at.Unix()), v)
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 330 {
		w := randomWindow(r, from.Add(time.Duration(i)*windowLen))
		for range 200 {
			w.Dests = append(w.Dests, nodeproto.XrayDest{User: "7", IP: "1.2.3.4", Host: fmt.Sprintf("host%d.example.org", r.Intn(90)), Port: 443, Out: "DIRECT", N: 1})
		}
		raw, _ := json.Marshal(w)
		put(i, raw)
	}
	put(330, []byte("{broken"))
	q := XrayQuery{From: now.Add(-48 * time.Hour), To: now}
	was, _ := s.QueryXray(q)
	if n, err := s.PackOld(context.Background()); n != 330 || err != nil {
		t.Fatalf("packed %d, %v", n, err)
	}
	if n, _ := s.PackOld(context.Background()); n != 0 {
		t.Fatalf("packed %d again", n)
	}
	is, _ := s.QueryXray(q)
	if was.Conns == 0 || !reflect.DeepEqual(was, is) {
		t.Fatalf("other answers:\n%+v\n%+v", was, is)
	}
	s.Close()
	big, _ := os.Stat(path)
	if s, err = Open(path, 7); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	small, _ := os.Stat(path)
	if is, _ = s.QueryXray(q); small.Size() > big.Size()/2 || !reflect.DeepEqual(was, is) {
		t.Fatalf("%d KB → %d KB, same answers: %v", big.Size()>>10, small.Size()>>10, reflect.DeepEqual(was, is))
	}
	if _, err := os.Stat(path + ".new"); err == nil {
		t.Fatal("the copy is left behind")
	}
}

func TestRemember(t *testing.T) {
	s, now := open(t)
	s.AddXray("n", []nodeproto.XrayWindow{{From: now.Add(-10 * time.Minute), Conns: []nodeproto.XrayConn{{User: "1", IP: "1.1.1.1", N: 5}, {User: "2", IP: "1.1.1.2", N: 1}}}})
	s.Memo = time.Hour
	q := XrayQuery{From: now.Add(-time.Hour), To: *now}
	rep, _ := s.QueryXray(q)
	SortClients(rep.Clients, "name")
	rep.Clients[0].User = "spoiled"
	s.AddXray("n", []nodeproto.XrayWindow{{From: now.Add(-5 * time.Minute), Conns: []nodeproto.XrayConn{{User: "3", IP: "1.1.1.1", N: 5}}}})
	if rep, _ = s.QueryXray(q); rep.Users != 2 || rep.Clients[0].User != "1" {
		t.Fatalf("remembered: %+v", rep.Clients)
	}
	for _, other := range []func(*XrayQuery){func(q *XrayQuery) { q.From = q.From.Add(-time.Hour) }, func(q *XrayQuery) { q.IP = "1.1.1.1" }, func(q *XrayQuery) { q.Version = "2" }} {
		o := q
		other(&o)
		if rep, _ = s.QueryXray(o); rep.Conns == 6 {
			t.Fatalf("the answer to another question: %+v", o)
		}
	}
	if err := s.ForgetNode("n"); err != nil {
		t.Fatal(err)
	}
	if s.memo.mu.Lock(); len(s.memo.have) != 0 {
		t.Fatal("a deleted node is still remembered")
	}
	s.memo.mu.Unlock()

	// Ten at once: worked out once. A failure is not kept.
	var asked atomic.Int32
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			v, err := remember(s, "k", func() (int, error) { asked.Add(1); time.Sleep(20 * time.Millisecond); return 7, nil })
			if v != 7 || err != nil {
				t.Errorf("%d %v", v, err)
			}
		})
	}
	wg.Wait()
	if asked.Load() != 1 {
		t.Fatalf("asked %d times", asked.Load())
	}
	_, err := remember(s, "bad", func() (int, error) { return 0, errWindow })
	if v, again := remember(s, "bad", func() (int, error) { return 1, nil }); err == nil || again != nil || v != 1 {
		t.Fatalf("a failure is remembered: %v %d %v", err, v, again)
	}
}

// Rows of the history are read the short way as json.Unmarshal reads them.
func TestReadHist(t *testing.T) {
	at := time.Date(2026, 12, 25, 10, 0, 0, 123456789, time.UTC)
	for _, r := range []HistRow{{N: 1, Last: at}, {N: 1234567, Label: "crowdsecurity/ssh-bf", Last: at.Truncate(time.Second)}, {N: -3, Label: "x", Last: at}, {Label: "a\"b\\c", N: 2, Last: at}, {Label: "клиент <1>", Last: at}} {
		raw, _ := json.Marshal(r)
		var got HistRow
		if !readHist(raw, &got, map[string]string{}) || got != r {
			t.Errorf("%s: %+v", raw, got)
		}
		for n := range raw {
			if readHist(raw[:n], &got, map[string]string{}) {
				t.Errorf("half a row is taken: %s", raw[:n])
			}
		}
	}
}

func TestTop(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	for _, n := range []int{0, 1, 7, 100, 5000} {
		var all []int
		b := newTop(n, func(a, b int) int { return cmp.Compare(b, a) })
		for range 3000 {
			v := r.Intn(1000)
			all = append(all, v)
			b.add(v)
		}
		slices.SortFunc(all, func(a, b int) int { return cmp.Compare(b, a) })
		if got := b.sorted(); !slices.Equal(got, all[:min(max(n, 1), len(all))]) {
			t.Fatalf("the first %d: %v", n, got)
		}
	}
}

// One node's rows and one kind's are picked out of all of them.
func TestEachHistory(t *testing.T) {
	s, now := open(t)
	if err := s.db.Update(func(tx *bolt.Tx) error {
		for _, node := range []string{"a", "ab", "b"} {
			for _, kind := range []string{HistClient, HistCrowdSec, HistList, HistOut} {
				for _, ip := range []string{"1.1.1.1", "2001:db8::1"} {
					if err := histAdd(tx, now.Add(-time.Hour), node, kind, ip, kind+node, 1); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		node, kind string
		want       int
	}{{"", "", 24}, {"a", "", 8}, {"", HistClient, 6}, {"", HistList, 6}, {"", HistOut, 6}, {"ab", HistCrowdSec, 2}, {"b", HistOut, 2}, {"", "none", 0}, {"c", "", 0}} {
		n := 0
		if err := s.eachHistory(now.Add(-48*time.Hour), *now, c.node, c.kind, func(node, kind, ip string, r HistRow) {
			if n++; c.node != "" && node != c.node || c.kind != "" && kind != c.kind || r.Label != kind+node {
				t.Errorf("%q %q: got %s %s %+v", c.node, c.kind, node, kind, r)
			}
		}); err != nil || n != c.want {
			t.Errorf("%q %q: %d rows, %v", c.node, c.kind, n, err)
		}
	}
}

func TestNumbers(t *testing.T) {
	r := rand.New(rand.NewSource(4))
	var s numbers
	want := map[int32]bool{}
	for range 5000 {
		id := int32(r.Intn(1 << r.Intn(18)))
		s.add(id)
		want[id] = true
	}
	got := slices.Collect(s.all())
	if s.n != len(want) || len(got) != len(want) || !slices.IsSorted(got) {
		t.Fatalf("%d and %d of %d", s.n, len(got), len(want))
	}
	for _, id := range got {
		if !want[id] {
			t.Fatalf("%d was not added", id)
		}
	}
}
