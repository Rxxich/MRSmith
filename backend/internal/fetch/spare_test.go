package fetch

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mrsmith/internal/netproxy"
	"mrsmith/internal/netproxy/socks5test"
)

const site = "example.com" // the name in the certificate of httptest

// cutSite is a site that is cut on the direct way: the panel reaches the
// first server, the proxy the second.
type cutSite struct {
	direct, far     *httptest.Server
	proxy           *socks5test.Server
	c               *Client
	on              atomic.Bool
	directN, spareN atomic.Int32
	clock           atomic.Int64 // hours to add to the time
}

func newCut(t *testing.T, direct, far http.HandlerFunc) *cutSite {
	t.Helper()
	s := &cutSite{}
	s.on.Store(true)
	s.direct = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.directN.Add(1); direct(w, r) }))
	s.far = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.spareN.Add(1); far(w, r) }))
	t.Cleanup(func() {
		s.direct.CloseClientConnections()
		s.far.CloseClientConnections()
		s.direct.Close()
		s.far.Close()
	})
	s.proxy = socks5test.Start(t, "", "", func(string) string { return s.far.Listener.Addr().String() })
	s.use(t, "socks5h://"+s.proxy.Addr)
	return s
}

func (s *cutSite) use(t *testing.T, proxy string) {
	t.Helper()
	p, err := netproxy.Parse(proxy)
	if err != nil {
		t.Fatal(err)
	}
	c := New(5*time.Second, 64<<20, true, nil, "test", WithSpareProxy(Spare{Proxy: p, On: s.on.Load}))
	c.wait, c.waitLast = 700*time.Millisecond, 1200*time.Millisecond
	c.now = func() time.Time { return time.Now().Add(time.Duration(s.clock.Load()) * time.Hour) }
	pool := x509.NewCertPool()
	pool.AddCert(s.direct.Certificate())
	for _, hc := range []*http.Client{c.http, c.around} {
		hc.Transport.(*http.Transport).TLSClientConfig.RootCAs = pool
	}
	c.http.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, s.direct.Listener.Addr().String())
	}
	s.c = c
}

func (s *cutSite) read(t *testing.T, path string) (string, *Stream, error) {
	t.Helper()
	st, err := s.c.Open(context.Background(), "https://"+site+path, "")
	if err != nil {
		return "", nil, err
	}
	defer st.Body.Close()
	b, err := io.ReadAll(st.Body)
	return string(b), st, err
}

func whole(data []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { w.Write(data) }
}

// cut hands over the first n bytes and falls silent.
func cut(data []byte, n int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.Write(data[:n])
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
}

// silent never answers, not even when it is hung up on: a handler that returns
// would send an empty 200, which may come before the connection is closed.
func silent(w http.ResponseWriter, r *http.Request) {
	<-r.Context().Done()
	panic(http.ErrAbortHandler)
}

func file(n int) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(1)).Read(b)
	return b
}

func TestCutDownloadGoesOnThroughProxy(t *testing.T) {
	t.Parallel()
	data := file(300 << 10)
	for name, direct := range map[string]http.HandlerFunc{
		"cut after 18 KB": cut(data, 18<<10), "cut before the end": cut(data, len(data)-1), "nothing but headers": cut(data, 0), "silent": silent,
		"hung up": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.Write(data[:50<<10])
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		},
		"closed for the country": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newCut(t, direct, whole(data))
			got, st, err := s.read(t, "/list")
			if err != nil || got != string(data) || !st.Proxied() {
				t.Fatalf("%d bytes, err %v", len(got), err)
			}
			if tg := s.proxy.Targets(); len(tg) != 1 || tg[0] != site+":443" {
				t.Fatalf("the proxy saw %v", tg)
			}
			res, err := s.c.Get(context.Background(), "https://"+site+"/list", "", "")
			if err != nil || !bytes.Equal(res.Body, data) || !res.Proxied {
				t.Fatalf("Get: %v", err)
			}
		})
	}
}

func TestGetGoesOnThroughProxy(t *testing.T) {
	t.Parallel()
	data := file(100 << 10)
	s := newCut(t, cut(data, 20<<10), whole(data))
	res, err := s.c.Get(context.Background(), "https://"+site+"/list", "", "")
	if err != nil || !bytes.Equal(res.Body, data) || !res.Proxied {
		t.Fatalf("%v", err)
	}
	// The whole time is counted on each way apart.
	s = newCut(t, silent, whole(data))
	s.c.timeout, s.c.wait = 800*time.Millisecond, time.Minute
	if res, err = s.c.Get(context.Background(), "https://"+site+"/list", "", ""); err != nil || !res.Proxied {
		t.Fatalf("%v", err)
	}
}

func TestSiteIsRememberedForADay(t *testing.T) {
	t.Parallel()
	data := file(60 << 10)
	var healed atomic.Bool
	s := newCut(t, func(w http.ResponseWriter, r *http.Request) {
		if healed.Load() {
			w.Write(data)
			return
		}
		cut(data, 16<<10)(w, r)
	}, whole(data))
	want := func(what string, direct, spare int32, proxied bool) {
		t.Helper()
		got, st, err := s.read(t, "/list")
		if err != nil || got != string(data) || st.Proxied() != proxied {
			t.Fatalf("%s: %d bytes, err %v", what, len(got), err)
		}
		if d, p := s.directN.Load(), s.spareN.Load(); d != direct || p != spare {
			t.Fatalf("%s: %d direct and %d through the proxy, want %d and %d", what, d, p, direct, spare)
		}
	}
	want("first", 1, 1, true)
	want("the site is known to be cut", 1, 2, true)
	healed.Store(true)
	s.clock.Store(25)
	want("a day later", 2, 2, false)

	// The proxy that dies is no worse than none.
	healed.Store(false)
	want("cut again", 3, 3, true)
	healed.Store(true)
	s.far.CloseClientConnections()
	s.far.Listener.Close()
	s.c.around.CloseIdleConnections()
	want("the proxy died", 4, 3, false)
	want("the site is asked directly again", 5, 3, false)
}

func TestNoSpareWay(t *testing.T) {
	t.Parallel()
	data := file(100 << 10)
	s := newCut(t, cut(data, 18<<10), whole(data))
	s.on.Store(false)
	start := time.Now()
	_, _, err := s.read(t, "/list")
	if err == nil || err.Error() != "загрузка оборвалась: скачалось 18 КБ из 100 КБ, дальше сервер молчал" {
		t.Fatalf("turned off: %v", err)
	}
	if d := time.Since(start); d < s.c.waitLast {
		t.Fatalf("gave up after %v: with no other way it must wait longer", d)
	}
	if n := s.spareN.Load(); n != 0 {
		t.Fatalf("turned off, and %d requests went to the proxy", n)
	}

	s.on.Store(true)
	for name, code := range map[string]int{"no such file": 404, "too many requests": 429, "a broken site": 500} {
		s := newCut(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }, whole(data))
		_, _, err := s.read(t, "/list")
		var se *StatusError
		if !errors.As(err, &se) || se.Code != code || s.spareN.Load() != 0 {
			t.Errorf("%s: %v, %d through the proxy", name, err, s.spareN.Load())
		}
	}
	limited := newCut(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.WriteHeader(403)
	}, whole(data))
	if _, _, err := limited.read(t, "/list"); err == nil || limited.spareN.Load() != 0 {
		t.Errorf("a limit on requests was got around: %v", err)
	}
}

func TestBothWaysFail(t *testing.T) {
	t.Parallel()
	data := file(100 << 10)
	s := newCut(t, cut(data, 18<<10), cut(data, 40<<10))
	_, _, err := s.read(t, "/list")
	want := "напрямую: загрузка оборвалась: скачалось 18 КБ из 100 КБ, дальше сервер молчал; через прокси: загрузка оборвалась: скачалось 40 КБ из 100 КБ, дальше сервер молчал"
	if err == nil || err.Error() != want {
		t.Fatalf("%v", err)
	}

	s = newCut(t, silent, whole(data))
	s.use(t, "socks5h://user:secret@127.0.0.1:1")
	if _, _, err = s.read(t, "/list"); err == nil || !strings.HasPrefix(err.Error(), "напрямую: сервер не ответил вовремя; не удалось подключиться через прокси socks5h://127.0.0.1:1") ||
		strings.Contains(err.Error(), "secret") {
		t.Fatalf("%v", err)
	}

	// What the site says through the proxy is the answer.
	s = newCut(t, silent, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) })
	_, _, err = s.read(t, "/list")
	var se *StatusError
	if !errors.As(err, &se) || se.Code != 404 || err.Error() != "сервер ответил 404 Not Found" {
		t.Fatalf("%v", err)
	}
}

func TestChangedFileIsNotGluedTogether(t *testing.T) {
	t.Parallel()
	data, other := file(100<<10), bytes.Repeat([]byte("x"), 100<<10)
	for name, far := range map[string][]byte{"another file": other, "a shorter one": data[:10<<10]} {
		s := newCut(t, cut(data, 18<<10), whole(far))
		got, _, err := s.read(t, "/list")
		if err == nil || !errors.Is(err, errChanged) || got != string(data[:18<<10]) {
			t.Errorf("%s: %d bytes, err %v", name, len(got), err)
		}
	}
	// A copy that did not change must not turn into an empty file.
	s := newCut(t, cut(data, 0), func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNotModified) })
	if res, err := s.c.Get(context.Background(), "https://"+site+"/list", `"tag"`, ""); err == nil {
		t.Errorf("got %d bytes, not modified %v", len(res.Body), res.NotModified)
	}
}

func TestStoppedByTheCaller(t *testing.T) {
	t.Parallel()
	data := file(100 << 10)
	s := newCut(t, cut(data, 18<<10), whole(data))
	s.c.wait = time.Minute
	read := func(ctx context.Context) error {
		st, err := s.c.Open(ctx, "https://"+site+"/list", "")
		if err != nil {
			return err
		}
		defer st.Body.Close()
		_, err = io.ReadAll(st.Body)
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(time.Second, cancel)
	if err := read(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	s.on.Store(false)
	ctx, cancel = context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := read(ctx); err == nil || err.Error() != "загрузка не закончилась вовремя: скачалось 18 КБ из 100 КБ" {
		t.Fatalf("%v", err)
	}
	if s.spareN.Load() != 0 {
		t.Fatal("went on after the caller had stopped")
	}
}

// A caller with little time gets the file too: some wait for 20 seconds in all.
func TestTimeIsLeftForTheProxy(t *testing.T) {
	t.Parallel()
	data := file(100 << 10)
	for name, direct := range map[string]http.HandlerFunc{"cut": cut(data, 18<<10), "silent": silent} {
		s := newCut(t, direct, whole(data))
		s.c.wait = time.Minute
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		st, err := s.c.Open(ctx, "https://"+site+"/list", "")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := io.ReadAll(st.Body)
		st.Body.Close()
		cancel()
		if err != nil || !bytes.Equal(got, data) || !st.Proxied() {
			t.Fatalf("%s: %d bytes, %v", name, len(got), err)
		}
	}
}

func TestProxyGetsNoInnerAddresses(t *testing.T) {
	t.Parallel()
	socks := socks5test.Start(t, "", "", nil)
	p, _ := netproxy.Parse("socks5h://" + socks.Addr)
	c := New(2*time.Second, 1<<20, false, nil, "test", WithSpareProxy(Spare{Proxy: p}))
	c.wait = 300 * time.Millisecond
	for _, u := range []string{"https://127.0.0.1/", "https://10.0.0.1/", "https://localhost/", "https://router.lan/", "https://intranet/", "https://[::1]/", "http://127.0.0.1:1/"} {
		if _, err := c.Get(context.Background(), u, "", ""); err == nil {
			t.Errorf("%s: downloaded", u)
		}
		c.learn(strings.Trim(strings.TrimPrefix(u, "https://"), "[]/"), route{spare: true}) // through the proxy first
		if _, err := c.Get(context.Background(), u, "", ""); err == nil {
			t.Errorf("%s: downloaded", u)
		}
	}
	if tg := socks.Targets(); len(tg) != 0 {
		t.Fatalf("the proxy was asked for %v", tg)
	}
	for _, h := range []string{"localhost", "router.lan", "intranet", "nas.local.", "db.internal", "x.home.arpa"} {
		if err := c.checkName(context.Background(), h); err == nil || !strings.Contains(err.Error(), "имя из внутренней сети") {
			t.Errorf("%s: %v", h, err)
		}
	}
}

func TestProxyWithoutHTTPS(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(silent))
	defer srv.Close()
	defer srv.CloseClientConnections()
	socks := socks5test.Start(t, "", "", nil)
	p, _ := netproxy.Parse("socks5h://" + socks.Addr)
	c := New(300*time.Millisecond, 1<<20, true, nil, "test", WithSpareProxy(Spare{Proxy: p}))
	if _, err := c.Get(context.Background(), srv.URL, "", ""); err == nil || len(socks.Targets()) != 0 {
		t.Fatalf("err %v, the proxy saw %v", err, socks.Targets())
	}
	s := newCut(t, silent, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, srv.URL, http.StatusFound) })
	if _, _, err := s.read(t, "/list"); err == nil || !strings.Contains(err.Error(), "без https") {
		t.Fatalf("redirect to http: %v", err)
	}
}

// GitHub that is out of reach is like any other site; so is the proxy for it.
func TestGitHubGoesOnThroughProxy(t *testing.T) {
	t.Parallel()
	data := file(100 << 10)
	const raw = "https://raw.githubusercontent.com/a/b/main/list.txt"
	for name, github := range map[string]string{"directly": "", "its own proxy is dead": "socks5h://127.0.0.1:1"} {
		s := newCut(t, silent, whole(data))
		if github != "" {
			gp, _ := netproxy.Parse(github)
			s.c.github = gp
			s.c.http.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				return gp.DialContext(ctx, network, addr, nil)
			}
		}
		for _, hc := range []*http.Client{s.c.http, s.c.around} {
			hc.Transport.(*http.Transport).TLSClientConfig.ServerName = site
		}
		res, err := s.c.Get(context.Background(), raw, "", "")
		if err != nil || !bytes.Equal(res.Body, data) || !res.Proxied {
			t.Fatalf("%s: %v", name, err)
		}
		if tg := s.proxy.Targets(); len(tg) != 1 || tg[0] != "raw.githubusercontent.com:443" {
			t.Fatalf("%s: the proxy saw %v", name, tg)
		}
	}
}

func TestGitHubProxyIsNotAskedTwice(t *testing.T) {
	t.Parallel()
	socks := socks5test.Start(t, "", "", func(string) string { return "127.0.0.1:1" })
	p, _ := netproxy.Parse("socks5h://" + socks.Addr)
	c := New(2*time.Second, 1<<20, true, nil, "test", WithGitHubProxy(p), WithSpareProxy(Spare{Proxy: p}))
	if _, err := c.Get(context.Background(), "https://raw.githubusercontent.com/a/b", "", ""); err == nil || strings.Contains(err.Error(), ";") {
		t.Fatalf("%v", err)
	}
	if n := len(socks.Targets()); n != 1 {
		t.Fatalf("%d attempts", n)
	}
}
