// Package catalog lists the ready-made rule lists of MetaCubeX
// (github.com/MetaCubeX/meta-rules-dat): sites by service or category,
// IP networks by country or service, and the networks of every autonomous
// system. A set takes them as ordinary links, so they update with it.
package catalog

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"mrsmith/internal/fetch"
)

const (
	repo   = "MetaCubeX/meta-rules-dat"
	branch = "meta"
	// keep is how long the list of names is trusted before asking again.
	keep = 24 * time.Hour
)

// Kinds of lists.
const (
	Sites = "site" // geo/geosite: domains of a service or a category
	IPs   = "ip"   // geo/geoip: networks of a country or a service
	ASN   = "asn"  // asn: networks of one autonomous system
)

// List is the catalog: the names of the site and IP lists. Autonomous
// systems are too many to list (tens of thousands); they are found by
// number or name through the ASN database instead.
type List struct {
	Sites     []string  `json:"sites"`
	IPs       []string  `json:"ips"`
	FetchedAt time.Time `json:"fetchedAt"`
	// Links tells how to build the link of a list: the prefix to put
	// before its name (an AS number for asn) and the suffix after it.
	Links map[string][2]string `json:"links"`
}

type Service struct {
	fetch *fetch.Client
	log   *slog.Logger
	// API and Raw are GitHub's addresses; tests point them elsewhere.
	API, Raw string
	// Token goes with GitHub API requests: 5000 an hour instead of 60.
	Token string

	mu   sync.Mutex
	list *List
}

func New(f *fetch.Client, token string, log *slog.Logger) *Service {
	return &Service{fetch: f, log: log, Token: token, API: "https://api.github.com", Raw: "https://raw.githubusercontent.com"}
}

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9!@._+-]{0,120}$`)

// URL is the link of a list in the text format the panel reads best.
func (s *Service) URL(kind, name string) (string, error) {
	switch kind {
	case Sites, IPs:
		if !nameRe.MatchString(name) {
			return "", errors.New("странное имя списка")
		}
		dir := "geosite"
		if kind == IPs {
			dir = "geoip"
		}
		return s.Raw + "/" + repo + "/" + branch + "/geo/" + dir + "/" + name + ".list", nil
	case ASN:
		n := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(name)), "AS")
		if n == "" || len(n) > 10 || strings.Trim(n, "0123456789") != "" {
			return "", errors.New("номер AS: только цифры, например 13335")
		}
		return s.Raw + "/" + repo + "/" + branch + "/asn/AS" + n + ".list", nil
	}
	return "", errors.New("неизвестный вид списка")
}

func (s *Service) links() map[string][2]string {
	base := s.Raw + "/" + repo + "/" + branch + "/"
	return map[string][2]string{
		Sites: {base + "geo/geosite/", ".list"},
		IPs:   {base + "geo/geoip/", ".list"},
		ASN:   {base + "asn/AS", ".list"},
	}
}

// Names returns the catalog, from memory when it is fresh. A failed
// refresh keeps the old list.
func (s *Service) Names(ctx context.Context) (*List, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.list != nil && time.Since(s.list.FetchedAt) < keep {
		return s.list, nil
	}
	defer func() {
		if s.list != nil {
			s.list.Links = s.links()
		}
	}()
	l, err := s.load(ctx)
	if err != nil {
		if s.list != nil {
			s.log.Warn("catalog: refresh failed, the old list stays", "err", err)
			return s.list, nil
		}
		return nil, err
	}
	s.list = l
	return l, nil
}

type tree struct {
	Truncated bool `json:"truncated"`
	Tree      []struct {
		Path string `json:"path"`
		Type string `json:"type"`
		SHA  string `json:"sha"`
	} `json:"tree"`
}

// load asks GitHub for the files of the geo folder: two requests.
func (s *Service) load(ctx context.Context) (*List, error) {
	var root tree
	if err := s.apiGet(ctx, "/repos/"+repo+"/git/trees/"+branch, &root); err != nil {
		return nil, err
	}
	sha := ""
	for _, t := range root.Tree {
		if t.Path == "geo" && t.Type == "tree" {
			sha = t.SHA
		}
	}
	if sha == "" {
		return nil, errors.New("в репозитории MetaCubeX не нашлась папка geo")
	}
	var geo tree
	if err := s.apiGet(ctx, "/repos/"+repo+"/git/trees/"+sha+"?recursive=1", &geo); err != nil {
		return nil, err
	}
	l := &List{Sites: []string{}, IPs: []string{}, FetchedAt: time.Now()}
	for _, t := range geo.Tree {
		dir, file, ok := strings.Cut(t.Path, "/")
		name, isList := strings.CutSuffix(file, ".list")
		if !ok || t.Type != "blob" || !isList || strings.Contains(name, "/") || !nameRe.MatchString(name) {
			continue
		}
		switch dir {
		case "geosite":
			l.Sites = append(l.Sites, name)
		case "geoip":
			l.IPs = append(l.IPs, name)
		}
	}
	slices.Sort(l.Sites)
	slices.Sort(l.IPs)
	if len(l.Sites) == 0 && len(l.IPs) == 0 {
		return nil, errors.New("каталог MetaCubeX пуст: возможно, у репозитория поменялось устройство")
	}
	return l, nil
}

func (s *Service) apiGet(ctx context.Context, path string, v any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	h := http.Header{}
	h.Set("Accept", "application/vnd.github+json")
	h.Set("X-GitHub-Api-Version", "2022-11-28")
	if s.Token != "" {
		h.Set("Authorization", "Bearer "+s.Token)
	}
	st, err := s.fetch.OpenWith(ctx, s.API+path, h)
	if err != nil {
		return explain(err)
	}
	defer st.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(st.Body, 32<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

func explain(err error) error {
	var se *fetch.StatusError
	if errors.As(err, &se) && (se.Code == 403 || se.Code == 429) && se.Header.Get("X-RateLimit-Remaining") == "0" {
		return errors.New("GitHub ограничил число запросов с этого сервера (без токена 60 в час): подождите или задайте MRSMITH_GITHUB_TOKEN")
	}
	if errors.As(err, &se) && se.Code == 401 {
		return errors.New("GitHub не принял токен MRSMITH_GITHUB_TOKEN")
	}
	return fmt.Errorf("GitHub не ответил: %w", err)
}

// Preview is the start of a list, shown before it is added.
type Preview struct {
	URL    string   `json:"url"`
	Count  int      `json:"count"`
	Sample []string `json:"sample"`
}

// Preview downloads a list and tells how many rules it has.
func (s *Service) Preview(ctx context.Context, kind, name string) (*Preview, error) {
	u, err := s.URL(kind, name)
	if err != nil {
		return nil, err
	}
	res, err := s.fetch.Get(ctx, u, "", "")
	if err != nil {
		var se *fetch.StatusError
		if errors.As(err, &se) && se.Code == http.StatusNotFound {
			if kind == ASN {
				return nil, errors.New("у MetaCubeX нет списка для этой AS: скорее всего, она ничего не анонсирует")
			}
			return nil, errors.New("такого списка у MetaCubeX больше нет")
		}
		return nil, err
	}
	p := &Preview{URL: u, Sample: []string{}}
	sc := bufio.NewScanner(bytes.NewReader(res.Body))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		p.Count++
		if len(p.Sample) < 8 {
			p.Sample = append(p.Sample, l)
		}
	}
	return p, nil
}
