package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// The guard is the nftables table of remnanode-tools (modules/protect.sh
// and blocklists.sh). The agent only reads it: counters of dropped packets,
// the sets of banned addresses (ban4/ban6) and of addresses that hit a block
// list (hit_<list>_4/6, kept for a day).
const (
	defaultGuardTable = "inet remnanode_tools"
	guardPollEvery    = time.Minute
	// Under an attack the sets hold tens of thousands of addresses and take
	// long to read: the pause grows to keep it near one percent of a core.
	guardPollMax    = 5 * time.Minute
	guardPollShare  = 100
	guardFullEvery  = 30 * time.Minute
	maxGuardEntries = 5000
	// An entry whose end moved less than this is not sent again.
	guardSlack = 90 * time.Second
)

var (
	guardTableRe = regexp.MustCompile(`^(inet|ip|ip6) ([A-Za-z0-9_]{1,64})$`)
	listIDRe     = regexp.MustCompile(`^c_bl_([a-z0-9]{1,10})$`)
)

func checkGuardTable(t string) error {
	if t == "" || t == "off" || guardTableRe.MatchString(t) {
		return nil
	}
	return fmt.Errorf("guard_table %q: ожидается вида \"inet remnanode_tools\" или off", t)
}

type guard struct {
	family, table string
	off           bool
	// candidates are tried in turn when no table is named: the agent's own
	// protection, then that of remnanode-tools.
	candidates [][2]string
	nft        func(ctx context.Context, args ...string) ([]byte, error)
	now        func() time.Time

	prev   map[string]uint64 // counter packets at prevAt
	prevAt time.Time

	status   nodeproto.GuardStatus
	lists    []string
	current  map[string]nodeproto.GuardEntry // "kind|ip" → entry, from the last poll
	polledAt time.Time
	pause    time.Duration        // until the next poll
	known    map[string]time.Time // "kind|ip" → end the panel has
	lastFull time.Time
	tryFull  bool // the last report was meant to be full
}

func newGuard(cfg *Config, now func() time.Time) *guard {
	g := &guard{now: now, nft: runNft, known: map[string]time.Time{}}
	t := cfg.GuardTable
	if t == "" {
		for _, c := range []string{nodeproto.ManagedTable, defaultGuardTable} {
			if m := guardTableRe.FindStringSubmatch(c); m != nil {
				g.candidates = append(g.candidates, [2]string{m[1], m[2]})
			}
		}
		g.family, g.table = g.candidates[0][0], g.candidates[0][1]
		return g
	}
	if t == "off" {
		g.off = true
		return g
	}
	m := guardTableRe.FindStringSubmatch(t)
	if m == nil {
		g.off = true
		return g
	}
	g.family, g.table = m[1], m[2]
	return g
}

func runNft(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return stdoutOf(ctx, "nft", args...)
}

func (g *guard) name() string { return g.family + " " + g.table }

// nftDoc is the JSON nft prints: a list of objects, one key each.
type nftDoc struct {
	Nftables []struct {
		Counter *struct {
			Name    string `json:"name"`
			Packets uint64 `json:"packets"`
		} `json:"counter"`
		Set *struct {
			Name    string            `json:"name"`
			Timeout int64             `json:"timeout"`
			Elem    []json.RawMessage `json:"elem"`
		} `json:"set"`
	} `json:"nftables"`
}

// rates reads the counters and returns packets per second since the last
// call (nil the first time and without the table).
func (g *guard) rates(ctx context.Context) map[string]float64 {
	if g.off {
		return nil
	}
	now := g.now()
	out, err := g.nft(ctx, "-j", "list", "counters", "table", g.family, g.table)
	if err != nil && len(g.candidates) > 1 {
		for _, c := range g.candidates {
			if c[0] == g.family && c[1] == g.table {
				continue
			}
			if o, e := g.nft(ctx, "-j", "list", "counters", "table", c[0], c[1]); e == nil {
				g.family, g.table, g.prev = c[0], c[1], nil
				out, err = o, nil
				break
			}
		}
	}
	if err != nil {
		g.prev = nil
		g.lists = nil
		if _, lookErr := exec.LookPath("nft"); lookErr != nil {
			g.status = nodeproto.GuardStatus{Note: "nftables не установлен"}
		} else {
			g.status = nodeproto.GuardStatus{Note: "защита nftables не включена"}
		}
		return nil
	}
	var doc nftDoc
	if err := json.Unmarshal(out, &doc); err != nil {
		g.status = nodeproto.GuardStatus{Note: "ответ nft не разобран"}
		return nil
	}
	cur := map[string]uint64{}
	var lists []string
	for _, o := range doc.Nftables {
		if o.Counter == nil {
			continue
		}
		cur[o.Counter.Name] = o.Counter.Packets
		if m := listIDRe.FindStringSubmatch(o.Counter.Name); m != nil {
			lists = append(lists, m[1])
		}
	}
	sort.Strings(lists)
	g.lists = lists
	g.status = nodeproto.GuardStatus{Table: g.name(), Lists: lists}
	var res map[string]float64
	if g.prev != nil {
		if dt := now.Sub(g.prevAt).Seconds(); dt > 0 {
			res = map[string]float64{}
			for k, v := range cur {
				p, ok := g.prev[k]
				if !ok || v < p { // a new counter or the table was made again
					continue
				}
				res[k] = round1(float64(v-p) / dt)
			}
		}
	}
	g.prev, g.prevAt = cur, now
	return res
}

// poll reads the ban and hit sets, at most once a minute.
func (g *guard) poll(ctx context.Context) {
	if g.off || g.status.Table == "" {
		g.current = nil
		return
	}
	now := g.now()
	if g.current != nil && now.Sub(g.polledAt) < g.pause {
		return
	}
	start := time.Now()
	cur := map[string]nodeproto.GuardEntry{}
	read := func(set, kind string) {
		out, err := g.nft(ctx, "-j", "list", "set", g.family, g.table, set)
		if err != nil {
			// Not there, or nft did not answer: a failure is no reason to say
			// that the bans were lifted.
			six := strings.HasSuffix(set, "6")
			for k, e := range g.current {
				if e.Kind == kind && strings.Contains(e.IP, ":") == six && (e.Until.IsZero() || e.Until.After(now)) {
					cur[k] = e
				}
			}
			return
		}
		for _, e := range parseSetElems(out, now) {
			e.Kind = kind
			cur[kind+"|"+e.IP] = e
		}
	}
	read("ban4", nodeproto.GuardBan)
	read("ban6", nodeproto.GuardBan)
	for _, id := range g.lists {
		read("hit_"+id+"_4", id)
		read("hit_"+id+"_6", id)
	}
	g.current, g.polledAt = cur, now
	g.pause = min(max(time.Since(start)*guardPollShare, guardPollEvery), guardPollMax)
	// What left the sets is news again when it comes back.
	for k := range g.known {
		if _, ok := cur[k]; !ok {
			delete(g.known, k)
		}
	}
}

// parseSetElems reads the elements of a set with timeouts. The timeout
// minus the time left is when the element was last put: the first time for
// sets filled with "add" (bans, remnanode-tools), the latest hit for the
// hit sets of the agent's table, which "update" renews. The panel keeps the
// earliest First it got, so both come out right.
func parseSetElems(raw []byte, now time.Time) []nodeproto.GuardEntry {
	var doc nftDoc
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	var out []nodeproto.GuardEntry
	for _, o := range doc.Nftables {
		if o.Set == nil {
			continue
		}
		for _, rawElem := range o.Set.Elem {
			var val string
			var timeout, expires int64
			if json.Unmarshal(rawElem, &val) != nil {
				var obj struct {
					Elem struct {
						Val     json.RawMessage `json:"val"`
						Timeout int64           `json:"timeout"`
						Expires int64           `json:"expires"`
					} `json:"elem"`
				}
				if json.Unmarshal(rawElem, &obj) != nil || json.Unmarshal(obj.Elem.Val, &val) != nil {
					continue
				}
				timeout, expires = obj.Elem.Timeout, obj.Elem.Expires
			}
			a, err := netip.ParseAddr(val)
			if err != nil {
				continue
			}
			if timeout == 0 {
				timeout = o.Set.Timeout
			}
			e := nodeproto.GuardEntry{IP: a.Unmap().String(), First: now.UTC().Truncate(time.Second)}
			if expires > 0 {
				e.Until = now.Add(time.Duration(expires) * time.Second).UTC().Truncate(time.Second)
				if timeout >= expires {
					e.First = now.Add(-time.Duration(timeout-expires) * time.Second).UTC().Truncate(time.Second)
				}
			}
			e.Last = e.First
			out = append(out, e)
		}
	}
	return out
}

// report returns entries the panel has not got (or all of them every half
// hour).
func (g *guard) report() *nodeproto.GuardReport {
	if g.current == nil {
		return nil
	}
	now := g.now()
	full := now.Sub(g.lastFull) >= guardFullEvery
	g.tryFull = full
	var list []nodeproto.GuardEntry
	for k, e := range g.current {
		if !full {
			if until, ok := g.known[k]; ok && absDur(until.Sub(e.Until)) < guardSlack {
				continue
			}
		}
		list = append(list, e)
	}
	if !full && len(list) == 0 {
		return nil
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].First.Equal(list[j].First) {
			return list[i].First.After(list[j].First)
		}
		return list[i].Kind+list[i].IP < list[j].Kind+list[j].IP
	})
	rep := &nodeproto.GuardReport{Full: full, Entries: list}
	if len(list) > maxGuardEntries {
		// The newest matter most; without the rest the list is not full.
		rep.Entries, rep.Full = list[:maxGuardEntries], false
	}
	return rep
}

// sent records what the panel has now.
func (g *guard) sent(rep *nodeproto.GuardReport) {
	if rep == nil {
		return
	}
	if g.tryFull {
		g.lastFull = g.now()
	}
	if rep.Full {
		g.known = map[string]time.Time{}
	}
	for _, e := range rep.Entries {
		g.known[e.Kind+"|"+e.IP] = e.Until
	}
}

func absDur(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
