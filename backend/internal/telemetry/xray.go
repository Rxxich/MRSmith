package telemetry

import (
	"cmp"
	"fmt"
	"iter"
	"math/bits"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/nodeproto"
)

// XrayQuery narrows the summary. Host matches the name and its subdomains;
// User and IP match exactly.
type XrayQuery struct {
	Node     string
	From, To time.Time
	User     string
	IP       string
	Host     string
	// Ru says why a destination is Russian ("": it is not); nil: nobody
	// asks. OnlyRu keeps only such destinations.
	Ru     func(host string) string
	OnlyRu bool
	// RuFree are nodes where no destination counts as Russian.
	RuFree []string
	// OnlyBlocked keeps only what Xray sent to a blocking outbound.
	OnlyBlocked bool
	// Version changes when the answers of Ru may.
	Version string
}

// key tells one question from another, whenever it is asked.
func (q *XrayQuery) key(kind string) string {
	return fmt.Sprintf("%q", []string{kind, q.Node, q.User, q.IP, q.Host, q.Version, fmt.Sprint(q.To.Sub(q.From), q.Ru != nil, q.OnlyRu, q.OnlyBlocked, q.RuFree)})
}

// byDest: the filter picks destinations, so connections are counted by them.
func (q *XrayQuery) byDest() bool { return q.Host != "" || q.OnlyRu || q.OnlyBlocked }

// windowLen is how long one agent summary covers.
const windowLen = 5 * time.Minute

type Point struct {
	At    time.Time `json:"at"`
	Conns int       `json:"conns"`
	Users int       `json:"users"`
}

// ClientAddr is an address a client came from.
type ClientAddr struct {
	IP    string    `json:"ip"`
	Conns int       `json:"conns"`
	Nodes []string  `json:"nodes,omitempty"`
	Last  time.Time `json:"last"`
}

// maxAddrs is how many addresses of one client are told: a leaked ID has
// hundreds.
const maxAddrs = 50

type UserRow struct {
	User  string `json:"user"`
	Conns int    `json:"conns"`
	// IPs counts the addresses, Addrs are the latest of them.
	IPs   int          `json:"ips"`
	Addrs []ClientAddr `json:"addrs"`
	Hosts int          `json:"hosts"`
	// Ru counts the connections to Russian addresses that went through.
	Ru    int       `json:"ru,omitempty"`
	Nodes []string  `json:"nodes"`
	First time.Time `json:"first"`
	Last  time.Time `json:"last"`
}

type IPRow struct {
	IP    string    `json:"ip"`
	Conns int       `json:"conns"`
	Nodes []string  `json:"nodes,omitempty"`
	Last  time.Time `json:"last"`
}

type XrayReport struct {
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	Conns    int       `json:"conns"`
	Users    int       `json:"users"`
	IPs      int       `json:"ips"`
	Rejected int       `json:"rejected"`
	// RejectIPs is how many addresses were refused.
	RejectIPs int     `json:"rejectIps"`
	Dropped   int     `json:"dropped"`
	Timeline  []Point `json:"timeline"`
	// Step is how many seconds a point of the timeline covers.
	Step int `json:"step"`
	// All of them, most connections first; the lists go out page by page.
	Clients []UserRow `json:"-"`
	Rejects []IPRow   `json:"-"`
}

// hostMatch: "x.com" matches x.com and any *.x.com; text without a dot
// matches anywhere in the name.
func hostMatch(host, q string) bool {
	if !strings.Contains(q, ".") {
		return strings.Contains(host, q)
	}
	return host == q || strings.HasSuffix(host, "."+q)
}

type userAcc struct {
	conns, ru   int
	ips         map[int32]*ipAcc
	hosts       numbers
	nodes       nodeSet
	first, last time.Time
	pt          *Point // the last bar of the timeline it was in
}

type ipAcc struct {
	conns int
	nodes nodeSet
	last  time.Time
}

// numbers is a set of the numbers of words: bits, in pieces made when they
// are needed. A map takes ten times as long, and there are millions to add.
type numbers struct {
	pieces []*[8]uint64
	n      int
}

func (s *numbers) add(id int32) {
	at := int(id >> 9)
	if at >= len(s.pieces) {
		s.pieces = append(s.pieces, make([]*[8]uint64, at+1-len(s.pieces))...)
	}
	p := s.pieces[at]
	if p == nil {
		p = new([8]uint64)
		s.pieces[at] = p
	}
	if bit := uint64(1) << (id & 63); p[id>>6&7]&bit == 0 {
		p[id>>6&7] |= bit
		s.n++
	}
}

func (s *numbers) all() iter.Seq[int32] {
	return func(yield func(int32) bool) {
		for i, p := range s.pieces {
			if p == nil {
				continue
			}
			for j, w := range p {
				for ; w != 0; w &= w - 1 {
					if !yield(int32(i<<9 | j<<6 | bits.TrailingZeros64(w))) {
						return
					}
				}
			}
		}
	}
}

// nodeSet is a few nodes, mostly the same one again and again.
type nodeSet []string

func (l *nodeSet) add(node string) {
	s := *l
	if n := len(s) - 1; n < 0 || s[n] != node {
		i := slices.Index(s, node)
		if i < 0 {
			*l = append(s, node)
			return
		}
		s[i], s[n] = s[n], s[i] // it comes again at once
	}
}

func (l nodeSet) sorted() []string {
	out := append([]string{}, l...)
	slices.Sort(out)
	return out
}

func (a *ipAcc) add(n int, node string, at time.Time) {
	a.conns += n
	a.nodes.add(node)
	if at.After(a.last) {
		a.last = at
	}
}

func addr(m map[int32]*ipAcc, ip int32) *ipAcc {
	a := m[ip]
	if a == nil {
		a = &ipAcc{}
		m[ip] = a
	}
	return a
}

// eachWindow calls fn with the key of every stored window that overlaps
// [from, to], of one node or all, and when it began, the earliest first.
func eachWindow(tx *bolt.Tx, from, to time.Time, node string, fn func(key, v []byte, node string, start time.Time) error) error {
	root := tx.Bucket(bXray)
	first := []byte(strconv.FormatInt(from.Add(-time.Hour).Unix(), 10))
	for d := from.Add(-time.Hour).UTC().Truncate(24 * time.Hour); !d.After(to); d = d.Add(24 * time.Hour) {
		b := root.Bucket(day(d))
		if b == nil {
			continue
		}
		c := b.Cursor()
		for k, v := c.Seek(first); k != nil; k, v = c.Next() {
			start, n, ok := winKey(k)
			if !ok || (node != "" && n != node) {
				continue
			}
			if start.Before(from.Add(-lengthOf(v))) {
				continue
			}
			if start.After(to) {
				break
			}
			if err := fn(k, v, n, start); err != nil {
				return err
			}
		}
	}
	return nil
}

// eachXray reads every stored window that overlaps [from, to]; at is when
// its lines happened at the latest.
func (s *Store) eachXray(from, to time.Time, node string, r *winReader, fn func(node string, start, at time.Time, w *winData)) error {
	return s.db.View(func(tx *bolt.Tx) error {
		return eachWindow(tx, from, to, node, func(_, v []byte, n string, start time.Time) error {
			at := start.Add(lengthOf(v))
			if at.After(to) {
				at = to
			}
			if w, err := r.read(v); err == nil {
				fn(n, start, at, w)
			}
			return nil
		})
	})
}

// addresses puts the client's address on the destinations of an old agent
// where there is no doubt: the client had one address in that window.
func (w *winData) addresses() {
	var only map[int32]int32
	for i := range w.groups {
		g := &w.groups[i]
		if g.ip != 0 {
			continue
		}
		if only == nil {
			only = map[int32]int32{}
			for _, c := range w.conns {
				if was, ok := only[c.user]; ok && was != c.ip {
					only[c.user] = 0
				} else {
					only[c.user] = c.ip
				}
			}
		}
		g.ip = only[g.user]
	}
}

// winFilter is the query ready for the windows of a reader.
type winFilter struct {
	*XrayQuery
	r       *winReader
	blocked known[bool]
	host    known[bool] // fits Host
	ru      known[string]
	free    bool // the window is of a node of RuFree, see on
}

// on is called with the node of every window before its rows are asked about.
func (f *winFilter) on(node string) { f.free = slices.Contains(f.RuFree, node) }

// russian says why a host of the window counts as Russian ("": it does not).
func (f *winFilter) russian(host int32) string {
	if f.free {
		return ""
	}
	return f.ru.of(host)
}

func (q *XrayQuery) filter(r *winReader) *winFilter {
	f := &winFilter{XrayQuery: q, r: r}
	f.blocked = known[bool]{n: &r.outs, ask: Blocked}
	f.host = known[bool]{n: &r.hosts, ask: func(h string) bool { return hostMatch(h, q.Host) }}
	f.ru = known[string]{n: &r.hosts, ask: func(h string) string {
		if q.Ru == nil {
			return ""
		}
		return q.Ru(h)
	}}
	if q.User != "" || q.IP != "" {
		// One client is on a server or two: most windows are not about it.
		user := known[bool]{n: &r.users, ask: func(u string) bool { return strings.EqualFold(u, q.User) }}
		ip := known[bool]{n: &r.ips, ask: func(ip string) bool { return ip == q.IP }}
		r.only = func(users, ips []int32) bool {
			return (q.User == "" || slices.ContainsFunc(users, user.of)) && (q.IP == "" || slices.ContainsFunc(ips, ip.of))
		}
	}
	return f
}

func (f *winFilter) destOK(d winDest) bool {
	return (!f.OnlyBlocked || f.blocked.of(d.out)) && (f.Host == "" || f.host.of(d.host)) && (!f.OnlyRu || f.russian(d.host) != "")
}

// matcher tells which users of a window, and from which address, fit the
// filter. An old agent ties an address or a site to a user, not to each
// other: with an empty address any of the user's fits.
func (f *winFilter) matcher(w *winData) func(user, ip int32) bool {
	if f.User == "" && f.IP == "" && !f.byDest() {
		return func(int32, int32) bool { return true }
	}
	w.addresses()
	type who struct{ user, ip int32 }
	set := map[who]bool{}
	for _, c := range w.conns {
		if (f.User == "" || strings.EqualFold(f.r.users.list[c.user], f.User)) && (f.IP == "" || f.r.ips.list[c.ip] == f.IP) {
			set[who{c.user, c.ip}] = true
			set[who{c.user, 0}] = true
		}
	}
	if !f.byDest() {
		return func(u, ip int32) bool { return set[who{u, ip}] }
	}
	hs, loose := map[who]bool{}, map[int32]bool{}
	for _, g := range w.groups {
		if me := (who{g.user, g.ip}); set[me] && !hs[me] && slices.ContainsFunc(g.dests, f.destOK) {
			hs[me] = true
			if g.ip == 0 {
				loose[g.user] = true
			}
		}
	}
	return func(u, ip int32) bool { return hs[who{u, ip}] || loose[u] && set[who{u, ip}] }
}

func (q *XrayQuery) clean() {
	q.User, q.IP, q.Host = strings.TrimSpace(q.User), strings.TrimSpace(q.IP), strings.ToLower(strings.TrimSpace(q.Host))
}

// QueryXray sums up the stored windows. The lists of the report may be
// sorted and cut by whoever asked.
func (s *Store) QueryXray(q XrayQuery) (*XrayReport, error) {
	q.clean()
	rep, err := remember(s, q.key("xray"), func() (*XrayReport, error) { return s.sumXray(q) })
	if err != nil {
		return nil, err
	}
	own := *rep
	own.Clients, own.Rejects = slices.Clone(rep.Clients), slices.Clone(rep.Rejects)
	return &own, nil
}

func (s *Store) sumXray(q XrayQuery) (*XrayReport, error) {
	rep := &XrayReport{From: q.From, To: q.To}
	r := newWinReader()
	f := q.filter(r)
	var users []*userAcc // by number
	var seen numbers
	rejects := map[int32]*ipAcc{}
	timeline := map[int64]*Point{}
	byDest := q.byDest()
	step := windowLen
	if q.To.Sub(q.From) > 25*time.Hour {
		step = time.Hour // that is all there is about older days
	}
	rep.Step = int(step / time.Second)

	err := s.eachXray(q.From, q.To, q.Node, r, func(node string, start, at time.Time, w *winData) {
		f.on(node)
		match := f.matcher(w)
		bar := start.Truncate(step)
		pt := timeline[bar.Unix()]
		if pt == nil {
			pt = &Point{At: bar}
			timeline[bar.Unix()] = pt
		}
		users = append(users, make([]*userAcc, len(r.users.list)-len(users))...)
		for _, c := range w.conns {
			if !match(c.user, c.ip) {
				continue
			}
			seen.add(c.ip)
			last := nodeproto.LastIn(start, c.s, at)
			u := users[c.user]
			if u == nil {
				u = &userAcc{ips: map[int32]*ipAcc{}, first: last}
				users[c.user] = u
			}
			if u.pt != pt {
				u.pt = pt
				pt.Users++
			}
			n := c.n
			if byDest {
				n = 0 // only those to the destinations count, below
			}
			u.conns += n
			rep.Conns += n
			pt.Conns += n
			addr(u.ips, c.ip).add(n, node, last)
			u.nodes.add(node)
			if last.After(u.last) {
				u.last = last
			}
			if last.Before(u.first) {
				u.first = last
			}
		}
		for _, g := range w.groups {
			u := users[g.user]
			if u == nil || !match(g.user, g.ip) {
				continue
			}
			n := 0
			for _, d := range g.dests {
				if byDest && !f.destOK(d) {
					continue
				}
				n += int(d.n)
				u.hosts.add(d.host)
				if q.Ru != nil && f.russian(d.host) != "" && !f.blocked.of(d.out) {
					u.ru += int(d.n)
				}
			}
			if byDest {
				u.conns += n
				rep.Conns += n
				pt.Conns += n
				if a := u.ips[g.ip]; a != nil {
					a.conns += n
				}
			}
		}
		if q.User == "" && !byDest {
			for _, c := range w.rejects {
				if q.IP != "" && r.ips.list[c.ip] != q.IP {
					continue
				}
				rep.Rejected += c.n
				addr(rejects, c.ip).add(c.n, node, nodeproto.LastIn(start, c.s, at))
			}
		}
		rep.Dropped += w.dropped
	})
	if err != nil {
		return nil, err
	}

	rep.IPs, rep.RejectIPs = seen.n, len(rejects)
	rep.Timeline = make([]Point, 0, len(timeline))
	for _, p := range timeline {
		rep.Timeline = append(rep.Timeline, *p)
	}
	sort.Slice(rep.Timeline, func(i, j int) bool { return rep.Timeline[i].At.Before(rep.Timeline[j].At) })

	for id, u := range users {
		if u == nil {
			continue
		}
		row := UserRow{User: r.users.list[id], Conns: u.conns, IPs: len(u.ips), Hosts: u.hosts.n, Ru: u.ru, Nodes: u.nodes.sorted(), First: u.first, Last: u.last}
		for ip, a := range u.ips {
			row.Addrs = append(row.Addrs, ClientAddr{IP: r.ips.list[ip], Conns: a.conns, Nodes: a.nodes.sorted(), Last: a.last})
		}
		slices.SortFunc(row.Addrs, func(a, b ClientAddr) int {
			return cmp.Or(b.Last.Compare(a.Last), b.Conns-a.Conns, cmp.Compare(a.IP, b.IP))
		})
		row.Addrs = slices.Clone(first(row.Addrs, maxAddrs))
		rep.Clients = append(rep.Clients, row)
	}
	rep.Users = len(rep.Clients)
	SortClients(rep.Clients, "")
	for ip, a := range rejects {
		rep.Rejects = append(rep.Rejects, IPRow{IP: r.ips.list[ip], Conns: a.conns, Nodes: a.nodes.sorted(), Last: a.last})
	}
	slices.SortFunc(rep.Rejects, func(a, b IPRow) int { return cmp.Or(b.Conns-a.Conns, cmp.Compare(a.IP, b.IP)) })
	return rep, nil
}

// SortClients orders clients by connections, or by "ips", "hosts", "last" or
// "name".
func SortClients(l []UserRow, by string) {
	slices.SortFunc(l, func(a, b UserRow) int {
		n := 0
		switch by {
		case "ips":
			n = b.IPs - a.IPs
		case "hosts":
			n = b.Hosts - a.Hosts
		case "last":
			n = b.Last.Compare(a.Last)
		case "name":
			// "9" stands before "101"
			n = cmp.Or(len(a.User)-len(b.User), cmp.Compare(a.User, b.User))
		}
		return cmp.Or(n, b.Conns-a.Conns, cmp.Compare(a.User, b.User))
	})
}

// Page is one page of a list and how many rows it has in all.
type Page[T any] struct {
	Rows  []T `json:"rows"`
	Total int `json:"total"`
}

func PageOf[T any](rows []T, off, n int) Page[T] {
	return Page[T]{Rows: window(rows, off, n), Total: len(rows)}
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// window is n items from off on.
func window[T any](s []T, off, n int) []T {
	if off <= 0 {
		return first(s, n)
	}
	if off >= len(s) {
		return []T{}
	}
	return first(s[off:], n)
}

func first[T any](s []T, n int) []T {
	if s == nil {
		return []T{}
	}
	if len(s) > n {
		return s[:n]
	}
	return s
}

func sortLines(l []ErrorLine) {
	sort.SliceStable(l, func(i, j int) bool { return l[i].At.After(l[j].At) })
}

// ClientSum is one client at one address of one node over a period.
type ClientSum struct {
	Node, User, IP string
	N              int
	Last           time.Time
}

// EachClient calls fn once for every client, address and node of the windows
// that overlap [from, to]; who was there last before from is left out.
func (s *Store) EachClient(from, to time.Time, node string, fn func(ClientSum)) error {
	type who struct{ node, user, ip int32 }
	type sum struct {
		n    int
		last time.Time
	}
	r := newWinReader()
	r.noDests = true
	names, sums := newWords(), map[who]*sum{}
	err := s.eachXray(from, to, node, r, func(n string, start, end time.Time, w *winData) {
		id := names.id([]byte(n))
		for _, c := range w.conns {
			at := nodeproto.LastIn(start, c.s, end)
			if at.Before(from) {
				continue
			}
			k := who{id, c.user, c.ip}
			a := sums[k]
			if a == nil {
				a = &sum{}
				sums[k] = a
			}
			if a.n += c.n; at.After(a.last) {
				a.last = at
			}
		}
	})
	for k, a := range sums {
		fn(ClientSum{Node: names.list[k.node], User: r.users.list[k.user], IP: r.ips.list[k.ip], N: a.n, Last: a.last})
	}
	return err
}

// Homes counts the clients of a period by the node each uses most, so every
// client once. It leaves out where they went, which is most of the logs: a
// ring on the first page is not worth reading them.
func (s *Store) Homes(from, to time.Time) ([]Count, error) {
	if to.Sub(from) > s.keep {
		from = to.Add(-s.keep) // the same answer, kept under one name
	}
	return remember(s, "homes "+to.Sub(from).String(), func() ([]Count, error) {
		type place struct{ user, node int32 }
		r := newWinReader()
		r.noDests = true
		names, sums := newWords(), map[place]int{}
		err := s.eachXray(from, to, "", r, func(node string, _, _ time.Time, w *winData) {
			id := names.id([]byte(node))
			for _, c := range w.conns {
				sums[place{c.user, id}] += c.n
			}
		})
		if err != nil {
			return nil, err
		}
		type most struct {
			node string
			n    int
		}
		best := map[int32]most{}
		for k, n := range sums {
			node := names.list[k.node]
			if b, ok := best[k.user]; !ok || n > b.n || n == b.n && node < b.node {
				best[k.user] = most{node, n}
			}
		}
		homes := map[string]int{}
		for _, b := range best {
			homes[b.node]++
		}
		return counts(homes), nil
	})
}
