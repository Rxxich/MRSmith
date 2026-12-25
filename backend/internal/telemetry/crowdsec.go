package telemetry

import (
	"cmp"
	"encoding/json"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/nodeproto"
)

// Decision is a ban as the panel saw it.
type Decision struct {
	nodeproto.Decision
	Node string    `json:"node"`
	Seen time.Time `json:"seen"`
	// Ended is when the ban was lifted or expired; zero while active.
	Ended time.Time `json:"ended,omitzero"`
	// Client: an Xray client came from this address lately. Not stored.
	Client *ClientHit `json:"client,omitempty"`
}

func decisionKey(node string, id int64) []byte {
	return []byte(node + "|" + strconv.FormatInt(id, 10))
}

// SetDecisions replaces the active bans of a node: new ones are added,
// missing ones are marked as ended.
func (s *Store) SetDecisions(node string, active []nodeproto.Decision) error {
	if err := s.room(); err != nil {
		return err
	}
	now := s.now().UTC()
	active = cleanDecisions(active)
	seen := map[string]bool{}
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bDecision)
		for _, d := range active {
			k := decisionKey(node, d.ID)
			seen[string(k)] = true
			var cur Decision
			if raw := b.Get(k); raw != nil && json.Unmarshal(raw, &cur) == nil && cur.Ended.IsZero() {
				if cur.Decision == d {
					continue
				}
				cur.Decision = d
			} else {
				cur = Decision{Decision: d, Node: node, Seen: now}
			}
			raw, _ := json.Marshal(cur)
			if err := b.Put(k, raw); err != nil {
				return err
			}
		}
		c := b.Cursor()
		p := []byte(node + "|")
		for k, v := c.Seek(p); k != nil && strings.HasPrefix(string(k), string(p)); k, v = c.Next() {
			if seen[string(k)] {
				continue
			}
			var d Decision
			if json.Unmarshal(v, &d) != nil || !d.Ended.IsZero() {
				continue
			}
			d.Ended = now
			if d.Until.Before(now) {
				d.Ended = d.Until
			}
			raw, _ := json.Marshal(d)
			if err := b.Put(append([]byte(nil), k...), raw); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) pruneDecisions(tx *bolt.Tx) error {
	cut := s.now().Add(-s.keep)
	b := tx.Bucket(bDecision)
	var old [][]byte
	_ = b.ForEach(func(k, v []byte) error {
		var d Decision
		if json.Unmarshal(v, &d) != nil || (!d.Ended.IsZero() && d.Ended.Before(cut)) {
			old = append(old, append([]byte(nil), k...))
		}
		return nil
	})
	for _, k := range old {
		if err := b.Delete(k); err != nil {
			return err
		}
	}
	return nil
}

type DecisionQuery struct {
	Node string
	// Since includes ended bans seen after it; zero shows active ones only.
	Since  time.Time
	Text   string
	Limit  int
	Offset int
	// OnlyClients keeps the bans of addresses clients came from.
	OnlyClients bool
}

type Count struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type DecisionReport struct {
	Active int `json:"active"`
	// Clients counts the active bans that hit a client.
	Clients   int        `json:"clients"`
	Total     int        `json:"total"`
	Items     []Decision `json:"items"`
	Scenarios []Count    `json:"scenarios"`
	Nodes     []Count    `json:"nodes"`
}

// Decisions lists bans, newest first, with counts by scenario and node.
// Bans of the nftables guard come along (Origin "nftables").
func (s *Store) Decisions(q DecisionQuery) (*DecisionReport, error) {
	if q.Limit <= 0 {
		q.Limit = 200
	}
	now := s.now()
	text := strings.ToLower(strings.TrimSpace(q.Text))
	rep := &DecisionReport{Items: []Decision{}}
	scen, nodes := map[string]int{}, map[string]int{}
	var all []Decision
	add := func(d Decision) {
		if q.Node != "" && d.Node != q.Node {
			return
		}
		active := d.Ended.IsZero() && d.Until.After(now)
		if !active && (q.Since.IsZero() || d.Seen.Before(q.Since)) {
			return
		}
		if text != "" && !strings.Contains(strings.ToLower(d.Value+" "+d.Scenario), text) {
			return
		}
		if !active && d.Ended.IsZero() {
			d.Ended = d.Until
		}
		all = append(all, d)
	}
	if err := s.guardDecisions(q.Node, add); err != nil {
		return nil, err
	}
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bDecision).ForEach(func(k, v []byte) error {
			var d Decision
			if json.Unmarshal(v, &d) == nil {
				add(d)
			}
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	ips := map[string]bool{}
	for _, d := range all {
		ips[d.Value] = true
	}
	hits, err := s.clientsAt(ips, now.Add(-clientDays*24*time.Hour), now)
	if err != nil {
		return nil, err
	}
	for _, d := range all {
		if h, ok := hits[d.Value]; ok {
			d.Client = &h
			if d.Ended.IsZero() {
				rep.Clients++
			}
		} else if q.OnlyClients {
			continue
		}
		if d.Ended.IsZero() {
			rep.Active++
		}
		rep.Total++
		scen[d.Scenario]++
		nodes[d.Node]++
		rep.Items = append(rep.Items, d)
	}
	// Among the bans in force those that hold clients lead.
	first := func(d Decision) int {
		if q.Since.IsZero() && d.Client != nil {
			return 0
		}
		return 1
	}
	// Bans read together have one time: without the rest of the order they
	// would change places with every look.
	slices.SortFunc(rep.Items, func(a, b Decision) int {
		return cmp.Or(first(a)-first(b), b.Seen.Compare(a.Seen), cmp.Compare(a.Node, b.Node), cmp.Compare(a.Value, b.Value), cmp.Compare(a.ID, b.ID))
	})
	rep.Items = window(rep.Items, q.Offset, q.Limit)
	rep.Scenarios, rep.Nodes = counts(scen), counts(nodes)
	return rep, nil
}

// Counts lists a tally, biggest first.
func Counts(m map[string]int) []Count { return counts(m) }

func counts(m map[string]int) []Count {
	out := make([]Count, 0, len(m))
	for k, n := range m {
		out = append(out, Count{k, n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	return out
}
