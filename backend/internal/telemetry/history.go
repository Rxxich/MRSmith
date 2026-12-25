package telemetry

import (
	"bytes"
	"encoding/json"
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
	return s.db.View(func(tx *bolt.Tx) error {
		root := tx.Bucket(bHistory)
		for d := from.UTC().Truncate(24 * time.Hour); !d.After(to); d = d.Add(24 * time.Hour) {
			b := root.Bucket(day(d))
			if b == nil {
				continue
			}
			c := b.Cursor()
			p := []byte(node + "|")
			k, v := c.First()
			if node != "" {
				k, v = c.Seek(p)
			}
			for ; k != nil && (node == "" || strings.HasPrefix(string(k), string(p))); k, v = c.Next() {
				parts := strings.SplitN(string(k), "|", 3)
				var r HistRow
				if len(parts) != 3 || json.Unmarshal(v, &r) != nil || r.Last.Before(from) || r.Last.After(to.Add(time.Minute)) {
					continue
				}
				fn(parts[0], parts[1], parts[2], r)
			}
		}
		return nil
	})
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

// askEach: more addresses than this are looked for by going over the clients
// instead. Block lists stop tens of thousands of addresses a day.
const askEach = 500

// clientsAt finds which of the addresses Xray clients came from.
func (s *Store) clientsAt(ips map[string]bool, from, to time.Time) (map[string]ClientHit, error) {
	out := map[string]ClientHit{}
	if len(ips) == 0 {
		return out, nil
	}
	take := func(node, ip string, raw []byte) {
		var r HistRow
		if raw == nil || json.Unmarshal(raw, &r) != nil || r.Last.Before(from) || !r.Last.After(out[ip].Last) {
			return
		}
		out[ip] = ClientHit{User: r.Label, Node: node, Last: r.Last}
	}
	err := s.db.View(func(tx *bolt.Tx) error {
		root := tx.Bucket(bHistory)
		for d := from.UTC().Truncate(24 * time.Hour); !d.After(to); d = d.Add(24 * time.Hour) {
			b := root.Bucket(day(d))
			if b == nil {
				continue
			}
			c := b.Cursor()
			for k, _ := c.First(); k != nil; {
				node, _, _ := strings.Cut(string(k), "|")
				if len(ips) <= askEach {
					for ip := range ips {
						take(node, ip, b.Get(histKey(node, HistClient, ip)))
					}
				} else {
					p := histKey(node, HistClient, "")
					for k, v := c.Seek(p); bytes.HasPrefix(k, p); k, v = c.Next() {
						if ip := k[len(p):]; ips[string(ip)] {
							take(node, string(ip), v)
						}
					}
				}
				k, _ = c.Seek([]byte(node + "}")) // the byte after "|": the next node
			}
		}
		return nil
	})
	return out, err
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
	return tx.Bucket(bXray).ForEachBucket(func(name []byte) error {
		return tx.Bucket(bXray).Bucket(name).ForEach(func(k, v []byte) error {
			ts, node, ok := strings.Cut(string(k), "|")
			var w nodeproto.XrayWindow
			if !ok || json.Unmarshal(v, &w) != nil {
				return nil
			}
			_ = ts
			end := w.From.Add(windowLen)
			for _, c := range w.Conns {
				if err := histAdd(tx, nodeproto.LastIn(w.From, c.S, end), node, HistClient, c.IP, c.User, c.N); err != nil {
					return err
				}
			}
			return nil
		})
	})
}
