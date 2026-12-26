package agent

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"mrsmith/internal/nodeproto"
)

// The panel may stand on the very server the agent looks after. Then the
// agent talks to it directly instead of going out to its public address and
// back in through the reverse proxy: a broken proxy or an expired certificate
// does not cut this node off. The public address stays the way back when the
// panel is not there any more.

const (
	nearDefault = "127.0.0.1:8090" // as docker-compose.yml publishes it
	nearEvery   = 10 * time.Second // is the direct way still there
	nearLook    = time.Hour        // a look for the panel
	nearAgain   = 5 * time.Minute  // the same when the direct way broke
	nearForget  = time.Hour        // without it this is the panel's server no more
	nearVisit   = time.Hour        // a call through the public address
	nearTime    = 5 * time.Second
)

// nearby looks for the panel on this server.
type nearby struct {
	c    *Client
	node string
	host string // of the panel's public address
	now  func() time.Time
	log  *slog.Logger

	here    atomic.Pointer[string] // where the panel was found
	last    string                 // the same, kept for trying again
	lost    time.Time              // since when it does not answer there
	looked  time.Time
	visited time.Time
}

func newNearby(c *Client, cfg *Config, now func() time.Time, log *slog.Logger) *nearby {
	n := &nearby{c: c, node: cfg.NodeID, now: now, log: log}
	// An http address is this machine already, or a tunnel the owner made.
	if u, err := url.Parse(cfg.Panel); err == nil && u.Scheme == "https" {
		n.host = u.Hostname()
	}
	return n
}

// place is the panel's address on this server, "" when it is elsewhere.
func (n *nearby) place() string {
	if p := n.here.Load(); p != nil {
		return *p
	}
	return ""
}

func (n *nearby) run(ctx context.Context) {
	if n.host == "" {
		return
	}
	for ctx.Err() == nil {
		n.step(ctx)
		sleep(ctx, nearEvery)
	}
}

func (n *nearby) step(ctx context.Context) {
	now := n.now()
	if n.c.near.Load() != nil {
		if now.Sub(n.visited) >= nearVisit {
			n.visited = now
			_ = n.c.visit(ctx)
		}
		return
	}
	again := nearLook
	if n.last != "" {
		if n.lost.IsZero() {
			n.lost = now
			n.log.Warn("панель не отвечает напрямую, связь через её адрес", "local", n.last)
		}
		if n.try(ctx, n.last) {
			return
		}
		if now.Sub(n.lost) < nearForget {
			again = nearAgain
		} else {
			n.here.Store(nil)
		}
	}
	if !n.looked.IsZero() && now.Sub(n.looked) < again {
		return
	}
	n.looked = now
	for _, addr := range n.places(ctx) {
		if n.try(ctx, addr) {
			return
		}
	}
}

func (n *nearby) try(ctx context.Context, addr string) bool {
	if n.c.Near(ctx, n.node, addr) != nil {
		return false
	}
	n.log.Info("панель на этом же сервере, связь с ней напрямую", "local", addr)
	n.here.Store(&addr)
	n.last, n.lost = addr, time.Time{}
	return true
}

// places are the addresses on this server where the panel could answer. On a
// server that has nothing to do with the panel there are none.
func (n *nearby) places(ctx context.Context) []string {
	var out []string
	add := func(a string) {
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	if ownHost(ctx, n.host) {
		add(nearDefault)
	}
	if _, ok := lookPath("docker"); !ok || !dockerOK {
		return out
	}
	list, err := runCmd(ctx, 15*time.Second, "docker", "ps", "--format", "{{.Names}}|{{.Image}}|{{.Ports}}")
	if err != nil {
		return out
	}
	for _, line := range strings.Split(list, "\n") {
		f := strings.Split(strings.TrimSpace(line), "|")
		if len(f) != 3 || !containerNameRe.MatchString(f[0]) || !strings.Contains(f[0]+" "+f[1][strings.LastIndex(f[1], "/")+1:], "mrsmith") {
			continue
		}
		published, inside := dockerPorts(f[2])
		for _, p := range published {
			add("127.0.0.1:" + p)
		}
		if len(published) > 0 || len(inside) == 0 {
			continue
		}
		// Not published: the reverse proxy reaches it over a network of Docker.
		ips, err := runCmd(ctx, 15*time.Second, "docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}", f[0])
		if err != nil {
			continue
		}
		for _, v := range strings.Fields(ips) {
			if ip, err := netip.ParseAddr(v); err == nil && ip.IsPrivate() {
				for _, p := range inside {
					add(net.JoinHostPort(v, p))
				}
			}
		}
	}
	return out[:min(len(out), 8)]
}

// dockerPorts reads "127.0.0.1:8090->8080/tcp, 9000/tcp": the ports of this
// server that lead into the container, and those open in the container only.
func dockerPorts(v string) (published, inside []string) {
	for _, p := range strings.Split(v, ",") {
		p, tcp := strings.CutSuffix(strings.TrimSpace(p), "/tcp")
		from, _, out := strings.Cut(p, "->")
		host, port := "", from
		if out {
			i := strings.LastIndex(from, ":")
			if i < 0 {
				continue
			}
			host, port = from[:i], from[i+1:]
		}
		if n, err := strconv.Atoi(port); !tcp || err != nil || n < 1 || n > 65535 {
			continue
		}
		switch ip, err := netip.ParseAddr(strings.Trim(host, "[]")); {
		case !out:
			inside = append(inside, port)
		case err == nil && (ip.IsUnspecified() || ip.IsLoopback()) && !slices.Contains(published, port):
			published = append(published, port)
		}
	}
	return published, inside
}

// ownHost: a name leads to this very server; tests replace it.
var ownHost = func(ctx context.Context, host string) bool {
	ctx, cancel := context.WithTimeout(ctx, nearTime)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return false
	}
	own, _ := net.InterfaceAddrs()
	return slices.ContainsFunc(ips, func(ip netip.Addr) bool {
		return ip.Unmap().IsLoopback() || slices.ContainsFunc(own, func(a net.Addr) bool {
			n, ok := a.(*net.IPNet)
			return ok && n.IP.Equal(net.IP(ip.Unmap().AsSlice()))
		})
	})
}

// Near makes addr the way to the panel when the panel of this node is what
// answers there. The token is not shown before that is proved.
func (c *Client) Near(ctx context.Context, node, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, nearTime)
	defer cancel()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	nonce := hex.EncodeToString(raw)
	body, _ := json.Marshal(nodeproto.NearRequest{Node: node, Nonce: nonce})
	res, err := c.send(ctx, c.direct, "http://"+addr, "", http.MethodPost, nodeproto.PathNear, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var out nodeproto.NearResponse
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<10)).Decode(&out); err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK || !hmac.Equal([]byte(out.Proof), []byte(nodeproto.NearProof(nodeproto.SecretHash(c.Token), node, nonce))) {
		return errors.New("по этому адресу отвечает не панель")
	}
	c.near.Store(&addr)
	return nil
}

// visit calls the panel through its public address, for it to see where the
// node comes from.
func (c *Client) visit(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := c.send(ctx, c.http, c.Panel, c.Token, http.MethodPost, nodeproto.PathAddress, []byte("{}"))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
	return nil
}

// nearTransport connects to ports of this server only when root holds them,
// as Docker does: while the panel is down, a program without rights could sit
// on its port and wait for the token.
func nearTransport() *http.Transport {
	d := net.Dialer{Timeout: nearTime, KeepAlive: 30 * time.Second}
	return &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := d.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			if to, err := netip.ParseAddrPort(addr); err == nil && to.Addr().IsLoopback() {
				if uid := portOwner(to.Port()); uid != 0 {
					conn.Close()
					return nil, &net.OpError{Op: "dial", Net: network, Err: fmt.Errorf("порт %d держит программа без прав root (uid %d)", to.Port(), uid)}
				}
			}
			return conn, nil
		},
		ResponseHeaderTimeout: 60 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConns:          4,
		MaxIdleConnsPerHost:   4,
	}
}

// portOwner is the user whose program listens on a TCP port, 0 for root and
// when nothing does (Docker may lead the port into a container without a
// program of its own).
func portOwner(port uint16) int {
	for _, p := range []string{"proc/net/tcp", "proc/net/tcp6"} {
		f, err := os.Open(procRoot + p)
		if err != nil {
			continue
		}
		owner := 0
		sc := bufio.NewScanner(f)
		for owner == 0 && sc.Scan() {
			if local, _, state, ok := parseSocket(sc.Bytes()); ok && state == tcpListen && local.Port() == port {
				if w := strings.Fields(sc.Text()); len(w) > 7 {
					owner, _ = strconv.Atoi(w[7])
				}
			}
		}
		f.Close()
		if owner != 0 {
			return owner
		}
	}
	return 0
}
