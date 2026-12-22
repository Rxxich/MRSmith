package nodes

import (
	"errors"
	"slices"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
	"mrsmith/internal/store"
)

// An attack is seen in the samples of a node: the panel knows what is usual
// for it and what the kernel and the protection threw away.

// Kinds of attacks.
const (
	AttackSYN     = "syn"     // half-open connections
	AttackUDP     = "udp"     // UDP nobody asked for, reflected or not
	AttackJunk    = "junk"    // packets that belong to no connection
	AttackICMP    = "icmp"    // pings
	AttackConns   = "conns"   // real connections, far more than usual
	AttackHTTP    = "http"    // requests to the node's nginx
	AttackBlocked = "blocked" // a crowd of banned and listed addresses
	AttackTraffic = "traffic" // the server gets much and sends little back
)

const (
	attackQuiet  = time.Minute // so long without signs, and it is over
	attackKeep   = 50          // attacks kept for a node
	baseTau      = 30 * time.Minute
	baseReady    = 10 * time.Minute
	attackNotice = 15 * time.Minute // between notices about one node
	// channelFull: the part of the measured channel that counts as all of it.
	channelFull = 0.85
)

type Attack struct {
	Start time.Time `json:"start"`
	// End is empty while it goes on.
	End   time.Time `json:"end,omitzero"`
	Kinds []string  `json:"kinds"`
	// The highest figures: packets and bytes a second in, packets a second
	// dropped by the protection, the share of conntrack and the processor.
	RxPps     float64 `json:"rxPps"`
	RxBps     float64 `json:"rxBps"`
	Dropped   float64 `json:"dropped"`
	Conntrack float64 `json:"conntrack"`
	CPU       float64 `json:"cpu"`
	// Full: the incoming traffic took the whole measured channel.
	Full bool `json:"full,omitempty"`
	// Told: a notice about the start went out, so one about the end must.
	Told bool `json:"told,omitempty"`
}

// AttackNotice tells the admins about the start or the end of an attack.
type AttackNotice struct {
	Node   string
	Name   string
	Attack Attack
}

// signs are what each kind is judged by, a second.
func signs(m nodeproto.Metrics) map[string]float64 {
	g := func(names ...string) (v float64) {
		for _, n := range names {
			v += m.Guard[n]
		}
		return v
	}
	lists := 0.0
	for k, v := range m.Guard {
		if strings.HasPrefix(k, "c_bl_") {
			lists += v
		}
	}
	out := map[string]float64{
		AttackSYN:     m.SynCookies + m.ListenDrops + g("c_synflood"),
		AttackUDP:     m.UDPClosed + g("c_reflect", "c_udpflood"),
		AttackJunk:    g("c_invalid", "c_badflags", "c_stray"),
		AttackICMP:    g("c_icmp"),
		AttackConns:   m.NewConns + g("c_connlimit"),
		AttackBlocked: lists + g("c_ban", "c_scan", "c_ssh"),
	}
	if m.HTTP != nil {
		out[AttackHTTP] = m.HTTP.Req
	}
	// A proxy sends on what it gets, so both directions are close.
	if m.RxBps >= 4*m.TxBps {
		out[AttackTraffic] = m.RxBps
	}
	return out
}

// kindRule: at least floor a second, times times the usual, for hold.
type kindRule struct {
	kind  string
	floor float64
	times float64
	hold  time.Duration
}

var attackRules = []kindRule{
	{AttackSYN, 100, 8, 10 * time.Second},
	{AttackUDP, 500, 8, 10 * time.Second},
	{AttackJunk, 500, 8, 10 * time.Second},
	{AttackICMP, 300, 8, 10 * time.Second},
	// All clients come back at once when a node restarts: that is short.
	{AttackConns, 300, 8, 40 * time.Second},
	{AttackHTTP, 200, 8, 30 * time.Second},
	{AttackBlocked, 1000, 8, 10 * time.Second},
	{AttackTraffic, 12.5e6, 6, time.Minute},
}

// watch looks for attacks in the samples of one node.
type watch struct {
	usual map[string]float64 // the average of each sign without attacks
	known time.Duration      // how much time it covers
	last  time.Time
	since map[string]time.Time // a sign over its limit since
	seen  time.Time            // the last sample with an attack
	cur   *Attack
	told  time.Time
}

// add takes a sample. busy: the panel's own job loads the node (a speed
// test looks like a flood). channel is the measured one, bytes a second.
// It returns an attack that has just begun or ended.
func (w *watch) add(m nodeproto.Metrics, busy bool, channel float64) (began, ended *Attack) {
	if w.usual == nil {
		w.usual, w.since = map[string]float64{}, map[string]time.Time{}
	}
	dt := m.At.Sub(w.last)
	if w.last.IsZero() || dt <= 0 || dt > 2*time.Minute {
		dt = 0 // a pause: what held before it says nothing now
		clear(w.since)
	}
	w.last = m.At
	now := signs(m)
	var hot []string
	for _, r := range attackRules {
		v := now[r.kind]
		over := v >= r.floor && v >= r.times*w.usual[r.kind]
		if w.known < baseReady {
			over = v >= 3*r.floor
		}
		if busy && (r.kind == AttackTraffic || r.kind == AttackConns) {
			over = false
		}
		if !over {
			delete(w.since, r.kind)
			continue
		}
		if w.since[r.kind].IsZero() {
			w.since[r.kind] = m.At
		}
		if m.At.Sub(w.since[r.kind]) >= r.hold {
			hot = append(hot, r.kind)
		}
	}

	if len(hot) == 0 {
		if w.cur != nil {
			if w.seen.IsZero() { // taken over from before a restart
				w.seen = m.At
			}
			if m.At.Sub(w.seen) >= attackQuiet {
				w.cur.End = w.seen
				ended, w.cur = w.cur, nil
			}
		}
		// What is close to an attack does not become usual.
		if w.cur == nil && len(w.since) == 0 && !busy && dt > 0 {
			k := min(1, float64(dt)/float64(baseTau))
			if w.known < baseTau {
				k = float64(dt) / float64(w.known+dt)
			}
			for _, r := range attackRules {
				w.usual[r.kind] += (now[r.kind] - w.usual[r.kind]) * k
			}
			w.known += dt
		}
		return nil, ended
	}

	w.seen = m.At
	if w.cur == nil {
		start := m.At
		for _, k := range hot {
			if t := w.since[k]; t.Before(start) {
				start = t
			}
		}
		w.cur = &Attack{Start: start}
		began = w.cur
	}
	a := w.cur
	for _, k := range hot {
		if !slices.Contains(a.Kinds, k) {
			a.Kinds = append(a.Kinds, k)
		}
	}
	dropped := 0.0
	for _, v := range m.Guard {
		dropped += v
	}
	a.RxPps, a.RxBps, a.Dropped, a.CPU = max(a.RxPps, m.RxPps), max(a.RxBps, m.RxBps), max(a.Dropped, dropped), max(a.CPU, m.CPU)
	if m.ConntrackMax > 0 {
		a.Conntrack = max(a.Conntrack, float64(int(float64(m.Conntrack)/float64(m.ConntrackMax)*1000))/10)
	}
	if channel > 0 && m.RxBps >= channelFull*channel {
		a.Full = true
	}
	return began, nil
}

func (a *Attack) copy() *Attack {
	if a == nil {
		return nil
	}
	c := *a
	c.Kinds = slices.Clone(a.Kinds)
	return &c
}

func attackKey(id string) string { return "attacks:" + id }

// Attacks lists the attacks on a node, the newest first.
func (s *Service) Attacks(id string) ([]Attack, error) {
	if _, err := s.get(id); err != nil {
		return nil, err
	}
	list, err := s.savedAttacks(id)
	if err != nil {
		return nil, err
	}
	// The one that goes on has newer figures in memory.
	s.mu.Lock()
	if l := s.live[id]; l != nil && l.watch.cur != nil && len(list) > 0 && list[0].Start.Equal(l.watch.cur.Start) {
		list[0] = *l.watch.cur.copy()
	}
	s.mu.Unlock()
	return list, nil
}

func (s *Service) savedAttacks(id string) ([]Attack, error) {
	list := []Attack{}
	if err := s.db.Get(store.Meta, attackKey(id), &list); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return list, nil
}

// resumeAttack takes over an attack that went on when the panel stopped.
func (s *Service) resumeAttack(id string, l *live) {
	if list, err := s.savedAttacks(id); err == nil && len(list) > 0 && list[0].End.IsZero() {
		l.watch.cur = list[0].copy()
	}
}

// saveAttack puts the attack in the list: a new one first, or the same one
// with its end.
func (s *Service) saveAttack(id string, a Attack) {
	list, err := s.savedAttacks(id)
	if err != nil {
		return
	}
	if len(list) > 0 && list[0].Start.Equal(a.Start) {
		list[0] = a
	} else {
		list = append([]Attack{a}, list...)
	}
	if err := s.db.Put(store.Meta, attackKey(id), list[:min(len(list), attackKeep)]); err != nil {
		s.log.Warn("attack not saved", "node", id, "err", err)
	}
}

// attackNews records what a sync brought and tells the admins.
func (s *Service) attackNews(id, name string, began, ended *Attack) {
	for _, a := range []*Attack{ended, began} {
		if a == nil {
			continue
		}
		s.saveAttack(id, *a)
		s.log.Warn("attack on a node", "node", name, "kinds", a.Kinds, "start", a.Start, "end", a.End)
		if a.Told && s.OnAttack != nil {
			s.OnAttack(AttackNotice{Node: id, Name: name, Attack: *a})
		}
	}
}
