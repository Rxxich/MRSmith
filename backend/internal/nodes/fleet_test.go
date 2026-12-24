package nodes

import (
	"path/filepath"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/nodeproto"
)

func TestFleet(t *testing.T) {
	svc, clock := newService(t)
	*clock = clock.Add(30 * time.Second)
	now := *clock
	ids := make([]string, 2)
	for i := range ids {
		code, _, err := svc.CreateCode()
		if err != nil {
			t.Fatal(err)
		}
		r, err := svc.Enroll(code, nodeproto.Info{Hostname: "n"}, "192.0.2.1")
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = r.NodeID
	}
	a, b := ids[0], ids[1]
	put := func(id string, at time.Time, cpu, rx float64) {
		svc.live[id].add(nodeproto.Metrics{At: at, CPU: cpu, RxBps: rx, TxBps: 2 * rx, TCPEstab: 10, Guard: map[string]float64{"c_scan": 1.5}})
	}
	// Two and a half minutes ago: two samples of the first node and one of the second; then only
	// the first one; the current minute is open.
	put(a, now.Add(-150*time.Second), 10, 100)
	put(a, now.Add(-140*time.Second), 30, 300)
	put(b, now.Add(-145*time.Second), 80, 1000)
	put(a, now.Add(-90*time.Second), 50, 500)
	put(a, now.Add(-5*time.Second), 99, 9000)

	f, err := svc.Fleet(now.Truncate(time.Minute).Add(-time.Hour), now.Add(time.Hour), "")
	if err != nil {
		t.Fatal(err)
	}
	if f.Step != 60 || len(f.Points) != 61 || !f.Points[60].Open || f.Points[59].Open {
		t.Fatalf("step %d, %d points: %+v", f.Step, len(f.Points), f.Points)
	}
	p := f.Points[58]
	if p.Nodes != 2 || p.Rx != 1200 || p.Tx != 2400 || p.CPU != 50 || p.CPUMax != 80 || p.Conns != 20 || p.Dropped != 3 || p.RxSum != 14000 || p.TxSum != 28000 {
		t.Errorf("first point: %+v", p)
	}
	if q := f.Points[59]; q.Nodes != 1 || q.Rx != 500 || q.CPU != 50 {
		t.Errorf("second point: %+v", q)
	}
	if n := f.Nodes[a]; n.Rx != (100+300+500+9000)*10 || n.CPU != 56.3 || n.CPUMax != 99 {
		t.Errorf("first node: %+v", n)
	}
	one, err := svc.Fleet(now.Add(-time.Hour), now, b)
	if err != nil || len(one.Nodes) != 1 || one.Nodes[b].Rx != 10000 {
		t.Errorf("one node: %+v %v", one, err)
	}
	if !f.Since.Equal(now.Add(-150 * time.Second)) {
		t.Errorf("since %s", f.Since)
	}
	if _, err := svc.Fleet(now, now.Add(-time.Hour), ""); err == nil {
		t.Error("an empty stretch must be refused")
	}
}

// Traffic of a day months ago: the hours stay on disk, survive a restart, and
// an hour the node was off for most of counts only what it was on.
func TestFleetLongAgo(t *testing.T) {
	s, now := newService(t)
	path := filepath.Join(t.TempDir(), "m.db")
	if err := s.OpenHistory(path); err != nil {
		t.Fatal(err)
	}
	code, _, _ := s.CreateCode()
	res, _ := s.Enroll(code, nodeproto.Info{Hostname: "a"}, "1.2.3.4")
	*now = now.Truncate(24 * time.Hour)
	day := *now
	send := func(from time.Time, d time.Duration) {
		var batch []nodeproto.Metrics
		for at := from; at.Before(from.Add(d)); at = at.Add(10 * time.Second) {
			batch = append(batch, nodeproto.Metrics{At: at, RxBps: 1000, TxBps: 500, CPU: 20})
		}
		*now = from.Add(d)
		if _, err := s.Sync(res.NodeID, nodeproto.SyncRequest{Samples: batch}, "1.2.3.4"); err != nil {
			t.Fatal(err)
		}
	}
	for m := range 90 { // an hour and a half
		send(day.Add(time.Duration(m)*time.Minute), time.Minute)
	}
	send(day.Add(5*time.Hour), time.Minute)
	for m := range 15 { // back after half a year: what was open is closed
		send(day.Add(200*24*time.Hour+time.Duration(m)*time.Minute), time.Minute)
	}
	want := 1000.0 * 91 * 60
	check := func(s *Service) {
		t.Helper()
		f, err := s.Fleet(day, day.Add(24*time.Hour), "")
		if err != nil {
			t.Fatal(err)
		}
		if f.Step != 3600 || len(f.Points) != 24 || f.Nodes[res.NodeID].Rx != want || f.Points[1].RxSum != 1000*1800 {
			t.Fatalf("step %d, %d points, %+v, second hour %v", f.Step, len(f.Points), f.Nodes, f.Points[1].RxSum)
		}
		if !f.Since.Equal(day) {
			t.Fatalf("since %s, want %s", f.Since, day)
		}
		// Every step of a whole year is there, and the sum is the same.
		if f, err = s.Fleet(day.Add(-150*24*time.Hour), day.Add(215*24*time.Hour), ""); err != nil || f.Step != 86400 || f.Nodes[res.NodeID].Rx < want {
			t.Fatalf("a year: %+v %v", f.Nodes, err)
		}
	}
	check(s)
	s.CloseHistory()
	s2, err := New(s.db, s.box, s.log)
	if err != nil {
		t.Fatal(err)
	}
	s2.now = func() time.Time { return *now }
	if err := s2.OpenHistory(path); err != nil {
		t.Fatal(err)
	}
	check(s2)
	// The points of a node that is gone go with the next start.
	s2.CloseHistory()
	s3, _ := New(s.db, s.box, s.log)
	delete(s3.live, res.NodeID)
	if err := s3.OpenHistory(path); err != nil {
		t.Fatal(err)
	}
	n := 0
	s3.hist.View(func(tx *bolt.Tx) error { n = tx.Bucket(histBucket).Stats().KeyN; return nil })
	s3.CloseHistory()
	if n != 0 {
		t.Fatalf("a deleted node keeps %d points", n)
	}
}

func TestThin(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var ms []nodeproto.Metrics
	for i := range 4000 {
		ms = append(ms, nodeproto.Metrics{At: at.Add(time.Duration(i) * time.Hour), CPU: 10})
	}
	out, step := thin(ms, time.Hour)
	if step != 3*time.Hour || len(out) > maxWindow+1 || out[0].CPU != 10 || out[1].Secs != 3*3600 {
		t.Fatalf("%d points, step %s, %+v", len(out), step, out[1])
	}
}
