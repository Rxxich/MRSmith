// Package telemetry keeps what node agents report about traffic and
// attacks: Xray summaries, Xray errors, CrowdSec decisions and alerts, and
// the sets of the nftables guard. It lives in
// its own bbolt file next to the main database, stores data by day and
// drops old days whole; it never goes into backups.
package telemetry

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/diskfree"
	"mrsmith/internal/nodeproto"
)

var (
	bXray     = []byte("xray")      // day → "unix|node" → XrayWindow, see winpack.go and roll.go
	bXrayErr  = []byte("xray_err")  // node → seq → nodeLine
	bDecision = []byte("decisions") // "node|id" → Decision
	bAlert    = []byte("alerts")    // day → "unix|node|id" → Alert
	bGuard    = []byte("guard")     // "node|kind|ip" → GuardRecord
)

const maxErrPerNode = 1000

type Store struct {
	// Memo is how long the answers to heavy questions are kept at least (0:
	// not at all).
	Memo time.Duration
	memo memo

	db   *bolt.DB
	now  func() time.Time
	keep time.Duration
	mu   sync.Mutex
	// g mirrors the guard records; gw keeps their writers one at a time.
	g  guardMem
	gw sync.Mutex
	ru ruMem
	// tooBig are the hours Roll left as they are.
	tooBig map[string]bool
	// maxSpan: the longest alert stored (ns), so a window read skips the rest.
	maxSpan atomic.Int64

	free     func() (uint64, bool) // room on the disk
	roomMu   sync.Mutex
	roomAt   time.Time
	roomFree uint64
	roomLow  bool
}

// Open opens (or creates) the file; keepDays bounds how long data stays.
func Open(path string, keepDays int) (*Store, error) {
	compact(path)
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: 3 * time.Second, NoFreelistSync: true})
	if err != nil {
		return nil, fmt.Errorf("telemetry: %w", err)
	}
	var span time.Duration
	err = db.Update(func(tx *bolt.Tx) error {
		for _, b := range [][]byte{bXray, bXrayErr, bDecision, bAlert, bGuard, bHistory, bOut, bTorrent} {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return err
			}
		}
		span = findSpan(tx)
		return backfillHistory(tx)
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	if keepDays < 1 {
		keepDays = 7
	}
	st := &Store{db: db, now: time.Now, keep: time.Duration(keepDays) * 24 * time.Hour}
	st.free = func() (uint64, bool) { return diskfree.Of(filepath.Dir(path)) }
	st.maxSpan.Store(int64(span))
	return st, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) KeepDays() int { return int(s.keep / (24 * time.Hour)) }

func day(t time.Time) []byte { return []byte(t.UTC().Format(time.DateOnly)) }

// AddXray saves finished windows of a node. A window sent twice (the agent
// did not get the answer) replaces itself.
func (s *Store) AddXray(node string, ws []nodeproto.XrayWindow) error {
	if len(ws) == 0 {
		return nil
	}
	if err := s.room(); err != nil {
		return err
	}
	oldest := s.now().Add(-s.keep)
	var again []string
	err := s.db.Update(func(tx *bolt.Tx) error {
		again = again[:0]
		root := tx.Bucket(bXray)
		for _, w := range ws {
			if w.From.Before(oldest) || w.From.After(s.now().Add(time.Hour)) {
				continue
			}
			b, err := root.CreateBucketIfNotExists(day(w.From))
			if err != nil {
				return err
			}
			key := strconv.FormatInt(w.From.Unix(), 10) + "|" + node
			resent := b.Get([]byte(key)) != nil
			if err := b.Put([]byte(key), packWindow(&w)); err != nil {
				return err
			}
			if resent {
				again = append(again, key)
				continue
			}
			end := w.From.Add(windowLen)
			for _, c := range w.Conns {
				if err := histAdd(tx, nodeproto.LastIn(w.From, c.S, end), node, HistClient, c.IP, c.User, c.N); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err == nil {
		s.ru.forget(again)
	}
	return err
}

type nodeLine struct {
	nodeproto.LogLine
	Node string `json:"node"`
}

func (s *Store) AddXrayErrors(node string, lines []nodeproto.LogLine) error {
	if len(lines) == 0 {
		return nil
	}
	if err := s.room(); err != nil {
		return err
	}
	now := s.now()
	return s.db.Update(func(tx *bolt.Tx) error {
		b, err := tx.Bucket(bXrayErr).CreateBucketIfNotExists([]byte(node))
		if err != nil {
			return err
		}
		for _, l := range lines {
			l.Level, l.Text = clip(l.Level, 20), clip(l.Text, maxErrText)
			if l.At.After(now.Add(time.Hour)) {
				l.At = now.UTC()
			}
			seq, _ := b.NextSequence()
			k := make([]byte, 8)
			binary.BigEndian.PutUint64(k, seq)
			raw, _ := json.Marshal(nodeLine{LogLine: l, Node: node})
			if err := b.Put(k, raw); err != nil {
				return err
			}
		}
		// keep the newest ones
		over := b.Stats().KeyN - maxErrPerNode
		c := b.Cursor()
		for k, _ := c.First(); k != nil && over > 0; k, _ = c.Next() {
			if err := c.Delete(); err != nil {
				return err
			}
			over--
		}
		return nil
	})
}

type ErrorLine struct {
	nodeproto.LogLine
	Node string `json:"node"`
}

// XrayErrors returns the error lines of one node or all, newest first: those
// with the text and of the level ("": any).
func (s *Store) XrayErrors(node, text, level string, off, limit int) (Page[ErrorLine], error) {
	var out []ErrorLine
	text = strings.ToLower(strings.TrimSpace(text))
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bXrayErr).ForEachBucket(func(name []byte) error {
			if node != "" && string(name) != node {
				return nil
			}
			c := tx.Bucket(bXrayErr).Bucket(name).Cursor()
			for k, v := c.Last(); k != nil; k, v = c.Prev() {
				var l ErrorLine
				if json.Unmarshal(v, &l) == nil && (level == "" || l.Level == level) && (text == "" || strings.Contains(strings.ToLower(l.Text), text)) {
					out = append(out, l)
				}
			}
			return nil
		})
	})
	sortLines(out)
	return PageOf(out, off, limit), err
}

// ClearXrayErrors drops the stored lines of a node ("": of all of them). New
// ones come as before.
func (s *Store) ClearXrayErrors(node string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		root := tx.Bucket(bXrayErr)
		if node != "" {
			if err := root.DeleteBucket([]byte(node)); err != nil && !errors.Is(err, bolt.ErrBucketNotFound) {
				return err
			}
			return nil
		}
		var names [][]byte
		_ = root.ForEachBucket(func(name []byte) error {
			names = append(names, bytes.Clone(name))
			return nil
		})
		for _, n := range names {
			if err := root.DeleteBucket(n); err != nil {
				return err
			}
		}
		return nil
	})
}

// ForgetNode drops what a deleted node reported.
func (s *Store) ForgetNode(node string) error {
	s.gw.Lock()
	defer s.gw.Unlock()
	defer s.g.dropNode(node)
	defer s.memo.clear()
	if err := s.forgetXray(node); err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		if err := tx.Bucket(bXrayErr).DeleteBucket([]byte(node)); err != nil && !errors.Is(err, bolt.ErrBucketNotFound) {
			return err
		}
		p := []byte(node + "|")
		for _, name := range [][]byte{bDecision, bGuard} {
			c := tx.Bucket(name).Cursor()
			for k, _ := c.Seek(p); k != nil && len(k) >= len(p) && string(k[:len(p)]) == string(p); k, _ = c.Seek(p) {
				if err := c.Delete(); err != nil {
					return err
				}
			}
		}
		if err := forgetHistory(tx, node); err != nil {
			return err
		}
		for _, b := range [][]byte{bOut, bTorrent} {
			if err := forgetIn(tx, b, node); err != nil {
				return err
			}
		}
		return forgetAlerts(tx, node)
	})
}

// forgetXray drops the log windows of a node, a day at a time so that the
// reports of others do not wait long.
func (s *Store) forgetXray(node string) error {
	var days [][]byte
	if err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bXray).ForEachBucket(func(name []byte) error {
			days = append(days, append([]byte(nil), name...))
			return nil
		})
	}); err != nil {
		return err
	}
	for _, d := range days {
		if err := s.db.Update(func(tx *bolt.Tx) error {
			b := tx.Bucket(bXray).Bucket(d)
			if b == nil {
				return nil
			}
			var keys [][]byte
			c := b.Cursor()
			for k, _ := c.First(); k != nil; k, _ = c.Next() {
				if _, n, ok := winKey(k); ok && n == node {
					keys = append(keys, append([]byte(nil), k...))
				}
			}
			for _, k := range keys {
				if err := b.Delete(k); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// Prune drops days older than the keep period.
func (s *Store) Prune() error {
	cut := string(day(s.now().Add(-s.keep)))
	s.gw.Lock()
	defer s.gw.Unlock()
	var gone []string
	err := s.db.Update(func(tx *bolt.Tx) error {
		root := tx.Bucket(bXray)
		var old [][]byte
		_ = root.ForEachBucket(func(name []byte) error {
			if string(name) < cut {
				old = append(old, append([]byte(nil), name...))
			}
			return nil
		})
		for _, n := range old {
			if err := root.DeleteBucket(n); err != nil {
				return err
			}
		}
		if err := s.pruneAlerts(tx); err != nil {
			return err
		}
		for _, b := range [][]byte{bOut, bTorrent} {
			if err := s.pruneDays(tx, b); err != nil {
				return err
			}
		}
		var err error
		if gone, err = s.pruneGuard(tx); err != nil {
			return err
		}
		if err := s.pruneHistory(tx); err != nil {
			return err
		}
		return s.pruneDecisions(tx)
	})
	if err == nil {
		s.g.apply(nil, gone)
	}
	return err
}
