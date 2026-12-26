package telemetry

import (
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/nodeproto"
)

// A request to the panel tells an address and no more. The logs of the nodes
// tell whose it was: a client came to a node from the same address, or the
// request itself went through a node, which saw the client go to the panel.

const (
	// askNear: a client seen at the address so close to the request goes
	// before one seen there within askFar. Providers give addresses anew.
	askNear = 30 * time.Minute
	askFar  = 12 * time.Hour
	// askSlack is how far the clocks of a node and the panel may differ, and
	// how long a request may take to come.
	askSlack = 30 * time.Second
	// MaxAskers is how many clients are named when it may be any of them.
	MaxAskers = 6
)

// Asked is a request to the panel.
type Asked struct {
	At time.Time
	IP string
	// Node is set when the address is that of a node: the request came
	// through it. Host is what the client asked for.
	Node, Host string
}

// Asker tells whose request it was: one client, or several of which it was
// one. IP is the client's own address, when the request showed another.
type Asker struct {
	Users []string
	IP    string
}

func addUser(l *[]string, user string) {
	if user != "" && len(*l) < MaxAskers && !slices.Contains(*l, user) {
		*l = append(*l, user)
	}
}

// Askers finds the clients behind requests; nodes are the nodes there are.
func (s *Store) Askers(list []Asked, nodes []string) ([]Asker, error) {
	out := make([]Asker, len(list))
	direct, through := map[string][]int{}, map[string][]int{}
	// An address may ask thousands of times: once in a few minutes is enough.
	type spot struct {
		ip string
		at int64
	}
	asked, as := map[spot]int{}, map[int]int{}
	for i, a := range list {
		if a.Node == "" && a.IP != "" {
			k := spot{a.IP, a.At.Unix() / int64(windowLen/time.Second)}
			if j, ok := asked[k]; ok {
				as[i] = j
				continue
			}
			asked[k] = i
		}
		if a.Node != "" {
			through[a.Node] = append(through[a.Node], i)
		} else if a.IP != "" {
			direct[a.IP] = append(direct[a.IP], i)
		}
	}
	if len(direct) > 0 {
		if err := s.askDirect(list, direct, nodes, out); err != nil {
			return nil, err
		}
	}
	for node, l := range through {
		if err := s.askThrough(node, list, l, out); err != nil {
			return nil, err
		}
	}
	for i, j := range as {
		out[i] = out[j]
	}
	return out, nil
}

func (s *Store) askDirect(list []Asked, at map[string][]int, nodes []string, out []Asker) error {
	var from, to time.Time
	for _, l := range at {
		for _, i := range l {
			if t := list[i].At; from.IsZero() || t.Before(from) {
				from = t
			}
			if t := list[i].At; t.After(to) {
				to = t
			}
		}
	}
	now := s.now()
	from, to = from.Add(-askFar), to.Add(askFar)
	if early := now.Add(-s.keep); from.Before(early) {
		from = early
	}
	if to.After(now) {
		to = now
	}
	near, far := make([][]string, len(list)), make([][]string, len(list))
	if from.Before(to) {
		r := newWinReader()
		r.noDests = true
		asked := known[[]int]{n: &r.ips, ask: func(ip string) []int { return at[ip] }}
		err := s.eachXray(from, to, "", r, func(_ string, start, end time.Time, w *winData) {
			for _, c := range w.conns {
				l := asked.of(c.ip)
				if len(l) == 0 {
					continue
				}
				last := nodeproto.LastIn(start, c.s, end)
				for _, i := range l {
					switch d := list[i].At.Sub(last).Abs(); {
					case d <= askNear:
						addUser(&near[i], r.users.list[c.user])
					case d <= askFar:
						addUser(&far[i], r.users.list[c.user])
					}
				}
			}
		})
		if err != nil {
			return err
		}
	}
	return s.db.View(func(tx *bolt.Tx) error {
		for ip, l := range at {
			for _, i := range l {
				if out[i].Users = near[i]; len(near[i]) == 0 {
					out[i].Users = far[i]
				}
				if len(out[i].Users) == 0 {
					addUser(&out[i].Users, lastAt(tx, ip, list[i].At, nodes))
				}
			}
		}
		return nil
	})
}

// lastAt is the client seen last at an address over the client days before t.
func lastAt(tx *bolt.Tx, ip string, t time.Time, nodes []string) string {
	var hit HistRow
	for n := range clientDays + 1 {
		b := tx.Bucket(bHistory).Bucket(day(t.AddDate(0, 0, -n)))
		if b == nil {
			continue
		}
		for _, node := range nodes {
			var r HistRow
			if raw := b.Get(histKey(node, HistClient, ip)); raw != nil && json.Unmarshal(raw, &r) == nil && r.Last.After(hit.Last) {
				hit = r
			}
		}
		if hit.Label != "" {
			break
		}
	}
	return hit.Label
}

// askThrough looks for the clients of one node that went to the panel when
// the requests came.
func (s *Store) askThrough(node string, list []Asked, l []int, out []Asker) error {
	slices.SortFunc(l, func(a, b int) int { return list[a].At.Compare(list[b].At) })
	hosts := map[string]bool{}
	for _, i := range l {
		hosts[list[i].Host] = true
	}
	r := newWinReader()
	r.times = true
	is := known[string]{n: &r.hosts, ask: func(h string) string {
		if h = strings.TrimSuffix(h, "."); hosts[h] {
			return h
		}
		return ""
	}}
	type found struct {
		users []string
		ip    string
	}
	near, window := make([]found, len(l)), make([]found, len(l))
	add := func(f *found, user, ip string) {
		if len(f.users) == 0 {
			f.ip = ip
		}
		addUser(&f.users, user)
	}
	oldest := s.now().Add(-s.keep)
	return s.db.View(func(tx *bolt.Tx) error {
		// Requests that lie close are looked up together.
		for a := 0; a < len(l); {
			b := a + 1
			for b < len(l) && list[l[b]].At.Sub(list[l[b-1]].At) < time.Hour {
				b++
			}
			from, to := list[l[a]].At.Add(-askSlack), list[l[b-1]].At.Add(askSlack)
			if from.Before(oldest) {
				from = oldest
			}
			err := eachWindow(tx, from, to, node, func(_, v []byte, _ string, start time.Time) error {
				w, err := r.read(v)
				if err != nil {
					return nil
				}
				length := lengthOf(v)
				end := start.Add(length)
				w.addresses()
				for _, g := range w.groups {
					for _, d := range g.dests {
						host := is.of(d.host)
						if host == "" {
							continue
						}
						user, ip := r.users.list[g.user], r.ips.list[g.ip]
						last := start.Add(time.Duration(d.s) * time.Second)
						late := last.Add(askSlack)
						if length == time.Hour {
							late = late.Add(time.Minute) // only the minute is known
						}
						// the first request that may belong to this window
						k, _ := slices.BinarySearchFunc(l[a:b], start.Add(-askSlack), func(i int, t time.Time) int { return list[i].At.Compare(t) })
						for k += a; k < b; k++ {
							t := list[l[k]].At
							if t.After(end.Add(askSlack)) {
								break
							}
							if list[l[k]].Host != host {
								continue
							}
							add(&window[k], user, ip)
							if d.s > 0 && t.Before(late) && (d.n > 1 || !t.Before(last.Add(-askSlack))) {
								add(&near[k], user, ip) // of several times only the last is known
							}
						}
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			a = b
		}
		for k, i := range l {
			f := near[k]
			if len(f.users) == 0 {
				f = window[k]
			}
			if out[i].Users = f.users; len(f.users) == 1 {
				out[i].IP = f.ip
			}
		}
		return nil
	})
}

// HostOnly is the name in a Host header, the way the logs have it.
func HostOnly(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if ap, err := netip.ParseAddrPort(host); err == nil {
		return ap.Addr().Unmap().String()
	}
	if i := strings.LastIndexByte(host, ':'); i >= 0 && !strings.Contains(host[:i], ":") {
		host = host[:i]
	}
	return clip(strings.TrimSuffix(host, "."), 255)
}
