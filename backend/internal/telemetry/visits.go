package telemetry

import (
	"cmp"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
	"golang.org/x/net/idna"

	"mrsmith/internal/nodeproto"
)

// Visits tell who went where and when, the latest first. A client talks to a
// site all the time it is open: what comes without a pause is one visit, from
// whatever address and through whatever node.

const (
	// visitPause is how long nothing may come within a visit.
	visitPause = windowLen
	// maxVisits is how many are told at once; the filter leads to the others.
	maxVisits = 2000
	// maxVisitRows bounds what is told about one visit.
	maxVisitRows = 300
)

// VisitQuery asks for visits. Text is part of a client's ID or of a site's
// name, or the beginning of an address of either.
type VisitQuery struct {
	XrayQuery
	Text string
}

type Visit struct {
	User string `json:"user"`
	// Key is the site or the address, Title the readable name of a site in
	// punycode.
	Key   string `json:"key"`
	Title string `json:"title,omitempty"`
	// Site: Key is a name, not an address.
	Site bool `json:"site"`
	// IP is the address the client came from last, IPs counts them all.
	IP    string   `json:"ip,omitempty"`
	IPs   int      `json:"ips"`
	Nodes []string `json:"nodes"` // the last one first
	// First and Last are the first and the last time that is known: of each
	// window only the last one is.
	First time.Time `json:"first"`
	Last  time.Time `json:"last"`
	Conns int       `json:"conns"`
	Ru    string    `json:"ru,omitempty"`
	// Blocked: Xray let nothing of it through.
	Blocked bool `json:"blocked,omitempty"`
	// Hourly: the times come from an hour told as one.
	Hourly bool `json:"hourly,omitempty"`
	// Rough: an old agent does not tell the time, Last is the end of what it
	// summed up.
	Rough bool `json:"rough,omitempty"`
	AddrInfo
}

type VisitReport struct {
	Page[Visit]
	// More: there are others, earlier than these.
	More bool `json:"more,omitempty"`
}

// VisitRow is what is known of a visit in the smallest: one name, from one
// address, through one node, in one window.
type VisitRow struct {
	At    time.Time `json:"at"`
	Host  string    `json:"host"`
	Port  int       `json:"port,omitempty"`
	Out   string    `json:"out,omitempty"`
	IP    string    `json:"ip,omitempty"`
	Node  string    `json:"node"`
	Conns int       `json:"conns"`
	// Rough: no time was told, At is the end of the window.
	Rough bool `json:"rough,omitempty"`
}

// eachWindowBack is eachWindow the other way round: the latest first.
func eachWindowBack(tx *bolt.Tx, from, to time.Time, node string, fn func(v []byte, node string, start time.Time) (more bool, err error)) error {
	root := tx.Bucket(bXray)
	early := from.Add(-time.Hour)
	for d := to.UTC().Truncate(24 * time.Hour); !d.Before(early.UTC().Truncate(24 * time.Hour)); d = d.Add(-24 * time.Hour) {
		b := root.Bucket(day(d))
		if b == nil {
			continue
		}
		c := b.Cursor()
		for k, v := c.Last(); k != nil; k, v = c.Prev() {
			start, n, ok := winKey(k)
			if !ok || start.After(to) || node != "" && n != node {
				continue
			}
			if start.Before(early) {
				return nil
			}
			if start.Before(from.Add(-lengthOf(v))) {
				continue
			}
			if more, err := fn(v, n, start); err != nil || !more {
				return err
			}
		}
	}
	return nil
}

type visitKey struct{ user, place int32 }

type visitAcc struct {
	Visit
	key   visitKey
	from  time.Time // the start of its earliest window
	ip    int32     // the last one
	ips   numbers
	nodes nodeSet
	last  string // the last node
	open  bool   // some of it was let through
}

// Visits lists the visits that fit the query, a page at a time.
func (s *Store) Visits(q VisitQuery, off, n int) (*VisitReport, error) {
	q.clean()
	q.Text = strings.ToLower(strings.TrimSpace(q.Text))
	all, err := remember(s, q.key("visits "+q.Text), func() (*VisitReport, error) { return s.sumVisits(q) })
	if err != nil {
		return nil, err
	}
	return &VisitReport{Page: PageOf(all.Rows, off, n), More: all.More}, nil
}

// visitText tells whether the search text fits a client, its address or a
// place; each word is looked at once.
type visitText struct {
	all               bool
	users, ips, hosts known[bool]
}

func (r *winReader) text(text string) *visitText {
	has := func(w string) bool { return strings.Contains(strings.ToLower(w), text) }
	begins := func(w string) bool { return strings.HasPrefix(w, text) }
	return &visitText{all: text == "",
		users: known[bool]{n: &r.users, ask: has}, ips: known[bool]{n: &r.ips, ask: begins},
		hosts: known[bool]{n: &r.hosts, ask: func(h string) bool {
			if isAddr(h) {
				return begins(h)
			}
			return has(h) || strings.Contains(h, "xn--") && has(readable(h))
		}}}
}

// readable is the name people know a host by.
func readable(host string) string {
	if t, err := idna.ToUnicode(host); err == nil {
		return t
	}
	return host
}

func (s *Store) sumVisits(q VisitQuery) (*VisitReport, error) {
	r := newWinReader()
	r.times = true
	f := q.filter(r)
	text := r.text(q.Text)
	places := newWords()
	place := known[int32]{n: &r.hosts, ask: func(h string) int32 {
		if !isAddr(h) {
			h = SiteOf(h)
		}
		return places.id([]byte(h))
	}}
	var list []*visitAcc
	going := map[visitKey]*visitAcc{}
	rep := &VisitReport{}
	seen := time.Time{} // the start of the window before

	err := s.db.View(func(tx *bolt.Tx) error {
		return eachWindowBack(tx, q.From, q.To, q.Node, func(v []byte, node string, start time.Time) (bool, error) {
			end := start.Add(lengthOf(v))
			if len(list) == maxVisits && !start.Equal(seen) {
				// Only those that go on still matter; an hour may follow.
				for k, a := range going {
					if a.from.Sub(start.Add(time.Hour)) > visitPause {
						delete(going, k)
					}
				}
				if len(going) == 0 {
					return false, nil
				}
			}
			seen = start
			w, err := r.read(v)
			if err != nil {
				return true, nil
			}
			w.addresses()
			till := end
			if till.After(q.To) {
				till = q.To
			}
			f.on(node)
			match := f.matcher(w)
			for _, g := range w.groups {
				if !match(g.user, g.ip) {
					continue
				}
				client := text.all || text.users.of(g.user) || text.ips.of(g.ip)
				for _, d := range g.dests {
					if !f.destOK(d) || !client && !text.hosts.of(d.host) {
						continue
					}
					at := nodeproto.LastIn(start, int(d.s), till)
					if at.Before(q.From) {
						continue
					}
					k := visitKey{g.user, place.of(d.host)}
					a := going[k]
					if a != nil && a.from.Sub(end) > visitPause {
						a = nil // that was another time
					}
					if a == nil {
						if len(list) == maxVisits {
							rep.More = true
							continue
						}
						a = &visitAcc{key: k, ip: g.ip, last: node, from: start}
						a.First, a.Last, a.Rough = at, at, d.s == 0
						list, going[k] = append(list, a), a
					}
					a.from = start
					if at.After(a.Last) {
						a.Last, a.last, a.Rough = at, node, d.s == 0
						if g.ip != 0 {
							a.ip = g.ip
						}
					}
					if at.Before(a.First) {
						a.First = at
					}
					if g.ip != 0 {
						a.ips.add(g.ip)
						if a.ip == 0 {
							a.ip = g.ip
						}
					}
					a.nodes.add(node)
					a.Conns += int(d.n)
					a.open = a.open || !f.blocked.of(d.out)
					a.Hourly = a.Hourly || end.Sub(start) == time.Hour
					if why := f.russian(d.host); why != "" {
						a.Ru = why
					}
				}
			}
			return true, nil
		})
	})
	if err != nil {
		return nil, err
	}
	rep.Rows = make([]Visit, 0, len(list))
	for _, a := range list {
		v := a.Visit
		v.User, v.Key, v.IP, v.IPs = r.users.list[a.key.user], places.list[a.key.place], r.ips.list[a.ip], a.ips.n
		if v.Site = !isAddr(v.Key); v.Site {
			if t := readable(v.Key); t != v.Key {
				v.Title = t
			}
		}
		v.Nodes = append([]string{a.last}, slices.DeleteFunc(a.nodes.sorted(), func(n string) bool { return n == a.last })...)
		v.Blocked = !a.open
		rep.Rows = append(rep.Rows, v)
	}
	slices.SortStableFunc(rep.Rows, func(a, b Visit) int {
		return cmp.Or(b.Last.Compare(a.Last), cmp.Compare(a.User, b.User), cmp.Compare(a.Key, b.Key))
	})
	rep.Total = len(rep.Rows)
	return rep, nil
}

// VisitRows tells one visit in full, the latest first: where exactly the
// client went, from which address and through which node.
func (s *Store) VisitRows(q XrayQuery, user, key string) (rows []VisitRow, more int, err error) {
	q.clean()
	r := newWinReader()
	r.times = true
	q.User = user // who may be without a name, then all is read
	f := q.filter(r)
	here := known[bool]{n: &r.hosts, ask: func(h string) bool {
		if !isAddr(h) {
			h = SiteOf(h)
		}
		return h == key
	}}
	err = s.eachXray(q.From, q.To, q.Node, r, func(node string, start, at time.Time, w *winData) {
		w.addresses()
		f.on(node)
		for _, g := range w.groups {
			if r.users.list[g.user] != user || q.IP != "" && r.ips.list[g.ip] != q.IP {
				continue
			}
			for _, d := range g.dests {
				last := nodeproto.LastIn(start, int(d.s), at)
				if !here.of(d.host) || !f.destOK(d) || last.Before(q.From) {
					continue
				}
				rows = append(rows, VisitRow{At: last, Host: r.hosts.list[d.host], Port: int(d.port), Out: r.outs.list[d.out], IP: r.ips.list[g.ip], Node: node, Conns: int(d.n), Rough: d.s == 0})
			}
		}
	})
	slices.SortStableFunc(rows, func(a, b VisitRow) int {
		return cmp.Or(b.At.Compare(a.At), b.Conns-a.Conns, cmp.Compare(a.Host, b.Host))
	})
	more = max(0, len(rows)-maxVisitRows)
	return first(rows, maxVisitRows), more, err
}
