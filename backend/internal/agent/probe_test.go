package agent

import (
	"context"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func TestParseClients(t *testing.T) {
	ss := `0 0 203.0.113.5:443 178.176.72.10:50001 bbr wscale:7,7 rto:264 rtt:60.5/3.2 ato:40 mss:1348 cwnd:80 bytes_sent:1000000 bytes_retrans:10000 bytes_acked:990000 busy:1000ms sndbuf_limited:100ms(10.0%) minrtt:58
0 0 [::ffff:203.0.113.5]:443 [::ffff:95.24.10.3]:50002 bbr rtt:30/1 bytes_sent:1000000 busy:1000ms
0 0 [2a01:4f8::1]:443 [2a00:1fa0::7]:50003 cubic rtt:90.1/1 bytes_sent:2000000 bytes_retrans:2000
0 0 203.0.113.5:22 178.176.72.10:50004 bbr rtt:900/1 bytes_sent:5
0 0 203.0.113.5:41000 149.154.167.41:443 bbr rtt:2/1 bytes_sent:500000000
0 0 127.0.0.1:443 127.0.0.1:50005 bbr rtt:0.1/1 bytes_sent:500000000
0 0 10.0.0.1%eth0:443 10.0.0.2:50006 bbr rtt:0.1/1 bytes_sent:500000000
garbage`
	c := parseClients(ss, map[int]bool{443: true, 22: true})
	if c == nil || c.Conns != 3 || c.RTTMs != 60.5 || c.RTT90Ms != 90.1 || c.Retrans != 0.3 || c.SndLimited != 5 {
		t.Fatalf("clients: %+v", c)
	}
	if parseClients("", nil) != nil {
		t.Fatal("nobody connected must give nothing")
	}
}

func TestConntrackDrops(t *testing.T) {
	raw := "entries  clashres found new invalid ignore delete chainlength insert insert_failed drop early_drop\n" +
		"00000066  00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000001 0000000a 00000000\n" +
		"00000066  00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000000 00000001 00000010 00000000\n"
	if n := conntrackDrops([]byte(raw)); n != 26 {
		t.Fatalf("drops: %d", n)
	}
	if conntrackDrops(nil) != 0 {
		t.Fatal("no file")
	}
}

func TestProbeNet(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/__up" {
			_, _ = io.Copy(io.Discard, r.Body)
			return
		}
		_, _ = io.CopyN(w, zeros{}, 1<<20)
		time.Sleep(20 * time.Millisecond)
	}))
	defer srv.Close()
	old := probeTransport
	probeTransport = func() *http.Transport {
		return &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, MaxConnsPerHost: 1}
	}
	defer func() { probeTransport = old }()
	bps, _, err := flow(context.Background(), 600*time.Millisecond, 150*time.Millisecond, 1<<40, probeFlows, func(ctx context.Context, c *http.Client, n *atomic.Int64) error {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/__down", nil)
		res, err := c.Do(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		_, err = io.Copy(io.Discard, &countReader{r: res.Body, n: n})
		return err
	})
	// Four connections with a megabyte every 20+ ms: at most 1.6 Gbit/s.
	if err != nil || bps < 1e8 || bps > 1.8e9 {
		t.Fatalf("down: %.0f %v", bps, err)
	}
	_, capped, _ := flow(context.Background(), 5*time.Second, 100*time.Millisecond, 8<<20, probeFlows, func(ctx context.Context, c *http.Client, n *atomic.Int64) error {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/__up", &countReader{r: io.LimitReader(zeros{}, 1<<20), n: n})
		res, err := c.Do(req)
		if err == nil {
			res.Body.Close()
		}
		return err
	})
	if !capped {
		t.Fatal("the traffic limit did not stop the test")
	}
}

func TestProbeCPUAndDisk(t *testing.T) {
	setupCS(t)
	c := probeCPU(context.Background(), 30*time.Millisecond)
	if c.AESCore < 1e7 || c.AESAll < c.AESCore/2 || c.ChaCha < 1e7 {
		t.Fatalf("cpu: %+v", c)
	}
	d, err := probeDisk(context.Background())
	// a /tmp in memory syncs at once
	if err != nil || d.WriteBps < 1e5 || d.SyncMs < 0 {
		t.Fatalf("disk: %+v %v", d, err)
	}
}

func TestTailor(t *testing.T) {
	plan := func(pr *nodeproto.Probe) nodeproto.OptimizePlan {
		p := nodeproto.PlanFor(967, 0, 1, 1, false)
		p.Tailor(pr)
		return p
	}
	if p := plan(nil); p.SockMax != 16<<20 || len(p.Notes) != 0 || p.Budget != 600 {
		t.Fatalf("without a check: %+v", p)
	}
	// a small channel with near clients needs little
	p := plan(&nodeproto.Probe{Net: &nodeproto.ProbeNet{Up: 1e8, Down: 1e8}, Clients: &nodeproto.ProbeClients{Conns: 50, RTTMs: 30, RTT90Ms: 60}})
	if p.SockMax != 8<<20 || len(p.Notes) != 1 || !strings.Contains(p.Notes[0].Why, "60 мс") {
		t.Fatalf("small: %+v", p)
	}
	// a wide one is held by the RAM
	p = plan(&nodeproto.Probe{Net: &nodeproto.ProbeNet{Up: 2e9, Down: 2e9}, Clients: &nodeproto.ProbeClients{Conns: 50, RTTMs: 90, RTT90Ms: 150}})
	if p.SockMax != 32<<20 {
		t.Fatalf("wide: %+v", p)
	}
	// what the kernel ran out of
	p = plan(&nodeproto.Probe{Kernel: &nodeproto.ProbeKernel{Uptime: 86400, MemPressure: 3, SoftnetDrops: 10, Squeezed: 5000, ConntrackPeak: 400000}})
	base := plan(nil)
	if p.TCPMem == "" || p.Backlog != base.Backlog*2 || p.Budget != 1200 || p.Conntrack <= base.Conntrack || p.SockMax != base.SockMax {
		t.Fatalf("counters: %+v", p)
	}
	conf := renderSysctl(p, "bbr", nil)
	if !strings.Contains(conf, "net.ipv4.tcp_mem = "+p.TCPMem+"\n") || !strings.Contains(conf, "netdev_budget = 1200\n") {
		t.Fatal(conf)
	}
}
