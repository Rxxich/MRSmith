package server

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mrsmith/internal/downloads"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/rulesets"
	"mrsmith/internal/store"
)

type counter struct {
	Downloads int64
	Checks    int64
	LastAt    time.Time
}

func (e *env) waitBuilt(p, id string) []byte {
	e.t.Helper()
	var body []byte
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); {
		_, body = e.do("GET", p+"/rulesets/"+id, nil, nil)
		var rs struct {
			State   struct{ Status string }
			Running bool // the state is written a moment before the build ends
		}
		json.Unmarshal(body, &rs)
		if rs.State.Status != "pending" && !rs.Running {
			return body
		}
		time.Sleep(50 * time.Millisecond)
	}
	e.t.Fatalf("build did not finish: %s", body)
	return nil
}

func TestDownloadCounters(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	resp, body := e.do("POST", "/api/rulesets", map[string]any{
		"name": "Счётчик", "slug": "counted", "behavior": "domain", "formats": []string{"txt", "mrs"},
		"include": []string{"example.com", "+.example.org"},
	}, nil)
	if resp.StatusCode != 201 {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	var rs struct{ ID string }
	json.Unmarshal(body, &rs)
	e.waitBuilt("/api", rs.ID)

	ua := map[string]string{"User-Agent": "mihomo/1.19.34"}
	r, _ := e.do("GET", "/r/counted.txt", nil, ua)
	etag := r.Header.Get("ETag")
	e.do("GET", "/r/counted.txt", nil, ua)
	if r, _ := e.do("GET", "/r/counted.txt", nil, map[string]string{"User-Agent": "mihomo/1.19.34", "If-None-Match": etag}); r.StatusCode != 304 {
		t.Fatalf("conditional request = %d", r.StatusCode)
	}
	e.do("HEAD", "/r/counted.txt", nil, ua)
	e.do("GET", "/r/counted.mrs", nil, map[string]string{"User-Agent": "clash-verge/v2.2.3"})
	e.do("GET", "/r/missing.txt", nil, ua)

	_, body = e.do("GET", "/api/rulesets/"+rs.ID, nil, nil)
	var got struct {
		Downloads map[string]counter
	}
	json.Unmarshal(body, &got)
	if c := got.Downloads["txt"]; c.Downloads != 2 || c.Checks != 1 || c.LastAt.IsZero() {
		t.Fatalf("txt counter %+v", c)
	}
	if c := got.Downloads["mrs"]; c.Downloads != 1 {
		t.Fatalf("mrs counter %+v", c)
	}

	// public bucket files
	e.do("POST", "/api/buckets", map[string]any{"name": "assets", "public": true}, nil)
	upload := func(content string) {
		b, ct := multipartBody(nil, "file", "list.txt", []byte(content))
		if r, out := e.do("POST", "/api/buckets/assets/upload", b, map[string]string{"Content-Type": ct}); r.StatusCode != 201 {
			t.Fatalf("upload: %d %s", r.StatusCode, out)
		}
	}
	upload("a.example\n")
	e.do("GET", "/f/assets/list.txt", nil, ua)
	e.do("GET", "/f/assets/list.txt", nil, ua)
	upload("a.example\nb.example\n") // a new version keeps the count
	e.do("POST", "/api/buckets/assets/rename", map[string]string{"from": "list.txt", "to": "renamed.txt"}, nil)
	_, body = e.do("GET", "/api/buckets/assets/list", nil, nil)
	var listing struct {
		Objects []struct {
			Key       string
			Downloads counter
		}
	}
	json.Unmarshal(body, &listing)
	if len(listing.Objects) != 1 || listing.Objects[0].Key != "renamed.txt" || listing.Objects[0].Downloads.Downloads != 2 {
		t.Fatalf("object counter after re-upload and rename: %s", body)
	}

	journal := e.journal("")
	if journal.Totals.Hits != 6 || journal.Totals.Clients != 1 || len(journal.Clients) != 1 || journal.Total != 1 {
		t.Fatalf("journal: %+v", journal)
	}
	c := journal.Clients[0]
	if c.Key != "i:127.0.0.1" || c.Downloads != 5 || c.Checks != 1 || len(c.Files) != 3 || len(c.Agents) != 2 || c.Agents[0].Hits != 5 || c.Files[0].Name != "assets/list.txt" || c.Files[0].Downloads != 2 {
		t.Fatalf("latest client: %+v", c)
	}
	if j := e.journal("?view=recent"); j.Total != 6 || len(j.Recent) != 6 || j.Recent[0].Outcome != "ok" {
		t.Fatalf("recent: %+v", j)
	}

	if r, _ := e.do("DELETE", "/api/downloads", nil, nil); r.StatusCode != 204 {
		t.Fatalf("clear = %d", r.StatusCode)
	}
	if j := e.journal(""); j.Totals.Hits != 0 {
		t.Fatalf("journal not cleared: %+v", j)
	}
	_, body = e.do("GET", "/api/rulesets/"+rs.ID, nil, nil)
	json.Unmarshal(body, &got)
	if got.Downloads["txt"].Downloads != 2 {
		t.Fatal("clearing the journal reset the counters")
	}
}

type journalPage struct {
	Totals struct{ Hits, Downloads, Checks, Failed, Clients, Known int }
	Total  int
	Recent []struct {
		Name, IP, UserAgent, Outcome, Host, Node, From string
		Users                                          []string
		Bytes, Size                                    int64
	}
	Clients []struct {
		Key, Node                 string
		Users                     []string
		Downloads, Checks, Failed int
		Files                     []struct {
			Name      string
			Downloads int
		}
		Addrs, Agents []struct {
			Name, Node string
			Hits       int
		}
	}
}

func (e *env) journal(query string) journalPage {
	e.t.Helper()
	r, body := e.do("GET", "/api/downloads"+query, nil, nil)
	if r.StatusCode != 200 {
		e.t.Fatalf("journal %s: %d %s", query, r.StatusCode, body)
	}
	var p journalPage
	json.Unmarshal(body, &p)
	return p
}

func TestJournalOutcomesSearchAndPages(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	_, body := e.do("POST", "/api/rulesets", map[string]any{
		"name": "Приватный", "slug": "secret", "behavior": "domain", "formats": []string{"txt"},
		"include": []string{"example.com"}, "private": true,
	}, nil)
	var rs struct{ ID, Token string }
	json.Unmarshal(body, &rs)
	e.waitBuilt("/api", rs.ID)
	e.do("POST", "/api/buckets", map[string]any{"name": "closed", "public": false}, nil)
	b, ct := multipartBody(nil, "file", "a.txt", []byte("a.example\n"))
	e.do("POST", "/api/buckets/closed/upload", b, map[string]string{"Content-Type": ct})

	phone := map[string]string{"User-Agent": "Dart/3.13", "X-Forwarded-For": "94.181.18.239"}
	laptop := map[string]string{"User-Agent": "mihomo/1.19.34", "X-Forwarded-For": "10.0.0.7"}
	for i := 0; i < 3; i++ {
		e.do("GET", "/r/secret.txt?token="+rs.Token, nil, phone)
	}
	if r, _ := e.do("GET", "/r/secret.txt?token=wrong", nil, phone); r.StatusCode != 404 {
		t.Fatalf("wrong token = %d", r.StatusCode)
	}
	e.do("GET", "/r/secret.yaml?token="+rs.Token, nil, laptop) // format not published
	e.do("GET", "/f/closed/a.txt", nil, laptop)                // private bucket
	e.do("GET", "/f/nobucket/a.txt", nil, laptop)              // unknown: not recorded
	e.do("HEAD", "/r/secret.txt?token=wrong", nil, laptop)     // HEAD: not recorded

	all := e.journal("?view=recent")
	if all.Totals.Hits != 6 || all.Totals.Downloads != 3 || all.Totals.Failed != 3 || all.Total != 6 {
		t.Fatalf("totals: %+v", all)
	}
	got := map[string]string{}
	for _, h := range all.Recent {
		got[h.Name+" "+h.Outcome] = h.IP
	}
	for _, want := range []string{"secret.txt bad-token", "secret.yaml missing", "closed/a.txt private", "secret.txt ok"} {
		if _, ok := got[want]; !ok {
			t.Fatalf("no %q in %v", want, got)
		}
	}
	for _, h := range all.Recent {
		if h.Outcome == "ok" && (h.Bytes == 0 || h.Bytes != h.Size) {
			t.Fatalf("a download: %+v", h)
		}
	}

	if j := e.journal("?view=recent&q=94.181"); j.Total != 4 || j.Recent[0].IP != "94.181.18.239" {
		t.Fatalf("search by IP: %+v", j)
	}
	if j := e.journal("?view=recent&q=MIHOMO&outcome=failed"); j.Total != 2 {
		t.Fatalf("search by app and outcome: %+v", j)
	}
	if j := e.journal("?view=recent&limit=2&offset=4"); j.Total != 6 || len(j.Recent) != 2 {
		t.Fatalf("last page: %+v", j)
	}
	if j := e.journal("?q=dart"); j.Total != 1 || j.Clients[0].Downloads != 3 || j.Clients[0].Failed != 1 || j.Totals.Clients != 2 {
		t.Fatalf("clients search: %+v", j)
	}
	if r, _ := e.do("GET", "/api/downloads?outcome=nope", nil, nil); r.StatusCode != 400 {
		t.Fatalf("bad outcome filter = %d", r.StatusCode)
	}

	// Counters on the set count only what really went out.
	_, body = e.do("GET", "/api/rulesets/"+rs.ID, nil, nil)
	var set struct{ Downloads map[string]counter }
	json.Unmarshal(body, &set)
	if c := set.Downloads["txt"]; c.Downloads != 3 || c.Checks != 0 {
		t.Fatalf("counter: %+v", c)
	}
}

// Requests are counted by client: known by the address it came to a node
// from, or by the node that saw it go to the panel.
func TestDownloadsByClient(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	e.app.dl.Owners = DownloadOwners(e.app.tm, e.app.nodes, "https://panel.example.org")
	de := e.enrollNode("de-1")
	now := time.Now().UTC()
	win := now.Add(-5 * time.Minute).Truncate(5 * time.Minute)
	e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{
		Info: nodeproto.Info{Addrs: []string{"45.12.133.10"}},
		Xray: []nodeproto.XrayWindow{{From: win,
			Conns: []nodeproto.XrayConn{{User: "101", IP: "94.181.18.239", N: 9, S: 60}, {User: "102", IP: "95.24.1.2", N: 3, S: 60}},
			Dests: []nodeproto.XrayDest{{User: "102", IP: "95.24.1.2", Host: "panel.example.org", Port: 443, N: 1, S: 100}}}},
	})
	e.do("POST", "/api/buckets", map[string]any{"name": "assets", "public": true}, nil)
	b, ct := multipartBody(nil, "file", "list.txt", []byte("a.example\n"))
	e.do("POST", "/api/buckets/assets/upload", b, map[string]string{"Content-Type": ct})
	from := func(ip string) map[string]string {
		return map[string]string{"User-Agent": "mihomo/1.19.34", "X-Forwarded-For": ip}
	}
	e.do("GET", "/f/assets/list.txt", nil, from("94.181.18.239")) // at the address of 101
	e.do("GET", "/f/assets/list.txt", nil, from("5.5.5.5"))       // nobody knows whose
	e.do("GET", "/f/assets/none.txt", nil, from("10.1.2.3"))      // a local address
	e.app.dl.Flush()
	// One that came through the node when 102 went to the panel.
	at := win.Add(101 * time.Second)
	if err := e.app.db.Put(store.Access, store.TimeKey(at), downloads.Hit{Time: at, IP: "45.12.133.10", UserAgent: "mihomo/1.19.34", Kind: "file", Name: "assets/list.txt", Outcome: "ok"}); err != nil {
		t.Fatal(err)
	}

	check := func(what string) {
		t.Helper()
		j := e.journal("")
		got := map[string]string{}
		for _, c := range j.Clients {
			got[c.Key] = strings.Join(c.Users, "+") + " " + c.Addrs[0].Name
		}
		want := map[string]string{"u:101": "101 94.181.18.239", "u:102": "102 95.24.1.2", "i:5.5.5.5": " 5.5.5.5", "i:10.1.2.3": " 10.1.2.3"}
		if !maps.Equal(got, want) || j.Totals.Known != 2 || j.Totals.Clients != 4 {
			t.Errorf("%s: %v, %+v", what, got, j.Totals)
		}
		if j := e.journal("?view=recent&client=u:102"); j.Total != 1 || j.Recent[0].Node != de.NodeID || j.Recent[0].From != "95.24.1.2" || j.Recent[0].IP != "45.12.133.10" {
			t.Errorf("%s: of one client: %+v", what, j.Recent)
		}
		if j := e.journal("?q=101&sort=name"); j.Total != 1 || j.Clients[0].Key != "u:101" {
			t.Errorf("%s: search by ID: %+v", what, j.Clients)
		}
		if j := e.journal("?sort=name"); j.Clients[0].Key != "u:101" || j.Clients[1].Key != "u:102" {
			t.Errorf("%s: by name: %+v", what, j.Clients)
		}
	}
	check("at once")
	// Nobody is known for two of them yet: their logs may be late.
	find, asked := e.app.dl.Owners, 0
	e.app.dl.Owners = func(h []downloads.Hit) ([]downloads.Owner, error) { asked = len(h); return find(h) }
	for _, want := range []int{4, 2, 2} {
		if err := e.app.dl.Settle(time.Now().Add(time.Minute)); err != nil || asked != want {
			t.Fatalf("asked about %d, not %d, %v", asked, want, err)
		}
	}
	if err := e.app.dl.Settle(time.Now().Add(2 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	e.app.dl.Owners = func([]downloads.Hit) ([]downloads.Owner, error) {
		t.Error("asked again about what is settled")
		return nil, nil
	}
	check("settled")
	if err := e.app.dl.Settle(time.Now().Add(2 * time.Hour)); err != nil {
		t.Fatal(err)
	}

	// Emptied while the owners were looked for: nothing comes back.
	e.do("GET", "/f/assets/list.txt", nil, from("5.5.5.5"))
	e.app.dl.Flush()
	e.app.dl.Owners = func(h []downloads.Hit) ([]downloads.Owner, error) {
		if err := e.app.dl.Clear(); err != nil {
			t.Error(err)
		}
		return make([]downloads.Owner, len(h)), nil
	}
	if err := e.app.dl.Settle(time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if j := e.journal(""); j.Totals.Hits != 0 {
		t.Fatalf("came back: %+v", j)
	}
}

func TestChangeNotice(t *testing.T) {
	var version atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "a.example\n")
		for i := int32(0); i < version.Load(); i++ {
			io.WriteString(w, string(rune('b'+i))+".example\n")
		}
	}))
	defer upstream.Close()

	e := newEnv(t, "/")
	var mu sync.Mutex
	var notices []rulesets.Event
	e.mgr.OnChange(func(_ *rulesets.Ruleset, ev *rulesets.Event) {
		mu.Lock()
		notices = append(notices, *ev)
		mu.Unlock()
	})
	e.login("/")
	in := map[string]any{
		"name": "Уведомления", "behavior": "domain", "formats": []string{"txt"}, "notify": true,
		"sources": []map[string]any{{"type": "url", "url": upstream.URL + "/list.txt"}},
	}
	_, body := e.do("POST", "/api/rulesets", in, nil)
	var rs struct {
		ID      string
		Sources []struct{ ID string }
	}
	json.Unmarshal(body, &rs)
	json.Unmarshal(e.waitBuilt("/api", rs.ID), &rs)

	refresh := func() {
		if r, b := e.do("POST", "/api/rulesets/"+rs.ID+"/refresh", nil, nil); r.StatusCode != 200 {
			t.Fatalf("refresh: %d %s", r.StatusCode, b)
		}
	}
	refresh() // nothing changed
	version.Store(1)
	refresh()
	mu.Lock()
	if len(notices) != 1 || notices[0].Added != 1 || notices[0].Trigger != "manual" {
		t.Fatalf("notices after one change: %+v", notices)
	}
	mu.Unlock()

	in["notify"] = false
	in["sources"] = []map[string]any{{"id": rs.Sources[0].ID, "type": "url", "url": upstream.URL + "/list.txt"}}
	if r, b := e.do("PUT", "/api/rulesets/"+rs.ID, in, nil); r.StatusCode != 200 {
		t.Fatalf("update: %d %s", r.StatusCode, b)
	}
	e.waitBuilt("/api", rs.ID)
	version.Store(2)
	refresh()
	mu.Lock()
	defer mu.Unlock()
	if len(notices) != 1 {
		t.Fatalf("a set with notices off still notified: %+v", notices)
	}
}

type brokenConn struct{ *httptest.ResponseRecorder }

func (b brokenConn) Write(p []byte) (int, error) { return len(p) / 2, io.ErrClosedPipe }

func TestResultOfBrokenTransfer(t *testing.T) {
	get := httptest.NewRequest("GET", "/r/x.txt", nil)
	rw := &recordingWriter{ResponseWriter: brokenConn{httptest.NewRecorder()}}
	rw.Header().Set("Content-Length", "100")
	rw.Write(make([]byte, 100))
	if res, ok := result(get, rw); !ok || res.Outcome != "aborted" || res.Bytes != 50 || res.Size != 100 {
		t.Fatalf("broken transfer: %+v %v", res, ok)
	}
	rw = &recordingWriter{ResponseWriter: httptest.NewRecorder()}
	rw.WriteHeader(http.StatusPartialContent)
	if _, ok := result(get, rw); ok {
		t.Fatal("range request recorded")
	}
}
