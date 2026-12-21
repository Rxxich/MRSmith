// Package nodes keeps the servers that run the MRSmith agent: enrollment
// codes, agent tokens, the latest state and a month of metrics.
package nodes

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"reflect"
	"regexp"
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
	// Domain points at the node: an A record the panel made through the DNS
	// access DomainAccount, to DomainIP.
	Domain        string `json:"domain,omitempty"`
	DomainAccount string `json:"domainAccount,omitempty"`
	DomainIP      string `json:"domainIp,omitempty"`
}

// View is what the admin UI gets.
type View struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	CreatedAt time.Time          `json:"createdAt"`
	LastSeen  time.Time          `json:"lastSeen,omitzero"`
	IP        string             `json:"ip,omitempty"`
	Online    bool               `json:"online"`
	Info      nodeproto.Info     `json:"info"`
	Latest    *nodeproto.Metrics `json:"latest,omitempty"`
	Protect   bool               `json:"protect,omitempty"`
	Domain    string             `json:"domain,omitempty"`
	DomainIP  string             `json:"domainIp,omitempty"`
}

type enrollCode struct {
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// live is what the panel remembers between syncs.
type live struct {
	lastSeen  time.Time
	ip        string
	saved     time.Time // LastSeen written to disk
	recent    []nodeproto.Metrics
	tiers     [len(tiers)]series
	lastAt    time.Time // the newest sample, to drop repeats
	infoDirty bool
}

type Service struct {
	// hist holds the charts on disk (nil: in memory only).
	hist *bolt.DB
	db   *store.DB
	box  *secret.Box
	log  *slog.Logger
	now  func() time.Time

	mu     sync.Mutex
	byHash map[string]string // token hash → node ID
	live   map[string]*live
	// unban: addresses to lift on a node, until its agent says it did.
	unban map[string]map[string]time.Time
}

func New(db *store.DB, box *secret.Box, log *slog.Logger) (*Service, error) {
	s := &Service{db: db, box: box, log: log, now: time.Now, byHash: map[string]string{}, live: map[string]*live{}, unban: map[string]map[string]time.Time{}}
	list, err := store.List[Node](db, store.Nodes, "")
	if err != nil {
		return nil, err
	}
	for _, n := range list {
		s.byHash[n.TokenHash] = n.ID
		s.live[n.ID] = &live{lastSeen: n.LastSeen, ip: n.LastIP, saved: n.LastSeen}
	}
	return s, nil
}

func hashSecret(v string) string {
	h := sha256.Sum256([]byte(v))
	return hex.EncodeToString(h[:])
}

// ---- enrollment --------------------------------------------------------------

// CreateCode returns a one-time code that lets one agent join. Expired
// codes are dropped; beyond maxCodes the oldest ones go.
func (s *Service) CreateCode() (string, time.Time, error) {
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
	if err := s.db.Put(store.NodeCodes, hashSecret(code), enrollCode{CreatedAt: now.UTC(), ExpiresAt: exp.UTC()}); err != nil {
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
	if err := s.db.Get(store.NodeCodes, key, &c); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrBadCode
		}
		return nil, err
	}
	// One use only, even when the rest fails.
	if err := s.db.Delete(store.NodeCodes, key); err != nil {
		return nil, err
	}
	now := s.now()
	if now.After(c.ExpiresAt) {
		return nil, ErrBadCode
	}
	if s.db.Count(store.Nodes) >= maxNodes {
		return nil, apperr.Bad("слишком много нод")
	}
	info = cleanInfo(info)
	token := tokenPrefix + store.RandomHex(32)
	n := Node{
		ID: store.NewID(), Name: defaultName(info), TokenHash: hashSecret(token),
		CreatedAt: now.UTC(), LastSeen: now.UTC(), LastIP: ip, Info: info,
	}
	if err := s.db.Put(store.Nodes, n.ID, n); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.byHash[n.TokenHash] = n.ID
	s.live[n.ID] = &live{lastSeen: now, ip: ip, saved: now}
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

func cleanInfo(in nodeproto.Info) nodeproto.Info {
	in.Hostname = clip(in.Hostname, 100)
	in.OS = clip(in.OS, 100)
	in.Kernel = clip(in.Kernel, 100)
	in.Arch = clip(in.Arch, 20)
	in.Agent = clip(in.Agent, 30)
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
	if cs := in.CrowdSec; cs != nil {
		cs.Note, cs.AlertsNote = clip(cs.Note, 300), clip(cs.AlertsNote, 300)
	}
	if r := in.Remnanode; r != nil {
		r.Base, r.Domain, r.Image, r.State = clip(r.Base, 40), clip(r.Domain, 253), clip(r.Image, 200), clip(r.State, 40)
		r.Proxy, r.Core, r.Docker, r.Note = clip(r.Proxy, 40), clip(r.Core, 40), clip(r.Docker, 40), clip(r.Note, 300)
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
	if sy := in.System; sy != nil {
		sy.Virt, sy.Congestion, sy.Qdisc = clip(sy.Virt, 40), clip(sy.Congestion, 40), clip(sy.Qdisc, 40)
		if len(sy.SysctlBad) > 12 {
			sy.SysctlBad = sy.SysctlBad[:12]
		}
		for i := range sy.SysctlBad {
			sy.SysctlBad[i] = clip(sy.SysctlBad[i], 200)
		}
		if sy.Updates != "agent" && sy.Updates != "os" {
			sy.Updates = ""
		}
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

// Sync takes a report from the agent of node id.
func (s *Service) Sync(id string, req nodeproto.SyncRequest, ip string) (*nodeproto.SyncResponse, error) {
	if len(req.Samples) > nodeproto.MaxSamples {
		req.Samples = req.Samples[len(req.Samples)-nodeproto.MaxSamples:]
	}
	info := cleanInfo(req.Info)
	now := s.now()

	s.mu.Lock()
	l := s.live[id]
	if l == nil {
		s.mu.Unlock()
		return nil, ErrBadToken
	}
	l.lastSeen, l.ip = now, ip
	var pts []point
	sort.Slice(req.Samples, func(i, j int) bool { return req.Samples[i].At.Before(req.Samples[j].At) })
	for _, m := range req.Samples {
		// A clock far off would break the charts; such samples are dropped.
		if m.At.After(now.Add(5*time.Minute)) || m.At.Before(now.Add(-recentKeep)) || !m.At.After(l.lastAt) {
			continue
		}
		m.Guard = cleanGuard(m.Guard)
		if h := m.HTTP; h != nil && (h.Req < 0 || h.Req > 1e8 || h.Conns > 1e8) {
			m.HTTP = nil
		}
		pts = append(pts, l.add(m)...)
	}
	l.trim(now)
	persist := now.Sub(l.saved) >= persistEvery
	if persist {
		l.saved = now
	}
	s.mu.Unlock()
	s.write(id, pts, now)

	// The record on disk changes when the node changes, and now and then
	// to keep LastSeen roughly right across restarts.
	_, err := store.Modify(s.db, store.Nodes, id, func(n *Node) error {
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
	res := &nodeproto.SyncResponse{Interval: int(SyncInterval / time.Second)}
	if info.Mode == nodeproto.ModeManage {
		res.Job = s.jobForAgent(id, req.Job)
	}
	res.Unban = s.takeUnban(id, req.Unbanned, info.Mode == nodeproto.ModeManage)
	return res, nil
}

var errUnchanged = errors.New("unchanged")

// Average combines samples into one: rates and gauges are averaged,
// capacities take the last value.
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
		memUsed += float64(m.MemUsed) / n
		swapUsed += float64(m.SwapUsed) / n
		diskUsed += float64(m.DiskUsed) / n
		ct += float64(m.Conntrack) / n
		estab += float64(m.TCPEstab) / n
	}
	last := ms[len(ms)-1]
	a.At = last.At
	a.MemUsed, a.SwapUsed, a.DiskUsed = uint64(memUsed), uint64(swapUsed), uint64(diskUsed)
	a.Conntrack, a.TCPEstab = uint64(ct), uint64(estab)
	a.MemTotal, a.SwapTotal, a.DiskTotal, a.ConntrackMax = last.MemTotal, last.SwapTotal, last.DiskTotal, last.ConntrackMax
	if httpN > 0 {
		a.HTTP = &nodeproto.HTTPStats{Req: httpReq / httpN, Conns: uint64(httpConns / httpN)}
	}
	a.MemCache = uint64(memCache)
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
	return a
}

// ---- admin -------------------------------------------------------------------

func (s *Service) view(n Node) View {
	v := View{ID: n.ID, Name: n.Name, CreatedAt: n.CreatedAt, LastSeen: n.LastSeen, IP: n.LastIP, Info: n.Info, Protect: n.Protect, Domain: n.Domain, DomainIP: n.DomainIP}
	s.mu.Lock()
	if l := s.live[n.ID]; l != nil {
		v.LastSeen, v.IP = l.lastSeen.UTC(), l.ip
		if len(l.recent) > 0 {
			m := l.recent[len(l.recent)-1]
			v.Latest = &m
		}
	}
	s.mu.Unlock()
	v.Online = !v.LastSeen.IsZero() && s.now().Sub(v.LastSeen) < offlineAfter
	return v
}

func (s *Service) List() ([]View, error) {
	list, err := store.List[Node](s.db, store.Nodes, "")
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(list))
	for _, n := range list {
		out = append(out, s.view(n))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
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

// SetProtect turns the panel's protection on or off for a node.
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
	if err := s.db.Delete(store.Nodes, id); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.byHash, n.TokenHash)
	delete(s.live, id)
	s.mu.Unlock()
	s.forgetJobs(id)
	s.forgetHistory(id)
	s.log.Info("node deleted", "node", id, "name", n.Name)
	return nil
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
