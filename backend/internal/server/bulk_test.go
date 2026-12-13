package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestBulkActions(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		io.WriteString(w, "a.example\n")
	}))
	defer upstream.Close()
	e := newEnv(t, "/")
	e.login("/")
	var ids []string
	for i := range 3 {
		ids = append(ids, e.createSet(fmt.Sprintf("Пачка %d", i), fmt.Sprintf("%s/l%d", upstream.URL, i), 0))
	}
	type set struct {
		ID          string
		IntervalMin int
		Notify      bool
		State       struct{ LastRunAt, NextRunAt time.Time }
	}
	get := func(id string) set {
		_, body := e.do("GET", "/api/rulesets/"+id, nil, nil)
		var s set
		json.Unmarshal(body, &s)
		return s
	}
	bulk := func(in map[string]any) (int, map[string]int) {
		r, body := e.do("POST", "/api/rulesets/bulk", in, nil)
		var out map[string]int
		json.Unmarshal(body, &out)
		return r.StatusCode, out
	}

	// Interval on two of three; the timer counts from the last check.
	code, out := bulk(map[string]any{"ids": ids[:2], "action": "interval", "intervalMin": 60})
	if code != 200 || out["done"] != 2 {
		t.Fatalf("interval: %d %v", code, out)
	}
	for _, id := range ids[:2] {
		s := get(id)
		if s.IntervalMin != 60 || s.State.NextRunAt.Sub(s.State.LastRunAt) != time.Hour {
			t.Fatalf("interval not applied: %+v", s)
		}
	}
	if get(ids[2]).IntervalMin != 0 {
		t.Fatal("a set that was not picked changed")
	}
	if code, _ := bulk(map[string]any{"ids": ids, "action": "interval", "intervalMin": 1}); code != 400 {
		t.Fatalf("1-minute interval = %d", code)
	}

	// Telegram notices on and off, without a rebuild or a log entry.
	_, body := e.do("GET", "/api/events", nil, nil)
	var before []any
	json.Unmarshal(body, &before)
	if code, out := bulk(map[string]any{"ids": ids, "action": "notify", "notify": true}); code != 200 || out["done"] != 3 {
		t.Fatalf("notify: %d %v", code, out)
	}
	if !get(ids[1]).Notify {
		t.Fatal("notify not applied")
	}
	_, body = e.do("GET", "/api/events", nil, nil)
	var after []any
	json.Unmarshal(body, &after)
	if len(after) != len(before) {
		t.Fatalf("a settings change added %d log entries", len(after)-len(before))
	}

	// Refresh goes through the queue.
	e.runManager(time.Hour, nil)
	start := hits.Load()
	if code, out := bulk(map[string]any{"ids": ids, "action": "refresh"}); code != 200 || out["done"] != 3 {
		t.Fatalf("refresh: %d %v", code, out)
	}
	waitFor(t, "queued refreshes", func() bool { return hits.Load()-start == 3 && e.mgr.QueueLength() == 0 })
	e.app.WaitBuilds()

	// Bad requests.
	for _, in := range []map[string]any{
		{"ids": []string{}, "action": "refresh"},
		{"ids": ids, "action": "explode"},
		{"ids": []string{"../x"}, "action": "refresh"},
		{"ids": ids, "action": "notify"},
	} {
		if code, _ := bulk(in); code != 400 {
			t.Fatalf("%v = %d", in, code)
		}
	}

	// Delete two; the third stays.
	if code, out := bulk(map[string]any{"ids": ids[:2], "action": "delete"}); code != 200 || out["done"] != 2 {
		t.Fatalf("delete: %d %v", code, out)
	}
	if r, _ := e.do("GET", "/api/rulesets/"+ids[0], nil, nil); r.StatusCode != 404 {
		t.Fatalf("deleted set = %d", r.StatusCode)
	}
	if r, _ := e.do("GET", "/api/rulesets/"+ids[2], nil, nil); r.StatusCode != 200 {
		t.Fatalf("kept set = %d", r.StatusCode)
	}
}
