package nodes

import (
	"context"
	"sort"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/store"
)

// The panel's side of the quick channel (nodeproto/live.go): what the agent
// of a node should do now, the samples of the last two minutes taken every
// second, and questions that wait for their answers.

const (
	// watchFor: samples every second stop this long after the last look.
	watchFor = 12 * time.Second
	// viewFor: the charts of a node are open, its agent syncs more often.
	viewFor      = 45 * time.Second
	viewInterval = 10 * time.Second
	liveKeep     = 2 * time.Minute
	// An agent that keeps the channel has asked within this time.
	linkFresh  = 2*nodeproto.WaitHold + 20*time.Second
	maxAsks    = 8
	askTimeout = 20 * time.Second
)

var (
	errNoLink = apperr.New(409, "агент этой ноды не умеет отвечать сразу: обновите его")
	errAway   = apperr.New(409, "нода не на связи")
)

type ask struct {
	q     nodeproto.Query
	taken bool
	out   chan nodeproto.Answer
}

// link is guarded by Service.mu.
type link struct {
	waitAt time.Time // the last wait of the agent
	watch  time.Time // samples every second until
	view   time.Time // a sync every 10 seconds until
	sync   bool
	asks   []*ask
	// news is closed when the agent has something to do, fresh when a live
	// sample came; both are made anew then.
	news, fresh chan struct{}
	live        []nodeproto.Metrics
}

func (l *link) wake() {
	if l.news != nil {
		close(l.news)
		l.news = nil
	}
}

// came wakes the pages that wait for samples.
func (l *link) came() {
	if l.fresh != nil {
		close(l.fresh)
		l.fresh = nil
	}
}

// linkOf returns the link of a node (nil: no such node). Call with s.mu held.
func (s *Service) linkOf(id string) *link {
	l := s.live[id]
	if l == nil {
		return nil
	}
	return &l.link
}

// Wait answers the agent as soon as there is something for it.
func (s *Service) Wait(ctx context.Context, id string, req nodeproto.WaitRequest) (*nodeproto.WaitResponse, error) {
	timer := time.NewTimer(nodeproto.WaitHold)
	defer timer.Stop()
	for {
		s.mu.Lock()
		l := s.linkOf(id)
		if l == nil {
			s.mu.Unlock()
			return nil, ErrBadToken
		}
		now := s.now()
		l.waitAt = now
		res := &nodeproto.WaitResponse{Live: !req.Live && l.watch.After(now), Sync: l.sync}
		l.sync = false
		for _, a := range l.asks {
			if !a.taken {
				a.taken = true
				q := a.q
				res.Query = &q
				break
			}
		}
		if res.Live || res.Sync || res.Query != nil {
			s.mu.Unlock()
			return res, nil
		}
		if l.news == nil {
			l.news = make(chan struct{})
		}
		news := l.news
		s.mu.Unlock()
		select {
		case <-news:
		case <-timer.C:
			return res, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Kick asks the agent of a node to sync now.
func (s *Service) Kick(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.linkOf(id); l != nil {
		l.sync = true
		l.wake()
	}
}

// Viewed says that somebody has the charts of a node open.
func (s *Service) Viewed(ids ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for _, id := range ids {
		l := s.linkOf(id)
		if l == nil {
			continue
		}
		if !l.view.After(now) {
			l.sync = true
			l.wake()
		}
		l.view = now.Add(viewFor)
	}
}

// AddLive takes samples of the last seconds; it returns whether somebody
// still looks at them.
func (s *Service) AddLive(id string, ms []nodeproto.Metrics) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.linkOf(id)
	if l == nil {
		return false, ErrBadToken
	}
	now := s.now()
	if len(ms) > 60 {
		ms = ms[len(ms)-60:]
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i].At.Before(ms[j].At) })
	for _, m := range ms {
		if m.At.After(now.Add(5*time.Minute)) || m.At.Before(now.Add(-liveKeep)) {
			continue
		}
		if n := len(l.live); n > 0 && !m.At.After(l.live[n-1].At) {
			continue
		}
		if !saneMetrics(&m) {
			continue
		}
		l.live = append(l.live, m)
	}
	l.live = dropBefore(l.live, now.Add(-liveKeep))
	l.came()
	return l.watch.After(now), nil
}

// LiveView is a part of the last minute.
type LiveView struct {
	Samples []nodeproto.Metrics `json:"samples"`
	// Usual are the ordinary samples of the same time. They fill the chart in
	// where there are none of a second: before the first look, and while the
	// page was hidden. The last of them reach the panel after that look.
	Usual []nodeproto.Metrics `json:"usual,omitempty"`
	// Ready: the agent sends samples every second.
	Ready bool `json:"ready"`
	// Old: the agent of this node cannot do it.
	Old bool `json:"old,omitempty"`
}

// Live returns the samples of a second after one moment and the ordinary ones
// after another, waiting a few seconds for one. The first call (both are
// zero) does not wait.
func (s *Service) Live(ctx context.Context, id string, after, usual time.Time) (*LiveView, error) {
	if _, err := s.get(id); err != nil {
		return nil, err
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	first := after.IsZero() && usual.IsZero()
	for {
		s.mu.Lock()
		lv := s.live[id]
		if lv == nil {
			s.mu.Unlock()
			return nil, ErrNotFound
		}
		l, now := &lv.link, s.now()
		if !l.watch.After(now) {
			l.live = nil
			l.sync = true // the agent has ordinary samples it has not sent yet
			l.wake()
		}
		l.watch = now.Add(watchFor)
		out := &LiveView{Samples: []nodeproto.Metrics{}, Ready: len(l.live) > 0}
		out.Old = !out.Ready && now.Sub(l.waitAt) > linkFresh && now.Sub(lv.lastSeen) < offlineAfter
		for _, m := range lv.recent {
			if m.At.After(usual) && m.At.After(now.Add(-liveKeep)) {
				out.Usual = append(out.Usual, m)
			}
		}
		for _, m := range l.live {
			if m.At.After(after) {
				out.Samples = append(out.Samples, m)
			}
		}
		if first || len(out.Samples)+len(out.Usual) > 0 {
			s.mu.Unlock()
			return out, nil
		}
		if l.fresh == nil {
			l.fresh = make(chan struct{})
		}
		fresh := l.fresh
		s.mu.Unlock()
		select {
		case <-fresh:
		case <-timer.C:
			return out, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Ask puts a question to the agent of a node and waits for the answer.
func (s *Service) Ask(ctx context.Context, id string, q nodeproto.Query) (*nodeproto.Answer, error) {
	n, err := s.get(id)
	if err != nil {
		return nil, err
	}
	if q.Kind == nodeproto.QueryLog && n.Info.Mode != nodeproto.ModeManage {
		return nil, apperr.Bad("агент на этой ноде в режиме «только наблюдать»: логи контейнеров он не отдаёт")
	}
	q.ID = store.RandomHex(16)
	a := &ask{q: q, out: make(chan nodeproto.Answer, 1)}
	s.mu.Lock()
	lv := s.live[id]
	if lv == nil {
		s.mu.Unlock()
		return nil, ErrNotFound
	}
	now := s.now()
	switch l := &lv.link; {
	case now.Sub(l.waitAt) > linkFresh:
		s.mu.Unlock()
		if now.Sub(lv.lastSeen) < offlineAfter {
			return nil, errNoLink
		}
		return nil, errAway
	case len(l.asks) >= maxAsks:
		s.mu.Unlock()
		return nil, apperr.New(429, "нода ещё отвечает на прошлые вопросы, подождите")
	default:
		l.asks = append(l.asks, a)
		l.wake()
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if l := s.linkOf(id); l != nil {
			for i, x := range l.asks {
				if x == a {
					l.asks = append(l.asks[:i:i], l.asks[i+1:]...)
					break
				}
			}
		}
	}()
	timer := time.NewTimer(askTimeout)
	defer timer.Stop()
	select {
	case r := <-a.out:
		if r.Error != "" {
			return nil, apperr.Bad("%s", clip(r.Error, 400))
		}
		return &r, nil
	case <-timer.C:
		return nil, apperr.New(504, "нода не ответила за 20 секунд")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Answer hands the agent's answer to the one who asked.
func (s *Service) Answer(id string, r nodeproto.Answer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.linkOf(id)
	if l == nil {
		return
	}
	for _, a := range l.asks {
		if a.q.ID == r.ID && a.taken {
			select {
			case a.out <- cleanAnswer(r):
			default:
			}
			return
		}
	}
}

func cleanAnswer(r nodeproto.Answer) nodeproto.Answer {
	if len(r.Containers) > 100 {
		r.Containers = r.Containers[:100]
	}
	for i := range r.Containers {
		c := &r.Containers[i]
		c.Name, c.Image, c.State, c.Status, c.Role = clip(c.Name, 128), clip(c.Image, 200), clip(c.State, 40), clip(c.Status, 100), clip(c.Role, 20)
	}
	if len(r.Log) > nodeproto.MaxLogLines {
		r.Log = r.Log[len(r.Log)-nodeproto.MaxLogLines:]
	}
	return r
}
