package telemetry

import (
	"cmp"
	"encoding/json"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/nodeproto"
)

// GuardRecord is an address in a set of the nftables guard of a node: a ban
// for scanning or SSH brute force (Kind "ban") or a hit of a block list
// (Kind is the list id).
type GuardRecord struct {
	Node  string    `json:"node"`
	Kind  string    `json:"kind"`
	IP    string    `json:"ip"`
	First time.Time `json:"first"`
	Until time.Time `json:"until,omitzero"`
	// Last is the latest hit (the first one when the node does not tell).
	Last time.Time `json:"last,omitzero"`
	// Seen is the last report that had it; Ended is when it left the set
	// before its end (an unban).
	Seen  time.Time `json:"seen"`
	Ended time.Time `json:"ended,omitzero"`
}

var guardKind = regexp.MustCompile(`^[a-z0-9]{1,10}$`)

func guardKey(node, kind, ip string) []byte { return []byte(node + "|" + kind + "|" + ip) }

// End is when the record stops: its end, an early removal, or (for an
// entry without a timeout) when it was last seen.
func (r GuardRecord) End() time.Time {
	if !r.Ended.IsZero() {
		return r.Ended
	}
	if !r.Until.IsZero() {
		return r.Until
	}
	return r.Seen
}

// LastHit is when the address last hit the list (or was banned).
func (r GuardRecord) LastHit() time.Time {
	if r.Last.After(r.First) {
		return r.Last
	}
	return r.First
}

// Active: still in the set.
func (r GuardRecord) Active(now time.Time) bool {
	return r.Ended.IsZero() && (r.Until.After(now) || r.Until.IsZero() && now.Sub(r.Seen) < 2*time.Hour)
}

// SetGuard takes a guard report of a node.
func (s *Store) SetGuard(node string, rep *nodeproto.GuardReport) error {
	if rep == nil {
		return nil
	}
	if err := s.room(); err != nil {
		return err
	}
	now := s.now().UTC()
	s.gw.Lock()
	defer s.gw.Unlock()
	changed := map[string]GuardRecord{}
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bGuard)
		listed := map[string]bool{}
		for i, e := range rep.Entries {
			if i >= 20000 {
				break
			}
			ip, err := netip.ParseAddr(e.IP)
			if err != nil || !guardKind.MatchString(e.Kind) || e.First.After(now.Add(time.Hour)) {
				continue
			}
			k := guardKey(node, e.Kind, ip.Unmap().String())
			listed[string(k)] = true
			var r GuardRecord
			raw := b.Get(k)
			same := raw != nil && json.Unmarshal(raw, &r) == nil && r.Ended.IsZero() &&
				(r.Until.IsZero() || !r.Until.Before(e.First.Add(-time.Minute)))
			if same {
				if e.First.Before(r.First) {
					r.First = e.First
				}
			} else {
				// New, or banned again after the last one ended.
				r = GuardRecord{Node: node, Kind: e.Kind, IP: ip.Unmap().String(), First: e.First.UTC()}
			}
			r.Until, r.Seen = e.Until.UTC(), now
			if last := e.Last.UTC(); last.After(r.Last) && !last.After(now.Add(time.Minute)) {
				r.Last = last
			}
			out, _ := json.Marshal(r)
			if err := b.Put(k, out); err != nil {
				return err
			}
			changed[string(k)] = r
			if err := histGuard(tx, node, r, !same); err != nil {
				return err
			}
		}
		if !rep.Full {
			return nil
		}
		// Anything of this node not in a full report has left its set.
		c := b.Cursor()
		p := []byte(node + "|")
		for k, v := c.Seek(p); k != nil && strings.HasPrefix(string(k), string(p)); k, v = c.Next() {
			if listed[string(k)] {
				continue
			}
			var r GuardRecord
			if json.Unmarshal(v, &r) != nil || !r.Active(now) {
				continue
			}
			r.Ended = now
			out, _ := json.Marshal(r)
			if err := b.Put(append([]byte(nil), k...), out); err != nil {
				return err
			}
			changed[string(k)] = r
		}
		return nil
	})
	if err == nil {
		s.g.apply(changed, nil)
	}
	return err
}

// EachGuard calls fn for the stored guard records of one node or all (in
// no particular order).
func (s *Store) EachGuard(node string, fn func(GuardRecord)) error {
	return s.g.each(s.db, node, fn)
}

// guardMem mirrors the guard bucket in memory. The map, the block lists and
// the bans read every record every few seconds; with ten busy nodes that is
// over a hundred thousand records, and decoding them each time cost far
// more than keeping them. Writers change the bucket and then the mirror,
// one at a time (Store.gw).
type guardMem struct {
	mu     sync.RWMutex
	loaded bool
	recs   map[string]GuardRecord // by key: "node|kind|ip"
}

// each calls fn for the records of one node or all, loading them on first
// use. fn runs under the read lock: it must not write guard records.
func (g *guardMem) each(db *bolt.DB, node string, fn func(GuardRecord)) error {
	g.mu.RLock()
	if !g.loaded {
		g.mu.RUnlock()
		if err := g.load(db); err != nil {
			return err
		}
		g.mu.RLock()
	}
	defer g.mu.RUnlock()
	for _, r := range g.recs {
		if node == "" || r.Node == node {
			fn(r)
		}
	}
	return nil
}

func (g *guardMem) load(db *bolt.DB) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.loaded {
		return nil
	}
	recs := map[string]GuardRecord{}
	err := db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bGuard).ForEach(func(k, v []byte) error {
			var r GuardRecord
			if json.Unmarshal(v, &r) == nil {
				recs[string(k)] = r
			}
			return nil
		})
	})
	if err != nil {
		return err
	}
	g.recs, g.loaded = recs, true
	return nil
}

// apply brings the mirror up to a committed change (nothing to do before
// the first load: it reads the bucket as it is then).
func (g *guardMem) apply(set map[string]GuardRecord, gone []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.loaded {
		return
	}
	for k, r := range set {
		g.recs[k] = r
	}
	for _, k := range gone {
		delete(g.recs, k)
	}
}

// dropNode forgets the records of a node.
func (g *guardMem) dropNode(node string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for k, r := range g.recs {
		if r.Node == node {
			delete(g.recs, k)
		}
	}
}

// pruneGuard deletes the records that ended before the keep period and
// returns their keys.
func (s *Store) pruneGuard(tx *bolt.Tx) ([]string, error) {
	cut := s.now().Add(-s.keep)
	b := tx.Bucket(bGuard)
	var old []string
	_ = b.ForEach(func(k, v []byte) error {
		var r GuardRecord
		if json.Unmarshal(v, &r) != nil || r.End().Before(cut) && r.Seen.Before(cut) {
			old = append(old, string(k))
		}
		return nil
	})
	for _, k := range old {
		if err := b.Delete([]byte(k)); err != nil {
			return nil, err
		}
	}
	return old, nil
}

type ListQuery struct {
	Node string
	// Since: hits that began after it; Kind: one list ("" all).
	Since  time.Time
	Kind   string
	Text   string
	Limit  int
	Offset int
	// OnlyClients keeps the addresses clients came from.
	OnlyClients bool
}

// ListHit is an address that hit a block list.
type ListHit struct {
	GuardRecord
	// Client is set when a client of ours came from there lately.
	Client *ClientHit `json:"client,omitempty"`
	// Passed: the owner has let it through since (the server knows).
	Passed bool `json:"passed,omitempty"`
}

// ListRow sums up one block list.
type ListRow struct {
	ID    string    `json:"id"`
	IPs   int       `json:"ips"`
	Nodes []Count   `json:"nodes"`
	Last  time.Time `json:"last"`
}

type ListReport struct {
	Lists []ListRow `json:"lists"`
	Items []ListHit `json:"items"`
	Total int       `json:"total"`
	// Clients counts the addresses of clients among them.
	Clients int `json:"clients"`
}

// BlockListHits sums up who hit the block lists (bans are left out: they
// are listed with the CrowdSec bans).
func (s *Store) BlockListHits(q ListQuery) (*ListReport, error) {
	if q.Limit <= 0 {
		q.Limit = 300
	}
	text := strings.ToLower(strings.TrimSpace(q.Text))
	rows := map[string]*ListRow{}
	nodes := map[string]map[string]int{}
	rep := &ListReport{Lists: []ListRow{}, Items: []ListHit{}}
	var all []GuardRecord
	ips := map[string]bool{}
	err := s.EachGuard(q.Node, func(r GuardRecord) {
		if r.Kind == nodeproto.GuardBan || r.LastHit().Before(q.Since) {
			return
		}
		row := rows[r.Kind]
		if row == nil {
			row = &ListRow{ID: r.Kind}
			rows[r.Kind] = row
			nodes[r.Kind] = map[string]int{}
		}
		row.IPs++
		nodes[r.Kind][r.Node]++
		if r.LastHit().After(row.Last) {
			row.Last = r.LastHit()
		}
		if (q.Kind != "" && r.Kind != q.Kind) || (text != "" && !strings.Contains(r.IP, text)) {
			return
		}
		all = append(all, r)
		ips[r.IP] = true
	})
	if err != nil {
		return nil, err
	}
	now := s.now()
	hits, err := s.clientsAt(ips, now.Add(-clientDays*24*time.Hour), now)
	if err != nil {
		return nil, err
	}
	mine := map[string]bool{}
	for _, r := range all {
		x := ListHit{GuardRecord: r}
		if h, ok := hits[r.IP]; ok {
			x.Client = &h
			mine[r.IP] = true
		} else if q.OnlyClients {
			continue
		}
		rep.Items = append(rep.Items, x)
	}
	rep.Total, rep.Clients = len(rep.Items), len(mine)
	for id, row := range rows {
		row.Nodes = counts(nodes[id])
		rep.Lists = append(rep.Lists, *row)
	}
	sort.Slice(rep.Lists, func(i, j int) bool {
		if rep.Lists[i].IPs != rep.Lists[j].IPs {
			return rep.Lists[i].IPs > rep.Lists[j].IPs
		}
		return rep.Lists[i].ID < rep.Lists[j].ID
	})
	// Clients lead. The rest of the order keeps rows of one time in place.
	first := func(h ListHit) int {
		if h.Client != nil {
			return 0
		}
		return 1
	}
	slices.SortFunc(rep.Items, func(a, b ListHit) int {
		return cmp.Or(first(a)-first(b), b.LastHit().Compare(a.LastHit()), cmp.Compare(a.Node, b.Node), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.IP, b.IP))
	})
	rep.Items = window(rep.Items, q.Offset, q.Limit)
	return rep, nil
}

// guardDecisions turns guard bans into ban rows for Decisions.
func (s *Store) guardDecisions(node string, fn func(Decision)) error {
	now := s.now()
	return s.EachGuard(node, func(r GuardRecord) {
		if r.Kind != nodeproto.GuardBan {
			return
		}
		d := Decision{
			Decision: nodeproto.Decision{ID: -1, Value: r.IP, Scope: "Ip", Type: "ban", Origin: "nftables", Scenario: GuardScenario, Until: r.Until, Ports: "all"},
			Node:     r.Node, Seen: r.First,
		}
		if !r.Active(now) {
			d.Ended = r.End()
		}
		fn(d)
	})
}

// GuardScenario names guard bans among CrowdSec ones.
const GuardScenario = "nftables/scan-or-ssh"

// Unbanned ends the bans of the addresses a node has just lifted: its
// guard bans and CrowdSec decisions. Block list hits stay.
func (s *Store) Unbanned(node string, ips []string) error {
	if len(ips) == 0 {
		return nil
	}
	now := s.now().UTC()
	want := map[string]bool{}
	for _, v := range ips {
		if a, err := netip.ParseAddr(strings.TrimSpace(v)); err == nil {
			want[a.Unmap().String()] = true
		}
	}
	s.gw.Lock()
	defer s.gw.Unlock()
	changed := map[string]GuardRecord{}
	err := s.db.Update(func(tx *bolt.Tx) error {
		gb := tx.Bucket(bGuard)
		for ip := range want {
			k := guardKey(node, nodeproto.GuardBan, ip)
			var r GuardRecord
			if raw := gb.Get(k); raw == nil || json.Unmarshal(raw, &r) != nil || !r.Active(now) {
				continue
			}
			r.Ended = now
			out, _ := json.Marshal(r)
			if err := gb.Put(k, out); err != nil {
				return err
			}
			changed[string(k)] = r
		}
		db := tx.Bucket(bDecision)
		c := db.Cursor()
		p := []byte(node + "|")
		for k, v := c.Seek(p); k != nil && strings.HasPrefix(string(k), string(p)); k, v = c.Next() {
			var d Decision
			if json.Unmarshal(v, &d) != nil || !d.Ended.IsZero() || !want[d.Value] {
				continue
			}
			d.Ended = now
			out, _ := json.Marshal(d)
			if err := db.Put(append([]byte(nil), k...), out); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.g.apply(changed, nil)
	}
	return err
}
