package rulesets

import (
	"context"
	"errors"
	"sync"
	"time"

	"mrsmith/internal/store"
)

// Automatic updates go through one queue served by a few workers, so a
// hundred sets due at the same minute are checked a couple at a time instead
// of all holding their downloads in memory at once.
//
// A set whose automatic update failed is checked again after a short pause
// (by default 1, 5 and 10 minutes). When those retries fail too, the set
// waits for its next planned update and, once per outage, an error notice
// goes out. The first good update after that sends a "works again" notice.

// RetryState tracks failed automatic updates of a set.
type RetryState struct {
	// Failures counts failed retries in the current round.
	Failures int `json:"failures,omitempty"`
	// NextAt is when the next retry runs; zero when none is planned.
	NextAt time.Time `json:"nextAt,omitzero"`
	// GaveUp: the retries ran out and the error notice went out. It stays
	// set until an update succeeds, so a long outage sends one notice.
	GaveUp bool `json:"gaveUp,omitempty"`
	// Error is what the last failed update said.
	Error string `json:"error,omitempty"`
}

// Retrying reports whether a retry is planned.
func (r RetryState) Retrying() bool { return !r.NextAt.IsZero() }

var defaultRetryDelays = []time.Duration{time.Minute, 5 * time.Minute, 10 * time.Minute}

// RetryDelays are the pauses before each retry of a failed automatic update.
func (m *Manager) RetryDelays() []time.Duration { return m.retryDelays }

type job struct {
	id      string
	trigger string
}

type queue struct {
	mu     sync.Mutex
	jobs   []job
	queued map[string]bool
	wake   chan struct{}
}

func newQueue() *queue {
	return &queue{queued: map[string]bool{}, wake: make(chan struct{}, 1)}
}

func (q *queue) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// Enqueue puts a set at the end of the update queue. A set already waiting
// or being built is not added twice.
func (m *Manager) Enqueue(id, trigger string) bool {
	if m.IsRunning(id) {
		return false
	}
	q := m.queue
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.queued[id] {
		return false
	}
	q.queued[id] = true
	q.jobs = append(q.jobs, job{id, trigger})
	q.signal()
	return true
}

// IsQueued reports whether a set waits in the update queue.
func (m *Manager) IsQueued(id string) bool {
	m.queue.mu.Lock()
	defer m.queue.mu.Unlock()
	return m.queue.queued[id]
}

// QueueLength is how many sets wait for their update.
func (m *Manager) QueueLength() int {
	m.queue.mu.Lock()
	defer m.queue.mu.Unlock()
	return len(m.queue.jobs)
}

func (m *Manager) dequeue(id string) {
	q := m.queue
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.queued[id] {
		return
	}
	delete(q.queued, id)
	for i, j := range q.jobs {
		if j.id == id {
			q.jobs = append(q.jobs[:i], q.jobs[i+1:]...)
			break
		}
	}
}

// next takes the first job and marks its set running, so the scheduler does
// not queue it again while it waits for a build slot.
func (m *Manager) next() (job, bool) {
	q := m.queue
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.jobs) == 0 {
		return job{}, false
	}
	j := q.jobs[0]
	q.jobs = q.jobs[1:]
	delete(q.queued, j.id)
	m.setRunning(j.id, true)
	if len(q.jobs) > 0 {
		q.signal() // another worker may take the next one
	}
	return j, true
}

func (m *Manager) worker(ctx context.Context) {
	for {
		j, ok := m.next()
		if !ok {
			select {
			case <-ctx.Done():
				return
			case <-m.queue.wake:
				continue
			}
		}
		if _, _, err := m.Refresh(ctx, j.id, true, j.trigger); err != nil &&
			!errors.Is(err, context.Canceled) && !errors.Is(err, ErrInterrupted) && !errors.Is(err, ErrNotFound) {
			m.log.Warn("queued build failed", "id", j.id, "trigger", j.trigger, "err", err)
		}
		m.setRunning(j.id, false)
		if ctx.Err() != nil {
			return
		}
	}
}

// automatic tells updates the panel started by itself from ones a person
// asked for: only the former are retried.
func automatic(trigger string) bool { return trigger == "schedule" || trigger == "retry" }

// runError is why the last check of a set's sources went wrong, or "".
// A source that failed but left its previous copy in use counts: the set
// is no longer being kept up to date.
func runError(rs *Ruleset) string {
	if rs.State.Status == StatusError {
		return rs.State.Error
	}
	for _, s := range rs.Sources {
		if s.State.Status == StatusError {
			return s.State.Error
		}
	}
	return ""
}

// settle records how a check of the sources went and plans a retry when an
// automatic one failed. It returns the saved set and, when a notice is due,
// whether it is about recovery (true) or about giving up (false).
func (m *Manager) settle(rs *Ruleset, trigger string) (*Ruleset, *bool, error) {
	msg := runError(rs)
	var notice *bool
	saved, err := store.Modify(m.db, store.Rulesets, rs.ID, func(r *Ruleset) error {
		rt := &r.Retry
		if msg == "" {
			if rt.GaveUp {
				ok := true
				notice = &ok
			}
			*rt = RetryState{}
			return nil
		}
		if !automatic(trigger) {
			// A failed refresh by hand does not start retries: the person
			// sees the error right away.
			if rt.Retrying() || rt.GaveUp {
				rt.Error = msg
			}
			return nil
		}
		rt.Error = msg
		if rt.Failures < len(m.retryDelays) {
			rt.NextAt = time.Now().Add(m.retryDelays[rt.Failures]).UTC()
			rt.Failures++
			if r.State.NextRunAt.IsZero() || rt.NextAt.Before(r.State.NextRunAt) {
				r.State.NextRunAt = rt.NextAt
			}
			return nil
		}
		// Out of retries: back to the planned interval, which the build
		// already set, and one notice per outage.
		if !rt.GaveUp {
			bad := false
			notice = &bad
		}
		rt.GaveUp, rt.Failures, rt.NextAt = true, 0, time.Time{}
		r.State.NextRunAt = nextRun(r.State.LastRunAt, r.IntervalMin)
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		return rs, nil, nil
	}
	return saved, notice, err
}

// OnFailure registers fn to run when a set's automatic updates keep failing
// after all retries (recovered false), and when it updates fine again after
// that (recovered true). Call it before Run.
func (m *Manager) OnFailure(fn func(rs *Ruleset, recovered bool)) { m.onFailure = fn }

// SetTiming changes how often the scheduler looks for due sets and the
// pauses before retries. Tests use it; call it before Run.
func (m *Manager) SetTiming(tick time.Duration, retries []time.Duration) {
	m.tick = tick
	m.retryDelays = retries
}
