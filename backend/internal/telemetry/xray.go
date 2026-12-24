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
	// OnlyBlocked keeps only what Xray sent to a blocking outbound.
	OnlyBlocked bool
}

// byDest: the filter picks destinations, so connections are counted by them.
func (q *XrayQuery) byDest() bool { return q.Host != "" || q.OnlyRu || q.OnlyBlocked }

func (q *XrayQuery) destOK(d *nodeproto.XrayDest) bool {
	return (!q.OnlyBlocked || Blocked(d.Out)) && (q.Host == "" || hostMatch(d.Host, q.Host)) && (!q.OnlyRu || q.Ru != nil && q.Ru(d.Host) != "")
}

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
	ips         map[string]*ipAcc
	hosts       map[string]bool
	nodes       map[string]bool
	first, last time.Time
}

type ipAcc struct {
	conns int
	nodes map[string]bool
	last  time.Time
}

func (a *ipAcc) add(n int, node string, at time.Time) {
	a.conns += n
	a.nodes[node] = true
	if at.After(a.last) {
		a.last = at
	}
}

func addr(m map[string]*ipAcc, ip string) *ipAcc {
	a := m[ip]
	if a == nil {
		a = &ipAcc{nodes: map[string]bool{}}
		m[ip] = a
	}
	return a
}

// eachXray calls fn for every stored window that overlaps [from, to]; at is
// when its lines happened at the latest.
func (s *Store) eachXray(from, to time.Time, node string, fn func(node string, start, at time.Time, w *nodeproto.XrayWindow)) error {
	return s.db.View(func(tx *bolt.Tx) error {
		root := tx.Bucket(bXray)
		for d := from.UTC().Truncate(24 * time.Hour); !d.After(to); d = d.Add(24 * time.Hour) {
			b := root.Bucket(day(d))
			if b == nil {
				continue
			}
			err := b.ForEach(func(k, v []byte) error {
				ts, n, ok := strings.Cut(string(k), "|")
				if !ok || (node != "" && n != node) {
					return nil
				}
				sec, _ := strconv.ParseInt(ts, 10, 64)
				start := time.Unix(sec, 0).UTC()
				if start.Before(from.Add(-windowLen)) || start.After(to) {
					return nil
				}
				at := start.Add(windowLen)
				if at.After(to) {
					at = to
				}
				var w nodeproto.XrayWindow
				if json.Unmarshal(v, &w) == nil {
					fn(n, start, at, &w)
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// addresses puts the client's address on the destinations of an old agent
// where there is no doubt: the client had one address in that window.
func addresses(w *nodeproto.XrayWindow) {
	var only map[string]string
	for i := range w.Dests {
		d := &w.Dests[i]
		if d.IP != "" {
			continue
		}
		if only == nil {
			only = map[string]string{}
			for _, c := range w.Conns {
				if was, ok := only[c.User]; ok && was != c.IP {
					only[c.User] = ""
				} else {
					only[c.User] = c.IP
				}
			}
		}
		d.IP = only[d.User]
	}
}

// matcher tells which users of a window, and from which address, fit the
// filter. An old agent ties an address or a site to a user, not to each
// other: with an empty address any of the user's fits.
func (q *XrayQuery) matcher(w *nodeproto.XrayWindow) func(user, ip string) bool {
	if q.User == "" && q.IP == "" && !q.byDest() {
		return func(string, string) bool { return true }
	}
	addresses(w)
	type who struct{ user, ip string }
	set := map[who]bool{}
	for _, c := range w.Conns {
		if (q.User == "" || strings.EqualFold(c.User, q.User)) && (q.IP == "" || c.IP == q.IP) {
			set[who{c.User, c.IP}] = true
			set[who{c.User, ""}] = true
		}
	}
	if !q.byDest() {
		return func(u, ip string) bool { return set[who{u, ip}] }
	}
	hs, loose := map[who]bool{}, map[string]bool{}
	for i := range w.Dests {
		if d := &w.Dests[i]; set[who{d.User, d.IP}] && q.destOK(d) {
			hs[who{d.User, d.IP}] = true
			loose[d.User] = loose[d.User] || d.IP == ""
		}
	}
	return func(u, ip string) bool { return hs[who{u, ip}] || loose[u] && set[who{u, ip}] }
}

func (q *XrayQuery) clean() {
	q.User, q.IP, q.Host = strings.TrimSpace(q.User), strings.TrimSpace(q.IP), strings.ToLower(strings.TrimSpace(q.Host))
}

// QueryXray sums up the stored windows.
func (s *Store) QueryXray(q XrayQuery) (*XrayReport, error) {
	q.clean()
	rep := &XrayReport{From: q.From, To: q.To}
	users := map[string]*userAcc{}
	ips := map[string]bool{}
	rejects := map[string]*ipAcc{}
	timeline := map[int64]*Point{}

	err := s.eachXray(q.From, q.To, q.Node, func(node string, start, at time.Time, w *nodeproto.XrayWindow) {
		match := q.matcher(w)
		pt := timeline[start.Unix()]
		if pt == nil {
			pt = &Point{At: start}
			timeline[start.Unix()] = pt
		}
		winUsers := map[string]bool{}
		for _, c := range w.Conns {
			if !match(c.User, c.IP) {
				continue
			}
			winUsers[c.User], ips[c.IP] = true, true
			last := nodeproto.LastIn(start, c.S, at)
			u := users[c.User]
			if u == nil {
				u = &userAcc{ips: map[string]*ipAcc{}, hosts: map[string]bool{}, nodes: map[string]bool{}, first: last}
				users[c.User] = u
			}
			n := c.N
			if q.byDest() {
				n = 0 // only those to the destinations count, below
			}
			u.conns += n
			rep.Conns += n
			pt.Conns += n
			addr(u.ips, c.IP).add(n, node, last)
			u.nodes[node] = true
			if last.After(u.last) {
				u.last = last
			}
			if last.Before(u.first) {
				u.first = last
			}
		}
		for i := range w.Dests {
			dst := &w.Dests[i]
			if !match(dst.User, dst.IP) || !q.destOK(dst) {
				continue
			}
			u := users[dst.User]
			if u == nil {
				continue
			}
			u.hosts[dst.Host] = true
			if q.Ru != nil && !Blocked(dst.Out) && q.Ru(dst.Host) != "" {
				u.ru += dst.N
			}
			if q.byDest() {
				u.conns += dst.N
				rep.Conns += dst.N
				pt.Conns += dst.N
				if a := u.ips[dst.IP]; a != nil {
					a.conns += dst.N
				}
			}
		}
		pt.Users += len(winUsers)
		if q.User == "" && !q.byDest() {
			for _, r := range w.Rejects {
				if q.IP != "" && r.IP != q.IP {
					continue
				}
				rep.Rejected += r.N
				addr(rejects, r.IP).add(r.N, node, nodeproto.LastIn(start, r.S, at))
			}
		}
		rep.Dropped += w.Dropped
	})
	if err != nil {
		return nil, err
	}

	rep.IPs, rep.RejectIPs = len(ips), len(rejects)
	rep.Timeline = make([]Point, 0, len(timeline))
	for _, p := range timeline {
		rep.Timeline = append(rep.Timeline, *p)
	}
	sort.Slice(rep.Timeline, func(i, j int) bool { return rep.Timeline[i].At.Before(rep.Timeline[j].At) })

	for name, u := range users {
		row := UserRow{User: name, Conns: u.conns, IPs: len(u.ips), Hosts: len(u.hosts), Ru: u.ru, Nodes: keys(u.nodes), First: u.first, Last: u.last}
		for ip, a := range u.ips {
			row.Addrs = append(row.Addrs, ClientAddr{IP: ip, Conns: a.conns, Nodes: keys(a.nodes), Last: a.last})
		}
		slices.SortFunc(row.Addrs, func(a, b ClientAddr) int {
			return cmp.Or(b.Last.Compare(a.Last), b.Conns-a.Conns, cmp.Compare(a.IP, b.IP))
		})
		row.Addrs = first(row.Addrs, maxAddrs)
		rep.Clients = append(rep.Clients, row)
	}
	rep.Users = len(rep.Clients)
	SortClients(rep.Clients, "")
	for ip, a := range rejects {
		rep.Rejects = append(rep.Rejects, IPRow{IP: ip, Conns: a.conns, Nodes: keys(a.nodes), Last: a.last})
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

// EachXrayConn calls fn for every client address (and refused source, with
// reject set) in the windows that overlap [from, to].
func (s *Store) EachXrayConn(from, to time.Time, node string, fn func(node string, at time.Time, c nodeproto.XrayConn, reject bool)) error {
	return s.eachXray(from, to, node, func(n string, start, _ time.Time, w *nodeproto.XrayWindow) {
		end := start.Add(windowLen)
		for _, c := range w.Conns {
			fn(n, nodeproto.LastIn(start, c.S, end), c, false)
		}
		for _, c := range w.Rejects {
			fn(n, nodeproto.LastIn(start, c.S, end), c, true)
		}
	})
}
