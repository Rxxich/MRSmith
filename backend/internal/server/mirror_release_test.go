package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type fakeRelease struct {
	tag   string
	pre   bool
	old   bool              // a fix of an old version: newer than the latest
	files map[string]string // name -> content
}

// fakeGitHub answers the GitHub API calls of release mirrors and serves
// the release files.
type fakeGitHub struct {
	mu       sync.Mutex
	srv      *httptest.Server
	repos    map[string][]fakeRelease // "owner/repo" -> releases, newest first
	limited  bool
	lastAuth string
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	g := &fakeGitHub{repos: map[string][]fakeRelease{}}
	g.srv = httptest.NewServer(http.HandlerFunc(g.serve))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeGitHub) push(repo string, r fakeRelease) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.repos[repo] = append([]fakeRelease{r}, g.repos[repo]...)
}

func (g *fakeGitHub) api(r fakeRelease) map[string]any {
	var assets []map[string]any
	for name, c := range r.files {
		assets = append(assets, map[string]any{
			"name": name, "size": len(c), "digest": "sha256:" + sum(c),
			"browser_download_url": g.srv.URL + "/dl/" + r.tag + "/" + name,
		})
	}
	return map[string]any{"tag_name": r.tag, "prerelease": r.pre, "draft": false, "assets": assets}
}

func (g *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	p := r.URL.Path
	if p == "/page" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, "<!doctype html><title>project</title>")
		return
	}
	if strings.HasPrefix(p, "/dl/") {
		parts := strings.SplitN(strings.TrimPrefix(p, "/dl/"), "/", 2)
		for _, rels := range g.repos {
			for _, rel := range rels {
				if c, ok := rel.files[parts[1]]; ok && rel.tag == parts[0] {
					io.WriteString(w, c)
					return
				}
			}
		}
		http.NotFound(w, r)
		return
	}
	g.lastAuth = r.Header.Get("Authorization")
	if g.limited {
		w.Header().Set("X-RateLimit-Remaining", "0")
		http.Error(w, `{"message":"API rate limit exceeded"}`, http.StatusForbidden)
		return
	}
	rest, ok := strings.CutPrefix(p, "/repos/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 3 || parts[2] != "releases" {
		http.NotFound(w, r)
		return
	}
	rels := g.repos[parts[0]+"/"+parts[1]]
	if rels == nil {
		http.NotFound(w, r)
		return
	}
	if len(parts) == 5 && parts[3] == "tags" {
		for _, rel := range rels {
			if rel.tag == parts[4] {
				json.NewEncoder(w).Encode(g.api(rel))
				return
			}
		}
		http.NotFound(w, r)
		return
	}
	if len(parts) == 4 && parts[3] == "latest" {
		for _, rel := range rels {
			if !rel.pre && !rel.old {
				json.NewEncoder(w).Encode(g.api(rel))
				return
			}
		}
		http.NotFound(w, r)
		return
	}
	var out []map[string]any
	for _, rel := range rels {
		out = append(out, g.api(rel))
	}
	json.NewEncoder(w).Encode(out)
}

func TestMirrorGitHubReleases(t *testing.T) {
	gh := newFakeGitHub(t)
	gh.push("o/core", fakeRelease{tag: "v1.0.0", files: map[string]string{
		"core-linux-amd64-v1.0.0.gz": "linux 1.0", "core-windows-amd64-v1.0.0.zip": "windows 1.0", "checksums.txt": "sums 1.0",
	}})
	gh.push("o/core", fakeRelease{tag: "v1.1.0-beta", pre: true, files: map[string]string{
		"core-linux-amd64-v1.1.0-beta.gz": "linux beta",
	}})
	e := newEnv(t, "/")
	e.login("/")
	e.ms.API = gh.srv.URL
	e.ms.GitHubToken = "github_pat_test"
	link := "https://github.com/o/core/releases"

	type preview struct {
		Kind, Version, ID         string
		Prerelease, HasPrerelease bool
		Files                     []struct{ Name, Stable, SHA256 string }
	}
	inspect := func(link string, pre bool) (int, preview, string) {
		r, body := e.do("POST", "/api/mirrors/inspect", map[string]any{"url": link, "prerelease": pre}, nil)
		var p preview
		json.Unmarshal(body, &p)
		return r.StatusCode, p, string(body)
	}

	// The releases page shows the newest stable release; the repository
	// has pre-releases, so the form will offer them.
	code, p, body := inspect(link, false)
	stable := map[string]string{}
	for _, f := range p.Files {
		stable[f.Name] = f.Stable
		if f.SHA256 == "" {
			t.Fatalf("no checksum from the digest: %s", body)
		}
	}
	if code != 200 || p.Kind != "release" || p.Version != "v1.0.0" || !p.HasPrerelease || p.Prerelease || p.ID != "core" ||
		stable["core-linux-amd64-v1.0.0.gz"] != "core-linux-amd64.gz" || stable["checksums.txt"] != "checksums.txt" {
		t.Fatalf("inspect: %d %s", code, body)
	}
	gh.mu.Lock()
	auth := gh.lastAuth
	gh.mu.Unlock()
	if auth != "Bearer github_pat_test" {
		t.Fatalf("token not sent to the API: %q", auth)
	}
	if code, p, body := inspect(link, true); code != 200 || p.Version != "v1.1.0-beta" || !p.Prerelease {
		t.Fatalf("inspect with pre-releases: %d %s", code, body)
	}
	if code, p, body := inspect("https://github.com/o/core/releases/tag/v1.0.0", true); code != 200 || p.Version != "v1.0.0" {
		t.Fatalf("pinned release: %d %s", code, body)
	}

	in := map[string]any{
		"id": "core", "name": "core", "kind": "release", "url": link,
		"assets": []string{"core-linux-amd64.gz"}, "intervalHours": 6,
	}
	if r, body := e.do("POST", "/api/mirrors", in, nil); r.StatusCode != 201 {
		t.Fatalf("create: %d %s", r.StatusCode, body)
	}
	if st, ver, msg := e.waitMirror("core"); st != "ok" || ver != "v1.0.0" {
		t.Fatalf("first sync: %s %s %s", st, ver, msg)
	}
	get := func(path string) (int, string) {
		r, got := e.do("GET", path, nil, nil)
		return r.StatusCode, string(got)
	}
	if code, got := get("/f/mirror/core/latest/core-linux-amd64.gz"); code != 200 || got != "linux 1.0" {
		t.Fatalf("latest link without the version: %d %q", code, got)
	}
	if code, got := get("/f/mirror/core/v1.0.0/core-linux-amd64-v1.0.0.gz"); code != 200 || got != "linux 1.0" {
		t.Fatalf("file of the version: %d %q", code, got)
	}
	if code, _ := get("/f/mirror/core/latest/core-windows-amd64.zip"); code != 404 {
		t.Fatalf("a file that was not picked = %d", code)
	}

	// A new release renames the file; the pick follows it and the latest
	// link stays the same.
	gh.push("o/core", fakeRelease{tag: "v1.2.0", files: map[string]string{
		"core-linux-amd64-v1.2.0.gz": "linux 1.2", "core-windows-amd64-v1.2.0.zip": "windows 1.2",
	}})
	e.do("POST", "/api/mirrors/core/sync", map[string]any{}, nil)
	if st, ver, msg := e.waitMirror("core"); st != "ok" || ver != "v1.2.0" {
		t.Fatalf("new release: %s %s %s", st, ver, msg)
	}
	if code, got := get("/f/mirror/core/latest/core-linux-amd64.gz"); code != 200 || got != "linux 1.2" {
		t.Fatalf("latest link after a new release: %d %q", code, got)
	}
	if code, _ := get("/f/mirror/core/v1.0.0/core-linux-amd64-v1.0.0.gz"); code != 404 {
		t.Fatalf("the old release stayed = %d", code)
	}

	// A fix of the old version comes out later: the mirror does not go back.
	gh.push("o/core", fakeRelease{tag: "v1.0.1", old: true, files: map[string]string{"core-linux-amd64-v1.0.1.gz": "linux 1.0.1"}})
	e.do("POST", "/api/mirrors/core/sync", map[string]any{}, nil)
	if st, ver, msg := e.waitMirror("core"); st != "ok" || ver != "v1.2.0" {
		t.Fatalf("a fix of an old version: %s %s %s", st, ver, msg)
	}

	// Pre-releases only when asked for.
	gh.push("o/core", fakeRelease{tag: "v1.3.0-rc1", pre: true, files: map[string]string{"core-linux-amd64-v1.3.0-rc1.gz": "linux rc"}})
	e.do("POST", "/api/mirrors/core/sync", map[string]any{}, nil)
	if _, ver, _ := e.waitMirror("core"); ver != "v1.2.0" {
		t.Fatalf("a pre-release taken without the switch: %s", ver)
	}
	in["prerelease"] = true
	if r, body := e.do("PUT", "/api/mirrors/core", in, nil); r.StatusCode != 200 {
		t.Fatalf("switch pre-releases on: %d %s", r.StatusCode, body)
	}
	if st, ver, msg := e.waitMirror("core"); st != "ok" || ver != "v1.3.0-rc1" {
		t.Fatalf("with pre-releases: %s %s %s", st, ver, msg)
	}
	if code, got := get("/f/mirror/core/latest/core-linux-amd64.gz"); got != "linux rc" {
		t.Fatalf("latest link to the pre-release: %d %q", code, got)
	}

	// The hourly limit of GitHub: a clear message, the files stay.
	gh.mu.Lock()
	gh.limited = true
	gh.mu.Unlock()
	e.do("POST", "/api/mirrors/core/sync", map[string]any{}, nil)
	if st, _, msg := e.waitMirror("core"); st != "error" || !strings.Contains(msg, "MRSMITH_GITHUB_TOKEN") {
		t.Fatalf("rate limit: %s %s", st, msg)
	}
	if code, got := get("/f/mirror/core/latest/core-linux-amd64.gz"); code != 200 || got != "linux rc" {
		t.Fatalf("files after a failed check: %d %q", code, got)
	}
	gh.mu.Lock()
	gh.limited = false
	gh.mu.Unlock()

	// A repository with nothing but pre-releases: the form learns it can
	// offer the switch.
	gh.push("o/beta", fakeRelease{tag: "v0.1.0", pre: true, files: map[string]string{"beta.zip": "beta"}})
	r, raw := e.do("POST", "/api/mirrors/inspect", map[string]any{"url": "https://github.com/o/beta/releases"}, nil)
	var only struct {
		Error   string
		Preview struct{ HasPrerelease bool }
	}
	json.Unmarshal(raw, &only)
	if r.StatusCode != 502 || !only.Preview.HasPrerelease || !strings.Contains(only.Error, "Предварительные версии") {
		t.Fatalf("only pre-releases: %d %s", r.StatusCode, raw)
	}

	// A web page is not mirrored as a file.
	if code, _, body := inspect(gh.srv.URL+"/page", false); code != 502 || !strings.Contains(body, "страница сайта") {
		t.Fatalf("html page: %d %s", code, body)
	}
}
