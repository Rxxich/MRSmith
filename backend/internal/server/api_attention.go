package server

import (
	"cmp"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/backup"
	"mrsmith/internal/guard"
	"mrsmith/internal/mirror"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/nodes"
	"mrsmith/internal/rulesets"
	"mrsmith/internal/store"
	"mrsmith/internal/telemetry"
)

// «Внимание»: everything in the panel that waits for a person, in one list.
// The server says what is wrong and with what; the words are the interface's.

const (
	levelBad  = "bad"  // broken or under attack now
	levelWarn = "warn" // will break, or works worse than it should
	levelInfo = "info" // can wait
)

type attentionItem struct {
	// ID stays the same while the trouble lasts: "offline:<node>".
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Level string `json:"level"`
	// Since is when it began, where that is known.
	Since time.Time `json:"since,omitzero"`
	// Ref and Name are the thing itself: a node, a rule set, a certificate...
	Ref  string `json:"ref,omitempty"`
	Name string `json:"name,omitempty"`
	// Error is what the program said, in its own words.
	Error string `json:"error,omitempty"`
	// Next is when the panel tries again by itself, Until a deadline.
	Next  time.Time `json:"next,omitzero"`
	Until time.Time `json:"until,omitzero"`
	// N and M are figures of the kind: security updates and all of them, the
	// percent of a disk.
	N      int           `json:"n,omitempty"`
	M      int           `json:"m,omitempty"`
	List   []string      `json:"list,omitempty"`
	Attack *nodes.Attack `json:"attack,omitempty"`
	// Bans are clients whose addresses a node has banned.
	Bans []attentionBan `json:"bans,omitempty"`
	// Blocks are clients whose addresses are in the block lists.
	Blocks []attentionBlock `json:"blocks,omitempty"`
	// Later: put off by the admin until that time.
	Later time.Time `json:"later,omitzero"`
}

// attentionBan is a client locked out by the protection of a node.
type attentionBan struct {
	IP       string    `json:"ip"`
	User     string    `json:"user"`
	Last     time.Time `json:"last"` // the last connection from there
	Scenario string    `json:"scenario"`
	Ports    string    `json:"ports,omitempty"`
	Seen     time.Time `json:"seen"`
	Until    time.Time `json:"until"`
	// Lifting: the node has been asked to let it in.
	Lifting bool `json:"lifting,omitempty"`
}

// attentionBlock is a client a block list keeps out.
type attentionBlock struct {
	IP    string    `json:"ip"`
	User  string    `json:"user"`
	Last  time.Time `json:"last"`  // the last connection from there
	Hit   time.Time `json:"hit"`   // the last try a list stopped
	Lists []string  `json:"lists"` // names
	Nodes []string  `json:"nodes"` // names
	// Key: one of the lists is of Russian state networks or scanners, worth a second look.
	Key bool `json:"key,omitempty"`
	// Foreign: the lists there are not the panel's, nor are the exceptions.
	Foreign bool `json:"foreign,omitempty"`
}

// attentionNews is one line of what has happened lately.
type attentionNews struct {
	At     time.Time       `json:"at"`
	Kind   string          `json:"kind"` // attack, job, build
	Node   string          `json:"node,omitempty"`
	Name   string          `json:"name,omitempty"`
	Attack *nodes.Attack   `json:"attack,omitempty"`
	Job    *nodes.Job      `json:"job,omitempty"`
	Build  *rulesets.Event `json:"build,omitempty"`
}

// attentionJob is work going on now, for the foot of the menu.
type attentionJob struct {
	Node  string `json:"node"`
	Name  string `json:"name"`
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Step  string `json:"step,omitempty"`
	Done  int    `json:"done"`
	Total int    `json:"total"`
}

// attentionNow is the state of everything in a few figures.
type attentionNow struct {
	Nodes    int       `json:"nodes"`
	Online   int       `json:"online"`
	Waiting  int       `json:"waiting,omitempty"` // the panel has just started
	Rx       float64   `json:"rx"`
	Tx       float64   `json:"tx"`
	Conns    uint64    `json:"conns"`
	Rulesets int       `json:"rulesets"`
	Failed   int       `json:"failed"`
	Rules    int       `json:"rules"`
	Building int       `json:"building"`
	Certs    int       `json:"certs"`
	CertEnds time.Time `json:"certEnds,omitzero"`
	Backup   time.Time `json:"backup,omitzero"`
}

// later is what the admin put off: the item comes back when the time is up
// or when it gets worse.
type later struct {
	Until time.Time `json:"until"`
	Level string    `json:"level"`
}

const (
	laterKey = "attention:later"
	// A disk this full (percent) is news; past diskBad writes will fail soon.
	diskWarn, diskBad = 85, 93
	memWarn           = 95
	newsSpan          = 7 * 24 * time.Hour
	newsMax           = 40
	// A certificate that lives less than this and is not renewed is urgent.
	certSoon = 3 * 24 * time.Hour
	certNear = 10 * 24 * time.Hour
)

func levelRank(l string) int {
	switch l {
	case levelBad:
		return 0
	case levelWarn:
		return 1
	}
	return 2
}

// attentionLook is everything «Внимание» shows.
type attentionLook struct {
	items []attentionItem
	jobs  []attentionJob
	news  []attentionNews
	now   attentionNow
}

func (s *Server) handleAttention(w http.ResponseWriter, r *http.Request) error {
	now := time.Now().UTC()
	l, err := s.look(now)
	if err != nil {
		return err
	}
	if userFrom(r).MustChangePassword {
		l.items = append(l.items, s.putOff(now, []attentionItem{{ID: "password:", Kind: "password", Level: levelWarn}})...)
	}
	slices.SortStableFunc(l.items, func(a, b attentionItem) int {
		return cmp.Or(cmp.Compare(levelRank(a.Level), levelRank(b.Level)), b.Since.Compare(a.Since), cmp.Compare(a.ID, b.ID))
	})
	slices.SortStableFunc(l.news, func(a, b attentionNews) int { return b.At.Compare(a.At) })
	if len(l.news) > newsMax {
		l.news = l.news[:newsMax]
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": l.items, "jobs": l.jobs, "news": l.news, "now": l.now, "at": now})
	return nil
}

// putOff marks what the admin does not want to see for now.
func (s *Server) putOff(now time.Time, items []attentionItem) []attentionItem {
	m := map[string]later{}
	_ = s.db.Get(store.Meta, laterKey, &m)
	for i := range items {
		it := &items[i]
		if l, ok := m[it.ID]; ok && now.Before(l.Until) && levelRank(it.Level) >= levelRank(l.Level) {
			it.Later = l.Until
		}
	}
	return items
}

// look goes over everything the panel keeps, in no order.
func (s *Server) look(now time.Time) (*attentionLook, error) {
	items := []attentionItem{}
	add := func(it attentionItem) {
		it.ID = it.Kind + ":" + it.Ref
		// One that ends and may happen again is a new one each time: putting
		// off yesterday's attack must not hide the next.
		switch {
		case it.Kind == "attack", it.Kind == "offline", it.Kind == "clientban", it.Kind == "clientlist", strings.HasPrefix(it.Kind, "job-"):
			it.ID += ":" + strconv.FormatInt(it.Since.Unix(), 10)
		}
		items = append(items, it)
	}
	var st attentionNow
	jobs := []attentionJob{}
	news := []attentionNews{}

	if s.nodes != nil {
		if err := s.nodeAttention(now, add, &st, &jobs, &news); err != nil {
			return nil, err
		}
	}
	if err := s.fileAttention(now, add, &st, &news); err != nil {
		return nil, err
	}
	return &attentionLook{items: s.putOff(now, items), jobs: jobs, news: news, now: st}, nil
}

func (s *Server) nodeAttention(now time.Time, add func(attentionItem), st *attentionNow, jobs *[]attentionJob, news *[]attentionNews) error {
	list, err := s.nodes.List()
	if err != nil {
		return err
	}
	builds := len(s.agentFS.available()) > 0
	names := map[string]string{}
	online := map[string]nodes.View{}
	for _, n := range list {
		names[n.ID] = n.Name
		st.Nodes++
		item := func(kind, level string) attentionItem {
			return attentionItem{Kind: kind, Level: level, Ref: n.ID, Name: n.Name}
		}
		if past, err := s.nodes.Attacks(n.ID); err == nil {
			for _, a := range past {
				if !a.End.IsZero() && now.Sub(a.End) < newsSpan {
					*news = append(*news, attentionNews{At: a.Start, Kind: "attack", Node: n.ID, Name: n.Name, Attack: &a})
				}
			}
		}
		if n.Waiting {
			st.Waiting++
			continue
		}
		if !n.Online {
			it := item("offline", levelBad)
			it.Since = n.LastSeen
			add(it)
			continue // the rest is what it was before
		}
		st.Online++
		online[n.ID] = n
		if n.Attack != nil {
			it := item("attack", levelBad)
			it.Since, it.Attack = n.Attack.Start, n.Attack
			add(it)
		}
		if m := n.Latest; m != nil {
			st.Rx += m.RxBps
			st.Tx += m.TxBps
			st.Conns += m.TCPEstab
			if p := percent(m.DiskUsed, m.DiskTotal); p >= diskWarn {
				it := item("disk", levelWarn)
				if p >= diskBad {
					it.Level = levelBad
				}
				it.N = p
				add(it)
			}
			if p := percent(m.MemUsed, m.MemTotal); p >= memWarn {
				it := item("memory", levelWarn)
				it.N = p
				add(it)
			}
		}
		in := n.Info
		if rn := in.Remnanode; rn != nil && rn.Installed {
			bad := func(state string) bool { return state != "" && state != "running" }
			if bad(rn.State) || bad(rn.Proxy) {
				it := item("remnanode", levelBad)
				it.List, it.N = []string{rn.State, rn.Proxy}, rn.Restarts
				add(it)
			}
		}
		if p := in.Packages; p != nil && p.Security > 0 {
			it := item("packages", levelWarn)
			it.N, it.M, it.Since = p.Security, p.Total, p.At
			add(it)
		}
		if sys := in.System; sys != nil {
			if sys.RebootRequired {
				add(item("reboot", levelWarn))
			}
			if len(sys.SysctlBad) > 0 {
				it := item("tuning", levelInfo)
				it.List = sys.SysctlBad
				add(it)
			}
		}
		if g := in.Guard; n.Protect && g != nil && g.Error != "" {
			it := item("guard", levelWarn)
			it.Error = g.Error
			if g.Applied != "" {
				it.N = 1 // it works, but not all of it
			}
			add(it)
		}
		if c := in.CrowdSec; c != nil && c.Installed && !c.Ready && !c.Settling {
			it := item("crowdsec", levelWarn)
			it.Error = c.Note
			add(it)
		}
		if builds && in.Agent != "" && in.Agent != s.version {
			it := item("agent", levelInfo)
			it.List = []string{in.Agent, s.version}
			add(it)
		}
	}

	recent, err := s.nodes.RecentJobs(now.Add(-newsSpan))
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, j := range recent {
		if names[j.Node] == "" {
			continue
		}
		if j.Status == nodes.JobQueued || j.Status == nodeproto.JobRunning {
			*jobs = append(*jobs, jobProgress(j, names[j.Node]))
			seen[j.Node+j.Kind] = true
			continue
		}
		at := j.UpdatedAt
		if j.State != nil && !j.State.Finished.IsZero() {
			at = j.State.Finished
		}
		if j.State != nil {
			// The log of a container or of a build is not for a list.
			brief := *j.State
			brief.Output, brief.Steps = "", []nodeproto.JobStep{}
			j.State = &brief
		}
		*news = append(*news, attentionNews{At: at, Kind: "job", Node: j.Node, Name: names[j.Node], Job: &j})
		// Only the last job of a kind counts: a second try may have worked.
		if !seen[j.Node+j.Kind] && j.Status == nodeproto.JobFailed && now.Sub(at) < 24*time.Hour {
			it := attentionItem{Kind: "job-" + j.Kind, Level: levelWarn, Ref: j.Node, Name: names[j.Node], Since: at}
			if j.State != nil {
				it.Error = j.State.Error
			}
			add(it)
		}
		seen[j.Node+j.Kind] = true
	}

	if s.guard != nil {
		lists, err := s.guard.Lists()
		if err != nil {
			return err
		}
		for _, l := range lists {
			if l.Enabled && l.Status == "fail" {
				add(attentionItem{Kind: "blocklist", Level: levelInfo, Ref: l.ID, Name: l.Name, Error: l.Error, Since: l.Updated})
			}
		}
	}
	if s.tm != nil {
		if err := s.clientBans(online, add); err != nil {
			return err
		}
		if err := s.clientBlocks(now, online, add); err != nil {
			return err
		}
		ru, err := s.russianNow()
		if err != nil {
			return err
		}
		if rep := ru.Report; rep != nil && rep.Conns > 0 {
			it := attentionItem{Kind: "russian", Level: levelWarn, N: rep.Conns, M: rep.Users, Since: rep.Last}
			for _, t := range rep.Top[:min(len(rep.Top), 3)] {
				it.List = append(it.List, t.Name)
			}
			add(it)
		}
	}
	return nil
}

// clientBans tells of the clients the protection of a node keeps out: one
// item for a node.
func (s *Server) clientBans(online map[string]nodes.View, add func(attentionItem)) error {
	rep, err := s.tm.Decisions(telemetry.DecisionQuery{OnlyClients: true, Limit: 1000})
	if err != nil {
		return err
	}
	byNode := map[string]*attentionItem{}
	for _, d := range rep.Items {
		n, ok := online[d.Node]
		if !ok {
			continue
		}
		it := byNode[d.Node]
		if it == nil {
			it = &attentionItem{Kind: "clientban", Level: levelWarn, Ref: n.ID, Name: n.Name, Since: d.Seen}
			byNode[d.Node] = it
		}
		// CrowdSec and nftables may both hold the same address.
		if slices.ContainsFunc(it.Bans, func(b attentionBan) bool { return b.IP == d.Value }) {
			continue
		}
		it.Bans = append(it.Bans, attentionBan{IP: d.Value, User: d.Client.User, Last: d.Client.Last, Scenario: d.Scenario, Ports: d.Ports, Seen: d.Seen, Until: d.Until,
			Lifting: slices.Contains(s.nodes.Unbanning(d.Node), d.Value)})
	}
	for _, it := range byNode {
		it.N = len(it.Bans)
		it.Bans = it.Bans[:min(it.N, 20)]
		add(*it)
	}
	return nil
}

// clientBlocks tells of the clients whose addresses are in the block lists:
// one item for all, as the exceptions are the same for every node.
func (s *Server) clientBlocks(now time.Time, online map[string]nodes.View, add func(attentionItem)) error {
	if s.guard == nil {
		return nil
	}
	rep, err := s.tm.BlockListHits(telemetry.ListQuery{OnlyClients: true, Since: now.Add(-24 * time.Hour), Limit: 1000})
	if err != nil || len(rep.Items) == 0 {
		return err
	}
	lists, err := s.guard.Lists()
	if err != nil {
		return err
	}
	names, key := map[string]string{guard.LocalID: "Свой список"}, map[string]bool{}
	for _, l := range lists {
		names[l.ID], key[l.ID] = l.Name, l.Group == guard.GroupRussia
	}
	st := s.guard.Settings()
	it := attentionItem{Kind: "clientlist", Level: levelWarn}
	at := map[string]int{}
	for _, h := range rep.Items {
		n, ok := online[h.Node]
		// The node remembers a hit for a day; the list may be off by now.
		if g := n.Info.Guard; !ok || !h.Active(now) || g == nil || !slices.Contains(g.Lists, h.Kind) || g.Managed && st.Passes(h.IP) {
			continue
		}
		// Has it been let in there after that? Connections come in windows
		// of some minutes, so a little later proves nothing.
		if h.Client.Node == h.Node && h.Client.Last.After(h.LastHit().Add(10*time.Minute)) {
			continue
		}
		i, ok := at[h.IP]
		if !ok {
			i = len(it.Blocks)
			at[h.IP] = i
			it.Blocks = append(it.Blocks, attentionBlock{IP: h.IP, User: h.Client.User, Last: h.Client.Last, Hit: h.LastHit(), Foreign: true})
		}
		b := &it.Blocks[i]
		if name := cmp.Or(names[h.Kind], h.Kind); !slices.Contains(b.Lists, name) {
			b.Lists = append(b.Lists, name)
		}
		if !slices.Contains(b.Nodes, n.Name) {
			b.Nodes = append(b.Nodes, n.Name)
		}
		b.Key = b.Key || key[h.Kind]
		b.Foreign = b.Foreign && !n.Info.Guard.Managed
		if h.First.After(it.Since) {
			it.Since = h.First
		}
	}
	if it.N = len(it.Blocks); it.N > 0 {
		it.Blocks = it.Blocks[:min(it.N, 20)]
		add(it)
	}
	return nil
}

func jobProgress(j nodes.Job, name string) attentionJob {
	out := attentionJob{Node: j.Node, Name: name, ID: j.ID, Kind: j.Kind}
	if j.State == nil {
		return out
	}
	out.Total = len(j.State.Steps)
	for _, st := range j.State.Steps {
		switch st.Status {
		case nodeproto.StepRun:
			out.Step = st.Title
		case nodeproto.StepWait:
		default:
			out.Done++
		}
	}
	return out
}

func percent(used, total uint64) int {
	if total == 0 {
		return 0
	}
	return int(math.Round(float64(used) / float64(total) * 100))
}

// fileAttention looks at what the panel itself keeps: rule sets, mirrors,
// certificates and backups.
func (s *Server) fileAttention(now time.Time, add func(attentionItem), st *attentionNow, news *[]attentionNews) error {
	sets, err := s.rs.List()
	if err != nil {
		return err
	}
	for _, x := range sets {
		st.Rulesets++
		st.Rules += x.State.Count
		if x.State.Status == rulesets.StatusPending {
			st.Building++
		}
		msg := cmp.Or(x.State.Error, x.Retry.Error)
		if x.State.Status != rulesets.StatusError && msg == "" {
			continue
		}
		st.Failed++
		it := attentionItem{Kind: "ruleset", Level: levelWarn, Ref: x.ID, Name: x.Name, Error: msg, Next: x.Retry.NextAt, Since: x.State.LastRunAt, N: x.State.Count}
		if len(x.State.Outputs) == 0 {
			it.Level = levelBad // there is no earlier build to give out
		}
		add(it)
	}
	if s.mirrors != nil {
		list, err := s.mirrors.List()
		if err != nil {
			return err
		}
		for _, m := range list {
			if m.State.Status == mirror.StatusError {
				add(attentionItem{Kind: "mirror", Level: levelWarn, Ref: m.ID, Name: m.Name, Error: m.State.Error, Next: m.State.NextCheckAt, Since: m.State.CheckedAt})
			}
		}
	}
	if s.certs != nil {
		list, err := s.certs.List()
		if err != nil {
			return err
		}
		for _, c := range list {
			st.Certs++
			it := attentionItem{Kind: "cert", Level: levelWarn, Ref: c.ID, Name: c.Name, Error: c.Error, Next: c.NextAttempt}
			left := time.Duration(1 << 62)
			if c.Issued != nil {
				it.Until = c.Issued.NotAfter
				left = c.Issued.NotAfter.Sub(now)
				if st.CertEnds.IsZero() || c.Issued.NotAfter.Before(st.CertEnds) {
					st.CertEnds = c.Issued.NotAfter
				}
			}
			switch {
			case c.Status == "issuing":
			case c.Status == "expired", c.Status == "error" && left < certSoon:
				it.Level = levelBad
				add(it)
			case c.Status == "error", left < certNear:
				add(it)
			}
			failed := attentionItem{Kind: "deploy", Level: levelWarn, Ref: c.ID, Name: c.Name}
			for _, d := range c.Deploy {
				if d.State == "error" {
					failed.List = append(failed.List, d.Node)
					failed.Error, failed.Since = d.Error, d.At
				}
			}
			if len(failed.List) > 0 {
				add(failed)
			}
		}
	}
	if s.tm != nil {
		if free, low := s.tm.LowDisk(); low {
			add(attentionItem{Kind: "paneldisk", Level: levelBad, N: int(free >> 20)})
		}
	}
	if s.bk != nil {
		b := s.bk.Status()
		if len(b.Files) > 0 {
			st.Backup = b.Files[0].ModTime
		}
		if b.LastError != "" {
			add(attentionItem{Kind: "backup", Level: levelWarn, Error: b.LastError, Next: b.NextAutoAt})
		}
		if u := b.Unsent; u != nil && !u.NextAt.IsZero() {
			level := levelInfo // the next tries usually get it through
			if u.Tries >= backup.FastTries {
				level = levelWarn
			}
			add(attentionItem{Kind: "backupsend", Level: level, Name: u.File, Error: u.Error, Next: u.NextAt, N: u.Tries})
		}
	}
	evs, err := s.rs.Events("", 60)
	if err != nil {
		return err
	}
	for _, e := range evs {
		if e.Kind == "unchanged" || now.Sub(e.Time) > newsSpan {
			continue
		}
		e.SampleAdded, e.SampleRemoved = nil, nil
		*news = append(*news, attentionNews{At: e.Time, Kind: "build", Name: e.RulesetName, Build: &e})
	}
	return nil
}

// handleAttentionLater puts an item off for some hours, or takes it back.
func (s *Server) handleAttentionLater(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		ID    string `json:"id"`
		Level string `json:"level"`
		Hours int    `json:"hours"`
	}
	if err := decodeJSON(w, r, &in, 4<<10); err != nil {
		return err
	}
	if in.ID == "" || len(in.ID) > 200 || in.Hours < 0 || in.Hours > 24*30 {
		return apperr.Bad("неверный запрос")
	}
	if in.Level != levelBad && in.Level != levelWarn && in.Level != levelInfo {
		return apperr.Bad("неверный запрос")
	}
	now := time.Now().UTC()
	s.laterMu.Lock()
	defer s.laterMu.Unlock()
	m := map[string]later{}
	_ = s.db.Get(store.Meta, laterKey, &m)
	for id, l := range m {
		if now.After(l.Until) {
			delete(m, id)
		}
	}
	delete(m, in.ID)
	if in.Hours > 0 {
		m[in.ID] = later{Until: now.Add(time.Duration(in.Hours) * time.Hour), Level: in.Level}
	}
	if err := s.db.Put(store.Meta, laterKey, m); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
