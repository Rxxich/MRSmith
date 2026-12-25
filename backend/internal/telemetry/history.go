package telemetry

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/nodeproto"
)

// History keeps, per day, who reached the nodes: one row per node, kind
// and address, with a count and the last time. Raw records stay for the
// telemetry days (a week); these rows stay for HistoryDays, so the map can
// show a month without keeping every event.
const HistoryDays = 30

// History kinds: what reached a node, and what it reached itself.
const (
	HistCrowdSec = "crowdsec" // CrowdSec alerts
	HistGuard    = "guard"    // nftables bans (scan, SSH brute force)
	HistList     = "list"     // block list addresses that knocked
	HistClient   = "client"   // Xray clients
	HistOut      = "out"      // addresses the node connected to
)

var (
	bHistory      = []byte("history") // day → "node|kind|ip" → HistRow
	backfilledKey = []byte("backfilled")
)

// HistRow is an address on a day. N counts alerts, bans or connections; a
// block list hit counts once a day (the node does not count its packets).
type HistRow struct {
	N     int       `json:"n"`
	Label string    `json:"l,omitempty"` // scenario, block list or client
	Last  time.Time `json:"t"`
}

func histKey(node, kind, ip string) []byte { return []byte(node + "|" + kind + "|" + ip) }

// histAdd adds to a row: inc events (0 only refreshes the last time).
func histAdd(tx *bolt.Tx, at time.Time, node, kind, ip, label string, inc int) error {
	b, err := tx.Bucket(bHistory).CreateBucketIfNotExists(day(at))
	if err != nil {
		return err
	}
	k := histKey(node, kind, ip)
	var r HistRow
	if raw := b.Get(k); raw != nil {
		_ = json.Unmarshal(raw, &r)
	} else if inc == 0 {
		inc = 1 // the first sight of the day counts
	}
	r.N += inc
	if label != "" {
		r.Label = label
	}
	if at.After(r.Last) {
		r.Last = at.UTC()
	}
	raw, _ := json.Marshal(r)
	return b.Put(k, raw)
}

// EachHistory calls fn for the rows of the days in [from, to], of one node or all.
func (s *Store) EachHistory(from, to time.Time, node string, fn func(node, kind, ip string, r HistRow)) error {
	return s.eachHistory(from, to, node, "", fn)
}

// eachHistory: kind "" is all of them.
func (s *Store) eachHistory(from, to time.Time, node, kind string, fn func(node, kind, ip string, r HistRow)) error {
	late := to.Add(time.Minute)
	labels := map[string]string{} // each label once
	return s.db.View(func(tx *bolt.Tx) error {
		root := tx.Bucket(bHistory)
		for d := from.UTC().Truncate(24 * time.Hour); !d.After(to); d = d.Add(24 * time.Hour) {
			b := root.Bucket(day(d))
			if b == nil {
				continue
			}
			c := b.Cursor()
			k, v := c.First()
			if node != "" {
				k, v = c.Seek([]byte(node + "|"))
			}
			for k != nil {
				of, rest, ok := bytes.Cut(k, []byte("|"))
				if node != "" && string(of) != node {
					break
				}
				what, ip, ok2 := bytes.Cut(rest, []byte("|"))
				if kind != "" && string(what) != kind {
					// Kinds sort within a node: go to this one, or past the node.
					next := histKey(string(of), kind, "")
					if bytes.Compare(next, k) <= 0 {
						next = append(bytes.Clone(of), '|'+1)
					}
					k, v = c.Seek(next)
					continue
				}
				var r HistRow
				if ok && ok2 && readHist(v, &r, labels) && !r.Last.Before(from) && !r.Last.After(late) {
					fn(string(of), string(what), string(ip), r)
				}
				k, v = c.Next()
			}
		}
		return nil
	})
}

// readHist reads a row the way histAdd writes it. A month of a busy fleet
// is millions of rows, and json.Unmarshal takes many times as long; it gets
// what looks different.
func readHist(v []byte, r *HistRow, labels map[string]string) bool {
	if rest, ok := bytes.CutPrefix(v, []byte(`{"n":`)); ok {
		n, i := 0, 0
		for ; i < len(rest) && i < 15 && rest[i] >= '0' && rest[i] <= '9'; i++ {
			n = n*10 + int(rest[i]-'0')
		}
		num, rest := i > 0, rest[i:]
		var label []byte
		if l, ok := bytes.CutPrefix(rest, []byte(`,"l":"`)); ok {
			end := bytes.IndexByte(l, '"')
			if end < 0 || bytes.IndexByte(l[:end], '\\') >= 0 {
				return json.Unmarshal(v, r) == nil
			}
			label, rest = l[:end], l[end+1:]
		}
		at, ok := bytes.CutPrefix(rest, []byte(`,"t":"`))
		at, ok2 := bytes.CutSuffix(at, []byte(`"}`))
		if num && ok && ok2 && r.Last.UnmarshalText(at) == nil {
			r.N = n
			if len(label) > 0 {
				l, ok := labels[string(label)]
				if !ok {
					l = string(label)
					labels[l] = l
				}
				r.Label = l
			}
			return true
		}
	}
	*r = HistRow{}
	return json.Unmarshal(v, r) == nil
}

// clientDays: an address counts as a client's for so long after the last
// connection; later it may well be somebody else's.
const clientDays = 7

// ClientHit is the client last seen at an address.
type ClientHit struct {
	User string    `json:"user"`
	Node string    `json:"node"`
	Last time.Time `json:"last"`
}

// clients tells which addresses Xray clients came from over the client days.
// The answer is shared: nobody may change it.
func (s *Store) clients() (map[string]ClientHit, error) {
	return remember(s, "clients", func() (map[string]ClientHit, error) {
		now := s.now()
		from := now.Add(-clientDays * 24 * time.Hour)
		out := map[string]ClientHit{}
		return out, s.eachHistory(from, now, "", HistClient, func(node, _, ip string, r HistRow) {
			if r.Last.After(out[ip].Last) {
				out[ip] = ClientHit{User: r.Label, Node: node, Last: r.Last}
			}
		})
	})
}

func (s *Store) pruneHistory(tx *bolt.Tx) error {
	cut := string(day(s.now().Add(-HistoryDays * 24 * time.Hour)))
	root := tx.Bucket(bHistory)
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
	return nil
}

func forgetHistory(tx *bolt.Tx, node string) error {
	p := []byte(node + "|")
	return tx.Bucket(bHistory).ForEachBucket(func(name []byte) error {
		c := tx.Bucket(bHistory).Bucket(name).Cursor()
		for k, _ := c.Seek(p); k != nil && strings.HasPrefix(string(k), string(p)); k, _ = c.Seek(p) {
			if err := c.Delete(); err != nil {
				return err
			}
		}
		return nil
	})
}

// histGuard records a guard entry: a ban counts when it is made, a block
// list address once a day.
func histGuard(tx *bolt.Tx, node string, r GuardRecord, newBan bool) error {
	if r.Kind == nodeproto.GuardBan {
		inc := 0
		if newBan {
			inc = 1
		}
		return histAdd(tx, r.First, node, HistGuard, r.IP, GuardScenario, inc)
	}
	return histAdd(tx, r.LastHit(), node, HistList, r.IP, r.Kind, 0)
}

// backfillHistory fills an empty history from the raw records once (a panel
// updated to keep history starts with the week it has).
func backfillHistory(tx *bolt.Tx) error {
	root := tx.Bucket(bHistory)
	if root.Get(backfilledKey) != nil {
		return nil
	}
	if err := root.Put(backfilledKey, []byte("1")); err != nil {
		return err
	}
	if err := tx.Bucket(bAlert).ForEachBucket(func(name []byte) error {
		return tx.Bucket(bAlert).Bucket(name).ForEach(func(k, v []byte) error {
			var a Alert
			if json.Unmarshal(v, &a) != nil || a.Node == "" {
				return nil
			}
			return histAdd(tx, a.Stop, a.Node, HistCrowdSec, a.Value, a.Scenario, 1)
		})
	}); err != nil {
		return err
	}
	if err := tx.Bucket(bGuard).ForEach(func(k, v []byte) error {
		var r GuardRecord
		if json.Unmarshal(v, &r) != nil || r.Node == "" {
			return nil
		}
		return histGuard(tx, r.Node, r, true)
	}); err != nil {
		return err
	}
	rd := newWinReader()
	rd.noDests = true
	return tx.Bucket(bXray).ForEachBucket(func(name []byte) error {
		return tx.Bucket(bXray).Bucket(name).ForEach(func(k, v []byte) error {
			ts, node, ok := strings.Cut(string(k), "|")
			sec, err := strconv.ParseInt(ts, 10, 64)
			if !ok || err != nil {
				return nil
			}
			w, err := rd.read(v)
			if err != nil {
				return nil
			}
			from := time.Unix(sec, 0).UTC()
			for _, c := range w.conns {
				at := nodeproto.LastIn(from, c.s, from.Add(windowLen))
				if err := histAdd(tx, at, node, HistClient, rd.ips.list[c.ip], rd.users.list[c.user], c.n); err != nil {
					return err
				}
			}
			return nil
		})
	})
}
