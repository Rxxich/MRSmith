package telemetry

import (
	"cmp"
	"encoding/json"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/nodeproto"
)

// What the torrent watch of the nodes counted: windows of five minutes by day.
var bTorrent = []byte("torrent") // day → "unix|node" → TorrentWindow

const (
	maxTorrentBytes = 1 << 43 // more no network card moves in five minutes
	torrentPoints   = 168     // of the chart
	// TorrentRows bounds the lists of a report.
	TorrentRows = 200
)

// AddTorrents saves windows of a node; one sent twice replaces itself.
func (s *Store) AddTorrents(node string, ws []nodeproto.TorrentWindow) error {
	if len(ws) == 0 {
		return nil
	}
	if err := s.room(); err != nil {
		return err
	}
	now := s.now()
	return s.db.Update(func(tx *bolt.Tx) error {
		for _, w := range ws[:min(len(ws), nodeproto.MaxTorrentWindows)] {
			w = cleanTorrent(w)
			if w.Secs == 0 || w.From.Before(now.Add(-s.keep)) || w.From.After(now.Add(time.Hour)) {
				continue
			}
			b, err := tx.Bucket(bTorrent).CreateBucketIfNotExists(day(w.From))
			if err != nil {
				return err
			}
			raw, err := json.Marshal(w)
			if err != nil {
				return err
			}
			if err := b.Put([]byte(strconv.FormatInt(w.From.Unix(), 10)+"|"+node), raw); err != nil {
				return err
			}
		}
		return nil
	})
}

func cleanTorrent(w nodeproto.TorrentWindow) nodeproto.TorrentWindow {
	bytes := func(n uint64) uint64 { return min(n, maxTorrentBytes) }
	times := func(n int) int { return min(max(n, 0), maxTimes) }
	w.From, w.Secs = w.From.UTC().Truncate(time.Second), min(max(w.Secs, 0), int(windowLen/time.Second))
	w.All, w.UDP, w.TCP, w.Web, w.Rest = bytes(w.All), bytes(w.UDP), bytes(w.TCP), bytes(w.Web), bytes(w.Rest)
	w.Cut = times(w.Cut)
	users := make([]nodeproto.TorrentUser, 0, min(len(w.Users), nodeproto.MaxTorrentUsers))
	for _, u := range w.Users {
		if u.IP != "" {
			a, err := netip.ParseAddr(u.IP)
			if err != nil {
				continue
			}
			u.IP = a.Unmap().String()
		}
		if len(users) == nodeproto.MaxTorrentUsers {
			break
		}
		u.User, u.Ports, u.Conns, u.Maybe = clip(u.User, 100), times(u.Ports), times(u.Conns), times(u.Maybe)
		u.UDP, u.TCP, u.MaybeTCP, u.Peers = bytes(u.UDP), bytes(u.TCP), bytes(u.MaybeTCP), times(u.Peers)
		u.Guess, u.Cut = min(u.Guess, u.TCP), times(u.Cut)
		swarm := make([]nodeproto.TorrentPort, 0, nodeproto.MaxTorrentPorts)
		for _, p := range u.Swarm[:min(len(u.Swarm), nodeproto.MaxTorrentPorts)] {
			if p.Port >= 1 && p.Port <= 65535 && p.N >= 1 && p.N <= u.Peers {
				swarm = append(swarm, p)
			}
		}
		u.Swarm = swarm
		users = append(users, u)
	}
	others := make([]nodeproto.TorrentOther, 0, min(len(w.Others), nodeproto.MaxTorrentOthers))
	for _, o := range w.Others {
		a, err := netip.ParseAddr(o.Host)
		if err != nil || o.Port < 1 || o.Port > 65535 || o.N < 1 || len(others) == nodeproto.MaxTorrentOthers {
			continue
		}
		if o.IP != "" {
			from, err := netip.ParseAddr(o.IP)
			if err != nil {
				continue
			}
			o.IP = from.Unmap().String()
		}
		o.Host, o.User, o.N = a.Unmap().String(), clip(o.User, 100), times(o.N)
		others = append(others, o)
	}
	w.Users, w.Others = users, others
	return w
}

// gamePort tells a launcher that fetches an update of its game: that is
// BitTorrent too, but all who play listen at the one port of the launcher,
// while the peers of a torrent program are at all kinds of them. The usual
// ports of torrent programs say nothing.
func gamePort(u *nodeproto.TorrentUser) int {
	if u.Peers < 3 || len(u.Swarm) == 0 {
		return 0
	}
	top := slices.MaxFunc(u.Swarm, func(a, b nodeproto.TorrentPort) int { return a.N - b.N })
	if top.N*2 <= u.Peers || top.Port >= 6881 && top.Port <= 6999 || top.Port == 51413 {
		return 0
	}
	return top.Port
}

// TorrentSum is traffic in bytes and how long it was watched.
type TorrentSum struct {
	Secs int    `json:"secs"`
	All  uint64 `json:"all"`
	UDP  uint64 `json:"udp"`
	TCP  uint64 `json:"tcp"`
}

func (t *TorrentSum) add(w *nodeproto.TorrentWindow) {
	t.Secs += w.Secs
	t.All += w.All
	t.UDP += w.UDP
	t.TCP += w.TCP
}

type TorrentNode struct {
	Node string `json:"node"`
	TorrentSum
	Clients int `json:"clients"`
}

// TorrentClient had a torrent proved.
type TorrentClient struct {
	User  string   `json:"user"`
	IPs   []string `json:"ips"`
	Nodes []string `json:"nodes"`
	UDP   uint64   `json:"udp"`
	TCP   uint64   `json:"tcp"`
	Conns int      `json:"conns"`
	// Guess is the part of TCP told by how the client behaves.
	Guess uint64 `json:"guess"`
	// Maybe are addresses nothing was proved of, MaybeTCP their bytes.
	Maybe    int       `json:"maybe"`
	MaybeTCP uint64    `json:"maybeTcp"`
	Cut      int       `json:"cut"` // peers it was cut off from
	First    time.Time `json:"first"`
	Last     time.Time `json:"last"`
	// Times is in how many windows of five minutes there was a torrent.
	Times int `json:"times"`
	// Peers is the most it exchanged data with in five minutes.
	Peers int `json:"peers"`
	// Game are the bytes that look like updates of a game, GamePort the port
	// most of the peers had then.
	Game     uint64 `json:"game"`
	GamePort int    `json:"gamePort,omitempty"`
	// Swarm are the ports most peers had, Met how many peers there were in
	// all windows together.
	Swarm []nodeproto.TorrentPort `json:"swarm"`
	Met   int                     `json:"met"`

	ports map[int]int
	games map[int]uint64
}

// TorrentPlace is a peer that clients without a torrent went to as well.
type TorrentPlace struct {
	Host  string    `json:"host"`
	Port  int       `json:"port"`
	Conns int       `json:"conns"`
	Cut   bool      `json:"cut"` // blocking refused somebody here
	Users []string  `json:"users"`
	Last  time.Time `json:"last"`
	AddrInfo
}

type TorrentPoint struct {
	At  time.Time `json:"at"`
	UDP uint64    `json:"udp"`
	TCP uint64    `json:"tcp"`
}

type TorrentReport struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	TorrentSum
	// Unknown are the bytes nobody was found for.
	Unknown uint64 `json:"unknown"`
	// Game are the bytes that look like updates of games.
	Game uint64 `json:"game"`
	// Guess are the bytes of encrypted torrents, told by behaviour.
	Guess uint64 `json:"guess"`
	// The rest of the traffic: Maybe went over TCP to bare addresses from
	// clients who had a torrent, Web to ports 80 and 443, Rest over TCP to
	// other high ports, Other is all else. Agents before 1.2.3 do not tell
	// these apart: Blind.
	Maybe uint64 `json:"maybe"`
	Web   uint64 `json:"web"`
	Rest  uint64 `json:"rest"`
	Other uint64 `json:"other"`
	Blind uint64 `json:"blind"`
	// Cut is how many peers clients were cut off from, OtherCut how many
	// places clients without a torrent were. Blocked: some of the time peers were cut off.
	Cut      int  `json:"cut"`
	OtherCut int  `json:"otherCut"`
	Blocked  bool `json:"blocked"`

	Nodes   []TorrentNode   `json:"nodes"`
	Clients []TorrentClient `json:"clients"`
	Others  []TorrentPlace  `json:"others"`
	// How many there are, the lists are cut to TorrentRows.
	ClientsTotal int `json:"clientsTotal"`
	OthersTotal  int `json:"othersTotal"`
	// OtherConns and OtherUsers: whom blocking would have hit without proof.
	OtherConns int            `json:"otherConns"`
	OtherUsers int            `json:"otherUsers"`
	Step       int            `json:"step"`
	Timeline   []TorrentPoint `json:"timeline"`
}

// addOnce keeps a short list of names, each once.
func addOnce(list []string, v string, most int) []string {
	if v == "" || len(list) >= most || slices.Contains(list, v) {
		return list
	}
	return append(list, v)
}

// Torrents sums up the watch of one node or all of them.
func (s *Store) Torrents(from, to time.Time, node string) (*TorrentReport, error) {
	from, to = from.UTC(), to.UTC()
	step := windowLen
	for _, next := range []time.Duration{10 * time.Minute, 30 * time.Minute, time.Hour, 6 * time.Hour, 24 * time.Hour} {
		if to.Sub(from)/step > torrentPoints {
			step = next
		}
	}
	rep := &TorrentReport{From: from, To: to, Step: int(step / time.Second), Nodes: []TorrentNode{}, Clients: []TorrentClient{}, Others: []TorrentPlace{}, Timeline: []TorrentPoint{}}
	nodes, clients := map[string]*TorrentNode{}, map[string]*TorrentClient{}
	perNode := map[[2]string]bool{}
	type moment struct {
		who string
		at  int64
	}
	busy := map[moment]bool{} // on several nodes at once is one time
	others, points, hit := map[netip.AddrPort]*TorrentPlace{}, map[int64]*TorrentPoint{}, map[string]bool{}
	err := s.db.View(func(tx *bolt.Tx) error {
		return eachDay(tx, bTorrent, from.Add(-windowLen), to, func(v []byte, n string, start time.Time) {
			if start.Before(from.Add(-windowLen)) || node != "" && n != node {
				return
			}
			var w nodeproto.TorrentWindow
			if json.Unmarshal(v, &w) != nil {
				return
			}
			rep.add(&w)
			rep.Cut += w.Cut
			rep.Blocked = rep.Blocked || w.Block
			left := w.All - min(w.All, w.UDP+w.TCP)
			if w.Web+w.Rest == 0 {
				rep.Blind += left
			} else {
				rep.Web += w.Web
				rep.Rest += w.Rest
				rep.Other += left - min(left, w.Web+w.Rest)
			}
			nd := nodes[n]
			if nd == nil {
				nd = &TorrentNode{Node: n}
				nodes[n] = nd
			}
			nd.add(&w)
			at := start.Truncate(step)
			p := points[at.Unix()]
			if p == nil {
				p = &TorrentPoint{At: at}
				points[at.Unix()] = p
			}
			p.UDP += w.UDP
			p.TCP += w.TCP
			end := start.Add(windowLen)
			if end.After(to) {
				end = to
			}
			for _, u := range w.Users {
				if u.User == "" && u.IP == "" {
					rep.Unknown += u.UDP + u.TCP
					continue
				}
				who := cmp.Or(u.User, u.IP)
				c := clients[who]
				if c == nil {
					c = &TorrentClient{User: who, First: start, ports: map[int]int{}, games: map[int]uint64{}}
					clients[who] = c
				}
				if m := (moment{who, start.Unix()}); u.UDP+u.TCP > 0 && !busy[m] {
					c.Times++
					busy[m] = true
				}
				c.UDP += u.UDP
				c.TCP += u.TCP
				c.Conns += u.Conns
				c.Maybe += u.Maybe
				c.MaybeTCP += u.MaybeTCP
				c.Guess += u.Guess
				c.Cut += u.Cut
				rep.Guess += u.Guess
				rep.Maybe += u.MaybeTCP
				c.Peers = max(c.Peers, u.Peers)
				c.Met += u.Peers
				for _, p := range u.Swarm {
					c.ports[p.Port] += p.N
				}
				if p := gamePort(&u); p != 0 {
					c.Game += u.UDP + u.TCP
					c.games[p] += u.UDP + u.TCP
					rep.Game += u.UDP + u.TCP
				}
				if start.Before(c.First) {
					c.First = start
				}
				if end.After(c.Last) {
					c.Last = end
				}
				c.IPs, c.Nodes = addOnce(c.IPs, u.IP, 20), addOnce(c.Nodes, n, 100)
				perNode[[2]string{n, who}] = true
			}
			for _, o := range w.Others {
				a, err := netip.ParseAddr(o.Host)
				if err != nil {
					continue
				}
				k := netip.AddrPortFrom(a, uint16(o.Port))
				pl := others[k]
				if pl == nil {
					pl = &TorrentPlace{Host: o.Host, Port: o.Port}
					others[k] = pl
				}
				who := cmp.Or(o.User, o.IP)
				pl.Conns += o.N
				pl.Users = addOnce(pl.Users, who, 50)
				if end.After(pl.Last) {
					pl.Last = end
				}
				rep.OtherConns += o.N
				pl.Cut = pl.Cut || o.Cut
				hit[who] = true
			}
		})
	})
	if err != nil {
		return nil, err
	}
	for k := range perNode {
		nodes[k[0]].Clients++
	}
	for _, n := range nodes {
		rep.Nodes = append(rep.Nodes, *n)
	}
	slices.SortFunc(rep.Nodes, func(a, b TorrentNode) int {
		return cmp.Or(cmp.Compare(b.UDP+b.TCP, a.UDP+a.TCP), strings.Compare(a.Node, b.Node))
	})
	for _, c := range clients {
		c.Swarm = []nodeproto.TorrentPort{}
		for p, n := range c.ports {
			c.Swarm = append(c.Swarm, nodeproto.TorrentPort{Port: p, N: n})
		}
		slices.SortFunc(c.Swarm, func(a, b nodeproto.TorrentPort) int { return cmp.Or(b.N-a.N, a.Port-b.Port) })
		c.Swarm = c.Swarm[:min(len(c.Swarm), nodeproto.MaxTorrentPorts)]
		for p, n := range c.games {
			if was := c.games[c.GamePort]; n > was || n == was && p < c.GamePort {
				c.GamePort = p
			}
		}
		rep.Clients = append(rep.Clients, *c)
	}
	slices.SortFunc(rep.Clients, func(a, b TorrentClient) int {
		return cmp.Or(cmp.Compare(b.UDP+b.TCP, a.UDP+a.TCP), strings.Compare(a.User, b.User))
	})
	for _, o := range others {
		if o.Cut {
			rep.OtherCut++
		}
		rep.Others = append(rep.Others, *o)
	}
	slices.SortFunc(rep.Others, func(a, b TorrentPlace) int {
		if a.Cut != b.Cut { // they matter most
			if a.Cut {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(len(b.Users), len(a.Users)), cmp.Compare(b.Conns, a.Conns), strings.Compare(a.Host, b.Host), cmp.Compare(a.Port, b.Port))
	})
	for _, p := range points {
		rep.Timeline = append(rep.Timeline, *p)
	}
	slices.SortFunc(rep.Timeline, func(a, b TorrentPoint) int { return a.At.Compare(b.At) })
	rep.Rest -= min(rep.Rest, rep.Maybe)
	rep.ClientsTotal, rep.OthersTotal, rep.OtherUsers = len(rep.Clients), len(rep.Others), len(hit)
	rep.Clients = rep.Clients[:min(len(rep.Clients), TorrentRows)]
	rep.Others = rep.Others[:min(len(rep.Others), TorrentRows)]
	return rep, nil
}

// eachDay walks a bucket of days with "unix|node" keys, the earliest first.
func eachDay(tx *bolt.Tx, bucket []byte, from, to time.Time, fn func(v []byte, node string, start time.Time)) error {
	first := []byte(strconv.FormatInt(from.Unix(), 10))
	for d := from.UTC().Truncate(24 * time.Hour); !d.After(to); d = d.Add(24 * time.Hour) {
		b := tx.Bucket(bucket).Bucket(day(d))
		if b == nil {
			continue
		}
		c := b.Cursor()
		for k, v := c.Seek(first); k != nil; k, v = c.Next() {
			start, n, ok := winKey(k)
			if !ok {
				continue
			}
			if start.After(to) {
				break
			}
			fn(v, n, start)
		}
	}
	return nil
}
