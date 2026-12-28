// Package nodes keeps the servers that run the MRSmith agent: enrollment
// codes, agent tokens, the latest state and a month of metrics.
package nodes

import (
	"cmp"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/apperr"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/secret"
	"mrsmith/internal/store"
)

const (
	// SyncInterval is how often agents report.
	SyncInterval = 30 * time.Second
	// A node is offline after missing three syncs.
	offlineAfter = 3 * SyncInterval
	codeTTL      = time.Hour
	maxCodes     = 20
	maxNodes     = 500
	// Raw samples (every 10 s) are kept for an hour; averages see history.go.
	recentKeep = time.Hour
	// LastSeen is written to disk at most this often; the live value is in memory.
	persistEvery = 5 * time.Minute
	tokenPrefix  = "mrn_"
)

var (
	ErrNotFound = apperr.NotFound("нода не найдена")
	ErrBadCode  = apperr.New(http.StatusForbidden, "код подключения неверный или устарел: создайте новый в панели")
	ErrBadToken = apperr.New(http.StatusUnauthorized, "агент не узнан: нода удалена из панели или токен отозван")
)

// Node is a server with the agent.
type Node struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	TokenHash string         `json:"tokenHash"`
	CreatedAt time.Time      `json:"createdAt"`
	LastSeen  time.Time      `json:"lastSeen,omitzero"`
	LastIP    string         `json:"lastIp,omitempty"`
	Info      nodeproto.Info `json:"info"`
	// Protect: the panel's protection profile goes to this node.
	Protect bool `json:"protect,omitempty"`
	// Torrent is what the node does about torrents: nodeproto.TorrentWatch,
	// nodeproto.TorrentBlock or nothing.
	Torrent string `json:"torrent,omitempty"`
	// Domain points at the node: an A record the panel made through the DNS
	// access DomainAccount, to DomainIP.
	Domain        string `json:"domain,omitempty"`
	DomainAccount string `json:"domainAccount,omitempty"`
	DomainIP      string `json:"domainIp,omitempty"`
	// JoinedAt is when an agent last took this node, if not at CreatedAt.
	JoinedAt time.Time `json:"joinedAt,omitzero"`
	// Order is the place the admin gave it among the others, from 1. Without
	// one it comes after those that have it, by name.
	Order int `json:"order,omitempty"`
}

// View is what the admin UI gets.
type View struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
	JoinedAt  time.Time `json:"joinedAt"`
	LastSeen  time.Time `json:"lastSeen,omitzero"`
	IP        string    `json:"ip,omitempty"`
	Online    bool      `json:"online"`
	// Direct: the agent is on the panel's server (Info.Local) and its reports
	// come from inside it.
	Direct bool `json:"direct,omitempty"`
	// Waiting: the panel has just started and this node, there before that,
	// has not come yet. It is neither online nor lost.
	Waiting  bool               `json:"waiting,omitempty"`
	Info     nodeproto.Info     `json:"info"`
	Latest   *nodeproto.Metrics `json:"latest,omitempty"`
	Protect  bool               `json:"protect,omitempty"`
	Torrent  string             `json:"torrent,omitempty"`
	Domain   string             `json:"domain,omitempty"`
	DomainIP string             `json:"domainIp,omitempty"`
	// Spark is the last hour in short, for the list of nodes.
	Spark *Spark `json:"spark,omitempty"`
	// Attack is the one going on now.
	Attack *Attack `json:"attack,omitempty"`
}

// Spark holds an average a minute for the last hour, oldest first.
type Spark struct {
	CPU []float64 `json:"cpu"` // percent
	Mem []float64 `json:"mem"` // percent
	Net []float64 `json:"net"` // bytes a second, both ways
}

type enrollCode struct {
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
	// Node: the server takes the place of this node. Fresh: it is a new one
	// even if it looks like one the panel knows.
	Node  string `json:"node,omitempty"`
	Fresh bool   `json:"fresh,omitempty"`
}

// live is what the panel remembers between syncs.
type live struct {
	lastSeen  time.Time
	heard     bool // a sync came since the panel started
	ip        string
	direct    bool      // the last report came past the reverse proxy
	near      bool      // the agent is on the panel's server: it came so before
	saved     time.Time // LastSeen written to disk
	recent    []nodeproto.Metrics
	tiers     [len(tiers)]series
	lastAt    time.Time // the newest sample, to drop repeats
	infoDirty bool
	link      link
	watch     watch
	csDown    time.Time // CrowdSec fails since then, see crowdsec.go
	breaks    bool      // since when the agent looks after the connection is written
}

type Service struct {
	// hist holds the charts on disk (nil: in memory only).
	hist *bolt.DB
	db   *store.DB
	box  *secret.Box
	log  *slog.Logger
	now  func() time.Time
	// started is when the panel began to listen, before the newest contact
	// it remembers from its previous life.
	started, before time.Time

	mu     sync.Mutex
	byHash map[string]string // token hash → node ID
	live   map[string]*live
	// unban: addresses to lift on a node, until its agent says it did.
	unban map[string]map[string]time.Time
	// OnAttack hears of attacks that begin and end (nil: nobody).
	OnAttack func(AttackNotice)
	// OnReturn hears of nodes that are back (nil: nobody).
	OnReturn func(Return)
}

func New(db *store.DB, box *secret.Box, log *slog.Logger) (*Service, error) {
	s := &Service{db: db, box: box, log: log, now: time.Now, byHash: map[string]string{}, live: map[string]*live{}, unban: map[string]map[string]time.Time{}}
	if err := s.Reload(); err != nil {
		return nil, err
	}
	return s, nil
}

// Reload reads the nodes again: at the start and after a restore. What is
// known of a node that stays is kept.
func (s *Service) Reload() error {
	list, err := store.List[Node](s.db, store.Nodes, "")
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.started, s.before = s.now(), time.Time{}
	stay := make(map[string]bool, len(list))
	for _, n := range list {
		stay[n.ID] = true
	}
	for id := range s.live {
		if !stay[id] {
			if l := s.linkOf(id); l != nil {
				l.wake()
			}
			delete(s.live, id)
		}
	}
	clear(s.byHash)
	for _, n := range list {
		if n.LastSeen.After(s.before) {
			s.before = n.LastSeen
		}
		s.byHash[n.TokenHash] = n.ID
		if s.live[n.ID] != nil {
			continue
		}
		l := &live{lastSeen: n.LastSeen, ip: n.LastIP, saved: n.LastSeen, near: n.Info.Local != ""}
		s.resumeAttack(n.ID, l)
		if crowdsecDown(n.Info.CrowdSec) {
			l.csDown = n.LastSeen
		}
		s.live[n.ID] = l
	}
	// A restore may bring back one that was deleted.
	for _, k := range s.keptAll() {
		if stay[k.ID] {
			_ = s.db.Delete(store.NodesKept, k.ID)
		}
	}
	return nil
}

func hashSecret(v string) string { return nodeproto.SecretHash(v) }

// ---- enrollment --------------------------------------------------------------

// CreateCode returns a one-time code that lets one agent join. Expired
// codes are dropped; beyond maxCodes the oldest ones go.
func (s *Service) CreateCode() (string, time.Time, error) { return s.CreateCodeFor("", false) }

// CreateCodeFor is CreateCode for a server that takes the place of a node,
// or (fresh) is a new one for sure.
func (s *Service) CreateCodeFor(node string, fresh bool) (string, time.Time, error) {
	if node != "" {
		var k kept
		if n, err := s.get(node); err == nil {
			if s.view(*n).Online {
				return "", time.Time{}, apperr.Conflict("нода «" + n.Name + "» на связи, занять её место нельзя")
			}
		} else if !store.IsID(node) || s.db.Get(store.NodesKept, node, &k) != nil {
			return "", time.Time{}, ErrNotFound
		}
	}
	now := s.now()
	type item struct {
		key string
		c   enrollCode
	}
	var items []item
	err := s.db.Scan(store.NodeCodes, "", func(k string, raw []byte) error {
		var c enrollCode
		if json.Unmarshal(raw, &c) == nil {
			items = append(items, item{k, c})
		}
		return nil
	})
	if err != nil {
		return "", time.Time{}, err
	}
	sort.Slice(items, func(i, j int) bool { return items[i].c.CreatedAt.Before(items[j].c.CreatedAt) })
	for i, it := range items {
		if now.After(it.c.ExpiresAt) || len(items)-i >= maxCodes {
			if err := s.db.Delete(store.NodeCodes, it.key); err != nil {
				return "", time.Time{}, err
			}
		}
	}
	code := store.RandomHex(16)
	exp := now.Add(codeTTL)
	if err := s.db.Put(store.NodeCodes, hashSecret(code), enrollCode{CreatedAt: now.UTC(), ExpiresAt: exp.UTC(), Node: node, Fresh: fresh}); err != nil {
		return "", time.Time{}, err
	}
	return code, exp, nil
}

// Enroll trades a code for a node and its agent token.
func (s *Service) Enroll(code string, info nodeproto.Info, ip string) (*nodeproto.EnrollResponse, error) {
	code = strings.TrimSpace(code)
	if len(code) != 32 {
		return nil, ErrBadCode
	}
	key := hashSecret(code)
	var c enrollCode
	// One use only, even when the rest fails.
	if err := s.db.Take(store.NodeCodes, key, &c); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrBadCode
		}
		return nil, err
	}
	now := s.now()
	if now.After(c.ExpiresAt) {
		return nil, ErrBadCode
	}
	info = cleanInfo(info)
	info.Local = ""
	token := tokenPrefix + store.RandomHex(32)
	if old, gone, err := s.place(c, info, ip); err != nil {
		return nil, err
	} else if old != nil {
		if err := s.rejoin(old, gone, info, ip, token); err != nil {
			return nil, err
		}
		return &nodeproto.EnrollResponse{NodeID: old.ID, Token: token, Name: old.Name}, nil
	}
	if s.db.Count(store.Nodes) >= maxNodes {
		return nil, apperr.Bad("слишком много нод")
	}
	n := Node{
		ID: store.NewID(), Name: defaultName(info), TokenHash: hashSecret(token),
		CreatedAt: now.UTC(), LastSeen: now.UTC(), LastIP: ip, Info: info,
	}
	if err := s.db.Put(store.Nodes, n.ID, n); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.byHash[n.TokenHash] = n.ID
	s.live[n.ID] = &live{lastSeen: now, heard: true, ip: ip, saved: now}
	s.mu.Unlock()
	s.log.Info("node enrolled", "node", n.ID, "name", n.Name, "ip", ip)
	return &nodeproto.EnrollResponse{NodeID: n.ID, Token: token}, nil
}

func defaultName(info nodeproto.Info) string {
	if info.Hostname != "" {
		return info.Hostname
	}
	return "нода"
}

// Authenticate returns the node an agent token belongs to.
func (s *Service) Authenticate(token string) (string, error) {
	if !strings.HasPrefix(token, tokenPrefix) || len(token) > 200 {
		return "", ErrBadToken
	}
	h := hashSecret(token)
	s.mu.Lock()
	defer s.mu.Unlock()
	for known, id := range s.byHash {
		if subtle.ConstantTimeCompare([]byte(known), []byte(h)) == 1 {
			return id, nil
		}
	}
	return "", ErrBadToken
}

// ---- sync --------------------------------------------------------------------

func clip(v string, n int) string {
	v = strings.TrimSpace(strings.ToValidUTF8(v, ""))
	if utf8.RuneCountInString(v) <= n {
		return v
	}
	return string([]rune(v)[:n])
}

func clipList(list []string, most, each int) []string {
	if len(list) > most {
		list = list[:most]
	}
	for i := range list {
		list[i] = clip(list[i], each)
	}
	return list
}

func cleanInfo(in nodeproto.Info) nodeproto.Info {
	in.Hostname = clip(in.Hostname, 100)
	in.OS = clip(in.OS, 100)
	in.Kernel = clip(in.Kernel, 100)
	in.Arch = clip(in.Arch, 20)
	in.Agent = clip(in.Agent, 30)
	if a, err := netip.ParseAddrPort(in.Local); err != nil || !a.Addr().IsLoopback() && !a.Addr().IsPrivate() {
		in.Local = ""
	}
	if in.Mode != nodeproto.ModeManage {
		in.Mode = nodeproto.ModeObserve
	}
	if len(in.Targets) > 20 {
		in.Targets = in.Targets[:20]
	}
	for i := range in.Targets {
		t := &in.Targets[i]
		t.Name, t.Title, t.Path, t.Note = clip(t.Name, 40), clip(t.Title, 80), clip(t.Path, 200), clip(t.Note, 200)
	}
	var addrs []string
	for _, a := range in.Addrs {
		if ip, err := netip.ParseAddr(a); err == nil && len(addrs) < 4 {
			addrs = append(addrs, ip.Unmap().String())
		}
	}
	in.Addrs = addrs
	in.NodeImages = clipList(in.NodeImages, 10, 40)
	if d := in.Docker; d != nil {
		d.Error, d.Every = clip(d.Error, 400), min(max(d.Every, 0), 24*7)
		d.Items = d.Items[:min(len(d.Items), nodeproto.MaxImages)]
		if d.Items == nil {
			d.Items = []nodeproto.ContainerImage{}
		}
		for i := range d.Items {
			it := &d.Items[i]
			it.Name, it.Image, it.Role = clip(it.Name, 128), clip(it.Image, 200), clip(it.Role, 20)
			it.Version, it.Note = clip(it.Version, 60), clip(it.Note, 400)
		}
	}
	if cs := in.CrowdSec; cs != nil {
		cs.Note, cs.AlertsNote = clip(cs.Note, 300), clip(cs.AlertsNote, 300)
		cs.Version, cs.Plan, cs.Settling = clip(cs.Version, 40), clip(cs.Plan, 40), false
		if cs.Scope != "ssh" && cs.Scope != "all" {
			cs.Scope = ""
		}
		cs.Community = max(cs.Community, 0)
		cs.Collections = cs.Collections[:min(len(cs.Collections), 60)]
		for i := range cs.Collections {
			cs.Collections[i] = clip(cs.Collections[i], 80)
		}
		cs.Lists = cs.Lists[:min(len(cs.Lists), 40)]
		for i := range cs.Lists {
			cs.Lists[i].Name, cs.Lists[i].Count = clip(cs.Lists[i].Name, 80), max(cs.Lists[i].Count, 0)
		}
	}
	if r := in.Remnanode; r != nil {
		r.Base, r.Domain, r.Image, r.State = clip(r.Base, 40), clip(r.Domain, 253), clip(r.Image, 200), clip(r.State, 40)
		r.Proxy, r.Core, r.Docker, r.Note = clip(r.Proxy, 40), clip(r.Core, 40), clip(r.Docker, 40), clip(r.Note, 300)
		if s := r.Setup; s != nil {
			s.Image, s.Version, s.Stub, s.Template = clip(s.Image, 40), clip(s.Version, 40), clip(s.Stub, 20), clip(s.Template, 80)
			s.Service, s.XHTTPPath, s.GRPCPath = clip(s.Service, 40), clip(s.XHTTPPath, 100), clip(s.GRPCPath, 100)
		}
	}
	if x := in.Xray; x != nil {
		x.Rotate, x.LogBytes, x.LogDays = clip(x.Rotate, 200), max(x.LogBytes, 0), max(x.LogDays, 0)
	}
	if g := in.Guard; g != nil {
		g.Table, g.Note = clip(g.Table, 80), clip(g.Note, 300)
		g.Applied, g.Pending, g.Error = clip(g.Applied, 80), clip(g.Pending, 80), clip(g.Error, 400)
		var lists []string
		for _, id := range g.Lists {
			if listID.MatchString(id) && len(lists) < 32 {
				lists = append(lists, id)
			}
		}
		g.Lists = lists
	}
	if p := in.Packages; p != nil {
		p.Total, p.Security, p.Error = max(p.Total, 0), max(p.Security, 0), clip(p.Error, 400)
		p.Held = clipList(p.Held, 20, 100)
		p.Every, p.Gone, p.Failed = min(max(p.Every, 0), 24*7), clipList(p.Gone, 20, 100), clip(p.Failed, 400)
	}
	if sy := in.System; sy != nil {
		sy.Virt, sy.Congestion, sy.Qdisc = clip(sy.Virt, 40), clip(sy.Congestion, 40), clip(sy.Qdisc, 40)
		if len(sy.SysctlBad) > 12 {
			sy.SysctlBad = sy.SysctlBad[:12]
		}
		for i := range sy.SysctlBad {
			sy.SysctlBad[i] = clip(sy.SysctlBad[i], 200)
		}
		if k := sy.Kept; k != nil {
			k.Boot, k.Fixed = clip(k.Boot, 40), clipList(k.Fixed, 40, 200)
		}
		if v := sy.IPv6; v != nil {
			switch v.State {
			case "on", "off", "partial", "kernel":
			default:
				v.State = "on"
			}
			v.Live, v.Addrs = clipList(v.Live, 16, 40), clipList(v.Addrs, 4, 60)
		}
		if sy.Updates != "agent" && sy.Updates != "os" {
			sy.Updates = ""
		}
		if p := sy.Plan; p != nil {
			p.TCPMem = clip(p.TCPMem, 60)
			if len(p.Notes) > 12 {
				p.Notes = p.Notes[:12]
			}
			for i := range p.Notes {
				p.Notes[i].What, p.Notes[i].Why = clip(p.Notes[i].What, 120), clip(p.Notes[i].Why, 300)
			}
		}
		now := map[string]string{}
		for k, v := range sy.Now {
			if len(now) < 20 {
				now[clip(k, 80)] = clip(v, 80)
			}
		}
		sy.Now = now
		for _, pr := range []*nodeproto.Probe{sy.Probe, sy.Before} {
			if pr == nil {
				continue
			}
			pr.Congestion = clip(pr.Congestion, 40)
			if pr.Net != nil {
				pr.Net.Error = clip(pr.Net.Error, 200)
			}
		}
		cleanSites(sy.Sites)
		cleanRegion(sy.Region)
		if m := sy.Memory; m != nil {
			if len(m.Top) > 8 {
				m.Top = m.Top[:8]
			}
			for i := range m.Top {
				m.Top[i].Name = clip(m.Top[i].Name, 32)
			}
		}
		if h := sy.SSH; h != nil {
			h.RootLogin, h.PortsFrom, h.Note = clip(h.RootLogin, 40), clip(h.PortsFrom, 200), clip(h.Note, 300)
			h.Ports, h.ManagedPorts = cleanPorts(h.Ports), cleanPorts(h.ManagedPorts)
			if len(h.KeyUsers) > 10 {
				h.KeyUsers = h.KeyUsers[:10]
			}
			for i := range h.KeyUsers {
				h.KeyUsers[i] = clip(h.KeyUsers[i], 32)
			}
		}
	}
	return in
}

func cleanSites(c *nodeproto.SitesCheck) {
	if c == nil {
		return
	}
	c.Sites, c.Speeds = c.Sites[:min(len(c.Sites), 60)], c.Speeds[:min(len(c.Speeds), 12)]
	for i := range c.Sites {
		s := &c.Sites[i]
		s.ID, s.Name, s.Group, s.State, s.Note = clip(s.ID, 40), clip(s.Name, 60), clip(s.Group, 60), clip(s.State, 20), clip(s.Note, 200)
	}
	for i := range c.Speeds {
		s := &c.Speeds[i]
		s.ID, s.Name, s.Error = clip(s.ID, 40), clip(s.Name, 60), clip(s.Error, 200)
	}
}

func cleanRegion(c *nodeproto.RegionCheck) {
	if c == nil {
		return
	}
	c.IPv4, c.IPv6 = clip(c.IPv4, 45), clip(c.IPv6, 45)
	c.List = c.List[:min(len(c.List), 60)]
	for i := range c.List {
		r := &c.List[i]
		r.ID, r.Name, r.Note = clip(r.ID, 40), clip(r.Name, 60), clip(r.Note, 200)
		r.V4, r.V6 = nodeproto.CountryCode(r.V4), nodeproto.CountryCode(r.V6)
	}
}

func cleanPorts(in []int) []int {
	var out []int
	for _, p := range in {
		if p > 0 && p < 65536 && len(out) < 8 {
			out = append(out, p)
		}
	}
	return out
}

// listID is a block list id in the guard (bl_<id>_4).
var listID = regexp.MustCompile(`^[a-z0-9]{1,10}$`)

// guardCounter is a counter name of the guard table.
var guardCounter = regexp.MustCompile(`^c_[a-z0-9_]{1,40}$`)

// cleanGuard keeps sane counter names and rates.
func cleanGuard(m map[string]float64) map[string]float64 {
	if len(m) == 0 {
		return nil
	}
	out := map[string]float64{}
	for k, v := range m {
		if guardCounter.MatchString(k) && v >= 0 && v < 1e9 && len(out) < 48 {
			out[k] = v
		}
	}
	return out
}

const (
	maxCores  = 1024
	maxIfaces = 32
	maxRate   = 1e13 // bytes or packets a second
)

// saneMetrics drops counters no server can have; false: the sample is no good.
func saneMetrics(m *nodeproto.Metrics) bool {
	for _, v := range []*float64{&m.RxBps, &m.TxBps, &m.RxPps, &m.TxPps, &m.SynCookies, &m.ListenDrops, &m.NewConns, &m.UDPIn, &m.UDPClosed,
		&m.DiskRead, &m.DiskWrite, &m.Load[0], &m.Load[1], &m.Load[2]} {
		if *v < 0 || *v > maxRate {
			*v = 0
		}
	}
	m.Secs, m.Peak = 0, nil // the panel counts them itself
	if len(m.Cores) > maxCores {
		m.Cores = nil
	}
	if len(m.Ifaces) > maxIfaces {
		m.Ifaces = nil
	}
	for k, v := range m.Ifaces {
		if len(k) > 32 || v.Rx < 0 || v.Rx > maxRate || v.Tx < 0 || v.Tx > maxRate {
			delete(m.Ifaces, k)
		}
	}
	m.Guard = cleanGuard(m.Guard)
	if h := m.HTTP; h != nil && (h.Req < 0 || h.Req > 1e8 || h.Conns > 1e8) {
		m.HTTP = nil
	}
	return m.CPU >= 0 && m.CPU <= 100
}

// Sync takes a report from the agent of node id.
func (s *Service) Sync(id string, req nodeproto.SyncRequest, ip string) (*nodeproto.SyncResponse, error) {
	if len(req.Samples) > nodeproto.MaxSamples {
		req.Samples = req.Samples[len(req.Samples)-nodeproto.MaxSamples:]
	}
	info := cleanInfo(req.Info)
	now := s.now()
	busy, csBusy := s.working(id)
	channel := 0.0
	if sy := info.System; sy != nil && sy.Probe != nil && sy.Probe.Net != nil && !sy.Probe.Net.Capped {
		channel = sy.Probe.Net.Down / 8
	}
	var began, ended *Attack

	s.mu.Lock()
	l := s.live[id]
	if l == nil {
		s.mu.Unlock()
		return nil, ErrBadToken
	}
	if _, public := publicIP(ip); info.Local != "" && !public {
		l.direct, l.near = true, true
		ip = outside(l.ip, info.Addrs)
	} else {
		// While the direct way is broken it stays the panel's server; a node
		// that never came so cannot call itself that.
		l.direct, l.near = false, l.near && info.Local != ""
		if !l.near {
			info.Local = ""
		}
	}
	l.lastSeen, l.heard, l.ip = now, true, ip
	l.crowdsec(info.CrowdSec, csBusy, now)
	var pts []point
	last, first := l.lastAt, time.Time{}
	sort.Slice(req.Samples, func(i, j int) bool { return req.Samples[i].At.Before(req.Samples[j].At) })
	for _, m := range req.Samples {
		// A clock far off would break the charts; such samples are dropped.
		if m.At.After(now.Add(5*time.Minute)) || m.At.Before(now.Add(-recentKeep)) || !m.At.After(l.lastAt) {
			continue
		}
		if !saneMetrics(&m) {
			continue
		}
		if first.IsZero() {
			first = m.At
		}
		pts = append(pts, l.add(m)...)
		b, e := l.watch.add(m, busy, channel)
		if b != nil && (l.watch.told.IsZero() || m.At.Sub(l.watch.told) >= attackNotice) {
			b.Told, l.watch.told = true, m.At
		}
		if b != nil {
			began = b
		}
		if e != nil {
			ended = e
			if began != nil && began.Start.Equal(e.Start) {
				began = nil // came and went within one report
			}
		}
	}
	began, ended = began.copy(), ended.copy()
	l.trim(now)
	l.link.sync = false
	interval := SyncInterval
	if l.link.view.After(now) {
		interval = viewInterval
	}
	persist := now.Sub(l.saved) >= persistEvery
	if persist {
		l.saved = now
	}
	if !first.IsZero() {
		l.link.came()
	}
	news := info.Breaks && (len(req.Breaks) > 0 || !l.breaks)
	l.breaks = info.Breaks
	s.mu.Unlock()
	s.write(id, pts, now)

	// The record on disk changes when the node changes, and now and then
	// to keep LastSeen roughly right across restarts.
	name, joined := id, time.Time{}
	_, err := store.Modify(s.db, store.Nodes, id, func(n *Node) error {
		name, joined = n.Name, n.JoinedAt
		if reflect.DeepEqual(n.Info, info) && n.LastIP == ip && !persist {
			return errUnchanged
		}
		n.Info, n.LastIP, n.LastSeen = info, ip, now.UTC()
		return nil
	})
	if err != nil && !errors.Is(err, errUnchanged) {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrBadToken
		}
		return nil, err
	}
	s.attackNews(id, name, began, ended)
	// The kernel started after the last sample: the server was away between the
	// two. Another server in the node's place is no restart.
	if info.Breaks && !last.IsZero() && !first.IsZero() && info.BootTime.After(last) && joined.Before(last) {
		req.Breaks, news = append(req.Breaks, nodeproto.Break{From: last, To: first, Kind: nodeproto.BreakReboot}), true
	}
	if news {
		s.saveBreaks(id, req.Breaks, now)
	}
	if req.Packages != nil {
		s.savePackages(id, req.Packages.Items)
	}
	res := &nodeproto.SyncResponse{Interval: int(interval / time.Second)}
	if info.Mode == nodeproto.ModeManage {
		res.Job = s.jobForAgent(id, req.Job)
	}
	res.Unban = s.takeUnban(id, req.Unbanned, info.Mode == nodeproto.ModeManage)
	return res, nil
}

var errUnchanged = errors.New("unchanged")

// peakOf is the highest a sample has seen: its own figures, or those of the
// samples it is the average of.
func peakOf(m *nodeproto.Metrics) nodeproto.Peak {
	var p nodeproto.Peak
	if m.Peak != nil {
		p = *m.Peak
	}
	own, lists := 0.0, 0.0
	for k, v := range m.Guard {
		if strings.HasPrefix(k, "c_bl_") {
			lists += v
		} else {
			own += v
		}
	}
	p.Guard, p.Lists = max(p.Guard, own), max(p.Lists, lists)
	if m.HTTP != nil {
		p.HTTP = max(p.HTTP, m.HTTP.Req)
	}
	p.CPU, p.MemUsed = max(p.CPU, m.CPU), max(p.MemUsed, m.MemUsed)
	p.RxBps, p.TxBps = max(p.RxBps, m.RxBps), max(p.TxBps, m.TxBps)
	p.DiskRead, p.DiskWrite = max(p.DiskRead, m.DiskRead), max(p.DiskWrite, m.DiskWrite)
	p.TCPEstab, p.Conntrack = max(p.TCPEstab, m.TCPEstab), max(p.Conntrack, m.Conntrack)
	return p
}

// peakOver is the peak of samples, rounded the way their average is.
func peakOver(ms []nodeproto.Metrics) nodeproto.Peak {
	var p nodeproto.Peak
	for i := range ms {
		q := peakOf(&ms[i])
		p.CPU, p.MemUsed = max(p.CPU, q.CPU), max(p.MemUsed, q.MemUsed)
		p.RxBps, p.TxBps = max(p.RxBps, q.RxBps), max(p.TxBps, q.TxBps)
		p.DiskRead, p.DiskWrite = max(p.DiskRead, q.DiskRead), max(p.DiskWrite, q.DiskWrite)
		p.TCPEstab, p.Conntrack = max(p.TCPEstab, q.TCPEstab), max(p.Conntrack, q.Conntrack)
		p.HTTP, p.Guard, p.Lists = max(p.HTTP, q.HTTP), max(p.Guard, q.Guard), max(p.Lists, q.Lists)
	}
	r2 := func(v float64) float64 { return math.Round(v*100) / 100 }
	p.CPU, p.HTTP, p.Guard, p.Lists = r2(p.CPU), r2(p.HTTP), r2(p.Guard), r2(p.Lists)
	p.RxBps, p.TxBps = math.Round(p.RxBps), math.Round(p.TxBps)
	p.DiskRead, p.DiskWrite = math.Round(p.DiskRead), math.Round(p.DiskWrite)
	return p
}

// Average combines samples into one: rates and gauges are averaged,
// capacities take the last value. A surge is kept as the peak.
func Average(ms []nodeproto.Metrics) nodeproto.Metrics {
	var a nodeproto.Metrics
	if len(ms) == 0 {
		return a
	}
	n := float64(len(ms))
	var memUsed, swapUsed, diskUsed, ct, estab, memCache float64
	var httpReq, httpConns, httpN float64
	var parts nodeproto.CPUParts
	var partsN float64
	var cores []float64
	var coresN float64
	for _, m := range ms {
		if p := m.CPUParts; p != nil {
			parts.User += p.User
			parts.Nice += p.Nice
			parts.System += p.System
			parts.IOWait += p.IOWait
			parts.IRQ += p.IRQ
			parts.Steal += p.Steal
			partsN++
		}
		if len(m.Cores) > 0 && (cores == nil || len(m.Cores) == len(cores)) {
			if cores == nil {
				cores = make([]float64, len(m.Cores))
			}
			for i, v := range m.Cores {
				cores[i] += v
			}
			coresN++
		}
		for k, v := range m.Ifaces {
			if a.Ifaces == nil {
				a.Ifaces = map[string]nodeproto.IfaceRate{}
			}
			r := a.Ifaces[k]
			r.Rx += v.Rx / n
			r.Tx += v.Tx / n
			a.Ifaces[k] = r
		}
		a.DiskRead += m.DiskRead / n
		a.DiskWrite += m.DiskWrite / n
		memCache += float64(m.MemCache) / n
		if m.HTTP != nil {
			httpReq += m.HTTP.Req
			httpConns += float64(m.HTTP.Conns)
			httpN++
		}
		for k, v := range m.Guard {
			if a.Guard == nil {
				a.Guard = map[string]float64{}
			}
			a.Guard[k] += v / n
		}
		a.CPU += m.CPU / n
		for i := range a.Load {
			a.Load[i] += m.Load[i] / n
		}
		a.RxBps += m.RxBps / n
		a.TxBps += m.TxBps / n
		a.RxPps += m.RxPps / n
		a.TxPps += m.TxPps / n
		a.SynCookies += m.SynCookies / n
		a.ListenDrops += m.ListenDrops / n
		a.NewConns += m.NewConns / n
		a.UDPIn += m.UDPIn / n
		a.UDPClosed += m.UDPClosed / n
		memUsed += float64(m.MemUsed) / n
		swapUsed += float64(m.SwapUsed) / n
		diskUsed += float64(m.DiskUsed) / n
		ct += float64(m.Conntrack) / n
		estab += float64(m.TCPEstab) / n
	}
	last := ms[len(ms)-1]
	a.At = last.At
	whole := func(v float64) uint64 { return uint64(math.Round(v)) }
	a.MemUsed, a.SwapUsed, a.DiskUsed = whole(memUsed), whole(swapUsed), whole(diskUsed)
	a.Conntrack, a.TCPEstab = whole(ct), whole(estab)
	a.MemTotal, a.SwapTotal, a.DiskTotal, a.ConntrackMax = last.MemTotal, last.SwapTotal, last.DiskTotal, last.ConntrackMax
	if httpN > 0 {
		a.HTTP = &nodeproto.HTTPStats{Req: httpReq / httpN, Conns: whole(httpConns / httpN)}
	}
	a.MemCache = whole(memCache)
	r1 := func(v float64) float64 { return math.Round(v*10) / 10 }
	if partsN > 0 {
		a.CPUParts = &nodeproto.CPUParts{
			User: r1(parts.User / partsN), Nice: r1(parts.Nice / partsN), System: r1(parts.System / partsN),
			IOWait: r1(parts.IOWait / partsN), IRQ: r1(parts.IRQ / partsN), Steal: r1(parts.Steal / partsN),
		}
	}
	for i := range cores {
		cores[i] = r1(cores[i] / coresN)
	}
	a.Cores = cores
	for k, v := range a.Ifaces {
		a.Ifaces[k] = nodeproto.IfaceRate{Rx: math.Round(v.Rx), Tx: math.Round(v.Tx)}
	}
	a.DiskRead, a.DiskWrite = math.Round(a.DiskRead), math.Round(a.DiskWrite)
	// Rounded, a point takes half the room on disk and on the wire.
	a.RxBps, a.TxBps, a.RxPps, a.TxPps = math.Round(a.RxBps), math.Round(a.TxBps), math.Round(a.RxPps), math.Round(a.TxPps)
	r2 := func(v float64) float64 { return math.Round(v*100) / 100 }
	a.CPU, a.SynCookies, a.ListenDrops = r2(a.CPU), r2(a.SynCookies), r2(a.ListenDrops)
	a.NewConns, a.UDPIn, a.UDPClosed = r1(a.NewConns), r1(a.UDPIn), r1(a.UDPClosed)
	for i := range a.Load {
		a.Load[i] = r2(a.Load[i])
	}
	for k, v := range a.Guard {
		a.Guard[k] = r2(v)
	}
	if p := peakOver(ms); p != peakOf(&a) {
		a.Peak = &p
	}
	return a
}

// ---- admin -------------------------------------------------------------------

func (s *Service) view(n Node) View {
	v := View{ID: n.ID, Name: n.Name, CreatedAt: n.CreatedAt, JoinedAt: n.CreatedAt, LastSeen: n.LastSeen, IP: n.LastIP, Info: n.Info, Protect: n.Protect, Torrent: n.Torrent, Domain: n.Domain, DomainIP: n.DomainIP}
	if n.JoinedAt.After(n.CreatedAt) {
		v.JoinedAt = n.JoinedAt
	}
	heard, now := false, s.now()
	s.mu.Lock()
	settling, before := s.settlingIn(now), s.before
	if l := s.live[n.ID]; l != nil {
		heard = l.heard
		v.LastSeen, v.IP, v.Direct = l.lastSeen.UTC(), l.ip, l.direct
		if len(l.recent) > 0 {
			m := l.recent[len(l.recent)-1]
			v.Latest = &m
		}
		v.Attack = l.watch.cur.copy()
		v.Info.CrowdSec = l.settling(v.Info.CrowdSec, s.now())
	}
	s.mu.Unlock()
	v.Online = !v.LastSeen.IsZero() && now.Sub(v.LastSeen) < offlineAfter
	v.Waiting = !v.Online && !heard && settling && before.Sub(v.LastSeen) < persistEvery+offlineAfter
	return v
}

// settlingIn: agents come every half a minute, so right after a start the
// panel does not know yet who is there. Call with s.mu held.
func (s *Service) settlingIn(now time.Time) bool {
	d := now.Sub(s.started)
	return d >= 0 && d < offlineAfter
}

// SaveSeen writes down when each node was last heard, before the panel
// stops: between syncs that is kept in memory.
func (s *Service) SaveSeen() {
	s.mu.Lock()
	seen := map[string]time.Time{}
	for id, l := range s.live {
		if l.heard && l.lastSeen.After(l.saved) {
			seen[id], l.saved = l.lastSeen, l.lastSeen
		}
	}
	s.mu.Unlock()
	for id, at := range seen {
		if _, err := store.Modify(s.db, store.Nodes, id, func(n *Node) error { n.LastSeen = at.UTC(); return nil }); err != nil {
			s.log.Warn("время связи с нодой не записано", "node", id, "err", err)
		}
	}
}

func (s *Service) List() ([]View, error) {
	list, err := store.List[Node](s.db, store.Nodes, "")
	if err != nil {
		return nil, err
	}
	inOrder(list)
	out := make([]View, 0, len(list))
	for _, n := range list {
		v := s.view(n)
		v.Spark = s.spark(n.ID)
		out = append(out, v)
	}
	return out, nil
}

// inOrder sorts nodes as the admin arranged them, the rest by name.
func inOrder(list []Node) {
	place := func(n Node) int {
		if n.Order > 0 {
			return n.Order
		}
		return math.MaxInt
	}
	slices.SortFunc(list, func(a, b Node) int {
		return cmp.Or(cmp.Compare(place(a), place(b)), cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
	})
}

// Arrange puts the nodes in the admin's own order. Those it does not name,
// such as one that joined meanwhile, stay behind them as they were.
func (s *Service) Arrange(ids []string) error {
	list, err := store.List[Node](s.db, store.Nodes, "")
	if err != nil {
		return err
	}
	inOrder(list)
	place := make(map[string]int, len(list))
	for _, id := range ids {
		if place[id] == 0 {
			place[id] = len(place) + 1
		}
	}
	var moved []string
	for _, n := range list {
		if place[n.ID] == 0 {
			place[n.ID] = len(place) + 1
		}
		if n.Order != place[n.ID] {
			moved = append(moved, n.ID)
		}
	}
	return store.ModifyEach(s.db, store.Nodes, moved, func(id string, n *Node) { n.Order = place[id] })
}

func (s *Service) spark(id string) *Spark {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.live[id]
	if l == nil {
		return nil
	}
	pts := l.tiers[0].points
	since := s.now().Add(-time.Hour)
	for len(pts) > 0 && pts[0].At.Before(since) {
		pts = pts[1:]
	}
	if len(pts) < 2 {
		return nil
	}
	sp := &Spark{}
	for _, m := range pts {
		mem := 0.0
		if m.MemTotal > 0 {
			mem = math.Round(float64(m.MemUsed)/float64(m.MemTotal)*1000) / 10
		}
		sp.CPU = append(sp.CPU, math.Round(m.CPU*10)/10)
		sp.Mem = append(sp.Mem, mem)
		sp.Net = append(sp.Net, math.Round(m.RxBps+m.TxBps))
	}
	return sp
}

func (s *Service) get(id string) (*Node, error) {
	if !store.IsID(id) {
		return nil, ErrNotFound
	}
	var n Node
	if err := s.db.Get(store.Nodes, id, &n); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &n, nil
}

func (s *Service) Get(id string) (*View, error) {
	n, err := s.get(id)
	if err != nil {
		return nil, err
	}
	v := s.view(*n)
	return &v, nil
}

// Domain returns the domain of a node, its DNS access and address.
func (s *Service) Domain(id string) (domain, account, ip string, err error) {
	n, err := s.get(id)
	if err != nil {
		return "", "", "", err
	}
	return n.Domain, n.DomainAccount, n.DomainIP, nil
}

// SetDomain remembers the record the panel made for a node ("" forgets it).
func (s *Service) SetDomain(id, domain, account, ip string) (*View, error) {
	if !store.IsID(id) {
		return nil, ErrNotFound
	}
	n, err := store.Modify(s.db, store.Nodes, id, func(n *Node) error {
		n.Domain, n.DomainAccount, n.DomainIP = domain, account, ip
		if domain == "" {
			n.DomainAccount, n.DomainIP = "", ""
		}
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	v := s.view(*n)
	return &v, nil
}

// PublicIPv4 is the address a name of the node should point at: a public
// one on its interfaces, else the one it reports from.
func PublicIPv4(v View) string {
	for _, a := range append(append([]string{}, v.Info.Addrs...), v.IP) {
		if ip, err := netip.ParseAddr(a); err == nil && ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() {
			return ip.String()
		}
	}
	return ""
}

// SetProtect turns the panel's protection on or off for a node.
func (s *Service) SetProtect(id string, on bool) (*View, error) {
	if !store.IsID(id) {
		return nil, ErrNotFound
	}
	n, err := store.Modify(s.db, store.Nodes, id, func(n *Node) error {
		if on && n.Info.Mode != nodeproto.ModeManage {
			return apperr.Bad("агент на этой ноде в режиме «только наблюдать»: защиту ставить нельзя")
		}
		n.Protect = on
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s.Kick(id)
	v := s.view(*n)
	return &v, nil
}

// unbanWait: a request the agent never took (it went offline) is dropped.
const unbanWait = 15 * time.Minute

// Unban asks the agent of a node to lift the bans of an address.
func (s *Service) Unban(id, ip string) error {
	n, err := s.get(id)
	if err != nil {
		return err
	}
	a, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return apperr.Bad("это не IP-адрес")
	}
	if n.Info.Mode != nodeproto.ModeManage {
		return apperr.Bad("агент на этой ноде в режиме «только наблюдать»: разбанить с панели нельзя, на сервере: cscli decisions delete --ip %s", a)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.unban[id]
	if m == nil {
		m = map[string]time.Time{}
		s.unban[id] = m
	}
	if len(m) >= nodeproto.MaxUnban {
		return apperr.Bad("слишком много адресов ждут разбана: подождите, пока нода их снимет")
	}
	m[a.Unmap().String()] = s.now()
	if l := s.linkOf(id); l != nil {
		l.sync = true
		l.wake()
	}
	return nil
}

// Unbanning lists the addresses waiting for a node.
func (s *Service) Unbanning(id string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.unban[id]))
	for ip := range s.unban[id] {
		out = append(out, ip)
	}
	sort.Strings(out)
	return out
}

// takeUnban drops what the agent has lifted and returns the rest.
func (s *Service) takeUnban(id string, done []string, manage bool) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.unban[id]
	if m == nil {
		return nil
	}
	if len(done) > nodeproto.MaxUnban {
		done = done[:nodeproto.MaxUnban]
	}
	for _, ip := range done {
		if a, err := netip.ParseAddr(strings.TrimSpace(ip)); err == nil {
			delete(m, a.Unmap().String())
		}
		delete(m, ip)
	}
	now := s.now()
	var out []string
	for ip, at := range m {
		if !manage || now.Sub(at) > unbanWait {
			delete(m, ip)
			continue
		}
		out = append(out, ip)
	}
	if len(m) == 0 {
		delete(s.unban, id)
	}
	sort.Strings(out)
	return out
}

// SetTorrent says what a node should do about torrents ("": nothing).
func (s *Service) SetTorrent(id, mode string) (*View, error) {
	if !store.IsID(id) {
		return nil, ErrNotFound
	}
	if mode != "" && mode != nodeproto.TorrentWatch && mode != nodeproto.TorrentBlock {
		return nil, apperr.Bad("неизвестный режим")
	}
	n, err := store.Modify(s.db, store.Nodes, id, func(n *Node) error {
		if mode != "" && n.Info.Mode != nodeproto.ModeManage {
			return apperr.Bad("%s: агент в режиме «только наблюдать», таблицу в nftables ставить нельзя", n.Name)
		}
		n.Torrent = mode
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s.Kick(id)
	v := s.view(*n)
	return &v, nil
}

// TorrentMode is what SetTorrent said.
func (s *Service) TorrentMode(id string) string {
	n, err := s.get(id)
	if err != nil {
		return ""
	}
	return n.Torrent
}

// Protected says whether a node gets the protection profile.
func (s *Service) Protected(id string) bool {
	n, err := s.get(id)
	return err == nil && n.Protect
}

func (s *Service) Rename(id, name string) (*View, error) {
	name = clip(name, 60)
	if name == "" {
		return nil, apperr.Bad("введите название")
	}
	if !store.IsID(id) {
		return nil, ErrNotFound
	}
	n, err := store.Modify(s.db, store.Nodes, id, func(n *Node) error { n.Name = name; return nil })
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	v := s.view(*n)
	return &v, nil
}

// Delete forgets the node; its agent is refused from now on.
func (s *Service) Delete(id string) error {
	n, err := s.get(id)
	if err != nil {
		return err
	}
	if err := s.drop(n); err != nil {
		return err
	}
	s.forget(id)
	s.log.Info("node deleted", "node", id, "name", n.Name)
	return nil
}

// forget drops what is stored about a node that is gone.
func (s *Service) forget(id string) {
	s.dropJobs(id, nil)
	s.forgetHistory(id)
	_ = s.db.Delete(store.Meta, attackKey(id))
	_ = s.db.Delete(store.Meta, breaksKey(id))
	_ = s.db.Delete(store.Meta, packagesKey(id))
}

// After returns the samples that came after the one taken at that moment;
// ok is false when there is no such sample.
func After(list []nodeproto.Metrics, at time.Time) (more []nodeproto.Metrics, ok bool) {
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].At.Equal(at) {
			return list[i+1:], true
		}
	}
	return nil, false
}

// History returns the points of a range: raw samples of the last hour, or
// averages of the last day, week or month.
func (s *Service) History(id string, r Range) ([]nodeproto.Metrics, error) {
	if _, err := s.get(id); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.live[id]
	if l == nil {
		return []nodeproto.Metrics{}, nil
	}
	return l.history(r), nil
}
