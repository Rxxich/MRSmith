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
}

// windowLen is how long one agent summary covers.
const windowLen = 5 * time.Minute

type Point struct {
	At    time.Time `json:"at"`
	Conns int       `json:"conns"`
	Users int       `json:"users"`
}

type UserRow struct {
	User  string    `json:"user"`
	Conns int       `json:"conns"`
	IPs   int       `json:"ips"`
	Hosts int       `json:"hosts"`
	Nodes []string  `json:"nodes"`
	First time.Time `json:"first"`
	Last  time.Time `json:"last"`
}

type HostRow struct {
	Host  string    `json:"host"`
	Conns int       `json:"conns"`
	Users int       `json:"users"`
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
	Hosts    int       `json:"hosts"`
	Rejected int       `json:"rejected"`
	Dropped  int       `json:"dropped"`
	Timeline []Point   `json:"timeline"`
	TopUsers []UserRow `json:"topUsers"`
	TopHosts []HostRow `json:"topHosts"`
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
	conns       int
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

// QueryXray sums up the stored windows.
func (s *Store) QueryXray(q XrayQuery) (*XrayReport, error) {
	q.User, q.IP, q.Host = strings.TrimSpace(q.User), strings.TrimSpace(q.IP), strings.ToLower(strings.TrimSpace(q.Host))
	if q.Limit <= 0 {
		q.Limit = 50
	}
	rep := &XrayReport{From: q.From, To: q.To}
	users := map[string]*userAcc{}
	hosts := map[string]*HostRow{}
	hostUsers := map[string]map[string]bool{}
	ips := map[string]*ipAcc{}
	rejects := map[string]*ipAcc{}
	timeline := map[int64]*Point{}
	allUsers := map[string]bool{}

	err := s.db.View(func(tx *bolt.Tx) error {
		root := tx.Bucket(bXray)
		for d := q.From.UTC().Truncate(24 * time.Hour); !d.After(q.To); d = d.Add(24 * time.Hour) {
			b := root.Bucket(day(d))
			if b == nil {
				continue
			}
			err := b.ForEach(func(k, v []byte) error {
				ts, node, ok := strings.Cut(string(k), "|")
				if !ok || (q.Node != "" && node != q.Node) {
					return nil
				}
				sec, _ := strconv.ParseInt(ts, 10, 64)
				start := time.Unix(sec, 0).UTC()
				if start.Before(q.From.Add(-windowLen)) || start.After(q.To) {
					return nil
				}
				// Lines of a window happened up to its end.
				at := start.Add(windowLen)
				if at.After(q.To) {
					at = q.To
				}
				var w nodeproto.XrayWindow
				if json.Unmarshal(v, &w) != nil {
					return nil
				}
				// Who matches the filter in this window.
				match := func(string) bool { return true }
				if q.User != "" || q.IP != "" || q.Host != "" {
					set := map[string]bool{}
					for _, c := range w.Conns {
						if (q.User == "" || strings.EqualFold(c.User, q.User)) && (q.IP == "" || c.IP == q.IP) {
							set[c.User] = true
						}
					}
					if q.Host != "" {
						hs := map[string]bool{}
						for _, dst := range w.Dests {
							if set[dst.User] && hostMatch(dst.Host, q.Host) {
								hs[dst.User] = true
							}
						}
						set = hs
					}
					match = func(u string) bool { return set[u] }
				}
				pt := timeline[sec]
				if pt == nil {
					pt = &Point{At: start}
					timeline[sec] = pt
				}
				winUsers := map[string]bool{}
				for _, c := range w.Conns {
					if !match(c.User) || (q.IP != "" && c.IP != q.IP) {
						continue
					}
					winUsers[c.User] = true
					u := users[c.User]
					if u == nil {
						u = &userAcc{ips: map[string]bool{}, hosts: map[string]bool{}, nodes: map[string]bool{}, first: at}
						users[c.User] = u
					}
					if q.Host == "" {
						u.conns += c.N
						rep.Conns += c.N
						pt.Conns += c.N
					}
					u.ips[c.IP], u.nodes[node] = true, true
					if at.After(u.last) {
						u.last = at
					}
					if at.Before(u.first) {
						u.first = at
					}
					ip := ips[c.IP]
					if ip == nil {
						ip = &ipAcc{users: map[string]bool{}, nodes: map[string]bool{}}
						ips[c.IP] = ip
					}
					ip.conns += c.N
					ip.users[c.User], ip.nodes[node] = true, true
					if at.After(ip.last) {
						ip.last = at
					}
				}
				for _, dst := range w.Dests {
					if !match(dst.User) || (q.Host != "" && !hostMatch(dst.Host, q.Host)) {
						continue
					}
					u := users[dst.User]
					if u == nil {
						continue
					}
					u.hosts[dst.Host] = true
					if q.Host != "" {
						u.conns += dst.N
						rep.Conns += dst.N
						pt.Conns += dst.N
					}
					h := hosts[dst.Host]
					if h == nil {
						h = &HostRow{Host: dst.Host}
						hosts[dst.Host] = h
						hostUsers[dst.Host] = map[string]bool{}
					}
					h.Conns += dst.N
					hostUsers[dst.Host][dst.User] = true
					if at.After(h.Last) {
						h.Last = at
					}
				}
				for u := range winUsers {
					allUsers[u] = true
				}
				pt.Users += len(winUsers)
				if q.User == "" && q.Host == "" {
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
						if at.After(ra.last) {
							ra.last = at
						}
					}
				}
				rep.Dropped += w.Dropped
				return nil
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	rep.Users, rep.IPs, rep.Hosts = len(allUsers), len(ips), len(hosts)
	for _, p := range timeline {
		rep.Timeline = append(rep.Timeline, *p)
	}
	sort.Slice(rep.Timeline, func(i, j int) bool { return rep.Timeline[i].At.Before(rep.Timeline[j].At) })

	for name, u := range users {
		if u.conns == 0 && len(u.hosts) == 0 {
			continue
		}
		rep.TopUsers = append(rep.TopUsers, UserRow{User: name, Conns: u.conns, IPs: len(u.ips), Hosts: len(u.hosts), Nodes: keys(u.nodes), First: u.first, Last: u.last})
	}
	sort.Slice(rep.TopUsers, func(i, j int) bool { return rep.TopUsers[i].Conns > rep.TopUsers[j].Conns })
	for name, h := range hosts {
		h.Users = len(hostUsers[name])
		rep.TopHosts = append(rep.TopHosts, *h)
	}
	sort.Slice(rep.TopHosts, func(i, j int) bool { return rep.TopHosts[i].Conns > rep.TopHosts[j].Conns })
	for addr, a := range ips {
		rep.TopIPs = append(rep.TopIPs, IPRow{IP: addr, Conns: a.conns, Users: first(keys(a.users), 5), Nodes: keys(a.nodes), Last: a.last})
	}
	sort.Slice(rep.TopIPs, func(i, j int) bool { return rep.TopIPs[i].Conns > rep.TopIPs[j].Conns })
	for addr, a := range rejects {
		rep.Rejects = append(rep.Rejects, IPRow{IP: addr, Conns: a.conns, Nodes: keys(a.nodes), Last: a.last})
	}
	sort.Slice(rep.Rejects, func(i, j int) bool { return rep.Rejects[i].Conns > rep.Rejects[j].Conns })

	rep.TopUsers, rep.TopHosts, rep.TopIPs, rep.Rejects = first(rep.TopUsers, q.Limit), first(rep.TopHosts, q.Limit), first(rep.TopIPs, q.Limit), first(rep.Rejects, q.Limit)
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
				var w nodeproto.XrayWindow
				if json.Unmarshal(v, &w) != nil {
					return nil
				}
				at := start.Add(windowLen)
				for _, c := range w.Conns {
					fn(n, at, c, false)
				}
				for _, c := range w.Rejects {
					fn(n, at, c, true)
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
