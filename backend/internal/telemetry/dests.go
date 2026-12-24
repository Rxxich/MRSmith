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

type partAcc struct {
	conns int
	users map[string]bool
	ports map[int]int
	last  time.Time
}

type destAcc struct {
	partAcc
	names map[string]bool
	outs  map[string]int
	nodes map[string]bool
	first time.Time
	spark []int
	info  AddrInfo
	// why and through: DestRow.Ru and RuConns
	why     string
	through int
}

func (a *partAcc) add(d *nodeproto.XrayDest, at time.Time) {
	a.conns += d.N
	a.users[d.User] = true
	if d.Port != 0 {
		a.ports[d.Port] += d.N
	}
	if at.After(a.last) {
		a.last = at
	}
}

func newPart() partAcc { return partAcc{users: map[string]bool{}, ports: map[int]int{}} }

// byCount lists keys, the most frequent first.
func byCount[K cmp.Ordered](m map[K]int, n int) []K {
	out := make([]K, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b K) int { return cmp.Or(m[b]-m[a], cmp.Compare(a, b)) })
	return out[:min(n, len(out))]
}

// dests walks the destinations that fit the filter.
func (s *Store) dests(q *XrayQuery, fn func(node string, start, at time.Time, d *nodeproto.XrayDest)) error {
	return s.eachXray(q.From, q.To, q.Node, func(node string, start, at time.Time, w *nodeproto.XrayWindow) {
		match := q.matcher(w)
		addresses(w)
		for i := range w.Dests {
			d := &w.Dests[i]
			if match(d.User, d.IP) && q.destOK(d) {
				fn(node, start, at, d)
			}
		}
	})
}

// keyer names the row a destination belongs to ("" — another kind).
func (q *DestQuery) keyer() func(host string) (string, AddrInfo) {
	type res struct {
		key  string
		info AddrInfo
	}
	memo := map[string]res{}
	return func(host string) (string, AddrInfo) {
		if r, ok := memo[host]; ok {
			return r.key, r.info
		}
		var r res
		switch addr := isAddr(host); {
		case q.Kind == DestSite && !addr:
			r.key = SiteOf(host)
		case q.Kind == DestIP && addr:
			r.key = host
		case q.Kind == DestNet && addr && q.Info != nil:
			in := q.Info(host)
			r.key = strconv.FormatUint(uint64(in.ASN), 10)
			r.info = AddrInfo{ASN: in.ASN, Org: in.Org}
		}
		memo[host] = r
		return r.key, r.info
	}
}

func (a *destAcc) row(key string) DestRow {
	title, err := idna.ToUnicode(key)
	if err != nil || title == key {
		title = ""
	}
	return DestRow{Key: key, Title: title, Conns: a.conns, Users: len(a.users), Names: len(a.names), Ports: byCount(a.ports, 6), Outs: byCount(a.outs, 4),
		Nodes: keys(a.nodes), First: a.first, Last: a.last, Spark: a.spark, Ru: a.why, RuConns: a.through, AddrInfo: a.info}
}

func (q *DestQuery) into(a *destAcc, node string, start, at time.Time, d *nodeproto.XrayDest) {
	a.add(d, at)
	a.names[d.Host], a.nodes[node] = true, true
	if d.Out != "" {
		a.outs[d.Out] += d.N
	}
	if q.Ru != nil {
		if why := q.Ru(d.Host); why != "" {
			a.why = why
			if !Blocked(d.Out) {
				a.through += d.N
			}
		}
	}
	if a.first.IsZero() || start.Before(a.first) {
		a.first = start
	}
	i := int(float64(start.Sub(q.From)) / float64(q.To.Sub(q.From)) * destBuckets)
	a.spark[min(max(i, 0), destBuckets-1)] += d.N
}

func newDest(info AddrInfo) *destAcc {
	return &destAcc{partAcc: newPart(), names: map[string]bool{}, outs: map[string]int{}, nodes: map[string]bool{}, spark: make([]int, destBuckets), info: info}
}

// QueryDests lists the destinations of one kind, a page at a time.
func (s *Store) QueryDests(q DestQuery) (*DestReport, error) {
	q.clean()
	if q.Limit <= 0 {
		q.Limit = 50
	}
	q.Text = strings.ToLower(strings.TrimSpace(q.Text))
	rep := &DestReport{Rows: []DestRow{}}
	accs := map[string]*destAcc{}
	key := q.keyer()
	hosts := map[string]bool{}
	err := s.dests(&q.XrayQuery, func(node string, start, at time.Time, d *nodeproto.XrayDest) {
		hosts[d.Host] = true
		k, info := key(d.Host)
		if k == "" {
			return
		}
		rep.Conns += d.N
		a := accs[k]
		if a == nil {
			a = newDest(info)
			accs[k] = a
		}
		q.into(a, node, start, at, d)
	})
	if err != nil {
		return nil, err
	}
	sites, nets := map[string]bool{}, map[uint]bool{}
	for h := range hosts {
		if !isAddr(h) {
			sites[SiteOf(h)] = true
			continue
		}
		rep.IPs++
		if q.Info != nil {
			nets[q.Info(h).ASN] = true
		}
	}
	rep.Sites, rep.Nets = len(sites), len(nets)

	rows := make([]DestRow, 0, len(accs))
	for k, a := range accs {
		if q.Kind == DestIP && q.Info != nil && q.Text != "" {
			a.info = q.Info(k)
		}
		if q.Text == "" || q.found(k, a) {
			rows = append(rows, a.row(k))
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
	return rep, nil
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
func (q *DestQuery) found(key string, a *destAcc) bool {
	in := a.info
	if q.Kind != DestSite {
		if strings.Contains(strings.ToLower(in.Org), q.Text) || (in.ASN != 0 && strings.TrimPrefix(q.Text, "as") == strconv.FormatUint(uint64(in.ASN), 10)) ||
			strings.HasPrefix(strings.ToLower(in.CountryName), q.Text) {
			return true
		}
	}
	if q.Kind == DestSite {
		if title, err := idna.ToUnicode(key); err == nil && strings.Contains(title, q.Text) {
			return true
		}
	}
	for n := range a.names {
		if strings.Contains(n, q.Text) {
			return true
		}
	}
	return false
}

// Dest tells everything about one row of the list.
func (s *Store) Dest(q DestQuery, want string) (*DestDetail, error) {
	q.clean()
	if q.Limit <= 0 {
		q.Limit = 50
	}
	key := q.keyer()
	a := newDest(AddrInfo{})
	names, users := map[string]*partAcc{}, map[string]*partAcc{}
	from := map[string]map[string]*ipAcc{} // user → address
	part := func(m map[string]*partAcc, k string) *partAcc {
		p := m[k]
		if p == nil {
			n := newPart()
			p = &n
			m[k] = p
		}
		return p
	}
	err := s.dests(&q.XrayQuery, func(node string, start, at time.Time, d *nodeproto.XrayDest) {
		k, info := key(d.Host)
		if k == "" || k != want {
			return
		}
		a.info = info
		q.into(a, node, start, at, d)
		part(names, d.Host).add(d, at)
		part(users, d.User).add(d, at)
		if from[d.User] == nil {
			from[d.User] = map[string]*ipAcc{}
		}
		addr(from[d.User], d.IP).add(d.N, node, at)
	})
	if err != nil {
		return nil, err
	}
	out := &DestDetail{Row: a.row(want)}
	if q.Kind == DestIP && q.Info != nil {
		out.Row.AddrInfo = q.Info(want)
	}
	list := func(m map[string]*partAcc) []DestPart {
		l := make([]DestPart, 0, len(m))
		for n, p := range m {
			l = append(l, DestPart{Name: n, Conns: p.conns, Users: len(p.users), Ports: byCount(p.ports, 4), Last: p.last})
		}
		slices.SortFunc(l, func(a, b DestPart) int { return cmp.Or(b.Conns-a.Conns, cmp.Compare(a.Name, b.Name)) })
		return l
	}
	all, who := list(names), list(users)
	out.Names, out.UserList = first(all, q.Limit), first(who, q.Limit)
	out.MoreNames, out.MoreUsers = len(all)-len(out.Names), len(who)-len(out.UserList)
	for i := range out.UserList {
		u := &out.UserList[i]
		for ip, a := range from[u.Name] {
			if ip == "" {
				u.Unsure = a.conns
				continue
			}
			u.Addrs = append(u.Addrs, ClientAddr{IP: ip, Conns: a.conns, Nodes: keys(a.nodes), Last: a.last})
		}
		slices.SortFunc(u.Addrs, func(a, b ClientAddr) int { return cmp.Or(b.Conns-a.Conns, cmp.Compare(a.IP, b.IP)) })
		u.Addrs = u.Addrs[:min(len(u.Addrs), maxAddrs)]
	}
	for i := range out.Names {
		n := &out.Names[i]
		if q.Kind == DestNet && q.Info != nil {
			n.AddrInfo = q.Info(n.Name)
		}
		if q.Ru != nil {
			n.Ru = q.Ru(n.Name)
		}
	}
	return out, nil
}
