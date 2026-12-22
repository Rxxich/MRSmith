package agent

import (
	"context"
	"errors"
	"net/http"
	"time"

	"mrsmith/internal/nodeproto"
)

// The quick channel (nodeproto/live.go): one request waits at the panel all
// the time, and its answer says what is wanted right now.

const (
	liveEvery = time.Second
	// A panel without the channel is asked again rarely.
	waitRetry   = 10 * time.Minute
	maxAnswers  = 4
	answerLimit = 18 * time.Second
)

// waitLoop keeps a request open at the panel and does what it asks for.
func (a *Agent) waitLoop(ctx context.Context) {
	slots := make(chan struct{}, maxAnswers)
	fails := 0
	for ctx.Err() == nil {
		began := time.Now()
		wctx, cancel := context.WithTimeout(ctx, nodeproto.WaitHold+20*time.Second)
		res, err := a.client.Wait(wctx, nodeproto.WaitRequest{Live: a.liveOn.Load()})
		cancel()
		if err != nil {
			pause := time.Duration(min(fails+1, 12)) * 5 * time.Second
			fails++
			var se *StatusError
			if errors.As(err, &se) && (se.Status == http.StatusNotFound || se.Status == http.StatusUnauthorized || se.Status == http.StatusForbidden) {
				pause = waitRetry
			}
			sleep(ctx, pause)
			continue
		}
		if fails > 0 {
			res.Sync = true // the panel is back
		}
		fails = 0
		if res.Live && a.liveOn.CompareAndSwap(false, true) {
			go a.runLive(ctx)
		}
		if res.Sync {
			select {
			case a.wake <- struct{}{}:
			default:
			}
		}
		if q := res.Query; q != nil {
			go func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				actx, cancel := context.WithTimeout(ctx, answerLimit)
				defer cancel()
				_ = a.client.Answer(actx, a.answer(actx, *q))
			}()
		}
		// An answer that says nothing and came at once is not a wait.
		if !res.Live && !res.Sync && res.Query == nil && time.Since(began) < time.Second {
			sleep(ctx, 5*time.Second)
		}
	}
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// sampler takes samples with counters of its own, so the ordinary samples
// and the ones of a second do not spoil each other's rates.
type sampler struct {
	col   *Collector
	guard *guard
	nginx nginxCounter
	now   func() time.Time
}

func (a *Agent) newSampler() *sampler {
	return &sampler{col: &Collector{Mode: a.cfg.Mode}, guard: newGuard(a.cfg, a.now), now: a.now}
}

func (s *sampler) take(ctx context.Context) nodeproto.Metrics {
	m := s.col.Sample(s.now())
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	m.Guard = s.guard.rates(ctx)
	m.HTTP = s.nginx.sample(ctx, s.now())
	return m
}

// runLive sends a sample every second while the panel wants more.
func (a *Agent) runLive(ctx context.Context) {
	defer a.liveOn.Store(false)
	s := a.newSampler()
	s.take(ctx) // primes the rates
	tick := time.NewTicker(liveEvery)
	defer tick.Stop()
	out := make(chan nodeproto.Metrics, 30)
	stop := make(chan struct{})
	go func() {
		defer close(stop)
		fails := 0
		for m := range out {
			batch := []nodeproto.Metrics{m}
			for more := true; more; {
				select {
				case m, ok := <-out:
					if !ok {
						return
					}
					batch = append(batch, m)
				default:
					more = false
				}
			}
			sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			on, err := a.client.Live(sctx, batch)
			cancel()
			if err != nil {
				if fails++; fails >= 3 {
					return
				}
				continue
			}
			fails = 0
			if !on {
				return
			}
		}
	}()
	defer close(out)
	for {
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		case <-tick.C:
			select {
			case out <- s.take(ctx):
			default: // the panel does not keep up: this one is lost
			}
		}
	}
}

// answer looks up what the panel asks about.
func (a *Agent) answer(ctx context.Context, q nodeproto.Query) nodeproto.Answer {
	r := nodeproto.Answer{ID: q.ID}
	var err error
	switch q.Kind {
	case nodeproto.QueryContainers:
		r.Containers, err = listContainers(ctx)
	case nodeproto.QueryLog:
		if a.cfg.Mode != nodeproto.ModeManage {
			err = errors.New("агент в режиме «только наблюдать»: логи контейнеров он не отдаёт")
			break
		}
		r.Log, err = containerLog(ctx, q)
	default:
		err = errors.New("агент не знает этого вопроса: обновите его")
	}
	if err != nil {
		r.Error = err.Error()
	}
	return r
}
