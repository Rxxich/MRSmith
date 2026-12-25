package nodes

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/nodeproto"
)

func samplePoint(at time.Time, i int) nodeproto.Metrics {
	v := math.Round(math.Abs(math.Sin(float64(i)))*1e8) / 100
	return nodeproto.Metrics{
		At: at, CPU: 12.34, Load: [3]float64{0.52, 0.48, 0.4}, MemUsed: 1<<30 + uint64(i), MemTotal: 4 << 30, DiskUsed: 9 << 30, DiskTotal: 40 << 30,
		RxBps: v, TxBps: v * 1.1, RxPps: 812.5, TxPps: 790.1, Conntrack: 900, ConntrackMax: 262144, TCPEstab: 321, NewConns: 4.2,
		Guard: map[string]float64{"c_scan": 1.5, "c_bl_gov": 0.2}, CPUParts: &nodeproto.CPUParts{User: 8, System: 3, IRQ: 1.34},
		Cores: []float64{10.1, 14.6}, MemCache: 1 << 30, DiskWrite: 20480, Ifaces: map[string]nodeproto.IfaceRate{"eth0": {Rx: v, Tx: v * 1.1}}, Secs: 3600,
	}
}

func TestPackPoint(t *testing.T) {
	m := samplePoint(time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC), 7)
	plain, _ := json.Marshal(m)
	v, err := packPoint(m)
	if err != nil {
		t.Fatal(err)
	}
	if len(v) > len(plain)*6/10 {
		t.Errorf("packed %d of %d bytes", len(v), len(plain))
	}
	for name, raw := range map[string][]byte{"packed": v, "plain": plain} {
		var got nodeproto.Metrics
		if err := unpackPoint(raw, &got); err != nil || !reflect.DeepEqual(got, m) {
			t.Errorf("%s: %v\n%+v\n%+v", name, err, got, m)
		}
	}
	for _, bad := range [][]byte{nil, {packDict}, {packDict, 0xff, 0xff}, {9}, []byte("{")} {
		if unpackPoint(bad, new(nodeproto.Metrics)) == nil {
			t.Errorf("%v must not be read", bad)
		}
	}
}

// A file of an older panel holds plain JSON in half empty pages: it is
// written anew once, with every point that is still kept.
func TestHistoryOfOlderPanel(t *testing.T) {
	s, now := newService(t)
	code, _, _ := s.CreateCode()
	res, _ := s.Enroll(code, nodeproto.Info{Hostname: "a"}, "1.2.3.4")
	path := filepath.Join(t.TempDir(), "m.db")
	db, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	start := now.Truncate(time.Hour).Add(-2000 * time.Hour)
	put := func(b *bolt.Bucket, node string, level byte, m nodeproto.Metrics) {
		raw, _ := json.Marshal(m)
		if err := b.Put(histKey(node, level, m.At), raw); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		b, _ := tx.CreateBucketIfNotExists(histBucket)
		for i := range 2000 {
			put(b, res.NodeID, 'h', samplePoint(start.Add(time.Duration(i)*time.Hour), i))
			put(b, "gone", 'h', samplePoint(start.Add(time.Duration(i)*time.Hour), i))
		}
		put(b, res.NodeID, 'm', samplePoint(now.Add(-30*24*time.Hour), 1)) // long past its keep
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	was, _ := os.Stat(path)
	if err := s.OpenHistory(path); err != nil {
		t.Fatal(err)
	}
	keys := func() (n int) {
		s.hist.View(func(tx *bolt.Tx) error { n = tx.Bucket(histBucket).Stats().KeyN; return nil })
		return n
	}
	if n := keys(); n != 2000 {
		t.Fatalf("%d points kept", n)
	}
	got, step, err := s.Window(res.NodeID, start, start.Add(100*time.Hour))
	if err != nil || step != 3600 || len(got) != 101 || !reflect.DeepEqual(got[7], samplePoint(start.Add(7*time.Hour), 7)) {
		t.Fatalf("step %d, %d points, %v", step, len(got), err)
	}
	if needsRewrite(s.hist) {
		t.Error("the new file must not be written again")
	}
	s.CloseHistory()
	if is, _ := os.Stat(path); is.Size() > was.Size()/2 {
		t.Errorf("%d bytes were %d", is.Size(), was.Size())
	}
	if _, err := os.Stat(path + ".new"); err == nil {
		t.Error("the working file is left behind")
	}
}

// Right after a start nobody has come yet: that is not a lost node, unless
// it was lost before.
func TestWaitingAfterStart(t *testing.T) {
	s, now := newService(t)
	enroll := func(name string) string {
		code, _, _ := s.CreateCode()
		res, err := s.Enroll(code, nodeproto.Info{Hostname: name}, "1.2.3.4")
		if err != nil {
			t.Fatal(err)
		}
		return res.NodeID
	}
	lost, here := enroll("lost"), enroll("here")
	for range 40 { // twenty minutes only one of them talks
		*now = now.Add(30 * time.Second)
		if _, err := s.Sync(here, nodeproto.SyncRequest{}, "1.2.3.4"); err != nil {
			t.Fatal(err)
		}
	}
	last := *now
	s.SaveSeen()
	s2, err := New(s.db, s.box, s.log)
	if err != nil {
		t.Fatal(err)
	}
	*now = now.Add(5 * time.Minute) // the panel was down
	s2.now = func() time.Time { return *now }
	s2.started = *now
	state := func(id string) (online, waiting bool) {
		v, err := s2.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		return v.Online, v.Waiting
	}
	if v, _ := s2.Get(here); !v.LastSeen.Equal(last) {
		t.Errorf("last seen %s, want %s", v.LastSeen, last)
	}
	if on, wait := state(here); on || !wait {
		t.Errorf("a node that was there: online %v, waiting %v", on, wait)
	}
	if on, wait := state(lost); on || wait {
		t.Errorf("a node lost before: online %v, waiting %v", on, wait)
	}
	*now = now.Add(20 * time.Second)
	if _, err := s2.Sync(here, nodeproto.SyncRequest{}, "1.2.3.4"); err != nil {
		t.Fatal(err)
	}
	if on, wait := state(here); !on || wait {
		t.Errorf("after a sync: online %v, waiting %v", on, wait)
	}
	*now = now.Add(2 * time.Minute)
	if on, wait := state(here); on || wait {
		t.Errorf("silent again: online %v, waiting %v", on, wait)
	}
}

// A file left mostly empty, after nodes were deleted, gets its space back.
func TestHistoryLoose(t *testing.T) {
	defer func(v int64) { histLoose = v }(histLoose)
	histLoose = 1 << 20
	s, now := newService(t)
	code, _, _ := s.CreateCode()
	res, _ := s.Enroll(code, nodeproto.Info{Hostname: "a"}, "1.2.3.4")
	path := filepath.Join(t.TempDir(), "m.db")
	if err := s.OpenHistory(path); err != nil {
		t.Fatal(err)
	}
	fill := func(node string, n int) {
		if err := s.hist.Update(func(tx *bolt.Tx) error {
			b := tx.Bucket(histBucket)
			for i := range n {
				m := samplePoint(now.Truncate(time.Hour).Add(-time.Duration(i)*time.Hour), i)
				v, _ := packPoint(m)
				if err := b.Put(histKey(node, 'h', m.At), v); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	fill("gone", 8000)
	fill(res.NodeID, 500)
	if needsRewrite(s.hist) {
		t.Fatal("a full file needs nothing")
	}
	s.forgetHistory("gone")
	s.CloseHistory()
	was, _ := os.Stat(path)
	if err := s.OpenHistory(path); err != nil {
		t.Fatal(err)
	}
	n := 0
	s.hist.View(func(tx *bolt.Tx) error { n = tx.Bucket(histBucket).Stats().KeyN; return nil })
	s.CloseHistory()
	if is, _ := os.Stat(path); n != 500 || is.Size() > was.Size()/2 {
		t.Errorf("%d points, %d bytes were %d", n, is.Size(), was.Size())
	}
}
