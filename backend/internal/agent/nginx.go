package agent

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// The node's nginx (installed by the agent) counts its requests on a unix
// socket (stub_status): requests a second show an HTTP flood that nftables
// cannot see on kept-alive connections, without reading a single log line.
const nginxStatusSock = "/dev/shm/mrsmith-nginx-status.sock"

type nginxCounter struct {
	prev uint64
	at   time.Time
	ok   bool
}

// sample returns requests a second since the last call and the open
// connections (nil without the socket).
func (c *nginxCounter) sample(ctx context.Context, now time.Time) *nodeproto.HTTPStats {
	if !exists(rooted(nginxStatusSock)) {
		c.ok = false
		return nil
	}
	// One connection a question: kept open, they pile up and nginx counts them.
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", rooted(nginxStatusSock))
		},
	}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://nginx/status", nil)
	resp, err := client.Do(req)
	if err != nil {
		c.ok = false
		return nil
	}
	defer resp.Body.Close()
	active, total, ok := parseStubStatus(io.LimitReader(resp.Body, 4096))
	if !ok {
		c.ok = false
		return nil
	}
	st := &nodeproto.HTTPStats{Conns: max(active, 1) - 1} // without this very question
	// A restarted nginx counts from zero: that sample has no rate.
	if c.ok && total >= c.prev {
		if dt := now.Sub(c.at).Seconds(); dt > 0 {
			st.Req = round1(float64(total-c.prev) / dt)
		}
	}
	c.prev, c.at, c.ok = total, now, true
	return st
}

// parseStubStatus reads "Active connections: N" and the requests counter
// (the third number under "server accepts handled requests").
func parseStubStatus(r io.Reader) (active, requests uint64, ok bool) {
	sc := bufio.NewScanner(r)
	next := false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "Active connections:"):
			active, _ = strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(line, "Active connections:")), 10, 64)
		case strings.HasPrefix(line, "server accepts handled requests"):
			next = true
		case next:
			f := strings.Fields(line)
			if len(f) == 3 {
				if n, err := strconv.ParseUint(f[2], 10, 64); err == nil {
					requests, ok = n, true
				}
			}
			next = false
		}
	}
	return active, requests, ok
}
