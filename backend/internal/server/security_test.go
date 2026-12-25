package server

import (
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"mrsmith/internal/nodeproto"
)

// routesOf reads the table of the API from its source, so a new method is
// checked without a word here.
func routesOf(t *testing.T) [][2]string {
	t.Helper()
	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	var out [][2]string
	for _, m := range regexp.MustCompile(`a\.HandleFunc\("([A-Z]+) (/api/[^"]+)"`).FindAllStringSubmatch(string(src), -1) {
		out = append(out, [2]string{m[1], regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(m[2], "0123456789abcdef")})
	}
	if len(out) < 100 {
		t.Fatalf("the table was not read: %d methods", len(out))
	}
	return out
}

// Every method of the API needs a session, and every change needs the token of
// the page.
func TestEveryMethodIsGuarded(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	node := e.enrollNode("n1x")
	ask := func(c *http.Client, method, path string, headers map[string]string) (int, string) {
		req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	stranger := &http.Client{}
	for _, r := range routesOf(t) {
		method, path := r[0], r[1]
		if path == "/api/auth/login" {
			continue
		}
		for name, h := range map[string]map[string]string{
			"nobody":       {"X-Requested-With": "MRSmith"},
			"wrong cookie": {"Cookie": "mrsmith_session=00; __Host-mrsmith=00", "X-CSRF-Token": e.csrf},
			"a node":       {"Authorization": "Bearer " + node.Token},
		} {
			if code, _ := ask(stranger, method, path, h); code != http.StatusUnauthorized {
				t.Errorf("%s %s let %s in: %d", method, path, name, code)
			}
		}
		if safeMethod(method) {
			continue
		}
		for name, h := range map[string]map[string]string{
			"no token":     {"X-Requested-With": "MRSmith"},
			"wrong token":  {"X-CSRF-Token": strings.Repeat("0", 64)},
			"another site": {"X-CSRF-Token": e.csrf, "Sec-Fetch-Site": "cross-site"},
			"a neighbour":  {"X-CSRF-Token": e.csrf, "Sec-Fetch-Site": "same-site"},
		} {
			if code, _ := ask(e.client, method, path, h); code != http.StatusForbidden {
				t.Errorf("%s %s took a change with %s: %d", method, path, name, code)
			}
		}
	}
}

// The address of the client comes from our own proxy only, and is the last
// one that is not ours.
func TestForgedAddress(t *testing.T) {
	e := newEnv(t, "/")
	for _, c := range []struct{ peer, xff, want string }{
		{"127.0.0.1:5000", "9.9.9.9", "9.9.9.9"},
		{"127.0.0.1:5000", "1.2.3.4, 9.9.9.9", "9.9.9.9"}, // the first was sent by the client
		{"127.0.0.1:5000", "1.2.3.4, 9.9.9.9, 127.0.0.9", "9.9.9.9"},
		{"8.8.8.8:5000", "1.2.3.4", "8.8.8.8"}, // not a proxy of ours
		{"127.0.0.1:5000", "junk", "127.0.0.1"},
	} {
		r, _ := http.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.peer
		r.Header.Set("X-Forwarded-For", c.xff)
		if got := e.app.clientIP(r); got != c.want {
			t.Errorf("%s with %q is %s, want %s", c.peer, c.xff, got, c.want)
		}
	}
}

// A node broken into cannot make the panel take many big reports at once.
func TestOneReportAtATime(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	a, b := e.enrollNode("a"), e.enrollNode("b")
	r, _ := http.NewRequest("POST", "/", nil)
	done, err := e.app.oneAtATime(r, a.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if res, _ := e.agentDo(nodeproto.PathSync, b.Token, nodeproto.SyncRequest{}); res.StatusCode != 200 {
		t.Fatalf("another node waits too: %d", res.StatusCode)
	}
	var wg sync.WaitGroup
	got := make(chan int, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		res, _ := e.agentDo(nodeproto.PathSync, a.Token, nodeproto.SyncRequest{})
		got <- res.StatusCode
	}()
	select {
	case code := <-got:
		t.Errorf("the second report was taken beside the first: %d", code)
	default:
	}
	done()
	wg.Wait()
	if len(got) == 1 && <-got != 200 {
		t.Error("the report was lost")
	}
}
