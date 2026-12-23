package telemetry

import (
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
	Limit    int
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

type UserRow struct {
	User  string `json:"user"`
	Conns int    `json:"conns"`
	IPs   int    `json:"ips"`
	Hosts int    `json:"hosts"`
	// Ru counts the connections to Russian addresses that went through.
	Ru    int       `json:"ru,omitempty"`
	Nodes []string  `json:"nodes"`
	First time.Time `json:"first"`
	Last  time.Time `json:"last"`
}

type IPRow struct {
	IP    string    `json:"ip"`
	Conns int       `json:"conns"`
	Users []string  `json:"users,omitempty"`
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
	Dropped  int       `json:"dropped"`
	Timeline []Point   `json:"timeline"`
	TopUsers []UserRow `json:"topUsers"`
	TopIPs   []IPRow   `json:"topIps"`
	Rejects  []IPRow   `json:"rejects"`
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
	ips, hosts  map[string]bool
	nodes       map[string]bool
	first, last time.Time
}

type ipAcc struct {
	conns int
	users map[string]bool
	nodes map[string]bool
	last  time.Time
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

// matcher tells which users of a window fit the filter: the log ties an
// address or a site to a user, not to each other.
func (q *XrayQuery) matcher(w *nodeproto.XrayWindow) func(string) bool {
	if q.User == "" && q.IP == "" && !q.byDest() {
		return func(string) bool { return true }
	}
	set := map[string]bool{}
	for _, c := range w.Conns {
		if (q.User == "" || strings.EqualFold(c.User, q.User)) && (q.IP == "" || c.IP == q.IP) {
			set[c.User] = true
		}
	}
	if q.byDest() {
		hs := map[string]bool{}
		for i := range w.Dests {
			if dst := &w.Dests[i]; set[dst.User] && q.destOK(dst) {
				hs[dst.User] = true
			}
		}
		set = hs
	}
	return func(u string) bool { return set[u] }
}

func (q *XrayQuery) clean() {
	q.User, q.IP, q.Host = strings.TrimSpace(q.User), strings.TrimSpace(q.IP), strings.ToLower(strings.TrimSpace(q.Host))
	if q.Limit <= 0 {
		q.Limit = 50
	}
}

// QueryXray sums up the stored windows.
func (s *Store) QueryXray(q XrayQuery) (*XrayReport, error) {
	q.clean()
	rep := &XrayReport{From: q.From, To: q.To}
	users := map[string]*userAcc{}
	ips := map[string]*ipAcc{}
	rejects := map[string]*ipAcc{}
	timeline := map[int64]*Point{}
	allUsers := map[string]bool{}

	err := s.eachXray(q.From, q.To, q.Node, func(node string, start, at time.Time, w *nodeproto.XrayWindow) {
		match := q.matcher(w)
		pt := timeline[start.Unix()]
		if pt == nil {
			pt = &Point{At: start}
			timeline[start.Unix()] = pt
		}
		winUsers := map[string]bool{}
		for _, c := range w.Conns {
			if !match(c.User) || (q.IP != "" && c.IP != q.IP) {
				continue
			}
			winUsers[c.User] = true
			last := nodeproto.LastIn(start, c.S, at)
			u := users[c.User]
			if u == nil {
				u = &userAcc{ips: map[string]bool{}, hosts: map[string]bool{}, nodes: map[string]bool{}, first: last}
				users[c.User] = u
			}
			if !q.byDest() {
				u.conns += c.N
				rep.Conns += c.N
				pt.Conns += c.N
			}
			u.ips[c.IP], u.nodes[node] = true, true
			if last.After(u.last) {
				u.last = last
			}
			if last.Before(u.first) {
				u.first = last
			}
			ip := ips[c.IP]
			if ip == nil {
				ip = &ipAcc{users: map[string]bool{}, nodes: map[string]bool{}}
				ips[c.IP] = ip
			}
			ip.conns += c.N
			ip.users[c.User], ip.nodes[node] = true, true
			if last.After(ip.last) {
				ip.last = last
			}
		}
		for i := range w.Dests {
			dst := &w.Dests[i]
			if !match(dst.User) || !q.destOK(dst) {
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
			}
		}
		for u := range winUsers {
			allUsers[u] = true
		}
		pt.Users += len(winUsers)
		if q.User == "" && !q.byDest() {
			for _, r := range w.Rejects {
				if q.IP != "" && r.IP != q.IP {
					continue
				}
				rep.Rejected += r.N
				ra := rejects[r.IP]
				if ra == nil {
					ra = &ipAcc{nodes: map[string]bool{}}
					rejects[r.IP] = ra
				}
				ra.conns += r.N
				ra.nodes[node] = true
				if last := nodeproto.LastIn(start, r.S, at); last.After(ra.last) {
					ra.last = last
				}
			}
		}
		rep.Dropped += w.Dropped
	})
	if err != nil {
		return nil, err
	}

	rep.Users, rep.IPs = len(allUsers), len(ips)
	for _, p := range timeline {
		rep.Timeline = append(rep.Timeline, *p)
	}
	sort.Slice(rep.Timeline, func(i, j int) bool { return rep.Timeline[i].At.Before(rep.Timeline[j].At) })

	for name, u := range users {
		if u.conns == 0 && len(u.hosts) == 0 {
			continue
		}
		rep.TopUsers = append(rep.TopUsers, UserRow{User: name, Conns: u.conns, IPs: len(u.ips), Hosts: len(u.hosts), Ru: u.ru, Nodes: keys(u.nodes), First: u.first, Last: u.last})
	}
	sort.Slice(rep.TopUsers, func(i, j int) bool { return rep.TopUsers[i].Conns > rep.TopUsers[j].Conns })
	for addr, a := range ips {
		rep.TopIPs = append(rep.TopIPs, IPRow{IP: addr, Conns: a.conns, Users: first(keys(a.users), 5), Nodes: keys(a.nodes), Last: a.last})
	}
	sort.Slice(rep.TopIPs, func(i, j int) bool { return rep.TopIPs[i].Conns > rep.TopIPs[j].Conns })
	for addr, a := range rejects {
		rep.Rejects = append(rep.Rejects, IPRow{IP: addr, Conns: a.conns, Nodes: keys(a.nodes), Last: a.last})
	}
	sort.Slice(rep.Rejects, func(i, j int) bool { return rep.Rejects[i].Conns > rep.Rejects[j].Conns })

	rep.TopUsers, rep.TopIPs, rep.Rejects = first(rep.TopUsers, q.Limit), first(rep.TopIPs, q.Limit), first(rep.Rejects, q.Limit)
	if rep.Timeline == nil {
		rep.Timeline = []Point{}
	}
	return rep, nil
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
