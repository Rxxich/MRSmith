package nodes

import (
	bolt "go.etcd.io/bbolt"

	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
	"mrsmith/internal/secret"
	"mrsmith/internal/store"
)

func newService(t *testing.T) (*Service, *time.Time) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	box, err := secret.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(db, box, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	return s, &now
}

func TestEnrollAndSync(t *testing.T) {
	s, now := newService(t)
	code, _, err := s.CreateCode()
	if err != nil {
		t.Fatal(err)
	}
	info := nodeproto.Info{Hostname: "de-1", OS: "Debian GNU/Linux 13 (trixie)", Arch: "amd64", Agent: "1.1.0", Mode: "manage"}
	res, err := s.Enroll(code, info, "203.0.113.5")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Enroll(code, info, "203.0.113.5"); !errors.Is(err, ErrBadCode) {
		t.Fatalf("a code works once, got %v", err)
	}
	id, err := s.Authenticate(res.Token)
	if err != nil || id != res.NodeID {
		t.Fatalf("authenticate = %q, %v", id, err)
	}
	if _, err := s.Authenticate(res.Token + "x"); !errors.Is(err, ErrBadToken) {
		t.Fatal("a wrong token must be refused")
	}

	// three samples a minute for two minutes
	var samples []nodeproto.Metrics
	for i := 0; i < 6; i++ {
		samples = append(samples, nodeproto.Metrics{At: now.Add(time.Duration(i*20) * time.Second), CPU: float64(i * 10), MemTotal: 1000, MemUsed: 500})
	}
	*now = now.Add(2 * time.Minute)
	if _, err := s.Sync(id, nodeproto.SyncRequest{Info: info, Samples: samples}, "203.0.113.5"); err != nil {
		t.Fatal(err)
	}
	// a repeat of old samples is ignored
	if _, err := s.Sync(id, nodeproto.SyncRequest{Info: info, Samples: samples[:2]}, "203.0.113.5"); err != nil {
		t.Fatal(err)
	}
	hour, _ := s.History(id, RangeHour)
	if len(hour) != 6 {
		t.Fatalf("hour history has %d samples", len(hour))
	}
	day, _ := s.History(id, RangeDay)
	if len(day) != 2 || day[0].CPU != 10 || day[1].CPU != 40 {
		t.Fatalf("minute averages: %+v", day)
	}
	v, err := s.Get(id)
	if err != nil || !v.Online || v.Latest == nil || v.Latest.CPU != 50 || v.Info.Hostname != "de-1" {
		t.Fatalf("view: %+v %v", v, err)
	}
	*now = now.Add(2 * time.Minute)
	if v, _ := s.Get(id); v.Online {
		t.Fatal("a node silent for 2 minutes must be offline")
	}

	if err := s.Delete(id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(res.Token); !errors.Is(err, ErrBadToken) {
		t.Fatal("a deleted node's token must be refused")
	}
}

func TestExpiredCode(t *testing.T) {
	s, now := newService(t)
	code, _, _ := s.CreateCode()
	*now = now.Add(codeTTL + time.Minute)
	if _, err := s.Enroll(code, nodeproto.Info{}, "1.2.3.4"); !errors.Is(err, ErrBadCode) {
		t.Fatalf("expired code: %v", err)
	}
}

func TestSettings(t *testing.T) {
	s, _ := newService(t)
	key := `SECRET_KEY="eyJub2RlQ2VydFBlbSI6Ii0tLS0tQkVHSU4gQ0VSVElGSUNBVEUt"`
	st, err := s.SetSettings(SettingsInput{SecretKey: &key, PanelIPs: "198.51.100.7, 2001:db8::1", NodePort: 2222})
	if err != nil {
		t.Fatal(err)
	}
	if !st.SecretKeySet || st.SecretKeyHint != "eyJub2…VEUt" || len(st.PanelIPs) != 2 {
		t.Fatalf("settings: %+v", st)
	}
	got, err := s.SecretKey()
	if err != nil || got != "eyJub2RlQ2VydFBlbSI6Ii0tLS0tQkVHSU4gQ0VSVElGSUNBVEUt" {
		t.Fatalf("secret = %q, %v", got, err)
	}
	// nil keeps the key, empty removes it
	if st, _ := s.SetSettings(SettingsInput{PanelIPs: ""}); !st.SecretKeySet {
		t.Fatal("key lost without being touched")
	}
	empty := ""
	if st, _ := s.SetSettings(SettingsInput{SecretKey: &empty}); st.SecretKeySet {
		t.Fatal("key not removed")
	}
	bad := "not a key!"
	if _, err := s.SetSettings(SettingsInput{SecretKey: &bad}); err == nil {
		t.Fatal("a bad key must be refused")
	}
}

func TestHistorySurvivesRestart(t *testing.T) {
	s, now := newService(t)
	path := filepath.Join(t.TempDir(), "metrics.db")
	if err := s.OpenHistory(path); err != nil {
		t.Fatal(err)
	}
	code, _, _ := s.CreateCode()
	res, _ := s.Enroll(code, nodeproto.Info{Hostname: "a"}, "1.2.3.4")
	*now = now.Truncate(time.Hour).Add(time.Hour)
	// 25 minutes of samples every 10 s, sent every 30 s
	for i := 0; i < 50; i++ {
		*now = now.Add(30 * time.Second)
		var batch []nodeproto.Metrics
		for j := 2; j >= 0; j-- {
			batch = append(batch, nodeproto.Metrics{At: now.Add(-time.Duration(j) * 10 * time.Second), CPU: float64(i)})
		}
		if _, err := s.Sync(res.NodeID, nodeproto.SyncRequest{Samples: batch}, "1.2.3.4"); err != nil {
			t.Fatal(err)
		}
	}
	before := map[Range]int{}
	for _, r := range []Range{RangeHour, RangeDay, RangeWeek, RangeMonth} {
		h, _ := s.History(res.NodeID, r)
		before[r] = len(h)
	}
	if before[RangeHour] != 150 || before[RangeDay] != 26 || before[RangeWeek] != 3 || before[RangeMonth] != 1 {
		t.Fatalf("points: %v", before)
	}
	// Killed without a word: everything was written as it came.
	s.CloseHistory()
	s2, err := New(s.db, s.box, s.log)
	if err != nil {
		t.Fatal(err)
	}
	s2.now = func() time.Time { return now.Add(30 * time.Second) }
	if err := s2.OpenHistory(path); err != nil {
		t.Fatal(err)
	}
	defer s2.CloseHistory()
	for r, n := range before {
		if h, _ := s2.History(res.NodeID, r); len(h) != n {
			t.Fatalf("%s after restart: %d points, was %d", r, len(h), n)
		}
	}
	if h, _ := s2.History(res.NodeID, RangeWeek); h[len(h)-1].CPU < 40 {
		t.Fatalf("the period at hand must hold the latest samples: %+v", h[len(h)-1])
	}
	// The next sample goes on from where the charts stopped.
	*now = now.Add(time.Minute)
	if _, err := s2.Sync(res.NodeID, nodeproto.SyncRequest{Samples: []nodeproto.Metrics{{At: *now, CPU: 99}}}, "1.2.3.4"); err != nil {
		t.Fatal(err)
	}
	if h, _ := s2.History(res.NodeID, RangeDay); len(h) != 27 {
		t.Fatalf("day after a new sample: %d", len(h))
	}
	if err := s2.Delete(res.NodeID); err != nil {
		t.Fatal(err)
	}
	n := 0
	s2.hist.View(func(tx *bolt.Tx) error { n = tx.Bucket(histBucket).Stats().KeyN; return nil })
	if n != 0 {
		t.Fatalf("a deleted node keeps %d points", n)
	}
}

func TestAfter(t *testing.T) {
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 678_000_000, time.UTC)
	list := []nodeproto.Metrics{{At: t0}, {At: t0.Add(10 * time.Second)}, {At: t0.Add(20 * time.Second)}}
	if more, ok := After(list, t0); !ok || len(more) != 2 || !more[0].At.Equal(list[1].At) {
		t.Fatalf("after the first: %v %v", more, ok)
	}
	if more, ok := After(list, list[2].At); !ok || more == nil || len(more) != 0 {
		t.Fatalf("after the last: %v %v", more, ok)
	}
	if _, ok := After(list, t0.Add(time.Second)); ok {
		t.Fatal("found a moment without a sample")
	}
}

// Two servers with one code at the same moment: one gets in.
func TestCodeWorksOnceAtOnce(t *testing.T) {
	s, _ := newService(t)
	for i := range 50 {
		code, _, err := s.CreateCode()
		if err != nil {
			t.Fatal(err)
		}
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for k := range errs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, errs[k] = s.Enroll(code, nodeproto.Info{Hostname: "h", Arch: "amd64", Mode: "manage"}, fmt.Sprintf("203.0.%d.%d", i, k+1))
			}()
		}
		wg.Wait()
		if (errs[0] == nil) == (errs[1] == nil) {
			t.Fatalf("one code, two servers: %v", errs)
		}
	}
}

// A job that ended by itself has no use for its secret, and neither do those
// an older panel left with one.
func TestEndedJobGivesUpItsSecret(t *testing.T) {
	s, now := newService(t)
	put := func(id, status string) {
		t.Helper()
		j := Job{ID: id, Node: "n", Kind: nodeproto.JobInstall, Status: status, Secret: "sealed", CreatedAt: *now, UpdatedAt: *now}
		if err := s.db.Put(store.NodeJobs, id, j); err != nil {
			t.Fatal(err)
		}
	}
	get := func(id string) (j Job) {
		t.Helper()
		if err := s.db.Get(store.NodeJobs, id, &j); err != nil {
			t.Fatal(err)
		}
		return j
	}
	put("waits", JobQueued)
	put("runs", nodeproto.JobRunning)
	put("old", nodeproto.JobFailed)
	if _, err := s.nodeJobs("n"); err != nil {
		t.Fatal(err)
	}
	if get("waits").Secret == "" || get("runs").Secret == "" || get("old").Secret != "" {
		t.Fatalf("secrets: %q %q %q", get("waits").Secret, get("runs").Secret, get("old").Secret)
	}
	*now = now.Add(2 * time.Hour)
	if _, err := s.nodeJobs("n"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"waits", "runs"} {
		if j := get(id); j.Status != nodeproto.JobFailed || j.Secret != "" {
			t.Fatalf("%s: %s, secret %q", id, j.Status, j.Secret)
		}
	}
	// A deleted job does not come back.
	if j := s.settled(Job{ID: "gone", Node: "n", Status: JobQueued}); j.Status != nodeproto.JobFailed || s.db.Get(store.NodeJobs, "gone", &j) == nil {
		t.Fatal("a deleted job was written back")
	}
}
