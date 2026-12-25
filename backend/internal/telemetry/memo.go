package telemetry

import (
	"sync"
	"time"
)

// memo keeps the answers to heavy questions for a while. An open page asks
// the same every minute, and its tables ask the same side by side.
type memo struct {
	mu   sync.Mutex
	have map[string]*memoAnswer
	turn chan struct{} // so many are worked out at once
}

type memoAnswer struct {
	ready chan struct{}
	v     any
	err   error
}

const memoMost = 5 * time.Minute // for one that takes half a minute

// remember returns the answer it has for the key or works it out. A costly
// one is kept longer: ten times as long as it took.
func remember[T any](s *Store, key string, ask func() (T, error)) (T, error) {
	if s.Memo <= 0 {
		return ask()
	}
	m := &s.memo
	m.mu.Lock()
	if m.have == nil {
		m.have, m.turn = map[string]*memoAnswer{}, make(chan struct{}, 2)
	}
	a := m.have[key]
	if a == nil {
		a = &memoAnswer{ready: make(chan struct{}), err: errWindow}
		m.have[key] = a
		m.mu.Unlock()
		m.work(a, key, s.Memo, func() (any, error) { return ask() })
	} else {
		m.mu.Unlock()
		<-a.ready
	}
	v, _ := a.v.(T)
	return v, a.err
}

func (m *memo) work(a *memoAnswer, key string, least time.Duration, ask func() (any, error)) {
	keep := time.Duration(0)
	defer func() {
		close(a.ready)
		if keep == 0 {
			m.forget(key, a)
			return
		}
		time.AfterFunc(keep, func() { m.forget(key, a) })
	}()
	m.turn <- struct{}{}
	defer func() { <-m.turn }()
	start := time.Now()
	if a.v, a.err = ask(); a.err == nil {
		keep = min(max(least, 10*time.Since(start)), memoMost)
	}
}

func (m *memo) forget(key string, a *memoAnswer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.have[key] == a {
		delete(m.have, key)
	}
}

// clear forgets all of them: what they are made of has changed.
func (m *memo) clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	clear(m.have)
}
