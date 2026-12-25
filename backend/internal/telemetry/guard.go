package telemetry

import (
	"cmp"
	"encoding/json"
	"net/netip"
	"regexp"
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

// EachGuard calls fn for the stored guard records of one node or all that
// were hit since then (in no particular order).
func (s *Store) EachGuard(node string, since time.Time, fn func(GuardRecord)) error {
	least := guardTime(since)
	return s.g.each(s.db, node, func(node string, a guardAddr, t guardTimes) {
		if t.hit() >= least {
			fn(t.record(node, a))
		}
	})
}

// guardMem mirrors the guard bucket in memory. The map, the block lists and
// the bans read every record every few seconds; with ten busy nodes that is
// over a hundred thousand records, and decoding them each time cost far
// more than keeping them. Writers change the bucket and then the mirror,
// one at a time (Store.gw).
type guardMem struct {
	mu     sync.RWMutex
	loaded bool
	nodes  map[string]map[guardAddr]guardTimes
	kinds  map[string]string // each kind once
}

// guardAddr and guardTimes are a GuardRecord in a quarter of the room: with
// thirty nodes there are hundreds of thousands. Times are Unix nanoseconds,
// 0 is none.
type guardAddr struct{ kind, ip string }

type guardTimes struct{ first, until, last, seen, ended int64 }

func guardTime(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

func (t guardTimes) hit() int64 { return max(t.first, t.last) }

func (t guardTimes) record(node string, a guardAddr) GuardRecord {
	at := func(n int64) time.Time {
		if n == 0 {
			return time.Time{}
		}
		return time.Unix(0, n).UTC()
	}
	return GuardRecord{Node: node, Kind: a.kind, IP: a.ip, First: at(t.first), Until: at(t.until), Last: at(t.last), Seen: at(t.seen), Ended: at(t.ended)}
}

// each calls fn for the records of one node or all, loading them on first
// use. fn runs under the read lock: it must not write guard records.
func (g *guardMem) each(db *bolt.DB, node string, fn func(string, guardAddr, guardTimes)) error {
	g.mu.RLock()
	if !g.loaded {
		g.mu.RUnlock()
		if err := g.load(db); err != nil {
			return err
		}
		g.mu.RLock()
	}
	defer g.mu.RUnlock()
	for id, recs := range g.nodes {
		if node != "" && id != node {
			continue
		}
		for a, t := range recs {
			fn(id, a, t)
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
	g.nodes, g.kinds = map[string]map[guardAddr]guardTimes{}, map[string]string{}
	err := db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bGuard).ForEach(func(k, v []byte) error {
			var r GuardRecord
			if json.Unmarshal(v, &r) == nil {
				g.put(string(k), r)
			}
			return nil
		})
	})
	g.loaded = err == nil
	return err
}

// split takes a key of the bucket apart.
func (g *guardMem) split(key string) (node string, a guardAddr) {
	node, rest, _ := strings.Cut(key, "|")
	kind, ip, _ := strings.Cut(rest, "|")
	if known, ok := g.kinds[kind]; ok {
		return node, guardAddr{known, ip}
	}
	kind = strings.Clone(kind)
	g.kinds[kind] = kind
	return node, guardAddr{kind, ip}
}

func (g *guardMem) put(key string, r GuardRecord) {
	node, a := g.split(key)
	recs := g.nodes[node]
	if recs == nil {
		recs = map[guardAddr]guardTimes{}
		g.nodes[strings.Clone(node)] = recs
	}
	a.ip = strings.Clone(a.ip) // not the whole key
	recs[a] = guardTimes{guardTime(r.First), guardTime(r.Until), guardTime(r.Last), guardTime(r.Seen), guardTime(r.Ended)}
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
		g.put(k, r)
	}
	for _, k := range gone {
		node, a := g.split(k)
		delete(g.nodes[node], a)
	}
}

// dropNode forgets the records of a node.
func (g *guardMem) dropNode(node string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.nodes, node)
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
	hits, err := s.clients()
	if err != nil {
		return nil, err
	}
	rows := map[string]*ListRow{}
	nodes := map[string]map[string]int{}
	rep := &ListReport{Lists: []ListRow{}}
	type hit struct {
		node string
		guardAddr
		guardTimes
		client bool
	}
	// Clients lead. The rest of the order keeps rows of one time in place.
	top := newTop(q.Offset+q.Limit, func(a, b hit) int {
		if a.client != b.client {
			if a.client {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(b.hit(), a.hit()), cmp.Compare(a.node, b.node), cmp.Compare(a.kind, b.kind), cmp.Compare(a.ip, b.ip))
	})
	mine := map[string]bool{}
	since := guardTime(q.Since)
	err = s.g.each(s.db, q.Node, func(node string, a guardAddr, t guardTimes) {
		if a.kind == nodeproto.GuardBan || t.hit() < since {
			return
		}
		row := rows[a.kind]
		if row == nil {
			row = &ListRow{ID: a.kind}
			rows[a.kind] = row
			nodes[a.kind] = map[string]int{}
		}
		row.IPs++
		nodes[a.kind][node]++
		if at := t.hit(); row.Last.IsZero() || at > row.Last.UnixNano() {
			row.Last = time.Unix(0, at).UTC()
		}
		if (q.Kind != "" && a.kind != q.Kind) || (text != "" && !strings.Contains(a.ip, text)) {
			return
		}
		_, client := hits[a.ip]
		if client {
			mine[a.ip] = true
		} else if q.OnlyClients {
			return
		}
		rep.Total++
		top.add(hit{node, a, t, client})
	})
	if err != nil {
		return nil, err
	}
	rep.Clients = len(mine)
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
	page := window(top.sorted(), q.Offset, q.Limit)
	rep.Items = make([]ListHit, 0, len(page))
	for _, h := range page {
		x := ListHit{GuardRecord: h.record(h.node, h.guardAddr)}
		if h.client {
			c := hits[h.ip]
			x.Client = &c
		}
		rep.Items = append(rep.Items, x)
	}
	return rep, nil
}

// guardDecisions turns guard bans into ban rows for Decisions.
func (s *Store) guardDecisions(node string, fn func(Decision)) error {
	now := s.now()
	return s.g.each(s.db, node, func(node string, a guardAddr, t guardTimes) {
		if a.kind != nodeproto.GuardBan {
			return
		}
		r := t.record(node, a)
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
