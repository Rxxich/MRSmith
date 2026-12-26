// Package downloads counts fetches of published files and remembers who
// made them. Hits are buffered in memory and written in batches, so a burst
// of requests does not turn into a burst of disk writes.
package downloads

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"mrsmith/internal/rules"
	"mrsmith/internal/rulesets"
	"mrsmith/internal/storage"
	"mrsmith/internal/store"
)

const (
	keepHits   = 10000
	maxPending = 5000
	flushEvery = 5 * time.Second
	maxUA      = 200
)

// What became of a request.
const (
	OutcomeOK          = "ok"           // the whole file was sent
	OutcomeNotModified = "not-modified" // the client already had this version (304)
	OutcomeAborted     = "aborted"      // the transfer broke off
	OutcomeBadToken    = "bad-token"    // private set, missing or wrong token
	OutcomeMissing     = "missing"      // no such file (not built, format not published)
	OutcomePrivate     = "private"      // the bucket is not public
	OutcomeError       = "error"        // the server failed
)

// Hit is one request for a published file.
type Hit struct {
	Time      time.Time `json:"time"`
	IP        string    `json:"ip"`
	UserAgent string    `json:"userAgent"`
	Kind      string    `json:"kind"` // ruleset | file
	// RulesetID or Bucket+Key identify the file; Name is how it is shown.
	RulesetID string `json:"rulesetId,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
	Key       string `json:"key,omitempty"`
	Name      string `json:"name"`
	// NotModified is how hits before 1.0.20 marked a 304.
	NotModified bool   `json:"notModified,omitempty"`
	Outcome     string `json:"outcome,omitempty"`
	Bytes       int64  `json:"bytes,omitempty"` // body bytes sent
	Size        int64  `json:"size,omitempty"`  // the whole file
	Host        string `json:"host,omitempty"`  // of the link
	Owner
	// Settled: the logs of that time are in, the owner stays as it is.
	Settled bool `json:"settled,omitempty"`
}

// Owner is whose request it was, as far as the logs of the nodes tell: one
// client, or several of which it was one.
type Owner struct {
	Users []string `json:"users,omitempty"`
	// Node is set when the request came through a node, From is then the
	// client's own address.
	Node string `json:"node,omitempty"`
	From string `json:"from,omitempty"`
}

// Result is how a request ended, as the server saw it.
type Result struct {
	Outcome     string
	Bytes, Size int64
}

func (h Hit) outcome() string {
	switch {
	case h.Outcome != "":
		return h.Outcome
	case h.NotModified:
		return OutcomeNotModified
	}
	return OutcomeOK
}

// Failed reports outcomes where the client got no file.
func Failed(outcome string) bool { return outcome != OutcomeOK && outcome != OutcomeNotModified }

type Recorder struct {
	db  *store.DB
	rs  *rulesets.Manager
	st  *storage.Service
	log *slog.Logger

	mu      sync.Mutex
	hits    []Hit
	rsDelta map[string]map[rules.OutputFormat]store.Counter
	stDelta map[string]store.Counter
	flushMu sync.Mutex

	// Owners finds the owners of requests; nil: there are no logs to ask.
	// Set before Run.
	Owners func([]Hit) ([]Owner, error)
	// cleared counts how often the journal was emptied, settledTo is the key
	// up to which every owner is settled (both under flushMu).
	cleared   int
	settledTo string
	newest    struct {
		sync.Mutex
		at time.Time
		of map[string]Owner // of the requests not settled yet, by key
	}
}

func New(db *store.DB, rs *rulesets.Manager, st *storage.Service, log *slog.Logger) *Recorder {
	return &Recorder{db: db, rs: rs, st: st, log: log,
		rsDelta: map[string]map[rules.OutputFormat]store.Counter{}, stDelta: map[string]store.Counter{}}
}

// count is what a request adds to a file's counter: only a whole file sent
// or a confirmed up-to-date copy count.
func count(outcome string, at time.Time) (store.Counter, bool) {
	switch outcome {
	case OutcomeOK:
		return store.Counter{Downloads: 1, LastAt: at}, true
	case OutcomeNotModified:
		return store.Counter{Checks: 1, LastAt: at}, true
	}
	return store.Counter{}, false
}

// Visitor is where a request came from and the name it was sent to.
type Visitor struct{ IP, UserAgent, Host string }

// Ruleset records a request for /r/{slug}.{format}.
func (r *Recorder) Ruleset(id, slug string, f rules.OutputFormat, from Visitor, res Result) {
	now := time.Now().UTC()
	r.mu.Lock()
	defer r.mu.Unlock()
	if d, ok := count(res.Outcome, now); ok {
		m := r.rsDelta[id]
		if m == nil {
			m = map[rules.OutputFormat]store.Counter{}
			r.rsDelta[id] = m
		}
		c := m[f]
		c.Add(d)
		m[f] = c
	}
	r.addHit(Hit{Time: now, IP: from.IP, UserAgent: clean(from.UserAgent), Host: from.Host, Kind: "ruleset", RulesetID: id, Name: slug + "." + string(f),
		Outcome: res.Outcome, Bytes: res.Bytes, Size: res.Size})
}

// File records a request for /f/{bucket}/{key}.
func (r *Recorder) File(bucket, key string, from Visitor, res Result) {
	now := time.Now().UTC()
	r.mu.Lock()
	defer r.mu.Unlock()
	if d, ok := count(res.Outcome, now); ok {
		k := storage.ObjectKey(bucket, key)
		c := r.stDelta[k]
		c.Add(d)
		r.stDelta[k] = c
	}
	r.addHit(Hit{Time: now, IP: from.IP, UserAgent: clean(from.UserAgent), Host: from.Host, Kind: "file", Bucket: bucket, Key: key, Name: bucket + "/" + key,
		Outcome: res.Outcome, Bytes: res.Bytes, Size: res.Size})
}

func (r *Recorder) addHit(h Hit) {
	// Counters stay exact; only the journal drops entries under a flood.
	if len(r.hits) < maxPending {
		r.hits = append(r.hits, h)
	}
}

func clean(ua string) string {
	ua = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, ua)
	ua = strings.ToValidUTF8(strings.TrimSpace(ua), "")
	if utf8.RuneCountInString(ua) > maxUA {
		ua = string([]rune(ua)[:maxUA])
	}
	return ua
}

// Flush writes buffered counts and hits.
func (r *Recorder) Flush() {
	r.flushMu.Lock()
	defer r.flushMu.Unlock()
	r.mu.Lock()
	hits, rsDelta, stDelta := r.hits, r.rsDelta, r.stDelta
	r.hits = nil
	r.rsDelta = map[string]map[rules.OutputFormat]store.Counter{}
	r.stDelta = map[string]store.Counter{}
	r.mu.Unlock()

	if len(rsDelta) > 0 {
		if err := r.rs.AddDownloads(rsDelta); err != nil {
			r.log.Error("save rule set download counts", "err", err)
		}
	}
	if len(stDelta) > 0 {
		if err := r.st.AddDownloads(stDelta); err != nil {
			r.log.Error("save file download counts", "err", err)
		}
	}
	if len(hits) > 0 {
		items := make(map[string]any, len(hits))
		for _, h := range hits {
			items[store.TimeKey(h.Time)] = h
		}
		if err := r.db.PutMany(store.Access, items); err != nil {
			r.log.Error("save download journal", "err", err)
			return
		}
		_ = r.db.TrimOldest(store.Access, keepHits)
	}
}

// Run flushes periodically and once more when ctx ends.
func (r *Recorder) Run(ctx context.Context) {
	t := time.NewTicker(flushEvery)
	defer t.Stop()
	if r.Owners != nil {
		go r.settleLoop(ctx)
	}
	for {
		select {
		case <-ctx.Done():
			r.Flush()
			return
		case <-t.C:
			r.Flush()
		}
	}
}

// Client is everything one client did, whatever its address and app: known
// by its ID, else by the node it came through or by the address.
type Client struct {
	Key string `json:"key"`
	Owner
	Downloads int       `json:"downloads"`
	Checks    int       `json:"checks"`
	Failed    int       `json:"failed"`
	FirstAt   time.Time `json:"firstAt"`
	LastAt    time.Time `json:"lastAt"`
	// The latest first; More counts those left out.
	Files     []FileSum `json:"files"`
	MoreFiles int       `json:"moreFiles,omitempty"`
	Addrs     []Seen    `json:"addrs"`
	MoreAddrs int       `json:"moreAddrs,omitempty"`
	Agents    []Seen    `json:"agents"`
}

// FileSum is one file as one client took it.
type FileSum struct {
	Name      string    `json:"name"`
	RulesetID string    `json:"rulesetId,omitempty"`
	Bucket    string    `json:"bucket,omitempty"`
	Key       string    `json:"key,omitempty"`
	Downloads int       `json:"downloads"`
	Checks    int       `json:"checks"`
	Failed    int       `json:"failed"`
	LastAt    time.Time `json:"lastAt"`
	Outcome   string    `json:"outcome"` // of the last request
}

// Seen is an address or an app, and when it was there last. Node: the
// address is that of a client behind this node.
type Seen struct {
	Name   string    `json:"name"`
	Node   string    `json:"node,omitempty"`
	Hits   int       `json:"hits"`
	LastAt time.Time `json:"lastAt"`
}

// Totals describe the whole journal, whatever is filtered.
type Totals struct {
	Hits      int `json:"hits"`
	Downloads int `json:"downloads"`
	Checks    int `json:"checks"`
	Failed    int `json:"failed"`
	Clients   int `json:"clients"`
	// Known counts the clients known by their ID.
	Known int       `json:"known"`
	Since time.Time `json:"since,omitzero"`
	Keep  int       `json:"keep"`
}

// Filter picks a page of the journal.
type Filter struct {
	View    string // "recent" lists requests, anything else groups them by client
	Query   string // part of a client's ID, an IP, an app or a file name
	Outcome string // "" for all, ok, not-modified or failed
	Client  string // the Key of one client
	Sort    string // of the clients: "" for the latest first, hits, failed or name
	Offset  int
	Limit   int
}

type Page struct {
	Totals Totals `json:"totals"`
	// Total counts what matches the filter: requests or clients.
	Total   int      `json:"total"`
	Recent  []Hit    `json:"recent"`
	Clients []Client `json:"clients"`
}

func (f Filter) match(h *Hit, o string) bool {
	switch f.Outcome {
	case "":
	case "failed":
		if !Failed(o) {
			return false
		}
	default:
		if o != f.Outcome {
			return false
		}
	}
	if f.Client != "" && f.Client != h.client() {
		return false
	}
	if f.Query == "" {
		return true
	}
	return strings.Contains(h.IP, f.Query) || strings.Contains(h.From, f.Query) || strings.Contains(strings.ToLower(h.UserAgent), f.Query) ||
		strings.Contains(strings.ToLower(h.Name), f.Query) ||
		slices.ContainsFunc(h.Users, func(u string) bool { return strings.Contains(strings.ToLower(u), f.Query) })
}

// client is the key the request is counted under.
func (h *Hit) client() string {
	switch {
	case len(h.Users) == 1:
		return "u:" + h.Users[0]
	case h.Node != "":
		return "n:" + h.Node
	}
	return "i:" + h.IP
}

const (
	maxFiles = 50
	maxSeen  = 20
)

type clientAcc struct {
	Client
	files         map[string]int // place in Files
	addrs, agents map[string]int
}

// seen counts a name of a short list; the journal is read from its end, so
// the first time it is met is the last one it was there.
func seen(l *[]Seen, at map[string]int, name, node string, t time.Time) {
	i, ok := at[name]
	if !ok {
		i = len(*l)
		at[name] = i
		*l = append(*l, Seen{Name: name, Node: node, LastAt: t})
	}
	(*l)[i].Hits++
}

func (a *clientAcc) add(h *Hit) {
	a.FirstAt = h.Time
	i, ok := a.files[h.Name]
	if !ok {
		i = len(a.Files)
		a.files[h.Name] = i
		a.Files = append(a.Files, FileSum{Name: h.Name, RulesetID: h.RulesetID, Bucket: h.Bucket, Key: h.Key, LastAt: h.Time, Outcome: h.Outcome})
	}
	f := &a.Files[i]
	switch h.Outcome {
	case OutcomeOK:
		a.Downloads++
		f.Downloads++
	case OutcomeNotModified:
		a.Checks++
		f.Checks++
	default:
		a.Failed++
		f.Failed++
	}
	if h.From != "" {
		seen(&a.Addrs, a.addrs, h.From, h.Node, h.Time)
	} else {
		seen(&a.Addrs, a.addrs, h.IP, h.Node, h.Time)
	}
	seen(&a.Agents, a.agents, h.UserAgent, "", h.Time)
	// Of several that it may have been, all are named.
	if len(a.Key) > 2 && a.Key[0] != 'u' {
		for _, u := range h.Users {
			if len(a.Users) < maxSeen && !slices.Contains(a.Users, u) {
				a.Users = append(a.Users, u)
			}
		}
	}
}

func sortClients(l []*clientAcc, by string) {
	slices.SortFunc(l, func(a, b *clientAcc) int {
		n := 0
		switch by {
		case "hits":
			n = b.Downloads - a.Downloads
		case "failed":
			n = b.Failed - a.Failed
		case "name":
			// known clients first, and "9" before "101"
			n = cmp.Or(cmp.Compare(b.Key[0], a.Key[0]), len(a.Key)-len(b.Key), cmp.Compare(a.Key, b.Key))
		}
		return cmp.Or(n, b.LastAt.Compare(a.LastAt), cmp.Compare(a.Key, b.Key))
	})
}

// Query reads the journal, newest first, and returns one page of it.
func (r *Recorder) Query(f Filter) (*Page, error) {
	f.Query = strings.ToLower(strings.TrimSpace(f.Query))
	if f.Limit <= 0 {
		f.Limit = 50
	}
	f.Offset = max(f.Offset, 0)
	hits, err := r.read()
	if err != nil {
		return nil, err
	}
	by := map[string]*clientAcc{}
	everyone := map[string]bool{}
	page := &Page{Totals: Totals{Keep: keepHits, Hits: len(hits)}, Recent: []Hit{}, Clients: []Client{}}
	t := &page.Totals
	for i := range hits {
		h := &hits[i].Hit
		o := h.Outcome
		t.Since = h.Time
		key := h.client()
		if !everyone[key] {
			everyone[key] = true
			if key[0] == 'u' {
				t.Known++
			}
		}
		switch o {
		case OutcomeOK:
			t.Downloads++
		case OutcomeNotModified:
			t.Checks++
		default:
			t.Failed++
		}
		if !f.match(h, o) {
			continue
		}
		if f.View == "recent" {
			if page.Total >= f.Offset && page.Total < f.Offset+f.Limit {
				page.Recent = append(page.Recent, *h)
			}
			page.Total++
			continue
		}
		a := by[key]
		if a == nil {
			a = &clientAcc{Client: Client{Key: key, Owner: Owner{Users: slices.Clone(h.Users), Node: h.Node, From: h.From}, LastAt: h.Time},
				files: map[string]int{}, addrs: map[string]int{}, agents: map[string]int{}}
			by[key] = a
		}
		a.add(h)
	}
	t.Clients = len(everyone)
	if f.View != "recent" {
		all := make([]*clientAcc, 0, len(by))
		for _, a := range by {
			all = append(all, a)
		}
		sortClients(all, f.Sort)
		page.Total = len(all)
		for _, a := range all[min(f.Offset, len(all)):min(f.Offset+f.Limit, len(all))] {
			a.MoreFiles, a.MoreAddrs = max(0, len(a.Files)-maxFiles), max(0, len(a.Addrs)-maxSeen)
			a.Files, a.Addrs, a.Agents = a.Files[:len(a.Files)-a.MoreFiles], a.Addrs[:len(a.Addrs)-a.MoreAddrs], a.Agents[:min(len(a.Agents), maxSeen)]
			page.Clients = append(page.Clients, a.Client)
		}
	}
	return page, nil
}

// Clear empties the journal. Counters on files stay.
func (r *Recorder) Clear() error {
	r.Flush()
	r.flushMu.Lock()
	defer r.flushMu.Unlock()
	r.cleared++
	_, err := r.db.DeletePrefix(store.Access, "")
	return err
}
