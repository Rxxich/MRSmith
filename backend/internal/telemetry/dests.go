package telemetry

import (
	"cmp"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"

	"mrsmith/internal/nodeproto"
)

// Kinds of destination lists.
const (
	DestSite = "site" // names, grouped by the registered domain
	DestIP   = "ip"   // addresses clients went to without a name
	DestNet  = "net"  // the same addresses, grouped by the owner (AS)
)

// AddrInfo is what the IP databases say about an address.
type AddrInfo struct {
	ASN         uint   `json:"asn,omitempty"`
	Org         string `json:"org,omitempty"`
	Country     string `json:"country,omitempty"`
	CountryName string `json:"countryName,omitempty"`
	City        string `json:"city,omitempty"`
}

// DestQuery asks where clients went. Info may be nil: then there are no
// owners.
type DestQuery struct {
	XrayQuery
	Kind string
	// Text searches the names, addresses and owners of the list.
	Text string
	// Sort is conns (default), users, last or name.
	Sort   string
	Offset int
	Limit  int
	Info   func(addr string) AddrInfo
}

// destBuckets is how many bars the activity of a row has.
const destBuckets = 24

type DestRow struct {
	Key string `json:"key"`
	// Title is the readable name when the key is punycode.
	Title string `json:"title,omitempty"`
	Conns int    `json:"conns"`
	Users int    `json:"users"`
	// Names counts the subdomains of a site or the addresses of a network.
	Names int       `json:"names"`
	Ports []int     `json:"ports,omitempty"`
	Outs  []string  `json:"outs,omitempty"`
	Nodes []string  `json:"nodes"`
	First time.Time `json:"first"`
	Last  time.Time `json:"last"`
	// Spark is the activity over the period.
	Spark []int `json:"spark"`
	// Ru says why the row is Russian; RuConns counts the connections to its
	// Russian addresses that Xray did not block.
	Ru      string `json:"ru,omitempty"`
	RuConns int    `json:"ruConns,omitempty"`
	AddrInfo
}

type DestReport struct {
	Rows []DestRow `json:"rows"`
	// Total counts the rows that fit the search, Conns everything of this
	// kind (for shares).
	Total int `json:"total"`
	Conns int `json:"conns"`
	// How many there are of every kind, whatever the search says.
	Sites int `json:"sites"`
	IPs   int `json:"ips"`
	Nets  int `json:"nets"`
}

// DestPart is one name of a site, one address of a network or one user.
type DestPart struct {
	Name  string    `json:"name"`
	Conns int       `json:"conns"`
	Users int       `json:"users,omitempty"`
	Ports []int     `json:"ports,omitempty"`
	Last  time.Time `json:"last"`
	Ru    string    `json:"ru,omitempty"`
	// Addrs are the addresses a user went there from; Unsure counts the
	// connections an old agent did not tell the address of.
	Addrs  []ClientAddr `json:"addrs,omitempty"`
	Unsure int          `json:"unsure,omitempty"`
	AddrInfo
}

// DestDetail is everything about one row.
type DestDetail struct {
	Row   DestRow    `json:"row"`
	Names []DestPart `json:"names"`
	// UserList is who went there.
	UserList []DestPart `json:"userList"`
	// More: how many names and users were left out.
	MoreNames int `json:"moreNames,omitempty"`
	MoreUsers int `json:"moreUsers,omitempty"`
}

// SiteOf is the registered domain of a name: "rr1.googlevideo.com" →
// "googlevideo.com". Shared hosting (cloudfront.net, amazonaws.com) counts
// as one site: the suffix list calls such names public suffixes too.
func SiteOf(host string) string {
	host = strings.TrimSuffix(host, ".")
	suffix, icann := publicsuffix.PublicSuffix(host)
	for !icann && strings.Contains(suffix, ".") {
		suffix, icann = publicsuffix.PublicSuffix(suffix[strings.IndexByte(suffix, '.')+1:])
	}
	rest := strings.TrimSuffix(host, "."+suffix)
	if rest == host {
		return host // a bare suffix or a name without dots
	}
	return rest[strings.LastIndexByte(rest, '.')+1:] + "." + suffix
}

func isAddr(host string) bool {
	_, err := netip.ParseAddr(host)
	return err == nil
}

// tally counts by a number. Most rows have one port and one outbound, so a
// short list comes before a map.
type tally struct {
	few  []tallyRow
	many map[int]int
}

type tallyRow struct{ k, n int }

func (t *tally) add(k, n int) {
	for i := range t.few {
		if t.few[i].k == k {
			t.few[i].n += n
			return
		}
	}
	if len(t.few) < 6 {
		t.few = append(t.few, tallyRow{k, n})
		return
	}
	if t.many == nil {
		t.many = map[int]int{}
	}
	t.many[k] += n
}

// top returns the most frequent ones, n at most.
func (t *tally) top(n int, less func(a, b int) int) []int {
	l := slices.Clone(t.few)
	for k, c := range t.many {
		l = append(l, tallyRow{k, c})
	}
	slices.SortFunc(l, func(a, b tallyRow) int { return cmp.Or(b.n-a.n, less(a.k, b.k)) })
	out := make([]int, 0, min(n, len(l)))
	for _, r := range l[:min(n, len(l))] {
		out = append(out, r.k)
	}
	return out
}

type partAcc struct {
	conns int
	users numbers
	ports tally
	last  time.Time
}

func (a *partAcc) add(user int32, d winDest, at time.Time) {
	a.conns += int(d.n)
	a.users.add(user)
	if d.port != 0 {
		a.ports.add(int(d.port), int(d.n))
	}
	if at.After(a.last) {
		a.last = at
	}
}

type destAcc struct {
	partAcc
	key   string
	names []string
	outs  tally
	nodes nodeSet
	first time.Time
	spark []int
	info  AddrInfo
	win   int // the last window it was in
	// why and through: DestRow.Ru and RuConns
	why     string
	through int
}

// destWalk goes over the destinations that fit the filter and sums them up
// by row.
type destWalk struct {
	*winFilter
	q    *DestQuery
	accs map[string]*destAcc
	of   known[*destAcc] // the row of a name, nil: another kind
	// The window being read: its number, its bar of the activity.
	win, bar  int
	node      string
	start, at time.Time
}

func (q *DestQuery) walk() *destWalk {
	r := newWinReader()
	w := &destWalk{winFilter: q.filter(r), q: q, accs: map[string]*destAcc{}}
	w.of = known[*destAcc]{n: &r.hosts, ask: w.row}
	return w
}

// row finds the row a name belongs to; it is asked once about each.
func (w *destWalk) row(host string) *destAcc {
	key, info := "", AddrInfo{}
	switch addr := isAddr(host); {
	case w.q.Kind == DestSite && !addr:
		key = SiteOf(host)
	case w.q.Kind == DestIP && addr:
		key = host
	case w.q.Kind == DestNet && addr && w.q.Info != nil:
		in := w.q.Info(host)
		key, info = strconv.FormatUint(uint64(in.ASN), 10), AddrInfo{ASN: in.ASN, Org: in.Org}
	}
	if key == "" {
		return nil
	}
	a := w.accs[key]
	if a == nil {
		a = &destAcc{key: key, spark: make([]int, destBuckets), info: info}
		w.accs[key] = a
	}
	a.names = append(a.names, host)
	return a
}

// run calls fn for every client of every window, with where it went; only
// what fits is left in the group.
func (w *destWalk) run(s *Store, fn func(g *winGroup)) error {
	q := &w.q.XrayQuery
	byDest := q.byDest()
	return s.eachXray(q.From, q.To, q.Node, w.r, func(node string, start, at time.Time, win *winData) {
		w.win, w.node, w.start, w.at = w.win+1, node, start, at
		bar := int(float64(start.Sub(q.From)) / float64(q.To.Sub(q.From)) * destBuckets)
		w.bar = min(max(bar, 0), destBuckets-1)
		w.on(node)
		match := w.matcher(win)
		win.addresses()
		for i := range win.groups {
			g := &win.groups[i]
			if !match(g.user, g.ip) {
				continue
			}
			if byDest {
				g.dests = slices.DeleteFunc(g.dests, func(d winDest) bool { return !w.destOK(d) })
			}
			fn(g)
		}
	})
}

// when is the last time of a row of the window: the end of the window for the
// lists, which read no times.
func (w *destWalk) when(d winDest) time.Time {
	if !w.r.times {
		return w.at
	}
	return nodeproto.LastIn(w.start, int(d.s), w.at)
}

func (w *destWalk) into(a *destAcc, user int32, d winDest) {
	a.add(user, d, w.when(d))
	if a.win != w.win { // the same for all of the window
		a.win = w.win
		a.nodes.add(w.node)
		if a.first.IsZero() || w.start.Before(a.first) {
			a.first = w.start
		}
	}
	if d.out != 0 {
		a.outs.add(int(d.out), int(d.n))
	}
	if why := w.russian(d.host); why != "" {
		a.why = why
		if !w.blocked.of(d.out) {
			a.through += int(d.n)
		}
	}
	a.spark[w.bar] += int(d.n)
}

func (w *destWalk) ports(t *tally, n int) []int { return t.top(n, cmp.Compare[int]) }

func (w *destWalk) destRow(a *destAcc) DestRow {
	title, err := idna.ToUnicode(a.key)
	if err != nil || title == a.key {
		title = ""
	}
	outs := []string{}
	for _, id := range a.outs.top(4, func(x, y int) int { return cmp.Compare(w.r.outs.list[x], w.r.outs.list[y]) }) {
		outs = append(outs, w.r.outs.list[id])
	}
	return DestRow{Key: a.key, Title: title, Conns: a.conns, Users: a.users.n, Names: len(a.names), Ports: w.ports(&a.ports, 6), Outs: outs,
		Nodes: a.nodes.sorted(), First: a.first, Last: a.last, Spark: a.spark, Ru: a.why, RuConns: a.through, AddrInfo: a.info}
}

// destSum is every row of one kind, in no order.
type destSum struct {
	DestReport
	names [][]string // of each row
}

func (s *Store) sumDests(q DestQuery) (*destSum, error) {
	w := q.walk()
	sum := &destSum{}
	var hosts numbers
	err := w.run(s, func(g *winGroup) {
		for _, d := range g.dests {
			hosts.add(d.host)
			if a := w.of.of(d.host); a != nil {
				sum.Conns += int(d.n)
				w.into(a, g.user, d)
			}
		}
	})
	if err != nil {
		return nil, err
	}
	sites, nets := map[string]bool{}, map[uint]bool{}
	for id := range hosts.all() {
		h := w.r.hosts.list[id]
		if !isAddr(h) {
			sites[SiteOf(h)] = true
			continue
		}
		sum.IPs++
		if q.Info != nil {
			nets[q.Info(h).ASN] = true
		}
	}
	sum.Sites, sum.Nets = len(sites), len(nets)
	for _, a := range w.accs {
		sum.Rows = append(sum.Rows, w.destRow(a))
		sum.names = append(sum.names, a.names)
	}
	return sum, nil
}

// QueryDests lists the destinations of one kind, a page at a time.
func (s *Store) QueryDests(q DestQuery) (*DestReport, error) {
	q.clean()
	if q.Limit <= 0 {
		q.Limit = 50
	}
	q.Text = strings.ToLower(strings.TrimSpace(q.Text))
	sum, err := remember(s, q.key("dests "+q.Kind+strconv.FormatBool(q.Info != nil)), func() (*destSum, error) { return s.sumDests(q) })
	if err != nil {
		return nil, err
	}
	rep := sum.DestReport
	rows := make([]DestRow, 0, len(sum.Rows))
	for i, r := range sum.Rows {
		if q.Kind == DestIP && q.Info != nil && q.Text != "" {
			r.AddrInfo = q.Info(r.Key)
		}
		if q.Text == "" || q.found(&r, sum.names[i]) {
			rows = append(rows, r)
		}
	}
	slices.SortFunc(rows, func(a, b DestRow) int {
		by := 0
		switch q.Sort {
		case "users":
			by = b.Users - a.Users
		case "last":
			by = b.Last.Compare(a.Last)
		case "name":
			by = cmpKeys(a, b)
		}
		return cmp.Or(by, b.Conns-a.Conns, cmpKeys(a, b))
	})
	rep.Total = len(rows)
	rep.Rows = window(rows, q.Offset, q.Limit)
	if q.Kind == DestIP && q.Info != nil {
		for i := range rep.Rows {
			rep.Rows[i].AddrInfo = q.Info(rep.Rows[i].Key)
		}
	}
	return &rep, nil
}

func cmpKeys(a, b DestRow) int {
	x, errA := netip.ParseAddr(a.Key)
	y, errB := netip.ParseAddr(b.Key)
	if errA == nil && errB == nil {
		return x.Compare(y)
	}
	return cmp.Or(cmp.Compare(strings.ToLower(a.Org), strings.ToLower(b.Org)), cmp.Compare(a.Key, b.Key))
}

// found: the search text is in the name of the row or in what it holds.
func (q *DestQuery) found(r *DestRow, names []string) bool {
	in := r.AddrInfo
	if q.Kind != DestSite {
		if strings.Contains(strings.ToLower(in.Org), q.Text) || (in.ASN != 0 && strings.TrimPrefix(q.Text, "as") == strconv.FormatUint(uint64(in.ASN), 10)) ||
			strings.HasPrefix(strings.ToLower(in.CountryName), q.Text) {
			return true
		}
	}
	return q.Kind == DestSite && strings.Contains(r.Title, q.Text) ||
		slices.ContainsFunc(names, func(n string) bool { return strings.Contains(n, q.Text) })
}

// Dest tells everything about one row of the list.
func (s *Store) Dest(q DestQuery, want string) (*DestDetail, error) {
	q.clean()
	if q.Limit <= 0 {
		q.Limit = 50
	}
	w := q.walk()
	w.r.times = true
	names, users := map[int32]*partAcc{}, map[int32]*partAcc{}
	from := map[int32]map[int32]*ipAcc{} // user → address
	marks := map[int32]string{}          // name → why it is Russian
	part := func(m map[int32]*partAcc, k int32) *partAcc {
		p := m[k]
		if p == nil {
			p = &partAcc{}
			m[k] = p
		}
		return p
	}
	err := w.run(s, func(g *winGroup) {
		for _, d := range g.dests {
			a := w.of.of(d.host)
			if a == nil || a.key != want {
				continue
			}
			w.into(a, g.user, d)
			at := w.when(d)
			part(names, d.host).add(g.user, d, at)
			if why := w.russian(d.host); why != "" {
				marks[d.host] = why
			}
			part(users, g.user).add(g.user, d, at)
			if from[g.user] == nil {
				from[g.user] = map[int32]*ipAcc{}
			}
			addr(from[g.user], g.ip).add(int(d.n), w.node, at)
		}
	})
	if err != nil {
		return nil, err
	}
	a := w.accs[want]
	if a == nil {
		a = &destAcc{key: want, spark: make([]int, destBuckets)}
	}
	out := &DestDetail{Row: w.destRow(a)}
	if q.Kind == DestIP && q.Info != nil {
		out.Row.AddrInfo = q.Info(want)
	}
	list := func(m map[int32]*partAcc, n *words) []DestPart {
		l := make([]DestPart, 0, len(m))
		for id, p := range m {
			l = append(l, DestPart{Name: n.list[id], Conns: p.conns, Users: p.users.n, Ports: w.ports(&p.ports, 4), Last: p.last})
		}
		slices.SortFunc(l, func(a, b DestPart) int { return cmp.Or(b.Conns-a.Conns, cmp.Compare(a.Name, b.Name)) })
		return l
	}
	all, who := list(names, &w.r.hosts), list(users, &w.r.users)
	// The question about clients is who was there and when.
	slices.SortStableFunc(who, func(a, b DestPart) int { return b.Last.Compare(a.Last) })
	out.Names, out.UserList = first(all, q.Limit), first(who, q.Limit)
	out.MoreNames, out.MoreUsers = len(all)-len(out.Names), len(who)-len(out.UserList)
	for i := range out.UserList {
		u := &out.UserList[i]
		for ip, a := range from[w.r.users.id([]byte(u.Name))] {
			if ip == 0 {
				u.Unsure = a.conns
				continue
			}
			u.Addrs = append(u.Addrs, ClientAddr{IP: w.r.ips.list[ip], Conns: a.conns, Nodes: a.nodes.sorted(), Last: a.last})
		}
		slices.SortFunc(u.Addrs, func(a, b ClientAddr) int {
			return cmp.Or(b.Last.Compare(a.Last), b.Conns-a.Conns, cmp.Compare(a.IP, b.IP))
		})
		u.Addrs = u.Addrs[:min(len(u.Addrs), maxAddrs)]
	}
	for i := range out.Names {
		n := &out.Names[i]
		if q.Kind == DestNet && q.Info != nil {
			n.AddrInfo = q.Info(n.Name)
		}
		n.Ru = marks[w.r.hosts.id([]byte(n.Name))]
	}
	return out, nil
}
