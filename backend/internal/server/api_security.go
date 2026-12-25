package server

import (
	"fmt"
	"math"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/ipinfo"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/nodes"
	"mrsmith/internal/prefs"
	"mrsmith/internal/store"
	"mrsmith/internal/telemetry"
)

// placer finds where addresses are, once per address.
type placer struct {
	ip    *ipinfo.Service
	cache map[string]*ipinfo.Place
}

func (s *Server) newPlacer() *placer { return &placer{ip: s.ipinfo, cache: map[string]*ipinfo.Place{}} }

// place returns the spot of an address (or of the first address of a
// network), or nil.
func (p *placer) place(v string) *ipinfo.Place {
	if pl, ok := p.cache[v]; ok {
		return pl
	}
	var res *ipinfo.Place
	if p.ip != nil {
		if a, err := netip.ParseAddr(v); err == nil {
			if pl, ok := p.ip.Locate(a); ok {
				res = &pl
			}
		} else if pr, err := netip.ParsePrefix(v); err == nil {
			if pl, ok := p.ip.Locate(pr.Addr()); ok {
				res = &pl
			}
		}
	}
	p.cache[v] = res
	return res
}

func placeText(p *ipinfo.Place) string {
	switch {
	case p == nil:
		return ""
	case p.City != "" && p.CountryName != "":
		return p.City + ", " + p.CountryName
	case p.CountryName != "":
		return p.CountryName
	}
	return p.Country
}

func (s *Server) handleAlerts(w http.ResponseWriter, r *http.Request) error {
	if err := s.telemetryOn(); err != nil {
		return err
	}
	node, err := queryNode(r)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	off, n := pageOf(r)
	rep, err := s.tm.Alerts(telemetry.AlertQuery{
		Node: node, From: now.Add(-span(r, 24*time.Hour)), To: now, Text: truncate(r.URL.Query().Get("q"), 100), Limit: n, Offset: off,
	})
	if err != nil {
		return err
	}
	// Countries of the sources, weighted by alerts.
	pl := s.newPlacer()
	byCountry := map[string]int{}
	for _, c := range rep.TopIPs {
		if p := pl.place(c.Name); p != nil && p.CountryName != "" {
			byCountry[p.CountryName] += c.Count
		}
	}
	countries := make([]telemetry.Count, 0, len(byCountry))
	for k, n := range byCountry {
		countries = append(countries, telemetry.Count{Name: k, Count: n})
	}
	sort.Slice(countries, func(i, j int) bool {
		if countries[i].Count != countries[j].Count {
			return countries[i].Count > countries[j].Count
		}
		return countries[i].Name < countries[j].Name
	})
	writeJSON(w, http.StatusOK, map[string]any{"report": rep, "countries": countries, "keepDays": s.tm.KeepDays()})
	return nil
}

// guardCounter is a counter of the guard with what it dropped.
type guardCounter struct {
	Name string `json:"name"`
	// Now is packets per second in the newest samples; Total is packets
	// over Span seconds of minute averages (at most a day).
	Now   float64 `json:"now"`
	Total float64 `json:"total"`
}

// guardCounters sums the drop counters of the guard over the nodes.
func (s *Server) guardCounters(views []nodes.View, span time.Duration) ([]guardCounter, int) {
	span = min(span, 24*time.Hour)
	from := time.Now().Add(-span)
	acc := map[string]*guardCounter{}
	get := func(k string) *guardCounter {
		c := acc[k]
		if c == nil {
			c = &guardCounter{Name: k}
			acc[k] = c
		}
		return c
	}
	for _, v := range views {
		if v.Latest != nil && v.Online {
			for k, rate := range v.Latest.Guard {
				get(k).Now += rate
			}
		}
		hist, err := s.nodes.History(v.ID, nodes.RangeDay)
		if err != nil {
			continue
		}
		for _, m := range hist {
			if m.At.Before(from) {
				continue
			}
			for k, rate := range m.Guard {
				get(k).Total += rate * 60
			}
		}
	}
	out := make([]guardCounter, 0, len(acc))
	for _, c := range acc {
		c.Total = math.Round(c.Total)
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		return out[i].Name < out[j].Name
	})
	return out, int(span.Seconds())
}

// nodeViews lists the nodes, or the one asked for.
func (s *Server) nodeViews(node string) ([]nodes.View, error) {
	all, err := s.nodes.List()
	if err != nil || node == "" {
		return all, err
	}
	for _, v := range all {
		if v.ID == node {
			return []nodes.View{v}, nil
		}
	}
	return []nodes.View{}, nil
}

func (s *Server) handleBlockLists(w http.ResponseWriter, r *http.Request) error {
	if err := s.telemetryOn(); err != nil {
		return err
	}
	node, err := queryNode(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	kind := q.Get("list")
	if kind != "" && !listIDOK(kind) {
		return apperr.Bad("неизвестный список")
	}
	sp := span(r, 24*time.Hour)
	off, n := pageOf(r)
	rep, err := s.tm.BlockListHits(telemetry.ListQuery{Node: node, Since: time.Now().Add(-sp), Kind: kind, Text: truncate(q.Get("q"), 60), OnlyClients: q.Get("clients") == "1", Limit: n, Offset: off})
	if err != nil {
		return err
	}
	views, err := s.nodeViews(node)
	if err != nil {
		return err
	}
	if s.guard != nil {
		managed := map[string]bool{}
		for _, v := range views {
			managed[v.ID] = v.Info.Guard != nil && v.Info.Guard.Managed
		}
		st := s.guard.Settings()
		for i := range rep.Items {
			h := &rep.Items[i]
			h.Passed = h.Client != nil && managed[h.Node] && st.Passes(h.IP)
		}
	}
	counters, cspan := s.guardCounters(views, sp)
	type guardNode struct {
		ID    string                 `json:"id"`
		Name  string                 `json:"name"`
		Guard *nodeproto.GuardStatus `json:"guard,omitempty"`
	}
	gn := make([]guardNode, 0, len(views))
	for _, v := range views {
		gn = append(gn, guardNode{ID: v.ID, Name: v.Name, Guard: v.Info.Guard})
	}
	writeJSON(w, http.StatusOK, map[string]any{"report": rep, "counters": counters, "countersSpan": cspan, "nodes": gn})
	return nil
}

// maxPage is the most rows one page of a list has, and how many it has when
// nobody says.
const maxPage = 100

// pageOf reads ?page= (from 0) and ?size=: how many rows to skip and to give.
func pageOf(r *http.Request) (off, n int) {
	n, err := strconv.Atoi(r.URL.Query().Get("size"))
	if err != nil || n < 1 || n > maxPage {
		n = maxPage
	}
	p, err := strconv.Atoi(r.URL.Query().Get("page"))
	if err != nil || p < 0 {
		p = 0
	}
	return min(p, 100000) * n, n
}

func listIDOK(v string) bool {
	if len(v) == 0 || len(v) > 10 {
		return false
	}
	for _, c := range v {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// ---- map --------------------------------------------------------------------

// Map kinds, apart as they are apart in the data: what CrowdSec decided,
// what the nftables guard banned, block list addresses that actually
// knocked (not the lists themselves), Xray clients and, the other way
// round, what the nodes connected to themselves.
const (
	kindCrowdSec = telemetry.HistCrowdSec
	kindGuard    = telemetry.HistGuard
	kindList     = telemetry.HistList
	kindClient   = telemetry.HistClient
	kindOut      = telemetry.HistOut
	// liveFor: how long a source counts as active when the map shows a
	// whole period (arcs, the feed).
	liveFor = 15 * time.Minute
	// outLive: the nodes' own connections are many and change all the time,
	// so on the map they are always the present, whatever is shown.
	outLive         = 5 * time.Minute
	maxPointsByKind = 300
	maxRecent       = 200
	maxJournal      = 2000 // ?recent=: the most events the journal of the map asks for
	maxAddrs        = 30
)

type mapNode struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Online bool    `json:"online"`
	Lat    float64 `json:"lat"`
	Lon    float64 `json:"lon"`
	Place  string  `json:"place,omitempty"`
	Placed bool    `json:"placed"`
}

// mapPoint is one place of one kind: sources of all nodes there together.
type mapPoint struct {
	Kind string `json:"kind"`
	// Node is the node it hit most; Nodes all of them, busiest first.
	Node  string            `json:"node"`
	Nodes []telemetry.Count `json:"nodes"`
	Lat   float64           `json:"lat"`
	Lon   float64           `json:"lon"`
	Place string            `json:"place"`
	Exact bool              `json:"exact,omitempty"`
	N     int               `json:"n"`
	IPs   int               `json:"ips"`
	Users int               `json:"users,omitempty"`
	Top   string            `json:"top"`
	// Addrs are the busiest addresses there (up to maxAddrs), Top first.
	Addrs   []telemetry.Count `json:"addrs,omitempty"`
	Labels  []telemetry.Count `json:"labels,omitempty"`
	Last    time.Time         `json:"last"`
	ipCount map[string]int
	users   map[string]bool
	labels  map[string]int
	nodes   map[string]int
}

type mapEvent struct {
	Kind  string    `json:"kind"`
	Node  string    `json:"node"`
	IP    string    `json:"ip"`
	Label string    `json:"label"`
	Lat   float64   `json:"lat"`
	Lon   float64   `json:"lon"`
	Place string    `json:"place"`
	At    time.Time `json:"at"`
}

type mapBuilder struct {
	pl       *placer
	points   map[string]*mapPoint
	spots    map[[2]string]*mapPoint // the point of a kind and an address
	recent   []mapEvent
	totals   map[string]int
	unplaced map[string]bool
	now      time.Time
	window   time.Duration // events this fresh go to the feed
	without  []string      // nodes left out of the map
}

func (b *mapBuilder) add(kind, node, ip, label string, n int, at time.Time, user string) *ipinfo.Place {
	if slices.Contains(b.without, node) {
		return nil
	}
	p := b.pl.place(ip)
	if p == nil {
		b.unplaced[ip] = true
		return nil
	}
	pt := b.spots[[2]string{kind, ip}]
	if pt == nil {
		pt = b.point(kind, p)
		b.spots[[2]string{kind, ip}] = pt
	}
	pt.N += n
	pt.nodes[node] += n
	pt.ipCount[ip] += n
	if label != "" {
		pt.labels[label] += n
	}
	if user != "" {
		pt.users[user] = true
	}
	if at.After(pt.Last) {
		pt.Last = at
	}
	b.totals[kind] += n
	return p
}

// point finds the point of a place or makes it.
func (b *mapBuilder) point(kind string, p *ipinfo.Place) *mapPoint {
	key := fmt.Sprintf("%s|%.1f|%.1f", kind, p.Lat, p.Lon)
	if p.City != "" {
		// two databases put the middle of a city a little differently; the
		// cell keeps apart towns of one name in one country
		key = fmt.Sprintf("%s|%s|%s|%.0f|%.0f", kind, p.Country, p.City, p.Lat/3, p.Lon/3)
	}
	pt := b.points[key]
	if pt == nil {
		pt = &mapPoint{Kind: kind, Lat: p.Lat, Lon: p.Lon, Place: placeText(p), Exact: p.Exact,
			ipCount: map[string]int{}, users: map[string]bool{}, labels: map[string]int{}, nodes: map[string]int{}}
		b.points[key] = pt
	}
	if p.Lat < pt.Lat || p.Lat == pt.Lat && p.Lon < pt.Lon {
		pt.Lat, pt.Lon = p.Lat, p.Lon // the same spot whatever came first
	}
	return pt
}

func (b *mapBuilder) event(kind, node, ip, label string, at time.Time, p *ipinfo.Place) {
	if p == nil || b.now.Sub(at) > b.window || slices.Contains(b.without, node) {
		return
	}
	b.recent = append(b.recent, mapEvent{Kind: kind, Node: node, IP: ip, Label: label, Lat: p.Lat, Lon: p.Lon, Place: placeText(p), At: at})
}

// cgnat is the shared address space of carriers (RFC 6598): not public.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

func isPublic(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsGlobalUnicast() && !a.IsPrivate() && !cgnat.Contains(a)
}

// placeNode finds a node by the address it syncs from, or by the public
// addresses on its interfaces (behind NAT or a tunnel).
func placeNode(pl *placer, v nodes.View) mapNode {
	n := mapNode{ID: v.ID, Name: v.Name, Online: v.Online}
	cands := append([]string{v.IP}, v.Info.Addrs...)
	for _, c := range cands {
		a, err := netip.ParseAddr(c)
		if err != nil || !isPublic(a) {
			continue
		}
		if p := pl.place(a.String()); p != nil {
			n.Lat, n.Lon, n.Place, n.Placed = p.Lat, p.Lon, placeText(p), true
			break
		}
	}
	return n
}

func (s *Server) handleMap(w http.ResponseWriter, r *http.Request) error {
	if err := s.telemetryOn(); err != nil {
		return err
	}
	node, err := queryNode(r)
	if err != nil {
		return err
	}
	without, err := mapWithout(r)
	if err != nil {
		return err
	}
	without = append(without, s.keptNodes()...)
	// By default the map shows what goes on now: a source quiet for the
	// live window leaves it, so many nodes over days do not smear it. The map
	// settings can show the whole period instead.
	now := time.Now().UTC()
	live, err := mapLive(r, prefs.Load(s.db).Map)
	if err != nil {
		return err
	}
	most := maxRecent
	if v := r.URL.Query().Get("recent"); v != "" {
		if most, err = strconv.Atoi(v); err != nil || most < 1 || most > maxJournal {
			return apperr.Bad("recent: от 1 до %d событий", maxJournal)
		}
	}
	from, active := now.Add(-span(r, 24*time.Hour)), liveFor
	if live > 0 {
		active = time.Duration(live) * time.Minute
		from = now.Add(-active)
	}
	outFor := min(active, outLive)
	b := &mapBuilder{pl: s.newPlacer(), points: map[string]*mapPoint{}, spots: map[[2]string]*mapPoint{}, totals: map[string]int{}, unplaced: map[string]bool{}, now: now, window: active, without: without}

	views, err := s.nodeViews(node)
	if err != nil {
		return err
	}
	ns := make([]mapNode, 0, len(views))
	for _, v := range views {
		if !slices.Contains(without, v.ID) {
			ns = append(ns, placeNode(b.pl, v))
		}
	}

	// A week or a month comes from the daily history; an hour or a day from
	// the raw records. The feed of events is always the raw last minutes.
	hist := live == 0 && now.Sub(from) > 25*time.Hour
	rawFrom := from
	if hist {
		rawFrom = now.Add(-active)
		err = s.tm.EachHistory(from, now, node, func(n, kind, ip string, h telemetry.HistRow) {
			if kind != kindOut {
				b.add(kind, n, ip, h.Label, h.N, h.Last, "")
			}
		})
		if err != nil {
			return err
		}
	}
	// add puts a source on the map (unless the history did) and the feed.
	add := func(kind, n, ip, label string, count int, at time.Time, user string) *ipinfo.Place {
		if !hist {
			return b.add(kind, n, ip, label, count, at, user)
		}
		return b.pl.place(ip)
	}
	err = s.tm.EachAlert(rawFrom, now, node, func(a telemetry.Alert) {
		if a.Stop.Before(rawFrom) {
			return
		}
		if b.pl.place(a.Value) == nil && (a.Lat != 0 || a.Lon != 0) {
			// The panel has no IP base: CrowdSec's own GeoIP places it.
			b.pl.cache[a.Value] = &ipinfo.Place{Lat: a.Lat, Lon: a.Lon, Country: a.Country, CountryName: a.Country, Exact: true}
		}
		p := add(kindCrowdSec, a.Node, a.Value, a.Scenario, 1, a.Stop, "")
		b.event(kindCrowdSec, a.Node, a.Value, a.Scenario, a.Stop, p)
	})
	if err != nil {
		return err
	}
	err = s.tm.EachGuard(node, rawFrom, func(g telemetry.GuardRecord) {
		// A ban is an event when it is made; a block list hit lasts while
		// the address keeps knocking (the agent's table tells the last hit).
		at := g.LastHit()
		if at.Before(rawFrom) || at.After(now.Add(time.Minute)) {
			return
		}
		kind, label := kindList, g.Kind
		if g.Kind == nodeproto.GuardBan {
			kind, label = kindGuard, telemetry.GuardScenario
		}
		p := add(kind, g.Node, g.IP, label, 1, at, "")
		b.event(kind, g.Node, g.IP, label, at, p)
	})
	if err != nil {
		return err
	}
	if !hist {
		err = s.tm.EachClient(from, now, node, func(c telemetry.ClientSum) {
			b.add(kindClient, c.Node, c.IP, "", c.N, c.Last, c.User)
		})
		if err != nil {
			return err
		}
	}
	outFrom := now.Add(-outFor)
	err = s.tm.EachOut(outFrom, now, node, func(n string, at time.Time, p nodeproto.OutPeer) {
		label := ""
		if p.Port > 0 {
			label = strconv.Itoa(p.Port)
		}
		if !at.Before(outFrom) {
			b.add(kindOut, n, p.IP, label, p.N, at, "")
		}
	})
	if err != nil {
		return err
	}
	// What happens unplaced: addresses the IP base does not know.
	for ip := range b.unplaced {
		if b.pl.place(ip) != nil {
			delete(b.unplaced, ip)
		}
	}

	byKind := map[string][]mapPoint{}
	for _, pt := range b.points {
		top, best := "", 0
		for ip, n := range pt.ipCount {
			if n > best || n == best && ip < top {
				top, best = ip, n
			}
		}
		pt.Top, pt.IPs, pt.Users = top, len(pt.ipCount), len(pt.users)
		if len(pt.ipCount) > 1 {
			pt.Addrs = telemetry.Counts(pt.ipCount)
			if len(pt.Addrs) > maxAddrs {
				pt.Addrs = pt.Addrs[:maxAddrs]
			}
		}
		pt.Nodes = telemetry.Counts(pt.nodes)
		pt.Node = pt.Nodes[0].Name
		for k, n := range pt.labels {
			pt.Labels = append(pt.Labels, telemetry.Count{Name: k, Count: n})
		}
		sort.Slice(pt.Labels, func(i, j int) bool {
			if pt.Labels[i].Count != pt.Labels[j].Count {
				return pt.Labels[i].Count > pt.Labels[j].Count
			}
			return pt.Labels[i].Name < pt.Labels[j].Name
		})
		if len(pt.Labels) > 4 {
			pt.Labels = pt.Labels[:4]
		}
		byKind[pt.Kind] = append(byKind[pt.Kind], *pt)
	}
	points := []mapPoint{}
	for _, list := range byKind {
		sort.Slice(list, func(i, j int) bool { return list[i].N > list[j].N })
		points = append(points, list[:min(len(list), maxPointsByKind)]...)
	}
	sort.Slice(b.recent, func(i, j int) bool { return b.recent[i].At.After(b.recent[j].At) })
	recent := b.recent[:min(len(b.recent), most)]
	if recent == nil {
		recent = []mapEvent{}
	}
	recentByKind := map[string]int{}
	for _, e := range b.recent {
		recentByKind[e.Kind]++
	}

	geo := "off"
	if s.ipinfo != nil {
		st := s.ipinfo.Status()
		for _, base := range st.Bases {
			switch {
			case base.Kind == ipinfo.City:
				geo = "city"
			case base.Kind == ipinfo.Country && geo != "city":
				geo = "country"
			}
		}
	}
	// The heat layer: history of the heat days, when the page asks for it.
	heat := []heatCell{}
	if d := r.URL.Query().Get("heat"); d == "1" || d == "7" || d == "30" {
		days := map[string]int{"1": 1, "7": 7, "30": 30}[d]
		if heat, err = s.mapHeat(node, without, days); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"heat":  heat,
		"nodes": ns, "points": points, "recent": recent, "totals": b.totals,
		// recentTotal: all events of the window (recentKinds by kind);
		// recent has the newest of them.
		"recentTotal": len(b.recent), "recentKinds": recentByKind,
		"unplaced": len(b.unplaced), "geo": geo, "from": from, "to": now,
		// live: the window in minutes (0: the whole period); recentFor: how
		// long a source counts as active (arcs, the feed); outFor: the same
		// for what the nodes connect to.
		"live": live, "recentFor": int(active.Seconds()), "outFor": int(outFor.Seconds()),
	})
	return nil
}

// mapWithout are the nodes the map leaves out: ?without=id,id, sorted.
func mapWithout(r *http.Request) ([]string, error) {
	v := r.URL.Query().Get("without")
	if v == "" {
		return nil, nil
	}
	ids := strings.Split(v, ",")
	for _, id := range ids {
		if !store.IsID(id) {
			return nil, apperr.Bad("without: неизвестная нода")
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// mapLive is the live window asked for: ?live=N minutes, ?range= for the
// whole period, or the saved settings.
func mapLive(r *http.Request, st prefs.MapSettings) (int, error) {
	q := r.URL.Query()
	if v := q.Get("live"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 1440 {
			return 0, apperr.Bad("live: от 0 до 1440 минут")
		}
		return n, nil
	}
	if q.Get("range") != "" {
		return 0, nil
	}
	return st.Live(), nil
}
