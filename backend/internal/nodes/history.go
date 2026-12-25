package nodes

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/apperr"
	"mrsmith/internal/nodeproto"
)

// The charts of a node: raw samples for the last hour and averages over a
// minute (a day), ten minutes (a week) and an hour (a month). Every point is
// written to its own bbolt file as it comes, so a restart, an update or a
// crash of the panel does not blank the charts. On disk the finer levels
// live longer than in memory: a stretch picked on a chart is read from there
// (Window). The hours stay for years: they are small, and what traffic a
// server has spent is asked about months later.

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
	keep time.Duration // in memory
	disk time.Duration // in the file
}

// recentKey marks raw samples; tiers average the level before them.
const recentKey = 'r'

var tiers = [...]tier{
	{'m', time.Minute, 24 * time.Hour, 7 * 24 * time.Hour},
	{'t', 10 * time.Minute, 7 * 24 * time.Hour, 30 * 24 * time.Hour},
	{'h', time.Hour, 30 * 24 * time.Hour, LongKeep},
}

// LongKeep is how far back the hours go: about 3 MB a year for a node.
const LongKeep = 3 * 366 * 24 * time.Hour

// rawTier are the samples as they come.
var rawTier = tier{recentKey, 10 * time.Second, recentKeep, 24 * time.Hour}

// levels are all of them, finest first.
var levels = append([]tier{rawTier}, tiers[:]...)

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

// below is the length of the points the averages of a level are made of.
func below(i int) time.Duration {
	if i == 0 {
		return rawTier.step
	}
	return tiers[i-1].step
}

// covered is how many seconds the points have samples for.
func covered(ms []nodeproto.Metrics, step time.Duration) int {
	n := 0
	for _, m := range ms {
		if m.Secs > 0 {
			n += m.Secs
		} else {
			n += int(step / time.Second)
		}
	}
	return n
}

func (l *live) feed(i int, m nodeproto.Metrics, out *[]point) {
	s := &l.tiers[i]
	start := m.At.Truncate(tiers[i].step)
	if len(s.acc) > 0 && !start.Equal(s.start) {
		avg := Average(s.acc)
		avg.At, avg.Secs = s.start, min(covered(s.acc, below(i)), int(tiers[i].step/time.Second))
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
	return append(append([]nodeproto.Metrics{}, l.tiers[i].points...), l.open(i)...)
}

// each calls fn for the points of a level, the unfinished period last.
func (l *live) each(key byte, fn func(*nodeproto.Metrics)) {
	pts, rest := l.recent, []nodeproto.Metrics(nil)
	for i := range tiers {
		if tiers[i].key == key {
			pts, rest = l.tiers[i].points, l.open(i)
		}
	}
	for i := range pts {
		fn(&pts[i])
	}
	for i := range rest {
		fn(&rest[i])
	}
}

// open is the period at hand of a level: what lower levels hold of it so far.
func (l *live) open(i int) (out []nodeproto.Metrics) {
	s := l.tiers[i]
	var part []nodeproto.Metrics
	part = append(part, s.acc...)
	for j := i - 1; j >= 0; j-- {
		if len(l.tiers[j].acc) > 0 {
			avg := Average(l.tiers[j].acc)
			avg.At, avg.Secs = l.tiers[j].start, covered(l.tiers[j].acc, below(j))
			part = append(part, avg)
		}
	}
	// After a pause in the samples a lower level is already in a later period
	// than the one still open above it: each gets its own point.
	step := tiers[i].step
	for lo := 0; lo < len(part); {
		at := part[lo].At.Truncate(step)
		hi := lo + 1
		for hi < len(part) && part[hi].At.Truncate(step).Equal(at) {
			hi++
		}
		cur := Average(part[lo:hi])
		cur.At, cur.Secs = at, min(covered(part[lo:hi], below(i)), int(step/time.Second))
		out = append(out, cur)
		lo = hi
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
	if needsRewrite(db) {
		if db, err = s.rewrite(db, path); err != nil {
			return err
		}
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(histBucket)
		if err != nil {
			return err
		}
		if k, _ := b.Cursor().First(); k == nil {
			return markFormat(tx) // a new file
		}
		return nil
	}); err != nil {
		db.Close()
		return err
	}
	now := s.now()
	remembered := map[string]bool{}
	for _, k := range s.keptAll() {
		remembered[k.ID] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hist = db
	return db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(histBucket)
		c := b.Cursor()
		var gone [][]byte // nodes that were deleted
		for k, _ := c.First(); k != nil; {
			id, _, ok := bytes.Cut(k, []byte("/"))
			node := string(id)
			if l := s.live[node]; ok && l != nil {
				s.loadHistory(tx, node, l, now)
			} else if !remembered[node] {
				gone = append(gone, []byte(node))
			}
			k, _ = c.Seek([]byte(node + "0")) // the byte after "/": the next node
		}
		for _, id := range gone {
			for k, _ := c.Seek(id); k != nil && bytes.HasPrefix(k, id); k, _ = c.Seek(id) {
				if err := c.Delete(); err != nil {
					return err
				}
			}
		}
		for _, l := range s.live {
			l.trim(now)
			l.rebuild()
		}
		return nil
	})
}

// loadHistory reads the points of a node that memory holds; older ones stay
// on disk only.
func (s *Service) loadHistory(tx *bolt.Tx, node string, l *live, now time.Time) {
	c := tx.Bucket(histBucket).Cursor()
	for _, t := range levels {
		end := histKey(node, t.key+1, time.Unix(0, 0))
		for k, v := c.Seek(histKey(node, t.key, now.Add(-t.keep))); k != nil && bytes.Compare(k, end) < 0; k, v = c.Next() {
			var m nodeproto.Metrics
			if unpackPoint(v, &m) != nil {
				continue
			}
			l.load(t.key, m)
		}
	}
}

// rewrite puts the file in order and opens it again.
func (s *Service) rewrite(db *bolt.DB, path string) (*bolt.DB, error) {
	size := func() int64 {
		if info, err := os.Stat(path); err == nil {
			return info.Size() >> 20
		}
		return 0
	}
	was, start := size(), time.Now()
	if err := db.Close(); err != nil {
		return nil, err
	}
	known := func(node string) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.live[node] != nil
	}
	if err := rewriteHistory(path, s.now(), known); err != nil {
		s.log.Warn("история графиков не сжата, остаётся прежний файл", "err", err)
	} else {
		s.log.Info("история графиков сжата", "wasMB", was, "nowMB", size(), "took", time.Since(start).Round(time.Millisecond))
	}
	return bolt.Open(path, 0o600, &bolt.Options{Timeout: 3 * time.Second})
}

// load puts back a point read from the file.
func (l *live) load(level byte, m nodeproto.Metrics) {
	if level == recentKey {
		l.recent = append(l.recent, m)
		if m.At.After(l.lastAt) {
			l.lastAt = m.At
		}
		return
	}
	for i, t := range tiers {
		if t.key == level {
			l.tiers[i].points = append(l.tiers[i].points, m)
		}
	}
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
		b.FillPercent = histFill
		for _, p := range pts {
			raw, err := packPoint(p.m)
			if err != nil {
				return err
			}
			if err := b.Put(histKey(node, p.key, p.m.At), raw); err != nil {
				return err
			}
		}
		c := b.Cursor()
		for _, t := range levels {
			from, to := histKey(node, t.key, time.Unix(0, 0)), histKey(node, t.key, now.Add(-t.disk))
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

// maxWindow is how many points a picked stretch may have.
const maxWindow = 1500

// windowTier is the finest level that still holds the moment from and does
// not give too many points for the stretch.
func windowTier(from, to, now time.Time) tier {
	for _, t := range levels {
		if !from.Before(now.Add(-t.disk)) && to.Sub(from)/t.step <= maxWindow {
			return t
		}
	}
	return levels[len(levels)-1]
}

// Window returns the points of a picked stretch and the seconds between them.
func (s *Service) Window(id string, from, to time.Time) ([]nodeproto.Metrics, int, error) {
	if _, err := s.get(id); err != nil {
		return nil, 0, err
	}
	now := s.now()
	if to.After(now) {
		to = now
	}
	if !from.Before(to) {
		return nil, 0, apperr.Bad("неверный отрезок времени")
	}
	out, step, err := window(s, id, from, to, now, windowTier(from, to, now), unpackPoint,
		func(m *nodeproto.Metrics) nodeproto.Metrics { return *m }, func(m *nodeproto.Metrics) time.Time { return m.At })
	if err != nil {
		return nil, 0, err
	}
	out, step = thin(out, step)
	return out, int(step / time.Second), nil
}

// window reads one level of a node's points, as they are or in short: unpack
// takes one from the file, short one from memory.
func window[T any](s *Service, id string, from, to, now time.Time, t tier, unpack func([]byte, *T) error, short func(*nodeproto.Metrics) T, at func(*T) time.Time) ([]T, time.Duration, error) {
	// A point stands at the start of its period: the one that began just
	// before the stretch belongs to it too.
	lo := from.Add(-t.step)
	out := []T{}
	// What the file may not have yet.
	var mem []T
	s.mu.Lock()
	l, db := s.live[id], s.hist
	if l != nil {
		l.each(t.key, func(m *nodeproto.Metrics) {
			if !m.At.Before(lo) && !m.At.After(to) {
				mem = append(mem, short(m))
			}
		})
	}
	s.mu.Unlock()
	if l == nil {
		return out, t.step, nil
	}
	if db != nil {
		err := db.View(func(tx *bolt.Tx) error {
			c := tx.Bucket(histBucket).Cursor()
			end := histKey(id, t.key, to)
			for k, v := c.Seek(histKey(id, t.key, lo)); k != nil && bytes.Compare(k, end) <= 0; k, v = c.Next() {
				var m T
				if unpack(v, &m) == nil {
					out = append(out, m)
				}
			}
			return nil
		})
		if err != nil && !errors.Is(err, bolt.ErrDatabaseNotOpen) {
			return nil, 0, err
		}
	}
	for i := range mem {
		if len(out) == 0 || at(&mem[i]).After(at(&out[len(out)-1])) {
			out = append(out, mem[i])
		}
	}
	return out, t.step, nil
}

// thin makes averages of points that are too many for a chart: months of
// hours.
func thin(ms []nodeproto.Metrics, step time.Duration) ([]nodeproto.Metrics, time.Duration) {
	k := (len(ms) + maxWindow - 1) / maxWindow
	if k <= 1 {
		return ms, step
	}
	long := time.Duration(k) * step
	out := make([]nodeproto.Metrics, 0, maxWindow+1)
	for lo := 0; lo < len(ms); {
		at := ms[lo].At.Truncate(long)
		hi := lo + 1
		for hi < len(ms) && ms[hi].At.Truncate(long).Equal(at) {
			hi++
		}
		m := Average(ms[lo:hi])
		m.At, m.Secs = at, covered(ms[lo:hi], step)
		out = append(out, m)
		lo = hi
	}
	return out, long
}

// oldest is the time of the first hour kept of any node.
func (s *Service) oldest(ids []string) time.Time {
	var first time.Time
	s.mu.Lock()
	db := s.hist
	for _, id := range ids {
		// Without a file, or in the first hour, memory knows.
		if l := s.live[id]; l != nil && len(l.recent) > 0 && (first.IsZero() || l.recent[0].At.Before(first)) {
			first = l.recent[0].At
		}
	}
	s.mu.Unlock()
	if db == nil {
		return first
	}
	_ = db.View(func(tx *bolt.Tx) error {
		c := tx.Bucket(histBucket).Cursor()
		for _, id := range ids {
			k, _ := c.Seek(histKey(id, 'h', time.Unix(0, 0)))
			if len(k) != len(id)+10 || string(k[:len(id)+2]) != id+"/h" {
				continue
			}
			if at := time.Unix(0, int64(binary.BigEndian.Uint64(k[len(id)+2:]))).UTC(); first.IsZero() || at.Before(first) {
				first = at
			}
		}
		return nil
	})
	return first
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
