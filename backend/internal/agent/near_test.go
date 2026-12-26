package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// nearPanel is a panel with two ways to it: the public one goes through a
// reverse proxy.
type nearPanel struct {
	mu     sync.Mutex
	calls  []string
	proof  func(nodeproto.NearRequest) string
	leaked bool // the token came before the panel had proved itself
}

func (p *nearPanel) handler(way string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.calls = append(p.calls, way+" "+strings.TrimPrefix(r.URL.Path, "/agent/v1/"))
		if r.URL.Path == nodeproto.PathNear {
			var in nodeproto.NearRequest
			_ = json.NewDecoder(r.Body).Decode(&in)
			p.leaked = p.leaked || r.Header.Get("Authorization") != ""
			_ = json.NewEncoder(w).Encode(nodeproto.NearResponse{Proof: p.proof(in)})
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"interval":30}`))
	})
}

func (p *nearPanel) took() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.calls
	p.calls = nil
	return c
}

func nearSetup(t *testing.T) (*nearPanel, *httptest.Server, *Client) {
	t.Helper()
	oldProc := procRoot
	procRoot = t.TempDir() + "/" // whose port it is, is tested apart
	p := &nearPanel{proof: func(in nodeproto.NearRequest) string {
		return nodeproto.NearProof(nodeproto.SecretHash("tok"), in.Node, in.Nonce)
	}}
	public, local := httptest.NewServer(p.handler("public")), httptest.NewServer(p.handler("local"))
	t.Cleanup(func() {
		procRoot = oldProc
		public.Close()
		local.Close()
	})
	return p, local, NewClient(public.URL, "tok")
}

func syncOnce(c *Client) error {
	_, err := c.Sync(context.Background(), nodeproto.SyncRequest{})
	return err
}

func TestNearIsProved(t *testing.T) {
	p, local, c := nearSetup(t)
	addr := strings.TrimPrefix(local.URL, "http://")
	real := p.proof
	for name, liar := range map[string]func(nodeproto.NearRequest) string{
		"nothing": func(nodeproto.NearRequest) string { return "" },
		"other token": func(in nodeproto.NearRequest) string {
			return nodeproto.NearProof(nodeproto.SecretHash("x"), in.Node, in.Nonce)
		},
		"other node": func(in nodeproto.NearRequest) string {
			return nodeproto.NearProof(nodeproto.SecretHash("tok"), "n2", in.Nonce)
		},
		"old answer": func(in nodeproto.NearRequest) string {
			return nodeproto.NearProof(nodeproto.SecretHash("tok"), in.Node, "00")
		},
	} {
		p.proof = liar
		if c.Near(context.Background(), "n1", addr) == nil {
			t.Fatalf("%s: taken for the panel", name)
		}
	}
	p.took()
	if err := syncOnce(c); err != nil || !slices.Equal(p.took(), []string{"public sync"}) {
		t.Fatalf("without a proof the public address stays: %v", err)
	}
	p.proof = real
	if err := c.Near(context.Background(), "n1", addr); err != nil {
		t.Fatal(err)
	}
	if err := syncOnce(c); err != nil || !slices.Equal(p.took(), []string{"local near", "local sync"}) {
		t.Fatalf("direct: %v", err)
	}
	if p.leaked {
		t.Fatal("the token went out before the proof")
	}
}

// The panel leaves this server or stops: the report goes the other way at
// once, and the direct way comes back with the panel.
func TestNearFallsBack(t *testing.T) {
	p, local, c := nearSetup(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	oldRun, oldOK, oldLook, oldOwn := runCmd, dockerOK, lookPath, ownHost
	t.Cleanup(func() { runCmd, dockerOK, lookPath, ownHost = oldRun, oldOK, oldLook, oldOwn })
	dockerOK = true
	lookPath = func(string) (string, bool) { return "/usr/bin/docker", true }
	ownHost = func(context.Context, string) bool { return false }
	addr := strings.TrimPrefix(local.URL, "http://")
	looks := 0
	runCmd = func(_ context.Context, _ time.Duration, name string, args ...string) (string, error) {
		looks++
		return "web|nginx:1.27|0.0.0.0:80->80/tcp\nmrsmith|ghcr.io/rxxich/mrsmith:latest|" + addr + "->8080/tcp\n", nil
	}
	n := newNearby(c, &Config{Panel: "https://rules.invalid", NodeID: "n1"}, func() time.Time { return now }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	n.step(ctx)
	if n.place() != addr || !slices.Equal(p.took(), []string{"local near"}) {
		t.Fatalf("not found: %q", n.place())
	}
	// Through the public address once an hour, for the panel to see it.
	for range 3 {
		n.step(ctx)
	}
	if got := p.took(); !slices.Equal(got, []string{"public address"}) {
		t.Fatalf("visits: %v", got)
	}
	now = now.Add(nearVisit)
	n.step(ctx)
	if got := p.took(); !slices.Equal(got, []string{"public address"}) {
		t.Fatalf("visit an hour later: %v", got)
	}

	h := local.Config.Handler
	local.Close()
	err := syncOnce(c)
	if err != nil {
		// It went into a connection that was just being closed and may have
		// got there: that one is not sent twice, the next goes the other way.
		err = syncOnce(c)
	}
	if err != nil || !slices.Equal(p.took(), []string{"public sync"}) {
		t.Fatalf("no way back: %v", err)
	}
	n.step(ctx)
	if n.place() != addr {
		t.Fatal("a restart of the panel does not make it another server")
	}
	// It is back at the same place.
	again := httptest.NewUnstartedServer(h)
	again.Listener.Close()
	ln, err := listenAt(addr)
	if err != nil {
		t.Skip("the port was taken meanwhile")
	}
	again.Listener = ln
	again.Start()
	p.took()
	n.step(ctx)
	if err := syncOnce(c); err != nil || !slices.Equal(p.took(), []string{"local near", "local sync"}) {
		t.Fatalf("not back: %v", err)
	}
	again.Close()
	_ = syncOnce(c)

	// Gone for good: an hour later this is a node like any other, and Docker
	// is asked rarely.
	looks = 0
	for range 3 * 60 {
		now = now.Add(time.Minute)
		n.step(ctx)
	}
	if n.place() != "" || looks > 16 {
		t.Fatalf("after three hours: %q, Docker asked %d times", n.place(), looks)
	}
}

// Halfway through, nobody knows what the panel has got: the caller decides.
func TestNearBrokenHalfway(t *testing.T) {
	p, _, c := nearSetup(t)
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == nodeproto.PathNear {
			p.handler("local").ServeHTTP(w, r)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
	}))
	defer cut.Close()
	if err := c.Near(context.Background(), "n1", strings.TrimPrefix(cut.URL, "http://")); err != nil {
		t.Fatal(err)
	}
	p.took()
	if err := syncOnce(c); err == nil || len(p.took()) != 0 {
		t.Fatalf("a report was sent twice: %v", err)
	}
	if err := syncOnce(c); err != nil || !slices.Equal(p.took(), []string{"public sync"}) {
		t.Fatalf("the next one: %v", err)
	}
}

// A program of a user without rights holds the panel's port: it gets nothing.
func TestNearPortOwner(t *testing.T) {
	p, local, c := nearSetup(t)
	addr := strings.TrimPrefix(local.URL, "http://")
	_, port, _ := net.SplitHostPort(addr)
	hex := map[string]string{}
	for _, uid := range []string{"0", "1000"} {
		hex[uid] = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n" +
			"   0: 0100007F:" + hexPort(t, port) + " 00000000:0000 0A 00000000:00000000 00:00000000 00000000  " + uid + "        0 12345 1\n"
	}
	put := func(uid string) {
		t.Helper()
		dir := filepath.Join(procRoot, "proc/net")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "tcp"), []byte(hex[uid]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("1000")
	if err := c.Near(context.Background(), "n1", addr); err == nil || !strings.Contains(err.Error(), "uid 1000") {
		t.Fatalf("a stranger's port: %v", err)
	}
	put("0")
	if err := c.Near(context.Background(), "n1", addr); err != nil {
		t.Fatal(err)
	}
	// It took the port while the panel was down.
	put("1000")
	c.direct.CloseIdleConnections()
	p.took()
	if err := syncOnce(c); err != nil || !slices.Equal(p.took(), []string{"public sync"}) {
		t.Fatalf("the token went to a stranger: %v", err)
	}
}

func TestNearPlaces(t *testing.T) {
	if !ownHost(context.Background(), "localhost") {
		t.Fatal("localhost is another server")
	}
	oldRun, oldOK, oldLook, oldOwn := runCmd, dockerOK, lookPath, ownHost
	t.Cleanup(func() { runCmd, dockerOK, lookPath, ownHost = oldRun, oldOK, oldLook, oldOwn })
	ownHost = func(_ context.Context, host string) bool { return host == "localhost" }
	dockerOK = true
	lookPath = func(string) (string, bool) { return "/usr/bin/docker", true }
	var ps string
	runCmd = func(_ context.Context, _ time.Duration, name string, args ...string) (string, error) {
		switch args[0] {
		case "ps":
			return ps, nil
		case "inspect":
			return "172.19.0.5 8.8.8.8 ", nil
		}
		return "", errors.New("unexpected")
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	places := func(panel string) string {
		return strings.Join(newNearby(NewClient(panel, "tok"), &Config{Panel: panel}, time.Now, log).places(context.Background()), " ")
	}
	for _, c := range []struct{ panel, ps, want string }{
		{"https://rules.invalid", "web|nginx|0.0.0.0:80->80/tcp\nshop|shop/api:2|127.0.0.1:8090->8080/tcp\n", ""},
		{"https://localhost", "", "127.0.0.1:8090"},
		{"https://rules.invalid", "mrsmith|ghcr.io/rxxich/mrsmith:latest|127.0.0.1:9001->8080/tcp\n", "127.0.0.1:9001"},
		{"https://rules.invalid", "panel|registry.example.com:5000/me/mrsmith:1|0.0.0.0:9001->8080/tcp, [::]:9001->8080/tcp\n", "127.0.0.1:9001"},
		{"https://rules.invalid", "mrsmith|ghcr.io/rxxich/mrsmith|8080/tcp\n", "172.19.0.5:8080"},
		{"https://rules.invalid", "mrsmith|ghcr.io/rxxich/mrsmith|10.0.0.2:9001->8080/tcp\n", ""},
	} {
		ps = c.ps
		if got := places(c.panel); got != c.want {
			t.Errorf("%s with %q: %q, want %q", c.panel, c.ps, got, c.want)
		}
	}
	// An address of this machine set by hand may be a tunnel to the panel.
	if n := newNearby(NewClient("http://127.0.0.1:8090", "tok"), &Config{Panel: "http://127.0.0.1:8090"}, time.Now, log); n.host != "" {
		t.Fatal("looked for a panel that is set by hand")
	}
}

func listenAt(addr string) (net.Listener, error) { return net.Listen("tcp", addr) }

func hexPort(t *testing.T, port string) string {
	t.Helper()
	n, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%04X", n)
}
