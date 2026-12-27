package agent

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"mrsmith/internal/nodeproto"
)

// The agent looks every few seconds whether the server has a connection. The
// panel counts a node as lost after a minute and a half: a break of half a
// minute, enough to throw everybody out, left no trace, and nobody could tell
// it from trouble on the way between a person and the server.

const (
	linkEvery = 5 * time.Second
	linkFast  = 500 * time.Millisecond // the same while nothing answers
	linkWait  = 3 * time.Second        // an answer later than this is none
	linkLeast = 5 * time.Second        // shorter breaks are not told
	linkAgain = time.Hour              // a look at who answers at all
	linkClock = 5 * time.Minute        // see heard
	linkSure  = 15 * time.Second       // the same: until the last answers of before are in
	linkKeep  = 200                    // breaks kept while the panel is away
)

// outsiders are public DNS servers of different owners: they are never all
// away at once. The panel is not one of them: a node next to it would not
// notice that both are cut off.
var outsiders = []string{
	"1.1.1.1:443", "8.8.8.8:443", "9.9.9.9:443", "208.67.222.222:443", "94.140.14.14:443",
	"[2606:4700:4700::1111]:443", "[2001:4860:4860::8888]:443", "[2620:fe::fe]:443",
}

type linkWatch struct {
	now  func() time.Time
	wall func() time.Time // the server's clock, as it is set
	log  *slog.Logger
	here func() bool // the panel is on this very server
	wake chan<- struct{}
	// reach says whether anything answers at an address.
	reach func(ctx context.Context, addr string) bool

	known []string // the outsiders asked in turn: they answer this server
	met   time.Time
	again time.Duration // until they are looked for again, when none does
	turn  int
	due   time.Time // when the next look should begin
	cut   time.Time // since when nothing answers, zero when something does

	on   atomic.Bool // there is somebody to ask
	mu   sync.Mutex  // guards what is below
	list []nodeproto.Break
	// The panel's clock against this server's, from born on: the most it was
	// ahead since the time since, and before that.
	born      time.Time
	since     time.Time
	most, was time.Duration
	set       time.Duration // how much this server's clock was put forward
	leapt     time.Time     // it got further ahead at once, and so far by peak
	peak      time.Duration
}

func newLinkWatch(a *Agent) *linkWatch {
	l := &linkWatch{now: a.now, wall: func() time.Time { return a.now().Round(0) }, log: a.log, wake: a.wake, reach: reachTCP, born: a.now()}
	loop := false
	if u, err := url.Parse(a.cfg.Panel); err == nil {
		ip, err := netip.ParseAddr(u.Hostname())
		loop = u.Hostname() == "localhost" || err == nil && ip.IsLoopback()
	}
	l.here = func() bool { return loop || a.nearby.place() != "" }
	return l
}

// reachTCP opens a connection and drops it. A refusal is an answer as well.
func reachTCP(ctx context.Context, addr string) bool {
	ctx, cancel := context.WithTimeout(ctx, linkWait)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return errors.Is(err, syscall.ECONNREFUSED)
	}
	// Gone at once, or it would stand among the addresses the server goes to.
	if c, ok := conn.(*net.TCPConn); ok {
		_ = c.SetLinger(0)
	}
	conn.Close()
	return true
}

func (l *linkWatch) run(ctx context.Context) {
	for ctx.Err() == nil {
		pause := l.look(ctx)
		l.due = l.now().Add(pause)
		sleep(ctx, pause)
	}
}

// look says how long to wait before the next one.
func (l *linkWatch) look(ctx context.Context) time.Duration {
	began := l.now()
	if !l.due.IsZero() && began.Sub(l.due) >= linkLeast {
		l.stood(l.due, began)
	}
	if len(l.known) == 0 || l.cut.IsZero() && began.Sub(l.met) >= linkAgain {
		l.meet(ctx)
	}
	if len(l.known) == 0 {
		l.again = min(max(2*l.again, linkEvery), linkAgain)
		return l.again
	}
	ok := l.ask(ctx)
	if ctx.Err() != nil {
		return 0
	}
	switch ended := l.now(); {
	case ended.Sub(began) >= 3*linkWait+linkLeast: // no look takes so long
		l.stood(began, ended)
		return 0
	case ok:
		l.over(ended)
		return linkEvery
	case l.cut.IsZero():
		l.cut = began
	}
	return linkFast
}

// meet finds out who outside answers this server.
func (l *linkWatch) meet(ctx context.Context) {
	l.met = l.now()
	ok := make([]bool, len(outsiders))
	var all sync.WaitGroup
	for i, addr := range outsiders {
		all.Go(func() { ok[i] = l.reach(ctx, addr) })
	}
	all.Wait()
	var known []string
	for i, addr := range outsiders {
		if ok[i] {
			known = append(known, addr)
		}
	}
	if len(known) > 0 { // else there may be no connection right now
		l.known = known
		l.on.Store(true)
	}
}

// ask says whether anybody answers: one of them in turn, and when that one is
// silent, or nobody answered before, all of them.
func (l *linkWatch) ask(ctx context.Context) bool {
	one := ""
	if l.cut.IsZero() {
		l.turn++
		one = l.known[l.turn%len(l.known)]
		if l.reach(ctx, one) {
			return true
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	answers := make(chan bool, len(outsiders))
	for _, addr := range outsiders {
		go func() { answers <- l.reach(ctx, addr) }()
	}
	for range outsiders {
		if <-answers {
			if len(l.known) > 1 { // the silent one is left alone until they are met again
				l.known = slices.DeleteFunc(l.known, func(addr string) bool { return addr == one })
			}
			return true
		}
	}
	return false
}

// stood: the agent did not run all this time, so nothing on the server did.
func (l *linkWatch) stood(from, to time.Time) {
	l.over(from)
	l.add(nodeproto.BreakStall, from, to)
}

// over ends the break that goes on.
func (l *linkWatch) over(at time.Time) {
	if !l.cut.IsZero() {
		l.add(nodeproto.BreakNet, l.cut, at)
		l.cut = time.Time{}
	}
}

func (l *linkWatch) add(kind string, from, to time.Time) {
	took := to.Sub(from) // by the clock that nobody sets
	if took < linkLeast {
		return
	}
	l.log.Warn("обрыв связи", "kind", kind, "took", took.Round(time.Second))
	l.mu.Lock()
	l.list = append(l.list, nodeproto.Break{From: to.Add(-took).UTC(), To: to.UTC(), Kind: kind})
	if over := len(l.list) - linkKeep; over > 0 {
		l.list = slices.Clone(l.list[over:])
	}
	l.mu.Unlock()
	select {
	case l.wake <- struct{}{}: // the panel hears of it now
	default:
	}
}

// heard takes the time an answer of the panel left it. A server its hoster
// stops for a while, to copy or to move it, does not notice: its clocks stop
// too, and the panel's leaps ahead. An answer that was long on its way only
// looks late, so the most of the last minutes is what counts.
func (l *linkWatch) heard(date string) {
	at, err := http.ParseTime(date)
	if err != nil || l.here() {
		return
	}
	now := l.now()
	var took time.Duration
	var end time.Time
	l.mu.Lock()
	ran := now.Sub(l.born)
	ahead := at.Sub(l.born) - ran
	set := l.wall().Sub(l.born) - ran
	switch most := max(l.most, l.was); {
	case l.since.IsZero():
		l.since, l.most, l.was, l.set = now, ahead, ahead, set
	case !l.leapt.IsZero():
		// What left the panel while the server stood tells a part of it only.
		l.peak = max(l.peak, ahead)
		if now.Sub(l.leapt) < linkSure {
			break
		}
		// It may be the panel's clock that was wrong and is put right: then the
		// two agree now, and nobody has touched the one here.
		if l.peak-set >= linkLeast || set-l.set >= linkLeast {
			took, end = l.peak-most, l.born.Round(0).Add(l.leapt.Sub(l.born)+l.peak)
		}
		l.since, l.most, l.was, l.set, l.leapt = now, l.peak, l.peak, set, time.Time{}
	case ahead-most >= 2*time.Second && ran >= time.Minute: // the header has whole seconds
		l.leapt, l.peak = now, ahead
	case now.Sub(l.since) >= linkClock:
		l.since, l.was, l.most, l.set = now, l.most, ahead, set
	default:
		l.most, l.set = max(l.most, ahead), set
	}
	l.mu.Unlock()
	if took > 0 {
		l.add(nodeproto.BreakStall, end.Add(-took), end)
	}
}

// report is what the panel has not heard of yet.
func (l *linkWatch) report() []nodeproto.Break {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.list)
}

// sent drops what the panel has got.
func (l *linkWatch) sent(got []nodeproto.Break) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.list = slices.DeleteFunc(l.list, func(b nodeproto.Break) bool { return slices.Contains(got, b) })
}
