package telemetry

import (
	"encoding/json"
	"net/netip"
	"strconv"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/nodeproto"
)

// Where the nodes themselves connect to: windows of five minutes by day,
// and the busiest addresses in the daily history.

var bOut = []byte("out") // day → "unix|node" → OutWindow

// histOut is how many addresses of a window go to the history of the day.
const histOut = 60

// AddOut saves windows of a node. A window comes again as it grows and
// replaces itself; the history gets only what was added.
func (s *Store) AddOut(node string, ws []nodeproto.OutWindow) error {
	if len(ws) == 0 {
		return nil
	}
	if err := s.room(); err != nil {
		return err
	}
	now := s.now()
	return s.db.Update(func(tx *bolt.Tx) error {
		for _, w := range ws {
			w.From = w.From.UTC().Truncate(nodeproto.OutWindowLen)
			if w.From.Before(now.Add(-s.keep)) || w.From.After(now.Add(time.Hour)) {
				continue
			}
			if w.At.Before(w.From) || w.At.After(w.From.Add(nodeproto.OutWindowLen)) {
				w.At = w.From.Add(nodeproto.OutWindowLen)
			}
			w.Peers = cleanPeers(w.Peers)
			b, err := tx.Bucket(bOut).CreateBucketIfNotExists(day(w.From))
			if err != nil {
				return err
			}
			key := []byte(strconv.FormatInt(w.From.Unix(), 10) + "|" + node)
			before := map[string]int{}
			if raw := b.Get(key); raw != nil {
				var old nodeproto.OutWindow
				if json.Unmarshal(raw, &old) == nil {
					if old.At.After(w.At) {
						continue
					}
					for i, p := range old.Peers {
						if i < histOut {
							before[p.IP] = p.N
						}
					}
				}
			}
			raw, err := json.Marshal(w)
			if err != nil {
				return err
			}
			if err := b.Put(key, raw); err != nil {
				return err
			}
			for i, p := range w.Peers {
				if i >= histOut {
					break
				}
				if inc := p.N - before[p.IP]; inc > 0 {
					if err := histAdd(tx, nodeproto.LastIn(w.From, p.S, w.At), node, HistOut, p.IP, portLabel(p.Port), inc); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
}

func portLabel(p int) string {
	if p <= 0 {
		return ""
	}
	return strconv.Itoa(p)
}

func cleanPeers(in []nodeproto.OutPeer) []nodeproto.OutPeer {
	out := make([]nodeproto.OutPeer, 0, min(len(in), nodeproto.MaxOutPeers))
	for _, p := range in {
		a, err := netip.ParseAddr(p.IP)
		if err != nil || p.N < 1 || p.N > 1e7 || p.Port < 0 || p.Port > 65535 || len(out) == nodeproto.MaxOutPeers {
			continue
		}
		p.IP = a.Unmap().String()
		out = append(out, p)
	}
	return out
}

// EachOut calls fn for the addresses the nodes connected to in the windows
// that overlap [from, to], of one node or all; at is when each was last
// seen connected.
func (s *Store) EachOut(from, to time.Time, node string, fn func(node string, at time.Time, p nodeproto.OutPeer)) error {
	return s.db.View(func(tx *bolt.Tx) error {
		first := from.UTC().Add(-nodeproto.OutWindowLen)
		for d := first.Truncate(24 * time.Hour); !d.After(to); d = d.Add(24 * time.Hour) {
			b := tx.Bucket(bOut).Bucket(day(d))
			if b == nil {
				continue
			}
			c := b.Cursor()
			// unix seconds have ten digits until 2286: keys sort by time
			for k, v := c.Seek([]byte(strconv.FormatInt(first.Unix(), 10))); k != nil; k, v = c.Next() {
				ts, n, ok := strings.Cut(string(k), "|")
				sec, err := strconv.ParseInt(ts, 10, 64)
				if !ok || err != nil || node != "" && n != node {
					continue
				}
				if sec > to.Unix() {
					break
				}
				var w nodeproto.OutWindow
				if json.Unmarshal(v, &w) != nil || w.At.Before(from) {
					continue
				}
				for _, p := range w.Peers {
					fn(n, nodeproto.LastIn(w.From, p.S, w.At), p)
				}
			}
		}
		return nil
	})
}

// pruneDays drops the days of a bucket older than the keep period.
func (s *Store) pruneDays(tx *bolt.Tx, bucket []byte) error {
	cut := string(day(s.now().Add(-s.keep)))
	root := tx.Bucket(bucket)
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

// forgetIn drops the "unix|node" rows of a node from a bucket of days.
func forgetIn(tx *bolt.Tx, bucket []byte, node string) error {
	root := tx.Bucket(bucket)
	return root.ForEachBucket(func(name []byte) error {
		b := root.Bucket(name)
		var gone [][]byte
		_ = b.ForEach(func(k, _ []byte) error {
			if strings.HasSuffix(string(k), "|"+node) {
				gone = append(gone, append([]byte(nil), k...))
			}
			return nil
		})
		for _, k := range gone {
			if err := b.Delete(k); err != nil {
				return err
			}
		}
		return nil
	})
}
