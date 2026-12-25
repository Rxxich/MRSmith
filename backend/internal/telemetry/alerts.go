package telemetry

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/nodeproto"
)

// Alert is a CrowdSec alert as the panel keeps it.
type Alert struct {
	nodeproto.Alert
	Node string `json:"node"`
}

func clip(v string, n int) string {
	v = strings.TrimSpace(strings.ToValidUTF8(v, ""))
	if utf8.RuneCountInString(v) <= n {
		return v
	}
	return string([]rune(v)[:n])
}

// validSource accepts an address or a network.
func validSource(v string) (string, bool) {
	if a, err := netip.ParseAddr(v); err == nil {
		return a.Unmap().String(), true
	}
	if p, err := netip.ParsePrefix(v); err == nil {
		return p.Masked().String(), true
	}
	return "", false
}

func cleanAlert(a nodeproto.Alert) (nodeproto.Alert, bool) {
	v, ok := validSource(a.Value)
	if !ok || a.Start.IsZero() {
		return a, false
	}
	a.Value = v
	a.Scenario, a.Scope = clip(a.Scenario, 200), clip(a.Scope, 20)
	a.ASN, a.ASName, a.Country = clip(a.ASN, 16), clip(a.ASName, 120), clip(a.Country, 4)
	a.Decision = clip(a.Decision, 20)
	if a.Lat < -90 || a.Lat > 90 || a.Lon < -180 || a.Lon > 180 {
		a.Lat, a.Lon = 0, 0
	}
	if a.Stop.Before(a.Start) {
		a.Stop = a.Start
	}
	if len(a.Details) > 24 {
		a.Details = a.Details[:24]
	}
	for i := range a.Details {
		d := &a.Details[i]
		d.Key, d.Value = clip(d.Key, 40), clip(d.Value, 160)
	}
	return a, true
}

func alertKey(a nodeproto.Alert, node string) []byte {
	return fmt.Appendf(nil, "%010d|%s|%d", a.Start.Unix(), node, a.ID)
}

// AddAlerts saves alerts of a node. An alert sent again replaces itself.
func (s *Store) AddAlerts(node string, list []nodeproto.Alert) error {
	if len(list) == 0 {
		return nil
	}
	if err := s.room(); err != nil {
		return err
	}
	now := s.now()
	oldest := now.Add(-s.keep)
	return s.db.Update(func(tx *bolt.Tx) error {
		root := tx.Bucket(bAlert)
		for _, a := range list {
			a, ok := cleanAlert(a)
			if !ok || a.Stop.Before(oldest) || a.Start.After(now.Add(time.Hour)) {
				continue
			}
			b, err := root.CreateBucketIfNotExists(day(a.Start))
			if err != nil {
				return err
			}
			raw, err := json.Marshal(Alert{Alert: a, Node: node})
			if err != nil {
				return err
			}
			s.noteSpan(a.Stop.Sub(a.Start))
			resent := b.Get(alertKey(a, node)) != nil
			if err := b.Put(alertKey(a, node), raw); err != nil {
				return err
			}
			if !resent {
				if err := histAdd(tx, a.Stop, node, HistCrowdSec, a.Value, a.Scenario, 1); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// alertSpan is how far before a window an alert that overlaps it can
// start: the longest alert stored, with a margin, at most a day.
func (s *Store) alertSpan() time.Duration {
	return min(24*time.Hour, time.Duration(s.maxSpan.Load())+time.Minute)
}

func (s *Store) noteSpan(d time.Duration) {
	for {
		cur := s.maxSpan.Load()
		if int64(d) <= cur || s.maxSpan.CompareAndSwap(cur, int64(d)) {
			return
		}
	}
}

// findSpan finds the longest stored alert (once, on opening).
func findSpan(tx *bolt.Tx) time.Duration {
	var span time.Duration
	_ = tx.Bucket(bAlert).ForEachBucket(func(name []byte) error {
		return tx.Bucket(bAlert).Bucket(name).ForEach(func(_, v []byte) error {
			var a struct{ Start, Stop time.Time }
			if json.Unmarshal(v, &a) == nil {
				span = max(span, a.Stop.Sub(a.Start))
			}
			return nil
		})
	})
	return span
}

// EachAlert calls fn for the alerts that overlap [from, to], of one node or
// all, oldest first. Long alerts start at most a day before they end.
func (s *Store) EachAlert(from, to time.Time, node string, fn func(Alert)) error {
	return s.db.View(func(tx *bolt.Tx) error {
		root := tx.Bucket(bAlert)
		// Keys begin with the start, so the walk begins as long before from
		// as the longest alert lasted and stops after to, instead of
		// decoding two whole days.
		first := fmt.Appendf(nil, "%010d", from.Add(-s.alertSpan()).Unix())
		for d := from.UTC().Add(-24 * time.Hour).Truncate(24 * time.Hour); !d.After(to); d = d.Add(24 * time.Hour) {
			b := root.Bucket(day(d))
			if b == nil {
				continue
			}
			c := b.Cursor()
			for k, v := c.Seek(first); k != nil; k, v = c.Next() {
				parts := strings.SplitN(string(k), "|", 3)
				if len(parts) != 3 {
					continue
				}
				if start, err := strconv.ParseInt(parts[0], 10, 64); err == nil && start > to.Unix() {
					break
				}
				if node != "" && parts[1] != node {
					continue
				}
				var a Alert
				if json.Unmarshal(v, &a) != nil || a.Stop.Before(from) || a.Start.After(to) {
					continue
				}
				fn(a)
			}
		}
		return nil
	})
}

type AlertQuery struct {
	Node     string
	From, To time.Time
	// Text matches the source, the scenario, the AS name and the details.
	Text  string
	Limit int
	// Offset skips that many of the newest (a page further on).
	Offset int
}

// TimeCount is a count over a stretch of time starting at At.
type TimeCount struct {
	At time.Time `json:"at"`
	N  int       `json:"n"`
}

type AlertReport struct {
	Total int `json:"total"`
	// Events sums the events behind the alerts; Sources counts addresses.
	Events    int         `json:"events"`
	Sources   int         `json:"sources"`
	Banned    int         `json:"banned"`
	Items     []Alert     `json:"items"`
	Scenarios []Count     `json:"scenarios"`
	Nodes     []Count     `json:"nodes"`
	TopIPs    []Count     `json:"topIps"`
	Timeline  []TimeCount `json:"timeline"`
	// Step is the length of one timeline stretch, in seconds.
	Step int `json:"step"`
}

// timelineStep picks a round stretch for about 48 bars.
func timelineStep(span time.Duration) time.Duration {
	for _, st := range []time.Duration{5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour, 3 * time.Hour, 6 * time.Hour} {
		if span/st <= 60 {
			return st
		}
	}
	return 12 * time.Hour
}

func alertMatch(a Alert, text string) bool {
	if text == "" {
		return true
	}
	if strings.Contains(strings.ToLower(a.Value+" "+a.Scenario+" "+a.ASName+" "+a.ASN), text) {
		return true
	}
	for _, d := range a.Details {
		if strings.Contains(strings.ToLower(d.Value), text) {
			return true
		}
	}
	return false
}

// Alerts sums up the alerts of a period, newest first.
func (s *Store) Alerts(q AlertQuery) (*AlertReport, error) {
	if q.Limit <= 0 {
		q.Limit = 200
	}
	text := strings.ToLower(strings.TrimSpace(q.Text))
	step := timelineStep(q.To.Sub(q.From))
	rep := &AlertReport{Items: []Alert{}, Step: int(step.Seconds())}
	scen, nodes, ips := map[string]int{}, map[string]int{}, map[string]int{}
	bars := map[int64]int{}
	err := s.EachAlert(q.From, q.To, q.Node, func(a Alert) {
		if !alertMatch(a, text) {
			return
		}
		rep.Total++
		rep.Events += a.Events
		if a.Decision != "" {
			rep.Banned++
		}
		scen[a.Scenario]++
		nodes[a.Node]++
		ips[a.Value]++
		at := a.Stop
		if at.Before(q.From) {
			at = q.From
		}
		bars[at.Truncate(step).Unix()]++
		rep.Items = append(rep.Items, a)
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(rep.Items, func(i, j int) bool { return rep.Items[i].Stop.After(rep.Items[j].Stop) })
	rep.Items = window(rep.Items, q.Offset, q.Limit)
	rep.Sources = len(ips)
	rep.Scenarios, rep.Nodes, rep.TopIPs = counts(scen), counts(nodes), first(counts(ips), 200)
	for t := q.From.Truncate(step); !t.After(q.To); t = t.Add(step) {
		rep.Timeline = append(rep.Timeline, TimeCount{At: t.UTC(), N: bars[t.Unix()]})
	}
	return rep, nil
}

func (s *Store) pruneAlerts(tx *bolt.Tx) error {
	// An alert is filed under the day it began and may end a day later.
	cut := string(day(s.now().Add(-s.keep - 24*time.Hour)))
	root := tx.Bucket(bAlert)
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

// forgetAlerts drops the alerts of a deleted node.
func forgetAlerts(tx *bolt.Tx, node string) error {
	root := tx.Bucket(bAlert)
	return root.ForEachBucket(func(name []byte) error {
		b := root.Bucket(name)
		var del [][]byte
		_ = b.ForEach(func(k, _ []byte) error {
			if parts := strings.SplitN(string(k), "|", 3); len(parts) == 3 && parts[1] == node {
				del = append(del, append([]byte(nil), k...))
			}
			return nil
		})
		for _, k := range del {
			if err := b.Delete(k); err != nil {
				return err
			}
		}
		return nil
	})
}
