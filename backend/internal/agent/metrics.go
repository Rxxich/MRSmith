package agent

import (
	"bufio"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// The parsers below read /proc formats. They take readers so the tests run
// on any OS.

type cpuTimes struct{ busy, total uint64 }

// cpuStat is the "cpu" line split into its fields (user, nice, system,
// idle, iowait, irq, softirq, steal) and the same for each core.
type cpuStat struct {
	cpuTimes
	parts [8]uint64
	cores []cpuTimes
}

// cpuLine reads one "cpuN" line; guest time is already counted in user time.
func cpuLine(f []string) (cpuTimes, [8]uint64) {
	var c cpuTimes
	var parts [8]uint64
	var idle uint64
	for i, v := range f {
		if i >= 8 {
			break
		}
		n, _ := strconv.ParseUint(v, 10, 64)
		parts[i] = n
		c.total += n
		if i == 3 || i == 4 { // idle, iowait
			idle += n
		}
	}
	c.busy = c.total - idle
	return c, parts
}

// parseStat reads the cpu lines and btime of /proc/stat.
func parseStat(r io.Reader) (cpuStat, time.Time) {
	var c cpuStat
	var boot time.Time
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 {
			continue
		}
		switch {
		case f[0] == "cpu":
			c.cpuTimes, c.parts = cpuLine(f[1:])
		case strings.HasPrefix(f[0], "cpu"):
			if len(c.cores) < maxCores {
				t, _ := cpuLine(f[1:])
				c.cores = append(c.cores, t)
			}
		case f[0] == "btime":
			if len(f) > 1 {
				if n, err := strconv.ParseInt(f[1], 10, 64); err == nil {
					boot = time.Unix(n, 0).UTC()
				}
			}
		}
	}
	return c, boot
}

// maxCores bounds the per-core figures of one sample.
const maxCores = 64

// parseCPUInfo returns the CPU model and the number of physical cores.
func parseCPUInfo(r io.Reader) (model string, cores int) {
	seen := map[string]bool{}
	phys := ""
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "model name", "Model", "cpu model":
			if model == "" {
				model = strings.Join(strings.Fields(v), " ")
			}
		case "physical id":
			phys = v
		case "core id":
			seen[phys+"/"+v] = true
		}
	}
	return model, len(seen)
}

// parseMeminfo returns /proc/meminfo values in bytes.
func parseMeminfo(r io.Reader) map[string]uint64 {
	out := map[string]uint64{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		f := strings.Fields(v)
		if len(f) == 0 {
			continue
		}
		n, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			continue
		}
		if len(f) > 1 && f[1] == "kB" {
			n <<= 10
		}
		out[k] = n
	}
	return out
}

func parseLoadavg(r io.Reader) [3]float64 {
	var out [3]float64
	b, _ := io.ReadAll(io.LimitReader(r, 4096))
	f := strings.Fields(string(b))
	for i := 0; i < 3 && i < len(f); i++ {
		out[i], _ = strconv.ParseFloat(f[i], 64)
	}
	return out
}

type netCounters struct{ rxBytes, rxPackets, txBytes, txPackets uint64 }

// virtualIface tells interfaces whose traffic is already counted on the
// physical one (containers, bridges, tunnels).
func virtualIface(name string) bool {
	if name == "lo" {
		return true
	}
	for _, p := range []string{"docker", "veth", "br-", "virbr", "cni", "flannel", "tun", "tap", "wg", "tailscale", "zt", "ifb"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// maxIfaces bounds the per-interface figures of one sample.
const maxIfaces = 8

// parseIfaces reads /proc/net/dev for the physical interfaces.
func parseIfaces(r io.Reader) map[string]netCounters {
	out := map[string]netCounters{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if virtualIface(name) || len(out) >= maxIfaces {
			continue
		}
		f := strings.Fields(rest)
		if len(f) < 10 {
			continue
		}
		num := func(i int) uint64 { n, _ := strconv.ParseUint(f[i], 10, 64); return n }
		out[name] = netCounters{rxBytes: num(0), rxPackets: num(1), txBytes: num(8), txPackets: num(9)}
	}
	return out
}

// ownTraffic leaves the interfaces whose traffic is counted nowhere else. A
// bond, a VLAN, a bridge or a tunnel carries what a network card has counted
// already. A container has no cards: there all but the stacked ones stay.
func ownTraffic(m map[string]netCounters) map[string]netCounters {
	cards, rest := map[string]netCounters{}, map[string]netCounters{}
	for name, c := range m {
		dir := procRoot + "sys/class/net/" + name
		if lower, _ := filepath.Glob(dir + "/lower_*"); len(lower) > 0 {
			continue
		}
		rest[name] = c
		if exists(dir + "/device") {
			cards[name] = c
		}
	}
	if len(cards) > 0 {
		return cards
	}
	return rest
}

// parseNetDev sums /proc/net/dev over the physical interfaces.
func parseNetDev(r io.Reader) netCounters {
	return sumIfaces(parseIfaces(r))
}

func sumIfaces(m map[string]netCounters) netCounters {
	var c netCounters
	for _, n := range m {
		c.rxBytes += n.rxBytes
		c.rxPackets += n.rxPackets
		c.txBytes += n.txBytes
		c.txPackets += n.txPackets
	}
	return c
}

type diskCounters struct{ read, written uint64 } // bytes

// parseDiskstats sums the bytes read and written by whole disks; isDisk
// tells them from partitions and stacked devices, which would count twice.
func parseDiskstats(r io.Reader, isDisk func(string) bool) diskCounters {
	var c diskCounters
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 10 || !isDisk(f[2]) {
			continue
		}
		rd, _ := strconv.ParseUint(f[5], 10, 64)
		wr, _ := strconv.ParseUint(f[9], 10, 64)
		c.read += rd * 512
		c.written += wr * 512
	}
	return c
}

// physicalDisk: a whole disk, not a partition, loop, RAM, LVM or RAID device.
func physicalDisk(name string) bool {
	for _, p := range []string{"loop", "ram", "zram", "dm-", "md", "sr", "fd", "nbd"} {
		if strings.HasPrefix(name, p) {
			return false
		}
	}
	_, err := os.Stat(procRoot + "sys/block/" + name)
	return err == nil
}

// parseProtoTable reads the paired header/value lines of /proc/net/snmp
// and /proc/net/netstat: "Tcp: a b c" then "Tcp: 1 2 3".
func parseProtoTable(r io.Reader) map[string]map[string]int64 {
	out := map[string]map[string]int64{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var head []string
	var headProto string
	for sc.Scan() {
		proto, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if proto != headProto || head == nil {
			head, headProto = f, proto
			continue
		}
		m := out[proto]
		if m == nil {
			m = map[string]int64{}
			out[proto] = m
		}
		for i, k := range head {
			if i < len(f) {
				m[k], _ = strconv.ParseInt(f[i], 10, 64)
			}
		}
		head, headProto = nil, ""
	}
	return out
}

// parseOSRelease returns PRETTY_NAME from /etc/os-release.
func parseOSRelease(r io.Reader) string {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "PRETTY_NAME="); ok {
			return strings.Trim(v, `"'`)
		}
	}
	return ""
}

// counters are the raw totals of one moment; rates come from two of them.
type counters struct {
	at          time.Time
	cpu         cpuStat
	net         netCounters
	ifaces      map[string]netCounters
	disk        diskCounters
	synCookies  int64
	listenDrops int64
	accepted    uint64 // TCP connections from outside
	udpIn       uint64
	udpClosed   uint64
}

// rate returns the change per second, or 0 when a counter went back
// (an interface was reset, the server rebooted).
func rate(now, prev uint64, d float64) float64 {
	if now < prev || d <= 0 {
		return 0
	}
	return float64(now-prev) / d
}

// derive fills the rates of m from two snapshots.
func derive(m *nodeproto.Metrics, cur, prev counters) {
	d := cur.at.Sub(prev.at).Seconds()
	if prev.at.IsZero() || d <= 0 {
		return
	}
	if dt := cur.cpu.total - prev.cpu.total; cur.cpu.total > prev.cpu.total && cur.cpu.busy >= prev.cpu.busy {
		m.CPU = round1(float64(cur.cpu.busy-prev.cpu.busy) / float64(dt) * 100)
		share := func(i int) float64 {
			if cur.cpu.parts[i] < prev.cpu.parts[i] {
				return 0
			}
			return round1(float64(cur.cpu.parts[i]-prev.cpu.parts[i]) / float64(dt) * 100)
		}
		m.CPUParts = &nodeproto.CPUParts{User: share(0), Nice: share(1), System: share(2), IOWait: share(4), IRQ: round1(share(5) + share(6)), Steal: share(7)}
	}
	if len(cur.cpu.cores) == len(prev.cpu.cores) && len(cur.cpu.cores) > 0 {
		m.Cores = make([]float64, len(cur.cpu.cores))
		for i, c := range cur.cpu.cores {
			p := prev.cpu.cores[i]
			if c.total > p.total && c.busy >= p.busy {
				m.Cores[i] = round1(float64(c.busy-p.busy) / float64(c.total-p.total) * 100)
			}
		}
	}
	for name, c := range cur.ifaces {
		p, ok := prev.ifaces[name]
		if !ok {
			continue
		}
		if m.Ifaces == nil {
			m.Ifaces = map[string]nodeproto.IfaceRate{}
		}
		m.Ifaces[name] = nodeproto.IfaceRate{Rx: math.Round(rate(c.rxBytes, p.rxBytes, d)), Tx: math.Round(rate(c.txBytes, p.txBytes, d))}
	}
	m.DiskRead = math.Round(rate(cur.disk.read, prev.disk.read, d))
	m.DiskWrite = math.Round(rate(cur.disk.written, prev.disk.written, d))
	m.RxBps = math.Round(rate(cur.net.rxBytes, prev.net.rxBytes, d))
	m.TxBps = math.Round(rate(cur.net.txBytes, prev.net.txBytes, d))
	m.RxPps = math.Round(rate(cur.net.rxPackets, prev.net.rxPackets, d))
	m.TxPps = math.Round(rate(cur.net.txPackets, prev.net.txPackets, d))
	if cur.synCookies >= prev.synCookies {
		m.SynCookies = round1(float64(cur.synCookies-prev.synCookies) / d)
	}
	if cur.listenDrops >= prev.listenDrops {
		m.ListenDrops = round1(float64(cur.listenDrops-prev.listenDrops) / d)
	}
	m.NewConns = round1(rate(cur.accepted, prev.accepted, d))
	m.UDPIn = round1(rate(cur.udpIn, prev.udpIn, d))
	m.UDPClosed = round1(rate(cur.udpClosed, prev.udpClosed, d))
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// sampleOf is derive for tests and callers that only need the rates.
func sampleOf(cur, prev counters) nodeproto.Metrics {
	var m nodeproto.Metrics
	derive(&m, cur, prev)
	return m
}
