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

// stretch returns the points of a node over a period and how long each is:
// from memory when it has them, from the file otherwise.
func (s *Service) stretch(id string, from, to, now time.Time) ([]nodeproto.Metrics, time.Duration, error) {
	t := windowTier(from, to, now)
	if !from.Before(now.Add(-t.keep)) {
		s.mu.Lock()
		defer s.mu.Unlock()
		l := s.live[id]
		if l == nil {
			return nil, t.step, nil
		}
		for r, i := range map[Range]int{RangeDay: 0, RangeWeek: 1, RangeMonth: 2} {
			if tiers[i].key == t.key {
				return l.history(r), t.step, nil
			}
		}
		return l.history(RangeHour), t.step, nil
	}
	pts, step, err := s.window(id, from, to, now, t, unpackBrief)
	return pts, step, err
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
		pts  []nodeproto.Metrics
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
		slot := func(m nodeproto.Metrics) int {
			if m.At.Before(from) || !m.At.Before(to) {
				return -1
			}
			return int(m.At.Sub(from) / step)
		}
		var sum FleetNode
		seen := 0
		for lo := 0; lo < len(pts); {
			i := slot(pts[lo])
			hi := lo + 1
			for hi < len(pts) && slot(pts[hi]) == i {
				hi++
			}
			part := pts[lo:hi]
			lo = hi
			if i < 0 || i >= n {
				continue
			}
			p := &out.Points[i]
			m := Average(part)
			p.Nodes++
			p.Rx += m.RxBps
			p.Tx += m.TxBps
			p.Conns += float64(m.TCPEstab)
			p.CPU += m.CPU
			p.CPUMax = max(p.CPUMax, m.CPU)
			for _, v := range m.Guard {
				p.Dropped += v
			}
			for _, x := range part {
				sec := float64(x.Secs)
				if x.Secs == 0 {
					sec = each.Seconds()
				}
				p.RxSum += x.RxBps * sec
				p.TxSum += x.TxBps * sec
				sum.Rx += x.RxBps * sec
				sum.Tx += x.TxBps * sec
			}
			seen++
			sum.CPU += m.CPU
			sum.CPUMax = max(sum.CPUMax, m.CPU)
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
