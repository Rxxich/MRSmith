package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"mrsmith/internal/nodeproto"
)

// internet answers in 20 ms, or not at all. A connection is tried again every
// second, as the kernel does.
type internet struct {
	mu     sync.Mutex
	asked  map[string]int
	silent func(addr string) bool
}

func (n *internet) reach(ctx context.Context, addr string) bool {
	n.mu.Lock()
	n.asked[addr]++
	n.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, linkWait)
	defer cancel()
	for ctx.Err() == nil {
		if !n.silent(addr) {
			sleep(ctx, 20*time.Millisecond)
			return ctx.Err() == nil
		}
		sleep(ctx, time.Second)
	}
	return false
}

func watchOver(n *internet) *linkWatch {
	n.asked = map[string]int{}
	l := &linkWatch{now: time.Now, log: slog.New(slog.NewTextHandler(io.Discard, nil)), wake: make(chan struct{}, 1),
		reach: n.reach, born: time.Now(), here: func() bool { return false }}
	l.wall = func() time.Time { return l.now().Round(0) }
	return l
}

// during runs the watch for so long and says what it found.
func during(l *linkWatch, d time.Duration) []nodeproto.Break {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	l.run(ctx)
	synctest.Wait()
	return l.report()
}

func TestBreakIsMeasured(t *testing.T) {
	for _, long := range []time.Duration{2 * time.Second, 11 * time.Second, 25 * time.Second, 4 * time.Minute} {
		for late := time.Duration(0); late < linkEvery; late += 700 * time.Millisecond {
			t.Run(fmt.Sprint(long, " after ", late), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					from := time.Now().Add(3*time.Minute + late)
					to := from.Add(long)
					got := during(watchOver(&internet{silent: func(string) bool { return !time.Now().Before(from) && time.Now().Before(to) }}), 10*time.Minute)
					if long < linkLeast {
						if len(got) != 0 {
							t.Fatalf("a break of %s is told: %+v", long, got)
						}
						return
					}
					if len(got) != 1 || got[0].Kind != nodeproto.BreakNet {
						t.Fatalf("got %+v", got)
					}
					if d := got[0].From.Sub(from); d < 0 || d > linkEvery+time.Second {
						t.Errorf("begins %s late", d)
					}
					if d := got[0].To.Sub(to); d < 0 || d > 2*time.Second {
						t.Errorf("ends %s late", d)
					}
				})
			})
		}
	}
}

func TestBreakNeedsAllToBeSilent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		after := func(d time.Duration) bool { return time.Since(start) > d }
		n := &internet{silent: func(addr string) bool {
			switch addr {
			case outsiders[0]:
				return after(10 * time.Minute) // goes for good
			case outsiders[5], outsiders[6], outsiders[7]:
				return true // no IPv6 here
			}
			return false
		}}
		l := watchOver(n)
		if got := during(l, 3*time.Hour); len(got) != 0 {
			t.Fatalf("a break though others answer: %+v", got)
		}
		if len(l.known) != 4 || slices.Contains(l.known, outsiders[0]) {
			t.Errorf("still asked: %v", l.known)
		}
		// One question every five seconds, no more: who is silent loses its turn.
		all := 0
		for _, n := range n.asked {
			all += n
		}
		if most := int(3*time.Hour/linkEvery) * 11 / 10; all > most {
			t.Errorf("%d questions in three hours, want at most %d", all, most)
		}
	})
}

func TestNobodyToAsk(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := &internet{silent: func(string) bool { return true }}
		l := watchOver(n)
		if got := during(l, 6*time.Hour); len(got) != 0 || l.on.Load() {
			t.Fatalf("a server that reaches nobody: %+v, watched %v", got, l.on.Load())
		}
		if n.asked[outsiders[0]] > 20 {
			t.Errorf("asked %d times in vain", n.asked[outsiders[0]])
		}
	})
}

// The clock went on while the agent stood still.
func TestStandstill(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		cut := func() bool { return time.Since(start) > 10*time.Minute && time.Since(start) < 11*time.Minute }
		l := watchOver(&internet{silent: func(string) bool { return cut() }})
		// 25 seconds are missing from the third minute, and 40 from the middle of
		// a break.
		l.now = func() time.Time {
			t := time.Now()
			if time.Since(start) > 3*time.Minute {
				t = t.Add(25 * time.Second)
			}
			if time.Since(start) > 10*time.Minute+30*time.Second {
				t = t.Add(40 * time.Second)
			}
			return t
		}
		got := during(l, 20*time.Minute)
		var kinds []string
		var took []int
		for _, b := range got {
			kinds, took = append(kinds, b.Kind), append(took, int(b.To.Sub(b.From).Round(time.Second)/time.Second))
		}
		if !slices.Equal(kinds, []string{"stall", "net", "stall", "net"}) {
			t.Fatalf("got %+v", got)
		}
		if took[0] < 20 || took[0] > 30 || took[2] < 38 || took[2] > 44 {
			t.Errorf("took %v", took)
		}
	})
}

// The server was stopped from outside, and its clock with it: only the
// panel's clock tells.
func TestStoppedClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := watchOver(&internet{silent: func(string) bool { return false }})
		var lost time.Duration // time this server did not see
		var fast time.Duration // its clock runs ahead of the panel's
		l.now = func() time.Time { return time.Now().Add(fast - lost) }
		l.born = l.now()
		// answer is one that was so long on its way; dates have whole seconds.
		answer := func(way time.Duration) {
			date := time.Now().UTC().Format(http.TimeFormat)
			time.Sleep(way)
			l.heard(date)
		}
		for i := range 600 { // two hours, the clock gains 2.4 seconds
			time.Sleep(12*time.Second + 300*time.Millisecond)
			fast += 4 * time.Millisecond
			answer(40 * time.Millisecond)
			if i%50 == 0 {
				answer(28 * time.Second) // held up by a break of the network
			}
		}
		if got := l.report(); len(got) != 0 {
			t.Fatalf("a standstill out of nothing: %+v", got)
		}
		// The panel answers the long wait in the middle of it.
		time.Sleep(7 * time.Second)
		date := time.Now().UTC().Format(http.TimeFormat)
		time.Sleep(18 * time.Second)
		lost = 25 * time.Second
		back := time.Now()
		l.heard(date)
		for range 20 {
			time.Sleep(12 * time.Second)
			answer(40 * time.Millisecond)
		}
		got := l.report()
		if len(got) != 1 || got[0].Kind != nodeproto.BreakStall {
			t.Fatalf("got %+v", got)
		}
		if d := got[0].To.Sub(got[0].From); d < 24*time.Second || d > 26*time.Second {
			t.Errorf("took %s", d)
		}
		if d := back.Sub(got[0].To); d < -time.Second || d > 4*time.Second { // this clock gained 2.4 seconds
			t.Errorf("ended %s before it was over", d)
		}
		// On the panel's own server both clocks stop: the header tells nothing.
		l.here = func() bool { return true }
		lost += time.Minute
		answer(0)
		if got := l.report(); len(got) != 1 {
			t.Errorf("a standstill told by its own clock: %+v", got)
		}
	})
}

func TestBreaksWaitForThePanel(t *testing.T) {
	var got []nodeproto.SyncRequest
	fail := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != nodeproto.PathSync {
			http.NotFound(w, r)
			return
		}
		var in nodeproto.SyncRequest
		_ = json.NewDecoder(r.Body).Decode(&in)
		got = append(got, in)
		if fail {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(nodeproto.SyncResponse{Interval: 30})
	}))
	defer srv.Close()
	a := New(&Config{Panel: srv.URL, Token: "tok"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	now := time.Now()
	for i := range linkKeep + 10 {
		a.link.add(nodeproto.BreakNet, now, now.Add(time.Duration(10+i)*time.Second))
	}
	a.link.on.Store(true)
	failures := 0
	a.sync(context.Background(), &failures)
	fail = false
	a.sync(context.Background(), &failures)
	a.sync(context.Background(), &failures)
	if len(got) != 3 || !got[0].Info.Breaks || len(got[0].Breaks) != linkKeep || len(got[1].Breaks) != linkKeep || len(got[2].Breaks) != 0 {
		t.Fatalf("breaks in the reports: %d, %d, %d of %d", len(got[0].Breaks), len(got[1].Breaks), len(got[2].Breaks), len(got))
	}
	if b := got[1].Breaks[linkKeep-1]; b.To.Sub(b.From) != time.Duration(10+linkKeep+9)*time.Second {
		t.Errorf("the newest one is lost: %+v", b)
	}
	select {
	case <-a.wake:
	default:
		t.Error("the panel is not told at once")
	}
}

// Whose clock was wrong when the two come apart, or together.
func TestWhoseClock(t *testing.T) {
	for name, c := range map[string]struct {
		lost, put, late time.Duration // what this server missed, how much its clock was put forward, how much the panel's lags
		told            bool
	}{
		"stopped":                        {lost: 25 * time.Second, told: true},
		"stopped and put right at once":  {lost: 25 * time.Second, put: 25 * time.Second, told: true},
		"only this clock put right":      {put: 25 * time.Second},
		"the panel's clock is put right": {late: 25 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := watchOver(&internet{silent: func(string) bool { return false }})
				var lost, put time.Duration
				late := c.late
				l.now = func() time.Time { return time.Now().Add(-lost) }
				l.wall = func() time.Time { return l.now().Round(0).Add(put) }
				l.born = l.now()
				talk := func(long time.Duration) {
					for end := time.Now().Add(long); time.Now().Before(end); time.Sleep(12 * time.Second) {
						l.heard(time.Now().Add(-late).UTC().Format(http.TimeFormat))
					}
				}
				talk(30 * time.Minute)
				lost, put, late = c.lost, c.put, 0
				talk(30 * time.Minute)
				if got := l.report(); (len(got) == 1) != c.told || len(got) > 1 {
					t.Errorf("got %+v", got)
				}
			})
		})
	}
}

func TestReachTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if !reachTCP(context.Background(), addr) {
		t.Error("an open port does not answer")
	}
	ln.Close()
	// Windows has an error of its own for it.
	if runtime.GOOS == "linux" && !reachTCP(context.Background(), addr) {
		t.Error("a refusal is not taken for an answer")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if reachTCP(ctx, "192.0.2.1:443") {
		t.Error("nobody is there")
	}
}
