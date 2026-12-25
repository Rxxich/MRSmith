package auth

import (
	"cmp"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// maxEntries bounds memory used by tracking; beyond it, the keys quiet for
// longest are dropped, those not blocked first.
const maxEntries = 100_000

// ipKey groups IPv6 clients by /64, since one host usually controls a whole /64.
func ipKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil || a.Is4() {
		return ip
	}
	p, _ := a.Prefix(64)
	return p.String()
}

// limiter blocks a key (client IP or username) after repeated failures.
// Each new block doubles in length.
type limiter struct {
	mu       sync.Mutex
	entries  map[string]*attempts
	maxFails int
	window   time.Duration
	baseLock time.Duration
	maxLock  time.Duration
}

type attempts struct {
	fails        int
	windowStart  time.Time
	blockedUntil time.Time
	strikes      int
	lastSeen     time.Time
}

func newLimiter(maxFails int, window, baseLock, maxLock time.Duration) *limiter {
	return &limiter{entries: map[string]*attempts{}, maxFails: maxFails, window: window, baseLock: baseLock, maxLock: maxLock}
}

// blocked returns how long the key stays blocked, or 0.
func (l *limiter) blocked(key string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.entries[key]
	if a == nil || !now.Before(a.blockedUntil) {
		return 0
	}
	return a.blockedUntil.Sub(now)
}

func (l *limiter) fail(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.entries[key]
	if a == nil {
		if len(l.entries) >= maxEntries {
			l.evictLocked(now)
		}
		a = &attempts{windowStart: now}
		l.entries[key] = a
	}
	a.lastSeen = now
	if now.Sub(a.windowStart) > l.window {
		a.fails, a.windowStart = 0, now
	}
	a.fails++
	if a.fails >= l.maxFails {
		lock := l.baseLock << a.strikes
		if lock > l.maxLock || lock <= 0 {
			lock = l.maxLock
		}
		a.blockedUntil = now.Add(lock)
		a.strikes++
		a.fails = 0
		a.windowStart = now
	}
}

func (l *limiter) success(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

// evictLocked makes room for a tenth of the keys. Dropping every key that is
// not blocked would let a flood from many addresses reset the counters.
func (l *limiter) evictLocked(now time.Time) {
	keys := make([]string, 0, len(l.entries))
	for k := range l.entries {
		keys = append(keys, k)
	}
	free := func(k string) int {
		if now.Before(l.entries[k].blockedUntil) {
			return 1
		}
		return 0
	}
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(free(a)-free(b), l.entries[a].lastSeen.Compare(l.entries[b].lastSeen))
	})
	for _, k := range keys[:len(keys)/10+1] {
		delete(l.entries, k)
	}
}

// sweep forgets keys that have been quiet for a day.
func (l *limiter) sweep(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, a := range l.entries {
		if now.After(a.blockedUntil) && now.Sub(a.lastSeen) > 24*time.Hour {
			delete(l.entries, k)
		}
	}
}

// Limiter blocks a client IP after repeated failures with some other secret,
// such as a node enrollment code.
type Limiter struct{ l *limiter }

func NewLimiter(maxFails int, window, baseLock, maxLock time.Duration) *Limiter {
	return &Limiter{newLimiter(maxFails, window, baseLock, maxLock)}
}

// Blocked returns how long ip stays blocked, or 0.
func (x *Limiter) Blocked(ip string) time.Duration { return x.l.blocked(ipKey(ip), time.Now()) }
func (x *Limiter) Fail(ip string)                  { x.l.fail(ipKey(ip), time.Now()) }
func (x *Limiter) Success(ip string)               { x.l.success(ipKey(ip)) }
