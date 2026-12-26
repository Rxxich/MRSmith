package agent

import (
	"bytes"
	"net"
	"net/netip"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
	"mrsmith/internal/version"
)

// procRoot lets tests point the collector at a fake /proc.
var procRoot = "/"

func readProc(path string) []byte {
	b, err := os.ReadFile(procRoot + strings.TrimPrefix(path, "/"))
	if err != nil {
		return nil
	}
	return b
}

func readUint(path string) uint64 {
	n, _ := strconv.ParseUint(strings.TrimSpace(string(readProc(path))), 10, 64)
	return n
}

// parsePairs reads "name value" lines, as in /proc/net/snmp6.
func parsePairs(b []byte) map[string]int64 {
	out := map[string]int64{}
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) == 2 {
			out[f[0]], _ = strconv.ParseInt(f[1], 10, 64)
		}
	}
	return out
}

// Collector takes samples; it keeps the previous counters for rates.
type Collector struct {
	prev counters
	Mode string
}

func (c *Collector) snapshot(now time.Time) counters {
	cpu, _ := parseStat(bytes.NewReader(readProc("/proc/stat")))
	ifaces := ownTraffic(parseIfaces(bytes.NewReader(readProc("/proc/net/dev"))))
	cur := counters{at: now, cpu: cpu, net: sumIfaces(ifaces), ifaces: ifaces}
	cur.disk = parseDiskstats(bytes.NewReader(readProc("/proc/diskstats")), physicalDisk)
	ext := parseProtoTable(bytes.NewReader(readProc("/proc/net/netstat")))["TcpExt"]
	cur.synCookies = ext["SyncookiesSent"]
	cur.listenDrops = ext["ListenDrops"]
	snmp := parseProtoTable(bytes.NewReader(readProc("/proc/net/snmp")))
	snmp6 := parsePairs(readProc("/proc/net/snmp6"))
	cur.accepted = uint64(max(0, snmp["Tcp"]["PassiveOpens"]))
	cur.udpClosed = uint64(max(0, snmp["Udp"]["NoPorts"]+snmp6["Udp6NoPorts"]))
	cur.udpIn = uint64(max(0, snmp["Udp"]["InDatagrams"]+snmp6["Udp6InDatagrams"])) + cur.udpClosed
	return cur
}

// Sample reads the current state. The first call has no rates yet.
func (c *Collector) Sample(now time.Time) nodeproto.Metrics {
	cur := c.snapshot(now)
	m := nodeproto.Metrics{At: now.UTC()}
	derive(&m, cur, c.prev)
	c.prev = cur

	mem := parseMeminfo(bytes.NewReader(readProc("/proc/meminfo")))
	m.MemTotal = mem["MemTotal"]
	if avail, ok := mem["MemAvailable"]; ok && avail <= m.MemTotal {
		m.MemUsed = m.MemTotal - avail
	}
	// The cache the kernel gives back at once: what is available beyond the
	// free memory. So used + cache + free make the total.
	if avail, free := mem["MemAvailable"], mem["MemFree"]; avail > free && avail <= m.MemTotal {
		m.MemCache = avail - free
	}
	m.SwapTotal = mem["SwapTotal"]
	if mem["SwapFree"] <= m.SwapTotal {
		m.SwapUsed = m.SwapTotal - mem["SwapFree"]
	}
	m.Load = parseLoadavg(bytes.NewReader(readProc("/proc/loadavg")))
	m.DiskTotal, m.DiskUsed = diskUsage("/")
	m.Conntrack = readUint("/proc/sys/net/netfilter/nf_conntrack_count")
	m.ConntrackMax = readUint("/proc/sys/net/netfilter/nf_conntrack_max")
	if est, ok := parseProtoTable(bytes.NewReader(readProc("/proc/net/snmp")))["Tcp"]["CurrEstab"]; ok && est >= 0 {
		m.TCPEstab = uint64(est)
	}
	return m
}

// Info describes this server.
func (c *Collector) Info() nodeproto.Info {
	host, _ := os.Hostname()
	_, boot := parseStat(bytes.NewReader(readProc("/proc/stat")))
	mem := parseMeminfo(bytes.NewReader(readProc("/proc/meminfo")))
	disk, _ := diskUsage("/")
	osName := parseOSRelease(bytes.NewReader(readProc("/etc/os-release")))
	if osName == "" {
		osName = parseOSRelease(bytes.NewReader(readProc("/usr/lib/os-release")))
	}
	model, cores := parseCPUInfo(bytes.NewReader(readProc("/proc/cpuinfo")))
	return nodeproto.Info{
		CPUModel:  model,
		CPUCores:  cores,
		Hostname:  host,
		OS:        osName,
		Kernel:    strings.TrimSpace(string(readProc("/proc/sys/kernel/osrelease"))),
		Arch:      runtime.GOARCH,
		CPUs:      runtime.NumCPU(),
		MemTotal:  mem["MemTotal"],
		DiskTotal: disk,
		BootTime:  boot,
		Agent:     version.Version,
		Mode:      c.Mode,
	}
}

// cgnat is the shared address space of carrier NAT (100.64.0.0/10).
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// PublicAddrs lists the public addresses on this server's interfaces.
func PublicAddrs() []string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var out []string
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(n.IP)
		if !ok {
			continue
		}
		ip = ip.Unmap()
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || cgnat.Contains(ip) {
			continue
		}
		out = append(out, ip.String())
		if len(out) == 4 {
			break
		}
	}
	return out
}
