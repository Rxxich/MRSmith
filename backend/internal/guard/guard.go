// Package guard keeps the node protection of the panel: one profile for
// the nftables guard of the nodes, and block lists the panel downloads and
// hands to the agents (as remnanode-tools did on each node by itself).
package guard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/fetch"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/store"
)

// Groups of block lists.
const (
	GroupRussia     = "russia"     // government networks and scanners of Russia
	GroupReputation = "reputation" // scanners and attackers from everywhere
	GroupOwn        = "own"        // added by the owner
)

// List is a block list.
type List struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Group   string   `json:"group"`
	URLs    []string `json:"urls"`
	Enabled bool     `json:"enabled"`
	Builtin bool     `json:"builtin,omitempty"`
	// Level is the chosen one of Levels, which go from the most careful to the
	// strictest. Got is the level the stored addresses are of: they stay until
	// those of another level are here.
	Level  int   `json:"level,omitempty"`
	Levels []int `json:"levels,omitempty"`
	Got    int   `json:"got,omitempty"`
	// What the last download gave.
	Updated time.Time `json:"updated,omitzero"`
	V4      int       `json:"v4"`
	V6      int       `json:"v6"`
	Version string    `json:"version,omitempty"`
	Status  string    `json:"status,omitempty"` // ok, fail
	Error   string    `json:"error,omitempty"`
	// Proxied: it did not come directly and was downloaded through the proxy.
	Proxied bool `json:"proxied,omitempty"`
}

// presets are the lists of remnanode-tools with its defaults, and two more
// that are off: big ones may hold addresses of clients or bridges.
var presets = []List{
	{ID: "gov", Name: "Госсети РФ (shadow-netlab)", Group: GroupRussia, Enabled: true,
		URLs: []string{"https://raw.githubusercontent.com/shadow-netlab/traffic-guard-lists/refs/heads/main/public/government_networks.list"}},
	{ID: "skipa", Name: "СКИПА (shadow-netlab)", Group: GroupRussia, Enabled: true,
		URLs: []string{"https://raw.githubusercontent.com/shadow-netlab/traffic-guard-lists/refs/heads/main/public/skipa.list"}},
	{ID: "antiscan", Name: "Сканеры РФ (shadow-netlab)", Group: GroupRussia, Enabled: true,
		URLs: []string{"https://raw.githubusercontent.com/shadow-netlab/traffic-guard-lists/refs/heads/main/public/antiscanner.list"}},
	{ID: "c24", Name: "AS blacklist (C24Be)", Group: GroupRussia, Enabled: true,
		URLs: []string{"https://raw.githubusercontent.com/C24Be/AS_Network_List/main/blacklists/blacklist.txt"}},
	{ID: "openfilter", Name: "Сканеры мира (OpenFilters)", Group: GroupReputation, Enabled: false,
		URLs: []string{openFilters}},
	{ID: "spamhaus", Name: "Spamhaus DROP", Group: GroupReputation, Enabled: true,
		URLs: []string{"https://www.spamhaus.org/drop/drop_v4.json", "https://www.spamhaus.org/drop/drop_v6.json"}},
	{ID: "firehol", Name: "FireHOL", Group: GroupReputation, Enabled: false, Level: 1, Levels: []int{1, 2, 3}},
	{ID: "ipsum", Name: "IPsum", Group: GroupReputation, Enabled: false, Level: 5, Levels: []int{7, 6, 5, 4, 3}},
}

const (
	openFilters = "https://raw.githubusercontent.com/OpenFilters/internet-scanners/main/scanners.nft"
	ipsumLevels = "https://raw.githubusercontent.com/stamparm/ipsum/master/levels/"
)

// levelURLs are the links of a preset that comes in levels.
var levelURLs = map[string]func(level int) []string{
	// Each file is made of other sources: a level takes the ones before along.
	"firehol": func(level int) []string {
		var out []string
		for i := 1; i <= level; i++ {
			out = append(out, fmt.Sprintf("https://iplists.firehol.org/files/firehol_level%d.netset", i))
		}
		return out
	},
	// Addresses that stand in as many lists or more.
	"ipsum": func(level int) []string { return []string{fmt.Sprintf("%s%d.txt", ipsumLevels, level)} },
}

// retired were presets once; "cyberok" had the same addresses as "skipa".
var retired = []string{"cyberok"}

// LocalID is the list of the owner's own addresses.
const LocalID = "local"

// Settings is the protection profile of all protected nodes.
type Settings struct {
	Features  []string `json:"features"`
	BanTime   string   `json:"banTime"`
	SSHRate   int      `json:"sshRate"`
	ScanRate  int      `json:"scanRate"`
	SYNRate   int      `json:"synRate"`
	ConnLimit int      `json:"connLimit"`
	Whitelist []string `json:"whitelist"`
	// Local are the owner's own blocked addresses; Exclude are never blocked by lists.
	Local   []string `json:"local"`
	Exclude []string `json:"exclude"`
	// EveryHours is how often lists are downloaded again.
	EveryHours int `json:"everyHours"`
}

// defaults are those of remnanode-tools.
func defaults() Settings {
	return Settings{
		Features: []string{nodeproto.FeatScan, nodeproto.FeatSSH, nodeproto.FeatSYN, nodeproto.FeatICMP, nodeproto.FeatFlood, nodeproto.FeatBL},
		BanTime:  "1d", SSHRate: 10, ScanRate: 20, SYNRate: 200, ConnLimit: 1000, EveryHours: 6,
		Whitelist: []string{}, Local: []string{}, Exclude: []string{},
	}
}

const (
	settingsKey = "guard-settings"
	listsKey    = "guard-lists"
	maxLists    = 40
	maxExclude  = 5000
	maxEntries  = 500_000
)

type Service struct {
	db    *store.DB
	fetch *fetch.Client
	dir   string
	log   *slog.Logger
	now   func() time.Time

	mu      sync.Mutex
	running bool
	wake    chan struct{}
}

func New(db *store.DB, f *fetch.Client, dir string, log *slog.Logger) (*Service, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Service{db: db, fetch: f, dir: dir, log: log, now: time.Now, wake: make(chan struct{}, 1)}
	for _, id := range retired {
		_ = os.Remove(s.file(id))
	}
	return s, s.adopt()
}

// adopt settles own lists with presets that came later: an own list of the
// same links becomes the preset, on or off as it was, and one that only has
// the preset's code gets another. A preset already saved is left alone.
func (s *Service) adopt() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	saved, err := s.saved()
	if err != nil {
		return err
	}
	has := func(id string, own bool) bool {
		return slices.ContainsFunc(saved, func(l List) bool { return l.ID == id && (l.Group == GroupOwn) == own })
	}
	changed := false
	move := func(l *List, id string) {
		if l.ID != id {
			_ = os.Rename(s.file(l.ID), s.file(id))
		}
		s.log.Info("block list has another code", "was", l.ID, "is", id)
		l.ID, changed = id, true
	}
	for i := range saved {
		l := &saved[i]
		if l.Group != GroupOwn || !slices.ContainsFunc(presets, func(p List) bool { return p.ID == l.ID }) {
			continue
		}
		if id, _ := presetOf(l.URLs); id == l.ID && !has(id, false) {
			continue // taken over below
		}
		for n := 2; ; n++ {
			tail := strconv.Itoa(n)
			id := l.ID[:min(len(l.ID), 10-len(tail))] + tail
			if !has(id, true) && !has(id, false) {
				move(l, id)
				break
			}
		}
	}
	// The one that has the code already goes first: it holds the file of that name.
	for _, sameID := range []bool{true, false} {
		for i := range saved {
			l := &saved[i]
			if l.Group != GroupOwn {
				continue
			}
			if id, level := presetOf(l.URLs); id != "" && !has(id, false) && (l.ID == id || !sameID) {
				move(l, id)
				l.Builtin, l.Group, l.Level, l.Got = true, GroupReputation, level, level
			}
		}
	}
	if !changed {
		return nil
	}
	return s.saveLists(saved)
}

// presetOf tells which of the later presets has these links, and at what level.
func presetOf(urls []string) (id string, level int) {
	if len(urls) != 1 {
		return "", 0
	}
	u := strings.Replace(urls[0], "/refs/heads/", "/", 1)
	if u == openFilters {
		return "openfilter", 0
	}
	for _, p := range presets {
		for _, n := range p.Levels {
			if p.ID == "ipsum" && levelURLs[p.ID](n)[0] == u {
				return p.ID, n
			}
		}
	}
	return "", 0
}

func (s *Service) Settings() Settings {
	st := defaults()
	_ = s.db.Get(store.Meta, settingsKey, &st)
	if st.EveryHours == 0 {
		st.EveryHours = 6
	}
	return st
}

var ipOrNetRe = regexp.MustCompile(`^[0-9a-fA-F:.]+(/[0-9]{1,3})?$`)

// cleanNets checks a list of addresses and networks.
func cleanNets(in []string, what string, max int) ([]string, error) {
	out := []string{}
	for _, raw := range in {
		for f := range strings.FieldsFuncSeq(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' || r == ';' }) {
			if !ipOrNetRe.MatchString(f) {
				return nil, apperr.Bad("%s: %q — не адрес и не сеть", what, f)
			}
			if a, err := netip.ParseAddr(f); err == nil {
				f = a.Unmap().String()
			} else if p, err := netip.ParsePrefix(f); err == nil {
				f = p.Masked().String()
			} else {
				return nil, apperr.Bad("%s: %q — не адрес и не сеть", what, f)
			}
			if !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
	}
	if len(out) > max {
		return nil, apperr.Bad("%s: не больше %d записей", what, max)
	}
	return out, nil
}

// Save sets the profile and, unless nil, the lists: presets are switched on
// and off, the owner's lists become those given. Nothing is saved when
// something is wrong.
func (s *Service) Save(in Settings, lists []ListInput) (Settings, error) {
	st, err := cleanSettings(in)
	if err != nil {
		return Settings{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if lists != nil {
		all, err := s.Lists()
		if err != nil {
			return Settings{}, err
		}
		next, err := applyLists(all, lists)
		if err != nil {
			return Settings{}, err
		}
		if err := s.saveLists(next); err != nil {
			return Settings{}, err
		}
		for _, l := range all {
			if !slices.ContainsFunc(next, func(n List) bool { return n.ID == l.ID && n.Version == l.Version }) {
				_ = os.Remove(s.file(l.ID))
			}
		}
	}
	if err := s.db.Put(store.Meta, settingsKey, st); err != nil {
		return Settings{}, err
	}
	// The local list is built from the settings at once.
	if err := s.buildLocal(st.Local); err != nil {
		return Settings{}, err
	}
	s.Wake()
	return st, nil
}

// Pass adds addresses to those no list blocks.
func (s *Service) Pass(ips []string) error {
	add, err := cleanNets(ips, "исключения", 100)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.Settings()
	for _, x := range add {
		if !slices.Contains(st.Exclude, x) {
			st.Exclude = append(st.Exclude, x)
		}
	}
	if st.Exclude, err = cleanNets(st.Exclude, "исключения", maxExclude); err != nil {
		return err
	}
	return s.db.Put(store.Meta, settingsKey, st)
}

// Passes tells whether the lists let an address through: it is among the
// exceptions or in the white list.
func (st Settings) Passes(ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	a = a.Unmap()
	in := func(x string) bool {
		if b, err := netip.ParseAddr(x); err == nil {
			return b.Unmap() == a
		}
		p, err := netip.ParsePrefix(x)
		return err == nil && p.Contains(a)
	}
	return slices.ContainsFunc(st.Exclude, in) || slices.ContainsFunc(st.Whitelist, in)
}

func cleanSettings(in Settings) (Settings, error) {
	var feats []string
	for _, f := range in.Features {
		if slices.Contains(nodeproto.GuardFeatures, f) && !slices.Contains(feats, f) {
			feats = append(feats, f)
		}
	}
	st := Settings{Features: feats, BanTime: in.BanTime, SSHRate: in.SSHRate, ScanRate: in.ScanRate, SYNRate: in.SYNRate,
		ConnLimit: in.ConnLimit, EveryHours: in.EveryHours}
	if st.Features == nil {
		st.Features = []string{}
	}
	switch {
	case !nodeproto.BanTimeRe.MatchString(st.BanTime):
		return Settings{}, apperr.Bad("срок бана: например 1h, 1d, 7d")
	case st.SSHRate < 1 || st.SSHRate > 1000:
		return Settings{}, apperr.Bad("SSH: от 1 до 1000 подключений в минуту")
	case st.ScanRate < 1 || st.ScanRate > 1000:
		return Settings{}, apperr.Bad("анти-скан: от 1 до 1000 в минуту")
	case st.SYNRate < 10 || st.SYNRate > 100000:
		return Settings{}, apperr.Bad("SYN: от 10 до 100000 в секунду")
	case st.ConnLimit < 10 || st.ConnLimit > 1000000:
		return Settings{}, apperr.Bad("лимит соединений: от 10 до 1000000")
	case !slices.Contains([]int{1, 3, 6, 12, 24}, st.EveryHours):
		return Settings{}, apperr.Bad("обновлять списки: раз в 1, 3, 6, 12 или 24 часа")
	}
	var err error
	if st.Whitelist, err = cleanNets(in.Whitelist, "белый список", 500); err != nil {
		return Settings{}, err
	}
	if st.Local, err = cleanNets(in.Local, "свои адреса", 20000); err != nil {
		return Settings{}, err
	}
	if st.Exclude, err = cleanNets(in.Exclude, "исключения", maxExclude); err != nil {
		return Settings{}, err
	}
	return st, nil
}

// Lists returns the block lists, presets first.
func (s *Service) Lists() ([]List, error) {
	saved, err := s.saved()
	if err != nil {
		return nil, err
	}
	out := []List{}
	for _, p := range presets {
		l := p
		l.Builtin = true
		for _, sv := range saved {
			if sv.ID != p.ID || sv.Group == GroupOwn {
				continue
			}
			l.Enabled, l.Updated, l.V4, l.V6, l.Version, l.Status, l.Error, l.Proxied = sv.Enabled, sv.Updated, sv.V4, sv.V6, sv.Version, sv.Status, sv.Error, sv.Proxied
			if slices.Contains(p.Levels, sv.Level) {
				l.Level = sv.Level
			}
			// Saved before there were levels: what it has is of the first choice.
			if l.Got = sv.Got; l.Got == 0 && l.Version != "" {
				l.Got = p.Level
			}
		}
		if links := levelURLs[p.ID]; links != nil {
			l.URLs = links(l.Level)
		}
		out = append(out, l)
	}
	for _, sv := range saved {
		if sv.Group == GroupOwn {
			out = append(out, sv)
		}
	}
	return out, nil
}

func (s *Service) saved() ([]List, error) {
	var out []List
	if err := s.db.Get(store.Meta, listsKey, &out); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	return out, nil
}

func (s *Service) saveLists(list []List) error { return s.db.Put(store.Meta, listsKey, list) }

// ListInput is a list as the owner wants it; presets only switch on and off
// and change their level, 0 leaves that as it is.
type ListInput struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	URLs    []string `json:"urls"`
	Enabled bool     `json:"enabled"`
	Level   int      `json:"level"`
}

func cleanURLs(in []string) ([]string, error) {
	var out []string
	for _, raw := range in {
		for u := range strings.FieldsSeq(raw) {
			if !strings.HasPrefix(u, "https://") || len(u) > 500 {
				return nil, apperr.Bad("ссылка %q: нужна https://", u)
			}
			if err := fetch.ValidateURL(u); err != nil {
				return nil, apperr.Bad("ссылка %q: %v", u, err)
			}
			out = append(out, u)
		}
	}
	if len(out) == 0 || len(out) > 5 {
		return nil, apperr.Bad("укажите от 1 до 5 ссылок")
	}
	return out, nil
}

// applyLists makes the lists what the owner wants: a preset not told about
// stays as it is, an own list not told about goes.
func applyLists(all []List, in []ListInput) ([]List, error) {
	out := []List{}
	for _, l := range all {
		if l.Builtin {
			out = append(out, l)
		}
	}
	seen := map[string]bool{}
	for _, x := range in {
		id := strings.ToLower(strings.TrimSpace(x.ID))
		if !nodeproto.ListIDRe.MatchString(id) || id == LocalID || slices.Contains(retired, id) {
			return nil, apperr.Bad("код списка %q: латиница и цифры, до 10 знаков (не local)", id)
		}
		if seen[id] {
			return nil, apperr.Bad("два списка с кодом %q", id)
		}
		seen[id] = true
		if i := slices.IndexFunc(out, func(l List) bool { return l.Builtin && l.ID == id }); i >= 0 {
			l := &out[i]
			l.Enabled = x.Enabled
			if x.Level != 0 && x.Level != l.Level {
				if !slices.Contains(l.Levels, x.Level) {
					return nil, apperr.Bad("у списка «%s» нет уровня %d", l.Name, x.Level)
				}
				l.Level, l.URLs = x.Level, levelURLs[id](x.Level)
				l.Status, l.Error = "", "" // to be downloaded at once
			}
			continue
		}
		name := strings.TrimSpace(x.Name)
		if name == "" || len([]rune(name)) > 80 {
			return nil, apperr.Bad("введите название списка")
		}
		urls, err := cleanURLs(x.URLs)
		if err != nil {
			return nil, err
		}
		l := List{ID: id, Group: GroupOwn}
		// Other links make another list: it is downloaded anew, and how long
		// the former one was says nothing about it.
		if i := slices.IndexFunc(all, func(l List) bool { return l.ID == id }); i >= 0 && slices.Equal(all[i].URLs, urls) {
			l = all[i]
		}
		l.Name, l.URLs, l.Enabled = name, urls, x.Enabled
		out = append(out, l)
	}
	if len(out) > maxLists {
		return nil, apperr.Bad("слишком много списков")
	}
	return out, nil
}

func (s *Service) file(id string) string { return filepath.Join(s.dir, id+".json") }

// Body returns a stored list for an agent.
func (s *Service) Body(id string) (*nodeproto.ListBody, error) {
	if !nodeproto.ListIDRe.MatchString(id) {
		return nil, apperr.NotFound("нет такого списка")
	}
	raw, err := os.ReadFile(s.file(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, apperr.NotFound("список ещё не скачан")
	}
	if err != nil {
		return nil, err
	}
	var b nodeproto.ListBody
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

func (s *Service) saveBody(id string, v4, v6 []string) (string, error) {
	h := sha256.New()
	for _, x := range v4 {
		io.WriteString(h, x+"\n")
	}
	for _, x := range v6 {
		io.WriteString(h, x+"\n")
	}
	ver := hex.EncodeToString(h.Sum(nil))[:16]
	if v4 == nil {
		v4 = []string{}
	}
	if v6 == nil {
		v6 = []string{}
	}
	raw, _ := json.Marshal(nodeproto.ListBody{ID: id, Version: ver, V4: v4, V6: v6})
	tmp := s.file(id) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return "", err
	}
	return ver, os.Rename(tmp, s.file(id))
}

func (s *Service) buildLocal(local []string) error {
	v4, v6 := Parse(strings.NewReader(strings.Join(local, "\n")))
	_, err := s.saveBody(LocalID, v4, v6)
	return err
}

// Spec is the protection a node with protection on should have, less the
// features its agent does not know.
func (s *Service) Spec(unknown ...string) (*nodeproto.GuardSpec, error) {
	st := s.Settings()
	st.Features = slices.DeleteFunc(slices.Clone(st.Features), func(f string) bool { return slices.Contains(unknown, f) })
	sp := &nodeproto.GuardSpec{
		Enabled: true, Features: st.Features, BanTime: st.BanTime, SSHRate: st.SSHRate, ScanRate: st.ScanRate,
		SYNRate: st.SYNRate, Whitelist: st.Whitelist, Exclude: st.Exclude,
	}
	if slices.Contains(st.Features, nodeproto.FeatConn) {
		sp.ConnLimit = st.ConnLimit
	}
	if slices.Contains(st.Features, nodeproto.FeatBL) {
		lists, err := s.Lists()
		if err != nil {
			return nil, err
		}
		for _, l := range lists {
			if l.Enabled && l.Version != "" {
				sp.Lists = append(sp.Lists, nodeproto.GuardList{ID: l.ID, Version: l.Version})
			}
		}
		if b, err := s.Body(LocalID); err == nil && len(b.V4)+len(b.V6) > 0 {
			sp.Lists = append(sp.Lists, nodeproto.GuardList{ID: LocalID, Version: b.Version})
		}
	}
	raw, _ := json.Marshal(sp)
	h := sha256.Sum256(raw)
	sp.Version = hex.EncodeToString(h[:8])
	return sp, nil
}

// ---- downloads ------------------------------------------------------------------

func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run downloads the lists on schedule and when woken.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTimer(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.wake:
		}
		s.UpdateDue(ctx, false)
		t.Reset(10 * time.Minute)
	}
}

// Updating says whether a download runs now.
func (s *Service) Updating() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// UpdateDue downloads the enabled lists that are due (all with force).
func (s *Service) UpdateDue(ctx context.Context, force bool) {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}
	s.running = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
	}()
	every := time.Duration(s.Settings().EveryHours) * time.Hour
	if err := s.adopt(); err != nil { // a backup of an older panel may have been put back
		s.log.Warn("block lists", "err", err)
	}
	lists, err := s.Lists()
	if err != nil {
		return
	}
	for _, l := range lists {
		if !l.Enabled || (!force && l.Status != "" && s.now().Sub(l.Updated) < every && (l.Status == "ok" || s.now().Sub(l.Updated) < time.Hour)) {
			continue
		}
		v4, v6, proxied, err := s.download(ctx, l)
		s.mu.Lock()
		all, lerr := s.Lists()
		if lerr == nil {
			// Its links may have changed during the download: then this is not
			// what the list wants any more.
			i := slices.IndexFunc(all, func(x List) bool { return x.ID == l.ID && slices.Equal(x.URLs, l.URLs) })
			if i < 0 {
				s.Wake()
			} else {
				cur := &all[i]
				cur.Updated = s.now().UTC()
				switch {
				case err != nil:
					cur.Status, cur.Error = "fail", err.Error()
				case len(v4)+len(v6) == 0:
					cur.Status, cur.Error = "fail", "в ответе нет ни одного адреса — оставлен прежний"
				case cur.Got == cur.Level && cur.V4+cur.V6 >= 50 && (len(v4)+len(v6))*10 < cur.V4+cur.V6:
					cur.Status, cur.Error = "fail", fmt.Sprintf("список сократился с %d до %d — оставлен прежний", cur.V4+cur.V6, len(v4)+len(v6))
				default:
					if ver, serr := s.saveBody(l.ID, v4, v6); serr != nil {
						cur.Status, cur.Error = "fail", serr.Error()
					} else {
						cur.Status, cur.Error, cur.V4, cur.V6, cur.Version, cur.Proxied = "ok", "", len(v4), len(v6), ver, proxied
						cur.Got = cur.Level
					}
				}
				if cur.Status == "fail" {
					s.log.Warn("block list not updated", "list", l.ID, "err", cur.Error)
				}
				_ = s.saveLists(all)
			}
		}
		s.mu.Unlock()
	}
}

func (s *Service) download(ctx context.Context, l List) (v4, v6 []string, proxied bool, err error) {
	var buf bytes.Buffer
	for _, u := range l.URLs {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		st, err := s.fetch.Open(ctx, u, "")
		if err != nil {
			cancel()
			return nil, nil, false, fmt.Errorf("не скачался %s: %v", u, err)
		}
		_, err = io.Copy(&buf, io.LimitReader(st.Body, 64<<20))
		proxied = proxied || st.Proxied()
		st.Body.Close()
		cancel()
		if err != nil {
			return nil, nil, false, fmt.Errorf("не скачался %s: %v", u, err)
		}
		buf.WriteByte('\n')
	}
	v4, v6 = Parse(&buf)
	if len(v4)+len(v6) > maxEntries {
		return nil, nil, false, fmt.Errorf("в списке больше %d записей", maxEntries)
	}
	return v4, v6, proxied, nil
}

// ---- parsing ----------------------------------------------------------------------

var (
	cidrJSONRe = regexp.MustCompile(`"cidr"\s*:\s*"([^"]+)"`)
	// reserved4 never go into a block list: private, loopback, link-local,
	// carrier NAT, multicast and above (as in remnanode-tools).
	reserved4 = mustPrefixes("0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16", "224.0.0.0/3")
	reserved6 = mustPrefixes("fe80::/10", "fc00::/7", "ff00::/8", "::/8")
)

func mustPrefixes(s ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(s))
	for i, x := range s {
		out[i] = netip.MustParsePrefix(x)
	}
	return out
}

func overlapsAny(p netip.Prefix, list []netip.Prefix) bool {
	for _, r := range list {
		if r.Overlaps(p) {
			return true
		}
	}
	return false
}

// Parse reads addresses and networks from a list in any of the usual
// shapes: one per line with comments, CSV, Spamhaus JSON. Reserved ranges,
// too wide networks and duplicates go; networks inside others merge.
func Parse(r io.Reader) (v4, v6 []string) {
	raw, _ := io.ReadAll(io.LimitReader(r, 128<<20))
	var p4, p6 []netip.Prefix
	for _, line := range strings.Split(string(raw), "\n") {
		tok := ""
		if m := cidrJSONRe.FindStringSubmatch(line); m != nil {
			tok = m[1]
		} else {
			if i := strings.IndexAny(line, "#;"); i >= 0 {
				line = line[:i]
			}
			f := strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == '\t' || r == '\r' || r == ',' })
			if len(f) == 0 {
				continue
			}
			tok = f[0]
		}
		var p netip.Prefix
		if a, err := netip.ParseAddr(tok); err == nil {
			a = a.Unmap()
			p = netip.PrefixFrom(a, a.BitLen())
		} else if q, err := netip.ParsePrefix(tok); err == nil {
			p = q.Masked()
		} else {
			continue
		}
		if p.Addr().Is4() {
			if p.Bits() < 8 || overlapsAny(p, reserved4) {
				continue
			}
			p4 = append(p4, p)
		} else {
			if p.Bits() < 19 || overlapsAny(p, reserved6) {
				continue
			}
			p6 = append(p6, p)
		}
	}
	return merge(p4), merge(p6)
}

// merge drops networks covered by a wider one.
func merge(ps []netip.Prefix) []string {
	sort.Slice(ps, func(i, j int) bool {
		if c := ps[i].Addr().Compare(ps[j].Addr()); c != 0 {
			return c < 0
		}
		return ps[i].Bits() < ps[j].Bits()
	})
	out := []string{}
	var last netip.Prefix
	for _, p := range ps {
		if last.IsValid() && last.Contains(p.Addr()) && last.Bits() <= p.Bits() {
			continue
		}
		last = p
		if p.IsSingleIP() {
			out = append(out, p.Addr().String())
		} else {
			out = append(out, p.String())
		}
	}
	return out
}
