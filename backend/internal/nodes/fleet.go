package nodes

import (
	"math"
	"runtime"
	"slices"
	"sync"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/store"
)

// All the nodes at once: what the page with the list of them draws.

// Fleet is the figures of all nodes over a period.
type Fleet struct {
	// Step is the seconds between points.
	Step   int          `json:"step"`
	Points []FleetPoint `json:"points"`
	// Nodes holds what each node did over the period, by its ID.
	Nodes map[string]FleetNode `json:"nodes"`
	// Since is the first moment the panel remembers.
	Since time.Time `json:"since,omitzero"`
}

// FleetPoint sums up the nodes that sent samples at that time.
type FleetPoint struct {
	At    time.Time `json:"at"`
	Nodes int       `json:"nodes"`
	Rx    float64   `json:"rx"` // bytes a second
	Tx    float64   `json:"tx"`
	// RxSum and TxSum are the bytes that went through meanwhile.
	RxSum float64 `json:"rxSum"`
	TxSum float64 `json:"txSum"`
	Conns float64 `json:"conns"`
	// CPU is the average node, CPUMax the busiest one, percent.
	CPU    float64 `json:"cpu"`
	CPUMax float64 `json:"cpuMax"`
	// Dropped is what the protection threw away, packets a second.
	Dropped float64 `json:"dropped"`
	// Open: the period at hand. Some nodes have not sent theirs yet, so its
	// rates would seem to fall; the bytes count.
	Open bool `json:"open,omitempty"`
}

// FleetNode is one node over the period.
type FleetNode struct {
	Rx     float64 `json:"rx"` // bytes, the whole period
	Tx     float64 `json:"tx"`
	CPU    float64 `json:"cpu"`
	CPUMax float64 `json:"cpuMax"`
}

var fleetSteps = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 6 * time.Hour, 24 * time.Hour}

// fleetStep is how long one point of a period is: 60 to 370 points on a
// chart, but not finer than what is kept of it.
func fleetStep(span, least time.Duration) time.Duration {
	for _, st := range fleetSteps {
		if st >= least && span/st <= 370 {
			return st
		}
	}
	return fleetSteps[len(fleetSteps)-1]
}

// brief is what of a point the page with all nodes adds up: a hundred
// thousand of them for thirty nodes over a day, and as many over a year.
type brief struct {
	at      time.Time
	cpu     float64
	rx, tx  float64
	conns   float64
	dropped float64
	secs    int
}

func briefOf(m *nodeproto.Metrics) brief {
	b := brief{at: m.At, cpu: m.CPU, rx: m.RxBps, tx: m.TxBps, conns: float64(m.TCPEstab), secs: m.Secs}
	for _, v := range m.Guard {
		b.dropped += v
	}
	return b
}

// stretch returns the points of a node over a period and how long each is:
// from memory when it has them, from the file otherwise.
func (s *Service) stretch(id string, from, to, now time.Time) ([]brief, time.Duration, error) {
	t := windowTier(from, to, now)
	if from.Before(now.Add(-t.keep)) {
		return window(s, id, from, to, now, t, unpackBrief, briefOf, func(b *brief) time.Time { return b.at })
	}
	var out []brief
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.live[id]; l != nil {
		l.each(t.key, func(m *nodeproto.Metrics) {
			if !m.At.Before(from) && m.At.Before(to) {
				out = append(out, briefOf(m))
			}
		})
	}
	return out, t.step, nil
}

// Fleet adds the nodes up over a period, or tells about one of them. Points
// start from its beginning, so days are the days of whoever asks. A node
// counts at a point with the average of its samples there.
func (s *Service) Fleet(from, to time.Time, only string) (*Fleet, error) {
	list, err := store.List[Node](s.db, store.Nodes, "")
	if err != nil {
		return nil, err
	}
	if only != "" {
		list = slices.DeleteFunc(list, func(n Node) bool { return n.ID != only })
	}
	now := s.now()
	if to.After(now) {
		to = now
	}
	if from.Before(now.Add(-LongKeep)) {
		from = now.Add(-LongKeep)
	}
	if !from.Before(to) {
		return nil, apperr.Bad("неверный отрезок времени")
	}
	step := fleetStep(to.Sub(from), windowTier(from, to, now).step)
	n := int((to.Sub(from) + step - 1) / step)
	out := &Fleet{Step: int(step / time.Second), Points: make([]FleetPoint, n), Nodes: map[string]FleetNode{}}
	for i := range out.Points {
		out.Points[i].At = from.Add(time.Duration(i) * step).UTC()
		out.Points[i].Open = from.Add(time.Duration(i+1) * step).After(now)
	}
	type read struct {
		pts  []brief
		each time.Duration
		err  error
	}
	reads := make([]read, len(list))
	var wg sync.WaitGroup
	turn := make(chan struct{}, min(runtime.GOMAXPROCS(0), 8))
	for i, node := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			turn <- struct{}{}
			defer func() { <-turn }()
			r := &reads[i]
			r.pts, r.each, r.err = s.stretch(node.ID, from, to, now)
		}()
	}
	wg.Wait()
	ids := make([]string, 0, len(list))
	for at, node := range list {
		ids = append(ids, node.ID)
		pts, each, err := reads[at].pts, reads[at].each, reads[at].err
		if err != nil {
			return nil, err
		}
		slot := func(b *brief) int {
			if b.at.Before(from) || !b.at.Before(to) {
				return -1
			}
			return int(b.at.Sub(from) / step)
		}
		var sum FleetNode
		seen := 0
		for lo := 0; lo < len(pts); {
			i := slot(&pts[lo])
			hi := lo + 1
			for hi < len(pts) && slot(&pts[hi]) == i {
				hi++
			}
			part := pts[lo:hi]
			lo = hi
			if i < 0 || i >= n {
				continue
			}
			p := &out.Points[i]
			p.Nodes++
			cpu, of := 0.0, float64(len(part))
			for _, x := range part {
				cpu += x.cpu / of
				p.Rx += x.rx / of
				p.Tx += x.tx / of
				p.Conns += x.conns / of
				p.Dropped += x.dropped / of
				sec := float64(x.secs)
				if x.secs == 0 {
					sec = each.Seconds()
				}
				p.RxSum += x.rx * sec
				p.TxSum += x.tx * sec
				sum.Rx += x.rx * sec
				sum.Tx += x.tx * sec
			}
			p.CPU += cpu
			p.CPUMax = max(p.CPUMax, cpu)
			seen++
			sum.CPU += cpu
			sum.CPUMax = max(sum.CPUMax, cpu)
		}
		if seen > 0 {
			sum.CPU = round1(sum.CPU / float64(seen))
			sum.CPUMax = round1(sum.CPUMax)
			sum.Rx, sum.Tx = math.Round(sum.Rx), math.Round(sum.Tx)
			out.Nodes[node.ID] = sum
		}
	}
	for i := range out.Points {
		p := &out.Points[i]
		if p.Nodes > 0 {
			p.CPU = round1(p.CPU / float64(p.Nodes))
		}
		p.CPUMax, p.Dropped = round1(p.CPUMax), round1(p.Dropped)
		p.Rx, p.Tx, p.Conns = math.Round(p.Rx), math.Round(p.Tx), math.Round(p.Conns)
		p.RxSum, p.TxSum = math.Round(p.RxSum), math.Round(p.TxSum)
	}
	out.Since = s.oldest(ids)
	return out, nil
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// RecentJobs returns the jobs of all nodes: those going on and those that
// ended after since, newest first.
func (s *Service) RecentJobs(since time.Time) ([]Job, error) {
	all, err := store.List[Job](s.db, store.NodeJobs, "")
	if err != nil {
		return nil, err
	}
	out := []Job{}
	for _, j := range all {
		if s.settle(&j) {
			_ = s.db.Put(store.NodeJobs, j.ID, j)
		}
		if active(j) || j.UpdatedAt.After(since) {
			out = append(out, j.view())
		}
	}
	slices.SortFunc(out, func(a, b Job) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out, nil
}
