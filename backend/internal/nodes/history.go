package nodes

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/nodeproto"
)

// The charts of a node: raw samples for the last hour and averages over a
// minute (a day), ten minutes (a week) and an hour (a month). Every point is
// written to its own bbolt file as it comes, so a restart, an update or a
// crash of the panel does not blank the charts.

// Range is a period of the charts.
type Range string

const (
	RangeHour  Range = "hour"
	RangeDay   Range = "day"
	RangeWeek  Range = "week"
	RangeMonth Range = "month"
)

type tier struct {
	key  byte
	step time.Duration
	keep time.Duration
}

// recentKey marks raw samples; tiers average the level before them.
const recentKey = 'r'

var tiers = [...]tier{
	{'m', time.Minute, 24 * time.Hour},
	{'t', 10 * time.Minute, 7 * 24 * time.Hour},
	{'h', time.Hour, 30 * 24 * time.Hour},
}

// RangeStep is the seconds between points of a range.
func RangeStep(r Range) int {
	switch r {
	case RangeDay:
		return 60
	case RangeWeek:
		return 600
	case RangeMonth:
		return 3600
	}
	return 10
}

// series is one level of averages: finished points and the period being
// collected.
type series struct {
	points []nodeproto.Metrics
	start  time.Time
	acc    []nodeproto.Metrics
}

// point is a finished sample or average to write.
type point struct {
	key byte
	m   nodeproto.Metrics
}

// add takes a sample and returns the points to write: the sample and the
// averages it finished.
func (l *live) add(m nodeproto.Metrics) []point {
	l.lastAt = m.At
	l.recent = append(l.recent, m)
	out := []point{{recentKey, m}}
	l.feed(0, m, &out)
	return out
}

func (l *live) feed(i int, m nodeproto.Metrics, out *[]point) {
	s := &l.tiers[i]
	start := m.At.Truncate(tiers[i].step)
	if len(s.acc) > 0 && !start.Equal(s.start) {
		avg := Average(s.acc)
		avg.At = s.start
		s.points = append(s.points, avg)
		s.acc = nil
		*out = append(*out, point{tiers[i].key, avg})
		if i+1 < len(tiers) {
			l.feed(i+1, avg, out)
		}
	}
	if len(s.acc) == 0 {
		s.start = start
	}
	s.acc = append(s.acc, m)
}

func (l *live) trim(now time.Time) {
	l.recent = dropBefore(l.recent, now.Add(-recentKeep))
	for i := range l.tiers {
		l.tiers[i].points = dropBefore(l.tiers[i].points, now.Add(-tiers[i].keep))
	}
}

func dropBefore(ms []nodeproto.Metrics, t time.Time) []nodeproto.Metrics {
	cut := 0
	for cut < len(ms) && ms[cut].At.Before(t) {
		cut++
	}
	if cut == 0 {
		return ms
	}
	return append([]nodeproto.Metrics(nil), ms[cut:]...)
}

// history returns the points of a range, the unfinished period last.
func (l *live) history(r Range) []nodeproto.Metrics {
	i := -1
	switch r {
	case RangeDay:
		i = 0
	case RangeWeek:
		i = 1
	case RangeMonth:
		i = 2
	}
	if i < 0 {
		return append([]nodeproto.Metrics{}, l.recent...)
	}
	s := l.tiers[i]
	out := append([]nodeproto.Metrics{}, s.points...)
	// The period at hand: what lower levels hold of it so far.
	var part []nodeproto.Metrics
	part = append(part, s.acc...)
	for j := i - 1; j >= 0; j-- {
		if len(l.tiers[j].acc) > 0 {
			avg := Average(l.tiers[j].acc)
			avg.At = l.tiers[j].start
			part = append(part, avg)
		}
	}
	if len(part) > 0 {
		cur := Average(part)
		cur.At = s.start
		if len(s.acc) == 0 {
			cur.At = part[0].At.Truncate(tiers[i].step)
		}
		out = append(out, cur)
	}
	return out
}

// ---- on disk ------------------------------------------------------------------

var histBucket = []byte("history")

// histKey is node id, level and time: one node's points sort together and
// by time.
func histKey(node string, level byte, at time.Time) []byte {
	k := make([]byte, 0, len(node)+10)
	k = append(k, node...)
	k = append(k, '/', level)
	return binary.BigEndian.AppendUint64(k, uint64(at.UnixNano()))
}

// OpenHistory opens the file of the charts and loads it. Without it the
// charts live in memory only.
func (s *Service) OpenHistory(path string) error {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 3 * time.Second})
	if err != nil {
		return err
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		_, err := tx.CreateBucketIfNotExists(histBucket)
		return err
	}); err != nil {
		db.Close()
		return err
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hist = db
	return db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(histBucket)
		var gone [][]byte
		err := b.ForEach(func(k, v []byte) error {
			id, rest, ok := bytes.Cut(k, []byte("/"))
			l := s.live[string(id)]
			if !ok || len(rest) != 9 || l == nil {
				gone = append(gone, append([]byte(nil), k...)) // a deleted node
				return nil
			}
			var m nodeproto.Metrics
			if json.Unmarshal(v, &m) != nil {
				gone = append(gone, append([]byte(nil), k...))
				return nil
			}
			switch rest[0] {
			case recentKey:
				l.recent = append(l.recent, m)
				if m.At.After(l.lastAt) {
					l.lastAt = m.At
				}
			default:
				for i, t := range tiers {
					if t.key == rest[0] {
						l.tiers[i].points = append(l.tiers[i].points, m)
					}
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, k := range gone {
			if err := b.Delete(k); err != nil {
				return err
			}
		}
		for _, l := range s.live {
			l.trim(now)
			l.rebuild()
		}
		return nil
	})
}

// rebuild fills the periods being collected from the level below: they are
// not written until they end.
func (l *live) rebuild() {
	src := l.recent
	for i := range l.tiers {
		s := &l.tiers[i]
		var after time.Time
		if n := len(s.points); n > 0 {
			after = s.points[n-1].At.Add(tiers[i].step)
		}
		s.acc = nil
		for _, m := range src {
			if !m.At.Before(after) {
				s.acc = append(s.acc, m)
			}
		}
		if len(s.acc) > 0 {
			s.start = s.acc[0].At.Truncate(tiers[i].step)
		}
		src = s.points
	}
}

// write stores new points and drops those past their keep.
func (s *Service) write(node string, pts []point, now time.Time) {
	if s.hist == nil {
		return
	}
	err := s.hist.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(histBucket)
		for _, p := range pts {
			raw, err := json.Marshal(p.m)
			if err != nil {
				return err
			}
			if err := b.Put(histKey(node, p.key, p.m.At), raw); err != nil {
				return err
			}
		}
		levels := []tier{{key: recentKey, keep: recentKeep}}
		levels = append(levels, tiers[:]...)
		c := b.Cursor()
		for _, t := range levels {
			from, to := histKey(node, t.key, time.Unix(0, 0)), histKey(node, t.key, now.Add(-t.keep))
			for k, _ := c.Seek(from); k != nil && bytes.Compare(k, to) < 0; k, _ = c.Seek(from) {
				if err := c.Delete(); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		s.log.Warn("графики ноды не записаны", "node", node, "err", err)
	}
}

// forgetHistory removes the charts of a deleted node.
func (s *Service) forgetHistory(node string) {
	if s.hist == nil {
		return
	}
	prefix := []byte(node + "/")
	_ = s.hist.Update(func(tx *bolt.Tx) error {
		c := tx.Bucket(histBucket).Cursor()
		for k, _ := c.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, _ = c.Seek(prefix) {
			if err := c.Delete(); err != nil {
				return err
			}
		}
		return nil
	})
}

// CloseHistory closes the file of the charts.
func (s *Service) CloseHistory() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hist == nil {
		return nil
	}
	err := s.hist.Close()
	s.hist = nil
	if err != nil {
		return fmt.Errorf("графики нод: %w", err)
	}
	return nil
}
