package server

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"mrsmith/internal/mirror"
)

// fakeSite serves a manifest, the files it lists and a single file behind
// a GitHub-like "latest" redirect.
type fakeSite struct {
	mu      sync.Mutex
	srv     *httptest.Server
	version string
	files   map[string]string // name -> content
	badSum  string            // file whose manifest checksum is wrong
	single  string            // content of the single file
	etag    string
}

func newFakeSite(t *testing.T) *fakeSite {
	f := &fakeSite{}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSite) set(version string, files map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.version, f.files, f.badSum = version, files, ""
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func (f *fakeSite) manifest() []byte {
	type asset struct {
		Name   string `json:"name"`
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
	}
	var assets []asset
	for _, name := range []string{"app-win.exe", "app-mac.dmg"} {
		c, ok := f.files[name]
		if !ok {
			continue
		}
		s := sum(c)
		if name == f.badSum {
			s = sum("something else")
		}
		assets = append(assets, asset{name, f.srv.URL + "/dl/" + f.version + "/" + name, s})
	}
	out, _ := json.Marshal(map[string]any{"version": f.version, "assets": assets, "signature": "SIG-" + f.version, "extra": map[string]int{"a": 1}})
	return out
}

func (f *fakeSite) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch p := r.URL.Path; {
	case p == "/app/manifest.json":
		w.Write(f.manifest())
	case p == "/not-a-manifest.json":
		io.WriteString(w, `{"hello": "world"}`)
	case strings.HasPrefix(p, "/dl/"+f.version+"/"):
		c, ok := f.files[strings.TrimPrefix(p, "/dl/"+f.version+"/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, c)
	case p == "/o/tool/releases/latest/download/Tool-setup.exe":
		http.Redirect(w, r, "/o/tool/releases/download/v3/Tool-setup.exe", http.StatusFound)
	case p == "/o/tool/releases/download/v3/Tool-setup.exe":
		w.Header().Set("ETag", f.etag)
		io.WriteString(w, f.single)
	default:
		http.NotFound(w, r)
	}
}

func (e *env) mirrorState(id string) (status, version, errText string) {
	_, raw := e.do("GET", "/api/mirrors/"+id, nil, nil)
	var m struct {
		Syncing bool
		State   struct{ Status, Version, Error string }
	}
	json.Unmarshal(raw, &m)
	if m.Syncing {
		return "syncing", m.State.Version, m.State.Error
	}
	return m.State.Status, m.State.Version, m.State.Error
}

func (e *env) waitMirror(id string) (string, string, string) {
	e.t.Helper()
	var st, ver, msg string
	waitFor(e.t, "mirror "+id, func() bool {
		st, ver, msg = e.mirrorState(id)
		return st == "ok" || st == "error"
	})
	return st, ver, msg
}

func TestMirrorManifest(t *testing.T) {
	site := newFakeSite(t)
	site.set("v1.0.0", map[string]string{"app-win.exe": "windows build 1", "app-mac.dmg": "mac build 1"})
	e := newEnv(t, "/")
	e.login("/")
	link := site.srv.URL + "/app/manifest.json"

	// The link is recognised as a manifest; its files are offered.
	r, body := e.do("POST", "/api/mirrors/inspect", map[string]any{"url": link}, nil)
	var p struct {
		Kind, Version, ID string
		Files             []struct{ Name, SHA256 string }
		Fields            []string
	}
	json.Unmarshal(body, &p)
	if r.StatusCode != 200 || p.Kind != "manifest" || p.Version != "v1.0.0" || len(p.Files) != 2 || p.Files[0].SHA256 == "" || p.ID == "" ||
		strings.Join(p.Fields, ",") != "extra,signature,version" {
		t.Fatalf("inspect: %d %s", r.StatusCode, body)
	}
	if r, body := e.do("POST", "/api/mirrors/inspect", map[string]any{"url": site.srv.URL + "/not-a-manifest.json"}, nil); r.StatusCode != 502 || !strings.Contains(string(body), "это не манифест") {
		t.Fatalf("json without assets: %d %s", r.StatusCode, body)
	}
	if r, body := e.do("POST", "/api/mirrors/inspect", map[string]any{"url": site.srv.URL + "/missing.exe"}, nil); r.StatusCode != 502 || !strings.Contains(string(body), "404") {
		t.Fatalf("missing link: %d %s", r.StatusCode, body)
	}

	in := map[string]any{
		"id": "app", "name": "App", "kind": "manifest", "url": link,
		"assets": []string{"app-win.exe"}, "intervalHours": 6, "baseUrl": "https://panel.example/",
	}
	if r, body := e.do("POST", "/api/mirrors", in, nil); r.StatusCode != 201 {
		t.Fatalf("create: %d %s", r.StatusCode, body)
	}
	if r, _ := e.do("POST", "/api/mirrors", in, nil); r.StatusCode != 400 {
		t.Fatalf("same folder twice = %d", r.StatusCode)
	}
	if st, ver, msg := e.waitMirror("app"); st != "ok" || ver != "v1.0.0" {
		t.Fatalf("first sync: %s %s %s", st, ver, msg)
	}
	if r, got := e.do("GET", "/f/mirror/app/v1.0.0/app-win.exe", nil, nil); r.StatusCode != 200 || string(got) != "windows build 1" {
		t.Fatalf("mirrored file: %d %q", r.StatusCode, got)
	}
	if r, _ := e.do("GET", "/f/mirror/app/v1.0.0/app-mac.dmg", nil, nil); r.StatusCode != 404 {
		t.Fatalf("a file that was not picked = %d", r.StatusCode)
	}
	latest := func(name string) (int, string) {
		r, got := e.do("GET", "/f/mirror/app/latest/"+name, nil, nil)
		return r.StatusCode, string(got)
	}
	if code, got := latest("app-win.exe"); code != 200 || got != "windows build 1" {
		t.Fatalf("latest link: %d %q", code, got)
	}
	if code, _ := latest("app-mac.dmg"); code != 404 {
		t.Fatalf("latest link to a file that was not picked = %d", code)
	}
	manifest := func() map[string]any {
		r, got := e.do("GET", "/f/mirror/app/manifest.json", nil, nil)
		if r.StatusCode != 200 {
			t.Fatalf("manifest = %d", r.StatusCode)
		}
		var m map[string]any
		if err := json.Unmarshal(got, &m); err != nil {
			t.Fatalf("manifest: %v %s", err, got)
		}
		return m
	}
	m := manifest()
	urls := map[string]string{}
	for _, a := range m["assets"].([]any) {
		a := a.(map[string]any)
		urls[a["name"].(string)] = a["url"].(string)
		if a["sha256"] != sum(site.files[a["name"].(string)]) {
			t.Fatalf("checksum changed: %v", a)
		}
	}
	if urls["app-win.exe"] != "https://panel.example/f/mirror/app/v1.0.0/app-win.exe" || urls["app-mac.dmg"] != site.srv.URL+"/dl/v1.0.0/app-mac.dmg" {
		t.Fatalf("links: %v", urls)
	}
	if m["signature"] != "SIG-v1.0.0" || m["version"] != "v1.0.0" || m["extra"].(map[string]any)["a"] != 1.0 {
		t.Fatalf("other fields changed: %v", m)
	}
	_, body = e.do("GET", "/api/mirrors/app", nil, nil)
	if !strings.Contains(string(body), `"link":"https://panel.example/f/mirror/app/manifest.json"`) {
		t.Fatalf("mirror link: %s", body)
	}

	// A new version: new files beside the old, then the old ones go.
	site.set("v1.1.0", map[string]string{"app-win.exe": "windows build 2", "app-mac.dmg": "mac build 2"})
	if r, body := e.do("POST", "/api/mirrors/app/sync", map[string]any{}, nil); r.StatusCode != 200 {
		t.Fatalf("sync: %d %s", r.StatusCode, body)
	}
	if st, ver, msg := e.waitMirror("app"); st != "ok" || ver != "v1.1.0" {
		t.Fatalf("second sync: %s %s %s", st, ver, msg)
	}
	if r, _ := e.do("GET", "/f/mirror/app/v1.0.0/app-win.exe", nil, nil); r.StatusCode != 404 {
		t.Fatalf("old version kept = %d", r.StatusCode)
	}
	if m := manifest(); m["version"] != "v1.1.0" {
		t.Fatalf("manifest version %v", m["version"])
	}
	// The latest/ link stays the same and leads to the new version.
	if code, got := latest("app-win.exe"); code != 200 || got != "windows build 2" {
		t.Fatalf("latest link after a new version: %d %q", code, got)
	}

	// Fields of one's own go over the original ones on every sync; null
	// removes a field; the list of files is the panel's.
	in["fields"] = map[string]any{"minVersion": "1.0.5", "signature": nil}
	if r, body := e.do("PUT", "/api/mirrors/app", in, nil); r.StatusCode != 200 {
		t.Fatalf("set fields: %d %s", r.StatusCode, body)
	}
	e.waitMirror("app")
	if m := manifest(); m["minVersion"] != "1.0.5" || m["version"] != "v1.1.0" || m["signature"] != nil || len(m["assets"].([]any)) != 2 {
		t.Fatalf("manifest with fields: %v", m)
	}
	in["fields"] = map[string]any{"assets": []any{}}
	if r, _ := e.do("PUT", "/api/mirrors/app", in, nil); r.StatusCode != 400 {
		t.Fatalf("fields with assets = %d", r.StatusCode)
	}
	delete(in, "fields")
	if r, body := e.do("PUT", "/api/mirrors/app", in, nil); r.StatusCode != 200 {
		t.Fatalf("clear fields: %d %s", r.StatusCode, body)
	}
	e.waitMirror("app")
	if m := manifest(); m["minVersion"] != nil || m["signature"] != "SIG-v1.1.0" {
		t.Fatalf("manifest after clearing fields: %v", m)
	}

	// A file that does not match its checksum is refused; the published
	// manifest and files stay as they were.
	site.set("v1.2.0", map[string]string{"app-win.exe": "tampered", "app-mac.dmg": "mac build 3"})
	site.mu.Lock()
	site.badSum = "app-win.exe"
	site.mu.Unlock()
	e.do("POST", "/api/mirrors/app/sync", map[string]any{}, nil)
	if st, _, msg := e.waitMirror("app"); st != "error" || !strings.Contains(msg, "контрольная сумма") {
		t.Fatalf("tampered file: %s %s", st, msg)
	}
	if m := manifest(); m["version"] != "v1.1.0" {
		t.Fatalf("a failed sync replaced the manifest: %v", m["version"])
	}
	if r, _ := e.do("GET", "/f/mirror/app/v1.2.0/app-win.exe", nil, nil); r.StatusCode != 404 {
		t.Fatal("a file with a wrong checksum was published")
	}

	// A mirror cannot grow past its cap: a manifest that suddenly lists
	// more than fits is refused and the published copy stays.
	e.ms.MaxBytes = int64(len("windows build 2")) + 5
	in["all"] = true
	site.set("v1.3.0", map[string]string{"app-win.exe": "windows build 3", "app-mac.dmg": "mac build 3"})
	site.mu.Lock()
	site.badSum = ""
	site.mu.Unlock()
	e.do("PUT", "/api/mirrors/app", in, nil)
	if st, _, msg := e.waitMirror("app"); st != "error" || !strings.Contains(msg, "выберите меньше файлов") {
		t.Fatalf("over the cap: %s %s", st, msg)
	}
	if m := manifest(); m["version"] != "v1.1.0" {
		t.Fatalf("an oversized sync replaced the manifest: %v", m["version"])
	}
	e.ms.MaxBytes = mirror.MaxMirror
	in["all"] = false
	site.set("v1.1.0", map[string]string{"app-win.exe": "windows build 2", "app-mac.dmg": "mac build 2"})
	e.do("PUT", "/api/mirrors/app", in, nil)
	if st, ver, msg := e.waitMirror("app"); st != "ok" || ver != "v1.1.0" {
		t.Fatalf("back under the cap: %s %s %s", st, ver, msg)
	}

	// The change log on the overview tells about new versions and the
	// first failure, not about every check.
	e.do("POST", "/api/mirrors/app/sync", map[string]any{}, nil)
	e.waitMirror("app")
	_, body = e.do("GET", "/api/events?limit=50", nil, nil)
	var log []struct {
		Mirror, Kind, Version, RulesetName string
		Added, Total                       int
	}
	json.Unmarshal(body, &log)
	var got []string
	for _, ev := range log {
		if ev.Mirror == "app" {
			got = append(got, ev.Kind+" "+ev.Version)
		}
	}
	if strings.Join(got, ",") != "error ,changed v1.1.0,changed v1.0.0" {
		t.Fatalf("mirror entries in the change log: %v", got)
	}

	// The mirror bucket is the panel's: no edits by hand.
	if r, _ := e.do("PUT", "/api/buckets/mirror/text?key=app/manifest.json", map[string]string{"content": "{}"}, nil); r.StatusCode != 403 {
		t.Fatalf("edit in the mirror bucket = %d", r.StatusCode)
	}

	// Backups keep the settings, not the files; a restore downloads them again.
	site.set("v1.1.0", map[string]string{"app-win.exe": "windows build 2", "app-mac.dmg": "mac build 2"})
	e.do("POST", "/api/mirrors/app/sync", map[string]any{}, nil)
	e.waitMirror("app")
	if r, body := e.do("POST", "/api/backups", map[string]any{"linkBase": "https://panel.example"}, nil); r.StatusCode != 202 {
		t.Fatalf("backup: %d %s", r.StatusCode, body)
	}
	e.bk.Wait()
	names, _ := filepath.Glob(filepath.Join(e.bkDir, "*.zip"))
	if len(names) != 1 {
		t.Fatalf("archives: %v", names)
	}
	zr, err := zip.OpenReader(names[0])
	if err != nil {
		t.Fatal(err)
	}
	var dump struct {
		Objects []struct{ Bucket, Key string }
	}
	var mirrors []map[string]any
	for _, f := range zr.File {
		rc, _ := f.Open()
		switch f.Name {
		case "storage.json":
			json.NewDecoder(rc).Decode(&dump)
		case "mirrors.json":
			json.NewDecoder(rc).Decode(&mirrors)
		}
		rc.Close()
	}
	zr.Close()
	for _, o := range dump.Objects {
		if o.Bucket == "mirror" {
			t.Fatalf("a mirror file went into the backup: %s", o.Key)
		}
	}
	if len(mirrors) != 1 || mirrors[0]["id"] != "app" {
		t.Fatalf("mirrors in the backup: %v", mirrors)
	}
	if r, _ := e.do("DELETE", "/api/mirrors/app", nil, nil); r.StatusCode != 204 {
		t.Fatalf("delete = %d", r.StatusCode)
	}
	if r, _ := e.do("GET", "/f/mirror/app/manifest.json", nil, nil); r.StatusCode != 404 {
		t.Fatalf("deleted mirror still serves = %d", r.StatusCode)
	}
	r, body = e.do("POST", "/api/backups/restore", map[string]any{"name": filepath.Base(names[0]), "linkBase": "https://panel.example"}, nil)
	if r.StatusCode != 202 {
		t.Fatalf("restore: %d %s", r.StatusCode, body)
	}
	e.bk.Wait()
	if st, ver, msg := e.waitMirror("app"); st != "ok" || ver != "v1.1.0" {
		t.Fatalf("after restore: %s %s %s", st, ver, msg)
	}
	if r, got := e.do("GET", "/f/mirror/app/v1.1.0/app-win.exe", nil, nil); r.StatusCode != 200 || string(got) != "windows build 2" {
		t.Fatalf("file after restore: %d %q", r.StatusCode, got)
	}
}

// A link to one file: a copy under a stable link, downloaded again only
// when the original changes.
func TestMirrorSingleFile(t *testing.T) {
	site := newFakeSite(t)
	site.single, site.etag = "tool build 3", `"a"`
	e := newEnv(t, "/")
	e.login("/")
	link := site.srv.URL + "/o/tool/releases/latest/download/Tool-setup.exe"

	r, body := e.do("POST", "/api/mirrors/inspect", map[string]any{"url": link}, nil)
	var p struct {
		Kind, Name, Version, ID string
		Files                   []struct {
			Name string
			Size int64
		}
	}
	json.Unmarshal(body, &p)
	if r.StatusCode != 200 || p.Kind != "file" || p.Name != "Tool-setup.exe" || p.Version != "v3" || p.ID != "tool-setup.exe" ||
		len(p.Files) != 1 || p.Files[0].Size != int64(len(site.single)) {
		t.Fatalf("inspect: %d %s", r.StatusCode, body)
	}
	in := map[string]any{"id": p.ID, "name": p.Name, "kind": "file", "url": link, "intervalHours": 24, "baseUrl": "https://panel.example"}
	if r, body := e.do("POST", "/api/mirrors", in, nil); r.StatusCode != 201 {
		t.Fatalf("create: %d %s", r.StatusCode, body)
	}
	if st, ver, msg := e.waitMirror(p.ID); st != "ok" || ver != "v3" {
		t.Fatalf("sync: %s %s %s", st, ver, msg)
	}
	get := func() string {
		r, got := e.do("GET", "/f/mirror/tool-setup.exe/Tool-setup.exe", nil, nil)
		if r.StatusCode != 200 {
			t.Fatalf("mirrored file = %d", r.StatusCode)
		}
		return string(got)
	}
	if got := get(); got != "tool build 3" {
		t.Fatalf("content %q", got)
	}
	_, body = e.do("GET", "/api/mirrors/"+p.ID, nil, nil)
	if !strings.Contains(string(body), `/f/mirror/tool-setup.exe/Tool-setup.exe"`) {
		t.Fatalf("link: %s", body)
	}
	obj, err := e.app.st.Object("mirror", "tool-setup.exe/Tool-setup.exe")
	if err != nil {
		t.Fatal(err)
	}

	// Same ETag: nothing is downloaded again.
	e.do("POST", "/api/mirrors/"+p.ID+"/sync", map[string]any{}, nil)
	e.waitMirror(p.ID)
	if again, _ := e.app.st.Object("mirror", "tool-setup.exe/Tool-setup.exe"); !again.UpdatedAt.Equal(obj.UpdatedAt) {
		t.Fatal("an unchanged file was downloaded again")
	}

	// The original changed: the copy follows.
	site.mu.Lock()
	site.single, site.etag = "tool build 4", `"b"`
	site.mu.Unlock()
	e.do("POST", "/api/mirrors/"+p.ID+"/sync", map[string]any{}, nil)
	if st, _, msg := e.waitMirror(p.ID); st != "ok" {
		t.Fatalf("resync: %s %s", st, msg)
	}
	if got := get(); got != "tool build 4" {
		t.Fatalf("content after change %q", got)
	}
}
