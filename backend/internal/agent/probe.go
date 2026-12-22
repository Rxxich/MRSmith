package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/chacha20poly1305"

	"mrsmith/internal/nodeproto"
)

// The check of the server: how fast its processor encrypts, how fast the
// disk writes, how wide the channel is, how far the clients are and what
// the kernel ran out of. The tuning is fitted to these numbers. Nothing is
// installed for it: a general benchmark such as sysbench measures prime
// numbers, a proxy needs encryption and the network.

const (
	optProbe       = optStateDir + "/probe.json"
	optProbeBefore = optStateDir + "/probe-before.json"

	probeSite  = "speed.cloudflare.com"
	probeFlows = 4
	// Every direction runs this long at most; its beginning, while the
	// connections speed up, does not count.
	probeRun  = 5 * time.Second
	probeWarm = 1200 * time.Millisecond
)

func readProbe(path string) *nodeproto.Probe {
	raw, err := os.ReadFile(rooted(path))
	if err != nil {
		return nil
	}
	var p nodeproto.Probe
	if json.Unmarshal(raw, &p) != nil || p.At.IsZero() {
		return nil
	}
	return &p
}

func (a *Agent) probe(ctx context.Context, sp *nodeproto.ProbeSpec, st *stepper) error {
	if sp == nil {
		sp = &nodeproto.ProbeSpec{}
	}
	var steps [][2]string
	if !sp.Only {
		steps = append(steps, [][2]string{{"cpu", "Процессор: скорость шифрования"}, {"disk", "Диск"}, {"kernel", "Счётчики ядра"}, {"clients", "Соединения клиентов"}}...)
		if sp.Network {
			steps = append(steps, [2]string{"net", "Канал до Cloudflare"})
		}
		steps = append(steps, [2]string{"plan", "Подбор настроек"})
	}
	if sp.Sites {
		steps = append(steps, [2]string{"sites", "Как открываются сайты"}, [2]string{"speeds", "Скорость до Google, Netflix, Европы и США"})
	}
	if sp.Region {
		steps = append(steps, [2]string{"region", "Какой страной считают адрес"})
	}
	st.plan(steps...)
	if !sp.Only {
		if err := a.probeServer(ctx, sp, st); err != nil {
			return err
		}
	}
	if sp.Sites {
		var c *nodeproto.SitesCheck
		_ = st.do("sites", func() (string, error) {
			c = checkSites(ctx, a.now().UTC())
			down, refused := 0, 0
			for _, s := range c.Sites {
				switch s.State {
				case nodeproto.SiteDown:
					down++
				case nodeproto.SiteRefused:
					refused++
				}
			}
			return fmt.Sprintf("открылись %d из %d, отказали %d, недоступны %d", len(c.Sites)-down-refused, len(c.Sites), refused, down), saveJSON(optSites, c)
		})
		if err := st.do("speeds", func() (string, error) {
			c.Speeds = checkSpeeds(ctx, 4*time.Second, time.Second)
			return "", saveJSON(optSites, c)
		}); err != nil {
			return err
		}
	}
	if sp.Region {
		return st.do("region", func() (string, error) {
			r := checkRegion(ctx, a.now().UTC())
			if r.IPv4 == "" && r.IPv6 == "" {
				return "", errors.New("нет связи с cloudflare.com")
			}
			return "", saveJSON(optRegion, r)
		})
	}
	return nil
}

func saveJSON(path string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return putFile(path, raw, 0o600)
}

// probeServer measures the server itself.
func (a *Agent) probeServer(ctx context.Context, sp *nodeproto.ProbeSpec, st *stepper) error {
	p := &nodeproto.Probe{At: a.now().UTC(), Optimized: exists(rooted(optSysctl))}
	p.Congestion, _ = sysctlGet("net.ipv4.tcp_congestion_control")

	_ = st.do("cpu", func() (string, error) {
		p.CPU = probeCPU(ctx, 700*time.Millisecond)
		return fmt.Sprintf("AES %s на ядро, %s на всех", gbit(p.CPU.AESCore), gbit(p.CPU.AESAll)), nil
	})
	// One failed measurement does not spoil the others.
	_ = st.do("disk", func() (string, error) {
		d, err := probeDisk(ctx)
		if err != nil {
			return "не измерен: " + err.Error(), errSkip
		}
		p.Disk = d
		return fmt.Sprintf("запись %.0f МБ/с, надёжная запись %.1f мс", d.WriteBps/1e6, d.SyncMs), nil
	})
	_ = st.do("kernel", func() (string, error) {
		p.Kernel = probeKernel(sp.ConntrackPeak)
		return "", nil
	})
	_ = st.do("clients", func() (string, error) {
		p.Clients = probeClients(ctx)
		if p.Clients == nil {
			return "сейчас никто не подключён", errSkip
		}
		return fmt.Sprintf("%d, задержка %.0f мс, повторов %.2f%%", p.Clients.Conns, p.Clients.RTTMs, p.Clients.Retrans), nil
	})
	if sp.Network {
		_ = st.do("net", func() (string, error) {
			p.Net = probeNet(ctx, probeSite, probeRun, probeWarm)
			if p.Net.Error != "" {
				return "не измерен: " + p.Net.Error, errSkip
			}
			return fmt.Sprintf("приём %s, отдача %s", gbit(p.Net.Down), gbit(p.Net.Up)), nil
		})
	} else if old := readProbe(optProbe); old != nil {
		p.Net = old.Net // the channel of the last check still says something
	}
	return st.do("plan", func() (string, error) {
		raw, err := json.Marshal(p)
		if err != nil {
			return "", err
		}
		if !p.Optimized {
			if err := putFile(optProbeBefore, raw, 0o600); err != nil {
				return "", err
			}
		}
		if err := putFile(optProbe, raw, 0o600); err != nil {
			return "", err
		}
		return "", nil
	})
}

func gbit(bps float64) string {
	if bps >= 1e9 {
		return fmt.Sprintf("%.1f Гбит/с", bps/1e9)
	}
	return fmt.Sprintf("%.0f Мбит/с", bps/1e6)
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// ---- processor ----------------------------------------------------------------

// probeCPU seals records of the size TLS sends, with the same library Xray
// uses.
func probeCPU(ctx context.Context, each time.Duration) *nodeproto.ProbeCPU {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	run := func(workers int, mk func() cipher.AEAD) float64 {
		var total atomic.Int64
		var wg sync.WaitGroup
		began := time.Now()
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				aead := mk()
				buf := make([]byte, 16<<10, 16<<10+aead.Overhead())
				nonce := make([]byte, aead.NonceSize())
				for time.Since(began) < each && ctx.Err() == nil {
					for range 16 {
						aead.Seal(buf[:0], nonce, buf[:16<<10], nil)
					}
					total.Add(16 * 16 << 10)
				}
			}()
		}
		wg.Wait()
		return math.Round(float64(total.Load()) * 8 / time.Since(began).Seconds())
	}
	gcm := func() cipher.AEAD {
		b, _ := aes.NewCipher(key[:16])
		g, _ := cipher.NewGCM(b)
		return g
	}
	before, _ := parseStat(bytes.NewReader(readProc("/proc/stat")))
	out := &nodeproto.ProbeCPU{AESCore: run(1, gcm)}
	out.AESAll = out.AESCore
	if n := runtime.NumCPU(); n > 1 {
		out.AESAll = run(n, gcm)
	}
	out.ChaCha = run(1, func() cipher.AEAD { c, _ := chacha20poly1305.New(key); return c })
	after, _ := parseStat(bytes.NewReader(readProc("/proc/stat")))
	if d := after.total - before.total; after.total > before.total {
		out.Steal = round1(float64(after.parts[7]-before.parts[7]) / float64(d) * 100)
	}
	return out
}

// ---- disk ---------------------------------------------------------------------

const probeDiskSize = 64 << 20

func probeDisk(ctx context.Context) (*nodeproto.ProbeDisk, error) {
	dir := rooted(optStateDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if total, used := diskUsage(dir); total > 0 && total-used < 4*probeDiskSize {
		return nil, errors.New("на диске мало места")
	}
	f, err := os.CreateTemp(dir, "probe-*.tmp")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	block := make([]byte, 1<<20)
	_, _ = rand.Read(block)
	out := &nodeproto.ProbeDisk{}
	began := time.Now()
	n := 0
	for n < probeDiskSize && time.Since(began) < 3*time.Second && ctx.Err() == nil {
		w, err := f.Write(block)
		if err != nil {
			return nil, err
		}
		n += w
	}
	if err := f.Sync(); err != nil {
		return nil, err
	}
	out.WriteBps = math.Round(float64(n) / time.Since(began).Seconds())
	var took []time.Duration
	for i := 0; i < 40 && time.Since(began) < 6*time.Second && ctx.Err() == nil; i++ {
		t := time.Now()
		if _, err := f.WriteAt(block[:4096], int64(i)*4096); err != nil {
			return nil, err
		}
		if err := f.Sync(); err != nil {
			return nil, err
		}
		took = append(took, time.Since(t))
	}
	if len(took) > 0 {
		slices.Sort(took)
		out.SyncMs = round2(float64(took[len(took)/2].Microseconds()) / 1000)
	}
	return out, nil
}

// ---- kernel -------------------------------------------------------------------

func probeKernel(peak int) *nodeproto.ProbeKernel {
	k := &nodeproto.ProbeKernel{ConntrackPeak: peak}
	if f := strings.Fields(string(readProc("/proc/uptime"))); len(f) > 0 {
		v, _ := strconv.ParseFloat(f[0], 64)
		k.Uptime = int64(v)
	}
	ext := parseProtoTable(bytes.NewReader(readProc("/proc/net/netstat")))["TcpExt"]
	k.ListenDrops, k.MemPressure = ext["ListenOverflows"], ext["TCPMemoryPressures"]
	tcp := parseProtoTable(bytes.NewReader(readProc("/proc/net/snmp")))["Tcp"]
	if out := tcp["OutSegs"]; out > 0 {
		k.Retrans = round2(float64(tcp["RetransSegs"]) / float64(out) * 100)
	}
	for _, row := range hexTable(readProc("/proc/net/softnet_stat")) {
		if len(row) > 2 {
			k.SoftnetDrops += row[1]
			k.Squeezed += row[2]
		}
	}
	k.ConntrackDrops = conntrackDrops(readProc("/proc/net/stat/nf_conntrack"))
	k.ConntrackPeak = max(peak, int(readUint("/proc/sys/net/netfilter/nf_conntrack_count")))
	return k
}

func hexTable(raw []byte) [][]int64 {
	var out [][]int64
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		var row []int64
		for _, f := range strings.Fields(sc.Text()) {
			n, _ := strconv.ParseInt(f, 16, 64)
			row = append(row, n)
		}
		out = append(out, row)
	}
	return out
}

// conntrackDrops sums the "drop" column: a connection that found the table
// full and nothing to push out.
func conntrackDrops(raw []byte) int64 {
	head, rest, ok := bytes.Cut(raw, []byte("\n"))
	if !ok {
		return 0
	}
	col := slices.Index(strings.Fields(string(head)), "drop")
	if col < 0 {
		return 0
	}
	n := int64(0)
	for _, row := range hexTable(rest) {
		if col < len(row) {
			n += row[col]
		}
	}
	return n
}

// ---- clients ------------------------------------------------------------------

// probeClients looks at the connections clients have open now.
func probeClients(ctx context.Context) *nodeproto.ProbeClients {
	out, err := runCmd(ctx, 20*time.Second, "ss", "-tinHO", "state", "established")
	if err != nil {
		return nil
	}
	listen := map[int]bool{}
	for _, p := range listenPorts() {
		listen[p] = true
	}
	return parseClients(out, listen)
}

// listenPorts are the TCP ports something on this server answers on.
func listenPorts() []int {
	var out []int
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		sc := bufio.NewScanner(bytes.NewReader(readProc(f)))
		sc.Scan()
		for sc.Scan() {
			fl := strings.Fields(sc.Text())
			if len(fl) < 4 || fl[3] != "0A" {
				continue
			}
			if _, port, ok := strings.Cut(fl[1], ":"); ok {
				if n, err := strconv.ParseUint(port, 16, 16); err == nil {
					out = append(out, int(n))
				}
			}
		}
	}
	return out
}

// publicPeer tells whether an address is somewhere on the internet.
func publicPeer(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsGlobalUnicast() && !a.IsPrivate() && !cgnat.Contains(a)
}

func parseClients(ss string, listen map[int]bool) *nodeproto.ProbeClients {
	var rtts []float64
	var sent, again, busy, limited float64
	for _, line := range strings.Split(ss, "\n") {
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		local, err1 := netip.ParseAddrPort(dropZone(f[2]))
		peer, err2 := netip.ParseAddrPort(dropZone(f[3]))
		if err1 != nil || err2 != nil || !listen[int(local.Port())] || local.Port() == 22 || !publicPeer(peer.Addr()) {
			continue
		}
		var s, r, rtt float64
		for _, kv := range f[4:] {
			k, v, ok := strings.Cut(kv, ":")
			if !ok {
				continue
			}
			switch k {
			case "rtt":
				v, _, _ = strings.Cut(v, "/")
				rtt, _ = strconv.ParseFloat(v, 64)
			case "bytes_sent":
				s, _ = strconv.ParseFloat(v, 64)
			case "bytes_retrans":
				r, _ = strconv.ParseFloat(v, 64)
			case "busy":
				n, _ := strconv.ParseFloat(strings.TrimSuffix(v, "ms"), 64)
				busy += n
			case "sndbuf_limited":
				v, _, _ = strings.Cut(v, "ms")
				n, _ := strconv.ParseFloat(v, 64)
				limited += n
			}
		}
		if rtt <= 0 {
			continue
		}
		rtts = append(rtts, rtt)
		sent += s
		again += r
	}
	if len(rtts) == 0 {
		return nil
	}
	slices.Sort(rtts)
	c := &nodeproto.ProbeClients{Conns: len(rtts), RTTMs: round1(rtts[len(rtts)/2]), RTT90Ms: round1(rtts[len(rtts)*9/10])}
	if sent > 0 {
		c.Retrans = round2(again / sent * 100)
	}
	if busy > 0 {
		c.SndLimited = round1(limited / busy * 100)
	}
	return c
}

// dropZone turns "[fe80::1%eth0]:443" and "[::ffff:1.2.3.4]:443" into
// something ParseAddrPort takes.
func dropZone(s string) string {
	if i := strings.IndexByte(s, '%'); i > 0 {
		if j := strings.IndexAny(s[i:], "]:"); j > 0 {
			return s[:i] + s[i+j:]
		}
	}
	return s
}

// ---- channel ------------------------------------------------------------------

// probeNet measures the channel over HTTPS with several connections.
func probeNet(ctx context.Context, site string, run, warm time.Duration) *nodeproto.ProbeNet {
	out := &nodeproto.ProbeNet{}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for range 4 {
		t := time.Now()
		c, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(site, "443"))
		if err != nil {
			out.Error = "нет связи с " + site
			return out
		}
		ms := round1(float64(time.Since(t).Microseconds()) / 1000)
		c.Close()
		if out.RTTMs == 0 || ms < out.RTTMs {
			out.RTTMs = ms
		}
	}
	base := "https://" + site
	var capped bool
	var err error
	if out.Down, capped, err = flow(ctx, run, warm, nodeproto.ProbeTraffic/2, probeFlows, func(ctx context.Context, c *http.Client, n *atomic.Int64) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/__down?bytes=25000000", nil)
		if err != nil {
			return err
		}
		res, err := c.Do(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return fmt.Errorf("%s ответил %d", site, res.StatusCode)
		}
		_, err = io.Copy(io.Discard, &countReader{r: res.Body, n: n})
		return err
	}); err != nil {
		out.Error = clipLine(err.Error())
		return out
	}
	out.Capped = capped
	if out.Up, capped, err = flow(ctx, run, warm, nodeproto.ProbeTraffic/2, probeFlows, func(ctx context.Context, c *http.Client, n *atomic.Int64) error {
		const size = 25_000_000
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/__up", &countReader{r: io.LimitReader(zeros{}, size), n: n})
		if err != nil {
			return err
		}
		req.ContentLength = size
		req.Header.Set("Content-Type", "application/octet-stream")
		res, err := c.Do(req)
		if err != nil {
			return err
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return fmt.Errorf("%s ответил %d", site, res.StatusCode)
		}
		return nil
	}); err != nil {
		out.Error = clipLine(err.Error())
		return out
	}
	out.Capped = out.Capped || capped
	return out
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { return len(p), nil }

type countReader struct {
	r io.Reader
	n *atomic.Int64
}

func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// flow repeats a transfer on several connections and returns the speed in
// bits a second after the warm-up. capped: the traffic limit came so early
// that the connections may not have reached their speed.
func flow(ctx context.Context, run, warm time.Duration, limit int64, flows int, one func(context.Context, *http.Client, *atomic.Int64) error) (bps float64, capped bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, run)
	defer cancel()
	var n atomic.Int64
	var wg sync.WaitGroup
	var failed atomic.Pointer[error]
	for range flows {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// A client of its own: HTTP/1.1 and one TCP connection.
			tr := probeTransport()
			defer tr.CloseIdleConnections()
			c := &http.Client{Transport: tr}
			for ctx.Err() == nil {
				if err := one(ctx, c, &n); err != nil && ctx.Err() == nil {
					failed.Store(&err)
					return
				}
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	began := time.Now()
	from, at := began, int64(0)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for loop := true; loop; {
		select {
		case <-done:
			loop = false
		case <-tick.C:
			if from == began && time.Since(began) >= warm {
				from, at = time.Now(), n.Load()
			}
			if n.Load() >= limit {
				capped, loop = time.Since(began) < warm+time.Second, false
			}
		}
	}
	got, took := n.Load(), time.Since(from).Seconds()
	cancel()
	<-done
	if e := failed.Load(); e != nil && got == 0 {
		return 0, false, *e
	}
	// A channel so fast that the limit came during the warm-up.
	if took < 0.3 {
		at, took = 0, time.Since(began).Seconds()
	}
	return math.Round(float64(got-at) * 8 / took), capped, nil
}

// probeTransport is replaced by tests.
var probeTransport = func() *http.Transport {
	return &http.Transport{Proxy: nil, TLSHandshakeTimeout: 8 * time.Second, MaxConnsPerHost: 1, DisableCompression: true}
}

func clipLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > 200 {
		s = s[:200]
	}
	return strings.ToValidUTF8(s, "")
}

// probeLeftovers removes test files of a check that was cut short.
func probeLeftovers() {
	m, _ := filepath.Glob(filepath.Join(rooted(optStateDir), "probe-*.tmp"))
	for _, f := range m {
		_ = os.Remove(f)
	}
}
