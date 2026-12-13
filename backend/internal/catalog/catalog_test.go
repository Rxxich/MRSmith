package catalog

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"mrsmith/internal/fetch"
)

type fakeGitHub struct {
	mu      sync.Mutex
	calls   int
	auth    string
	limited bool
}

func (g *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	switch p := r.URL.Path; {
	case p == "/repos/"+repo+"/git/trees/"+branch:
		g.calls++
		g.auth = r.Header.Get("Authorization")
		if g.limited {
			w.Header().Set("X-RateLimit-Remaining", "0")
			http.Error(w, "limit", http.StatusForbidden)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"tree": []map[string]string{
			{"path": "asn", "type": "tree", "sha": "a1"}, {"path": "geo", "type": "tree", "sha": "g1"},
		}})
	case p == "/repos/"+repo+"/git/trees/g1":
		g.calls++
		var tree []map[string]string
		for _, f := range []string{"geosite/google.list", "geosite/google.mrs", "geosite/geolocation-!cn.list", "geosite/classical/google.list",
			"geoip/ru.list", "geoip/telegram.yaml", "geoip/telegram.list", "geoip/classical/ru.list"} {
			tree = append(tree, map[string]string{"path": f, "type": "blob"})
		}
		tree = append(tree, map[string]string{"path": "geosite", "type": "tree"})
		json.NewEncoder(w).Encode(map[string]any{"tree": tree})
	case p == "/"+repo+"/"+branch+"/geo/geosite/google.list":
		io.WriteString(w, "# Google\n+.google.com\n+.youtube.com\n\nDOMAIN,www.google.com\n")
	case p == "/"+repo+"/"+branch+"/asn/AS13335.list":
		io.WriteString(w, "1.1.1.0/24\n1.0.0.0/24\n")
	default:
		http.NotFound(w, r)
	}
}

func TestCatalog(t *testing.T) {
	g := &fakeGitHub{}
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	s := New(fetch.New(10*time.Second, 1<<20, true, nil, "test"), "github_pat_x", slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.API, s.Raw = srv.URL, srv.URL
	ctx := context.Background()

	l, err := s.Names(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(l.Sites, ",") != "geolocation-!cn,google" || strings.Join(l.IPs, ",") != "ru,telegram" {
		t.Fatalf("names: %+v", l)
	}
	if l.Links[ASN][0] != srv.URL+"/"+repo+"/"+branch+"/asn/AS" || l.Links[Sites][1] != ".list" {
		t.Fatalf("links: %+v", l.Links)
	}
	if g.auth != "Bearer github_pat_x" {
		t.Fatalf("token: %q", g.auth)
	}
	// The list is kept for a day: no new requests.
	if _, err := s.Names(ctx); err != nil || g.calls != 2 {
		t.Fatalf("cached: %v, %d calls", err, g.calls)
	}
	// A failed refresh keeps the old list.
	s.list.FetchedAt = time.Now().Add(-48 * time.Hour)
	g.mu.Lock()
	g.limited = true
	g.mu.Unlock()
	if l2, err := s.Names(ctx); err != nil || len(l2.Sites) != 2 {
		t.Fatalf("stale list on a failure: %v %+v", err, l2)
	}
	// Without an old list the limit is explained.
	s.list = nil
	if _, err := s.Names(ctx); err == nil || !strings.Contains(err.Error(), "MRSMITH_GITHUB_TOKEN") {
		t.Fatalf("rate limit: %v", err)
	}

	p, err := s.Preview(ctx, Sites, "google")
	if err != nil || p.Count != 3 || p.Sample[0] != "+.google.com" || !strings.HasSuffix(p.URL, "/geo/geosite/google.list") {
		t.Fatalf("preview: %v %+v", err, p)
	}
	if p, err := s.Preview(ctx, ASN, "as13335"); err != nil || p.Count != 2 || !strings.HasSuffix(p.URL, "/asn/AS13335.list") {
		t.Fatalf("asn preview: %v %+v", err, p)
	}
	if _, err := s.Preview(ctx, ASN, "64500"); err == nil || !strings.Contains(err.Error(), "нет списка") {
		t.Fatalf("missing asn: %v", err)
	}
	for _, bad := range [][2]string{{Sites, "../etc"}, {Sites, "Google"}, {ASN, "13335; rm"}, {"other", "x"}} {
		if _, err := s.URL(bad[0], bad[1]); err == nil {
			t.Errorf("URL(%q, %q) accepted", bad[0], bad[1])
		}
	}
}
