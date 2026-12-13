package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mrsmith/internal/rulesets"
)

// runManager starts the scheduler and its workers for the test and stops
// them before the data dir is removed.
func (e *env) runManager(tick time.Duration, retries []time.Duration) {
	e.mgr.SetTiming(tick, retries)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		e.mgr.Run(ctx)
		close(done)
	}()
	e.t.Cleanup(func() {
		cancel()
		<-done
	})
}

func (e *env) createSet(name, url string, interval int) string {
	e.t.Helper()
	r, body := e.do("POST", "/api/rulesets", map[string]any{
		"name": name, "behavior": "domain", "formats": []string{"txt"}, "intervalMin": interval,
		"sources": []map[string]any{{"type": "url", "url": url}},
	}, nil)
	if r.StatusCode != 201 {
		e.t.Fatalf("create %s: %d %s", name, r.StatusCode, body)
	}
	var rs struct{ ID string }
	json.Unmarshal(body, &rs)
	e.waitBuilt("/api", rs.ID)
	return rs.ID
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// Queued updates run two at a time, however many sets are due.
func TestQueueRunsFewAtATime(t *testing.T) {
	var inFlight, peak, served atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(60 * time.Millisecond)
		served.Add(1)
		fmt.Fprintf(w, "%s.example\n", r.URL.Path[1:])
	}))
	defer upstream.Close()
	e := newEnv(t, "/")
	e.login("/")
	var ids []string
	for i := range 6 {
		ids = append(ids, e.createSet(fmt.Sprintf("Очередь %d", i), fmt.Sprintf("%s/q%d", upstream.URL, i), 60))
	}
	peak.Store(0)
	served.Store(0)
	e.runManager(time.Hour, nil)
	for _, id := range ids {
		if !e.mgr.Enqueue(id, "schedule") {
			t.Fatalf("%s was not queued", id)
		}
	}
	if e.mgr.Enqueue(ids[5], "schedule") {
		t.Fatal("a set waiting in the queue was queued twice")
	}
	waitFor(t, "all queued updates", func() bool { return served.Load() == 6 && e.mgr.QueueLength() == 0 })
	if p := peak.Load(); p > 2 {
		t.Fatalf("%d downloads ran at once, want at most 2", p)
	}
}

// A failed automatic update is retried after each pause; when the retries
// run out, one notice goes out, and another when the set works again.
func TestRetriesThenNotice(t *testing.T) {
	var broken atomic.Bool
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if broken.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		io.WriteString(w, "a.example\n")
	}))
	defer upstream.Close()
	e := newEnv(t, "/")
	e.login("/")
	var mu sync.Mutex
	var notices []bool
	e.mgr.OnFailure(func(_ *rulesets.Ruleset, recovered bool) {
		mu.Lock()
		notices = append(notices, recovered)
		mu.Unlock()
	})
	got := func() []bool {
		mu.Lock()
		defer mu.Unlock()
		return append([]bool(nil), notices...)
	}
	id := e.createSet("Повторы", upstream.URL+"/list.txt", 60)
	pause := 40 * time.Millisecond
	e.runManager(10*time.Millisecond, []time.Duration{pause, pause, pause})

	// A refresh by hand that fails starts no retries.
	broken.Store(true)
	before := hits.Load()
	rs, _, err := e.mgr.Refresh(context.Background(), id, true, "manual")
	if err != nil || rs.Retry.Retrying() || rs.Retry.Failures != 0 {
		t.Fatalf("manual failure: %v %+v", err, rs.Retry)
	}

	// A scheduled one does: three retries, then the planned interval.
	rs, _, err = e.mgr.Refresh(context.Background(), id, true, "schedule")
	if err != nil || !rs.Retry.Retrying() || rs.Retry.Failures != 1 || rs.Retry.Error == "" {
		t.Fatalf("after a failed scheduled update: %v %+v", err, rs.Retry)
	}
	if !rs.State.NextRunAt.Equal(rs.Retry.NextAt) {
		t.Fatalf("next update %v, retry planned at %v", rs.State.NextRunAt, rs.Retry.NextAt)
	}
	waitFor(t, "the error notice", func() bool { return len(got()) == 1 })
	if n := hits.Load() - before; n != 5 { // manual + scheduled + 3 retries
		t.Fatalf("%d checks of the source, want 5", n)
	}
	if g := got(); g[0] {
		t.Fatalf("notices %v", g)
	}
	cur, _ := e.mgr.Get(id)
	if !cur.Retry.GaveUp || cur.Retry.Retrying() || time.Until(cur.State.NextRunAt) < 50*time.Minute {
		t.Fatalf("after the retries ran out: %+v next %v", cur.Retry, cur.State.NextRunAt)
	}
	time.Sleep(5 * pause)
	if n := hits.Load() - before; n != 5 {
		t.Fatalf("retries went on: %d checks", n)
	}

	// The next planned update fails again: retries, but no second notice.
	if _, _, err := e.mgr.Refresh(context.Background(), id, true, "schedule"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the second round of retries", func() bool {
		cur, _ := e.mgr.Get(id)
		return !cur.Retry.Retrying() && hits.Load()-before == 9
	})
	if g := got(); len(g) != 1 {
		t.Fatalf("a long outage sent %d notices", len(g))
	}

	// Works again: one notice, and the retry state is gone.
	broken.Store(false)
	rs, _, err = e.mgr.Refresh(context.Background(), id, true, "schedule")
	if err != nil || rs.Retry != (rulesets.RetryState{}) {
		t.Fatalf("after recovery: %v %+v", err, rs.Retry)
	}
	if g := got(); len(g) != 2 || !g[1] {
		t.Fatalf("notices %v", g)
	}
}
