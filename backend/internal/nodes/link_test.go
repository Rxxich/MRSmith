package nodes

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func linkedNode(t *testing.T, mode string) (*Service, string) {
	t.Helper()
	s, _ := newService(t)
	s.now = time.Now
	code, _, err := s.CreateCode()
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Enroll(code, nodeproto.Info{Hostname: "a", Mode: mode}, "203.0.113.5")
	if err != nil {
		t.Fatal(err)
	}
	return s, res.NodeID
}

func wait(t *testing.T, s *Service, id string, req nodeproto.WaitRequest) *nodeproto.WaitResponse {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	r, err := s.Wait(ctx, id, req)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestWaitWakesOnAJob(t *testing.T) {
	s, id := linkedNode(t, nodeproto.ModeManage)
	got := make(chan *nodeproto.WaitResponse, 1)
	go func() { got <- wait(t, s, id, nodeproto.WaitRequest{}) }()
	time.Sleep(20 * time.Millisecond)
	if _, err := s.CreateJob(id, JobRequest{Kind: nodeproto.JobRestart}); err != nil {
		t.Fatal(err)
	}
	if r := <-got; !r.Sync || r.Live || r.Query != nil {
		t.Fatalf("a job asks for a sync: %+v", r)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if r, err := s.Wait(ctx, id, nodeproto.WaitRequest{}); err == nil {
		t.Fatalf("one kick, one answer: %+v", r)
	}
}

func TestLive(t *testing.T) {
	s, id := linkedNode(t, nodeproto.ModeObserve)
	ctx := context.Background()
	at := time.Now().UTC()
	if _, err := s.Sync(id, nodeproto.SyncRequest{Samples: []nodeproto.Metrics{{At: at.Add(-20 * time.Second), CPU: 7}}}, "203.0.113.5"); err != nil {
		t.Fatal(err)
	}
	// Nobody looks: samples of a second are not wanted.
	if more, _ := s.AddLive(id, nil); more {
		t.Fatal("nobody asked for live samples")
	}
	v, err := s.Live(ctx, id, time.Time{}, time.Time{})
	if err != nil || len(v.Usual) != 1 || v.Usual[0].CPU != 7 || len(v.Samples) != 0 || v.Ready {
		t.Fatalf("the first look starts with ordinary samples: %+v %v", v, err)
	}
	if r := wait(t, s, id, nodeproto.WaitRequest{}); !r.Live || !r.Sync {
		t.Fatalf("the agent must be asked for samples, and for those it has: %+v", r)
	}
	look := func(after, usual time.Time) chan *LiveView {
		got := make(chan *LiveView, 1)
		go func() { v, _ := s.Live(ctx, id, after, usual); got <- v }()
		time.Sleep(20 * time.Millisecond)
		return got
	}
	never, had := time.Unix(0, 0), v.Usual[0].At
	got := look(never, had)
	if more, _ := s.AddLive(id, []nodeproto.Metrics{{At: at, CPU: 50}, {At: at.Add(-time.Hour), CPU: 1}}); !more {
		t.Fatal("somebody looks")
	}
	if v := <-got; len(v.Samples) != 1 || v.Samples[0].CPU != 50 || len(v.Usual) != 0 || !v.Ready {
		t.Fatalf("the new sample: %+v", v)
	}

	// The ordinary sample between the two comes last: without it the chart has a hole.
	got = look(at, had)
	if _, err := s.Sync(id, nodeproto.SyncRequest{Samples: []nodeproto.Metrics{{At: at.Add(-10 * time.Second), CPU: 8}}}, "203.0.113.5"); err != nil {
		t.Fatal(err)
	}
	if v := <-got; len(v.Samples) != 0 || len(v.Usual) != 1 || v.Usual[0].CPU != 8 {
		t.Fatalf("a late ordinary sample: %+v", v)
	}
	// Nothing new: the answer waits.
	select {
	case v := <-look(at, at.Add(-10*time.Second)):
		t.Fatalf("answered at once: %+v", v)
	default:
	}
}

// A hidden tab is shown again. The agent waits since before that, with the word
// that samples are going: it must not sit out the rest of that wait.
func TestLiveAgain(t *testing.T) {
	s, id := linkedNode(t, nodeproto.ModeObserve)
	var ahead atomic.Int64
	s.now = func() time.Time { return time.Now().Add(time.Duration(ahead.Load())) }
	look := func() {
		if _, err := s.Live(context.Background(), id, time.Time{}, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	look()
	if r := wait(t, s, id, nodeproto.WaitRequest{}); !r.Live {
		t.Fatalf("somebody looks: %+v", r)
	}
	got := make(chan *nodeproto.WaitResponse, 1)
	go func() { got <- wait(t, s, id, nodeproto.WaitRequest{Live: true}) }()
	time.Sleep(20 * time.Millisecond)
	ahead.Store(int64(watchFor + time.Second))
	if more, _ := s.AddLive(id, nil); more {
		t.Fatal("nobody looks any more")
	}
	look()
	select {
	case <-got:
	case <-time.After(time.Second):
		t.Fatal("the agent is not told that somebody looks again")
	}
	if r := wait(t, s, id, nodeproto.WaitRequest{}); !r.Live {
		t.Fatalf("somebody looks again: %+v", r)
	}
}

func TestAsk(t *testing.T) {
	s, id := linkedNode(t, nodeproto.ModeManage)
	ctx := context.Background()
	if _, err := s.Ask(ctx, id, nodeproto.Query{Kind: nodeproto.QueryContainers}); err == nil || !strings.Contains(err.Error(), "обновите") {
		t.Fatalf("an agent without the channel: %v", err)
	}
	s.Kick(id)
	wait(t, s, id, nodeproto.WaitRequest{})
	go func() {
		r := wait(t, s, id, nodeproto.WaitRequest{})
		s.Answer(id, nodeproto.Answer{ID: "someone else's"})
		s.Answer(id, nodeproto.Answer{ID: r.Query.ID, Log: []nodeproto.ContLine{{Text: r.Query.Container}}})
	}()
	a, err := s.Ask(ctx, id, nodeproto.Query{Kind: nodeproto.QueryLog, Container: "remnanode"})
	if err != nil || len(a.Log) != 1 || a.Log[0].Text != "remnanode" {
		t.Fatalf("answer: %+v %v", a, err)
	}
	if n := len(s.live[id].link.asks); n != 0 {
		t.Fatalf("%d questions left", n)
	}
	o, oid := linkedNode(t, nodeproto.ModeObserve)
	if _, err := o.Ask(ctx, oid, nodeproto.Query{Kind: nodeproto.QueryLog, Container: "x"}); err == nil {
		t.Fatal("logs need the manage mode")
	}
}

// A stretch picked on a chart comes from the disk at the finest level that
// still holds it.
func TestWindow(t *testing.T) {
	s, now := newService(t)
	if err := s.OpenHistory(filepath.Join(t.TempDir(), "m.db")); err != nil {
		t.Fatal(err)
	}
	defer s.CloseHistory()
	code, _, _ := s.CreateCode()
	res, _ := s.Enroll(code, nodeproto.Info{Hostname: "a"}, "1.2.3.4")
	start := *now
	for i := 0; i < 3*60; i++ { // three hours, a sync a minute
		var batch []nodeproto.Metrics
		for j := 0; j < 6; j++ {
			batch = append(batch, nodeproto.Metrics{At: now.Add(time.Duration(j) * 10 * time.Second), CPU: float64(i % 100)})
		}
		*now = now.Add(time.Minute)
		if _, err := s.Sync(res.NodeID, nodeproto.SyncRequest{Samples: batch}, "1.2.3.4"); err != nil {
			t.Fatal(err)
		}
	}
	// Ten minutes two hours ago: raw samples, gone from memory long since.
	ms, step, err := s.Window(res.NodeID, start.Add(30*time.Minute), start.Add(40*time.Minute))
	if err != nil || step != 10 || len(ms) != 62 || ms[1].CPU != 30 {
		t.Fatalf("raw: %d points, step %d, %v", len(ms), step, err)
	}
	if _, _, err := s.Window(res.NodeID, start, start.Add(-time.Minute)); err == nil {
		t.Fatal("an empty stretch must be refused")
	}
	for _, c := range []struct {
		ago, span time.Duration
		step      time.Duration
	}{
		{time.Hour, time.Hour, 10 * time.Second},
		{12 * time.Hour, 12 * time.Hour, time.Minute},
		{3 * 24 * time.Hour, time.Hour, time.Minute},
		{7 * 24 * time.Hour, 7 * 24 * time.Hour, 10 * time.Minute},
		{20 * 24 * time.Hour, 24 * time.Hour, 10 * time.Minute},
		{30 * 24 * time.Hour, 30 * 24 * time.Hour, time.Hour},
	} {
		if got := windowTier(now.Add(-c.ago), now.Add(-c.ago+c.span), *now).step; got != c.step {
			t.Errorf("%s from %s ago: step %s, want %s", c.span, c.ago, got, c.step)
		}
	}
}
