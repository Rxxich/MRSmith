package telemetry

import (
	"cmp"
	_ "embed"
	"math"
	"regexp"
	"slices"
	"strconv"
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

// MaxRuNetworks bounds the list of networks left out.
const MaxRuNetworks = 500

// Network is an autonomous system with the comment of its line.
type Network struct {
	ASN  uint
	Name string
}

// ParseNetworks reads numbers of autonomous systems: "AS13238 # Yandex", one
// or several a line.
func ParseNetworks(text string) (list []Network, skipped []string) {
	seen := map[uint]bool{}
	for line := range strings.Lines(text) {
		line, note, _ := strings.Cut(line, "#")
		words := strings.FieldsFunc(line, func(r rune) bool { return strings.ContainsRune(" \t\r\n,;", r) })
		for _, f := range words {
			n, err := strconv.ParseUint(strings.TrimPrefix(strings.ToUpper(f), "AS"), 10, 32)
			if err != nil || n == 0 {
				skipped = append(skipped, f)
				continue
			}
			if seen[uint(n)] {
				continue
			}
			seen[uint(n)] = true
			w := Network{ASN: uint(n)}
			if len(words) == 1 {
				if name := []rune(strings.TrimSpace(note)); len(name) > 0 {
					w.Name = string(name[:min(len(name), 80)])
				}
			}
			list = append(list, w)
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
	// Free are nodes where nothing counts as Russian.
	Free []string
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

// ruHit: connections of one user to one Russian site in one window, in the
// numbers of ruNames.
type ruHit struct{ user, name, why, n int32 }

// ruNames are the words of the hits: a busy node has thousands in a window.
type ruNames struct{ users, names, whys words }

func newRuNames() *ruNames { return &ruNames{newWords(), newWords(), newWords()} }

func (n *ruNames) size() int { return len(n.users.list) + len(n.names.list) }

// ruMem remembers what was found in each stored window: reading a day of them
// again for every question is slow. A window a node sends again is forgotten.
type ruMem struct {
	mu      sync.Mutex
	version string
	wins    map[string][]ruHit
	words   *ruNames
	full    int // so many words are gone through for those out of use
}

func (m *ruMem) forget(keys []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		delete(m.wins, k)
	}
}

// tidy drops the words no window has any more.
func (m *ruMem) tidy() {
	if m.words.size() <= m.full {
		return
	}
	was := m.words
	m.words = newRuNames()
	again := func(id int32, from, to *words) int32 { return to.id([]byte(from.list[id])) }
	for _, hits := range m.wins {
		for i := range hits {
			h := &hits[i]
			h.user, h.name, h.why = again(h.user, &was.users, &m.words.users), again(h.name, &was.names, &m.words.names), again(h.why, &was.whys, &m.words.whys)
		}
	}
	m.full = max(20_000, 2*m.words.size())
}

type ruName struct{ name, why int32 }

// ruReader finds the Russian ones in the windows of one reader.
type ruReader struct {
	*winReader
	names   *ruNames
	site    known[ruName] // 0: not Russian
	blocked known[bool]
	at      map[int32]int
}

func (n *ruNames) reader(why func(string) string) *ruReader {
	r := newWinReader()
	return &ruReader{winReader: r, names: n, at: map[int32]int{}, blocked: known[bool]{n: &r.outs, ask: Blocked}, site: known[ruName]{n: &r.hosts, ask: func(host string) ruName {
		reason := why(host)
		if reason == "" {
			return ruName{}
		}
		if !isAddr(host) {
			host = SiteOf(host)
		}
		return ruName{n.names.id([]byte(host)), n.whys.id([]byte(reason))}
	}}}
}

func (r *ruReader) hits(w *winData) []ruHit {
	var out []ruHit
	for _, g := range w.groups {
		clear(r.at)
		user := int32(0)
		for _, d := range g.dests {
			site := r.site.of(d.host)
			if site.why == 0 || r.blocked.of(d.out) {
				continue
			}
			if i, ok := r.at[site.name]; ok {
				out[i].n = int32(min(int64(out[i].n)+int64(d.n), math.MaxInt32))
				continue
			}
			if user == 0 {
				user = r.names.users.id([]byte(r.users.list[g.user]))
			}
			r.at[site.name] = len(out)
			out = append(out, ruHit{user: user, name: site.name, why: site.why, n: d.n})
		}
	}
	return slices.Clip(slices.Clone(out))
}

// Russian reports the news about connections to Russian addresses.
func (s *Store) Russian(q RuQuery) (*RuReport, error) {
	m := &s.ru
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.wins == nil || m.version != q.Version {
		m.wins, m.version, m.words, m.full = map[string][]ruHit{}, q.Version, newRuNames(), 20_000
	}
	type win struct {
		node string
		end  time.Time
		hits []ruHit
	}
	var wins []win
	have := map[string][]ruHit{}
	var old numbers
	r := m.words.reader(q.Why)
	err := s.db.View(func(tx *bolt.Tx) error {
		return eachWindow(tx, q.From, q.To, "", func(k, v []byte, node string, start time.Time) error {
			if slices.Contains(q.Free, node) {
				return nil
			}
			key, end := string(k), start.Add(lengthOf(v))
			hits, ok := m.wins[key]
			if !ok {
				w, err := r.read(v)
				if err != nil {
					return nil
				}
				hits = r.hits(w)
			}
			have[key] = hits
			if len(hits) == 0 {
				return nil
			}
			if !end.After(q.Seen) {
				for _, h := range hits {
					old.add(h.name)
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
	m.wins = have // windows out of the period are forgotten

	rep := &RuReport{Nodes: []string{}, Top: []RuRow{}}
	var users numbers
	nodes, rows := map[string]bool{}, make([]*RuRow, len(m.words.names.list))
	for id := range old.all() {
		rows[id] = &RuRow{} // seen: no news
	}
	for _, w := range wins {
		for _, h := range w.hits {
			r := rows[h.name]
			if r == nil {
				name := m.words.names.list[h.name]
				r = &RuRow{Name: name, Why: m.words.whys.list[h.why]}
				if title, err := idna.ToUnicode(name); err == nil && title != name {
					r.Title = title
				}
				rows[h.name] = r
				if isAddr(name) {
					rep.IPs++
				} else {
					rep.Sites++
				}
			}
			if r.Name == "" {
				continue
			}
			r.Conns += int(h.n)
			rep.Conns += int(h.n)
			users.add(h.user)
			nodes[w.node] = true
			if w.end.After(rep.Last) {
				rep.Last = w.end
			}
		}
	}
	for _, r := range rows {
		if r != nil && r.Name != "" {
			rep.Top = append(rep.Top, *r)
		}
	}
	slices.SortFunc(rep.Top, func(a, b RuRow) int { return cmp.Or(b.Conns-a.Conns, cmp.Compare(a.Name, b.Name)) })
	rep.Top, rep.Users, rep.Nodes = first(rep.Top, 8), users.n, keys(nodes)
	m.tidy()
	return rep, nil
}
