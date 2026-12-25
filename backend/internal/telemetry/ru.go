package telemetry

import (
	"cmp"
	_ "embed"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/net/idna"
)

// Why a destination counts as Russian.
const (
	RuZone = "zone" // the name ends in a zone of the list (.ru)
	RuList = "list" // the name is in the list
	RuAS   = "as"   // the owner's network is Russian
	RuGeo  = "geo"  // the address is in Russia, whoever owns it
)

// RuDefault is the list of domains the panel comes with.
//
//go:embed ru_default.txt
var RuDefault string

// MaxRuDomains bounds the list.
const MaxRuDomains = 5000

// Domains is a list of names; each covers its subdomains too.
type Domains map[string]bool

var domainRe = regexp.MustCompile(`^[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?(\.[a-z0-9_]([a-z0-9_-]{0,61}[a-z0-9_])?)*$`)

// ParseDomains reads a list as it stands in an Xray config ("domain:ru",) or
// one name a line. Kinds other than a domain (geosite, regexp, keyword) are
// returned as skipped.
func ParseDomains(text string) (list, skipped []string) {
	seen := map[string]bool{}
	for line := range strings.Lines(text) {
		line, _, _ = strings.Cut(line, "#")
		for _, f := range strings.FieldsFunc(line, func(r rune) bool { return strings.ContainsRune(" \t\r\n,;\"'[]", r) }) {
			name := strings.ToLower(f)
			for _, p := range []string{"domain:", "full:", "domain-suffix:"} {
				name = strings.TrimPrefix(name, p)
			}
			name = strings.Trim(strings.TrimPrefix(strings.TrimPrefix(name, "+."), "*."), ".")
			if ascii, err := idna.ToASCII(name); err == nil {
				name = ascii
			}
			if len(name) > 253 || !domainRe.MatchString(name) || isAddr(name) {
				skipped = append(skipped, f)
				continue
			}
			if !seen[name] {
				seen[name] = true
				list = append(list, name)
			}
		}
	}
	return list, skipped
}

// NewDomains makes the list ready for questions.
func NewDomains(list []string) Domains {
	d := make(Domains, len(list))
	for _, n := range list {
		d[n] = true
	}
	return d
}

// Why tells whether a name is in the list: by its zone or by itself.
func (d Domains) Why(host string) string {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for rest := host; ; {
		zone := !strings.Contains(rest, ".")
		if d[rest] && !(zone && rest == host) {
			if zone {
				return RuZone
			}
			return RuList
		}
		i := strings.IndexByte(rest, '.')
		if i < 0 {
			return ""
		}
		rest = rest[i+1:]
	}
}

var blockRe = regexp.MustCompile(`(?i)block|black|reject|deny`)

// Blocked: an outbound with such a name lets nothing through.
func Blocked(out string) bool { return blockRe.MatchString(out) }

// RuQuery asks for the Russian destinations that are news: connections went
// there after Seen, and none between From and Seen. What Xray blocked is
// not a connection.
type RuQuery struct {
	From, To, Seen time.Time
	// Why says why a host is Russian ("": it is not). Version changes when
	// its answers may.
	Why     func(host string) string
	Version string
}

type RuRow struct {
	Name  string `json:"name"`
	Title string `json:"title,omitempty"`
	Why   string `json:"why"`
	Conns int    `json:"conns"`
}

type RuReport struct {
	// Last is the end of the last window with such a connection.
	Last  time.Time `json:"last,omitzero"`
	Conns int       `json:"conns"`
	Users int       `json:"users"`
	Sites int       `json:"sites"`
	IPs   int       `json:"ips"`
	Nodes []string  `json:"nodes"`
	Top   []RuRow   `json:"top"`
}

type ruHit struct {
	user, name, why string
	n               int
}

// ruMem remembers what was found in each stored window: reading a day of them
// again for every question is slow. A window a node sends again is forgotten.
type ruMem struct {
	mu      sync.Mutex
	version string
	wins    map[string][]ruHit
}

func (m *ruMem) forget(keys []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		delete(m.wins, k)
	}
}

func ruHits(r *winReader, w *winData, why *known[string], blocked *known[bool]) []ruHit {
	var out []ruHit
	for i := range w.dests {
		d := &w.dests[i]
		reason := why.of(d.host)
		if reason == "" || blocked.of(d.out) {
			continue
		}
		name := r.hosts.list[d.host]
		if !isAddr(name) {
			name = SiteOf(name)
		}
		out = append(out, ruHit{user: r.users.list[d.user], name: name, why: reason, n: d.n})
	}
	return out
}

// Russian reports the news about connections to Russian addresses.
func (s *Store) Russian(q RuQuery) (*RuReport, error) {
	s.ru.mu.Lock()
	defer s.ru.mu.Unlock()
	if s.ru.wins == nil || s.ru.version != q.Version {
		s.ru.wins, s.ru.version = map[string][]ruHit{}, q.Version
	}
	type win struct {
		node string
		end  time.Time
		hits []ruHit
	}
	var wins []win
	have := map[string][]ruHit{}
	old := map[string]bool{}
	r := newWinReader()
	why, blocked := known[string]{n: &r.hosts, ask: q.Why}, known[bool]{n: &r.outs, ask: Blocked}
	err := s.db.View(func(tx *bolt.Tx) error {
		return eachWindow(tx, q.From, q.To, "", func(k, v []byte, node string, start time.Time) error {
			key, end := string(k), start.Add(windowLen)
			hits, ok := s.ru.wins[key]
			if !ok {
				w, err := r.read(v)
				if err != nil {
					return nil
				}
				hits = ruHits(r, w, &why, &blocked)
			}
			have[key] = hits
			if len(hits) == 0 {
				return nil
			}
			if !end.After(q.Seen) {
				for _, h := range hits {
					old[h.name] = true
				}
				return nil
			}
			wins = append(wins, win{node: node, end: end, hits: hits})
			return nil
		})
	})
	if err != nil {
		return nil, err
	}
	s.ru.wins = have // windows out of the period are forgotten

	rep := &RuReport{Nodes: []string{}, Top: []RuRow{}}
	users, nodes, rows := map[string]bool{}, map[string]bool{}, map[string]*RuRow{}
	for _, w := range wins {
		for _, h := range w.hits {
			if old[h.name] {
				continue
			}
			r := rows[h.name]
			if r == nil {
				r = &RuRow{Name: h.name, Why: h.why}
				if title, err := idna.ToUnicode(h.name); err == nil && title != h.name {
					r.Title = title
				}
				rows[h.name] = r
				if isAddr(h.name) {
					rep.IPs++
				} else {
					rep.Sites++
				}
			}
			r.Conns += h.n
			rep.Conns += h.n
			users[h.user], nodes[w.node] = true, true
			if w.end.After(rep.Last) {
				rep.Last = w.end
			}
		}
	}
	for _, r := range rows {
		rep.Top = append(rep.Top, *r)
	}
	slices.SortFunc(rep.Top, func(a, b RuRow) int { return cmp.Or(b.Conns-a.Conns, cmp.Compare(a.Name, b.Name)) })
	rep.Top, rep.Users, rep.Nodes = first(rep.Top, 8), len(users), keys(nodes)
	return rep, nil
}
