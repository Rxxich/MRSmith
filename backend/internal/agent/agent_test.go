package agent

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const statA = `cpu  100 0 100 700 100 0 0 0 0 0
cpu0 100 0 100 700 100 0 0 0 0 0
btime 1766131200
`

const statB = `cpu  150 0 150 750 150 0 0 0 0 0
btime 1766131200
`

const netDevA = `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo:  5000      50    0    0    0     0          0         0     5000      50    0    0    0     0       0          0
  eth0: 10000     100    0    0    0     0          0         0    20000     200    0    0    0     0       0          0
docker0: 99999    999    0    0    0     0          0         0    99999     999    0    0    0     0       0          0
`

const netDevB = `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo:  9000      90    0    0    0     0          0         0     9000      90    0    0    0     0       0          0
  eth0: 30000     300    0    0    0     0          0         0    60000     600    0    0    0     0       0          0
`

const netstat = `TcpExt: SyncookiesSent SyncookiesRecv ListenOverflows ListenDrops
TcpExt: 40 0 3 7
IpExt: InNoRoutes InTruncatedPkts
IpExt: 0 0
`

const snmp = `Ip: Forwarding DefaultTTL
Ip: 1 64
Tcp: RtoAlgorithm RtoMin RtoMax MaxConn ActiveOpens PassiveOpens AttemptFails EstabResets CurrEstab InSegs
Tcp: 1 200 120000 -1 10 20 0 0 42 1000
`

func TestParsers(t *testing.T) {
	a, boot := parseStat(strings.NewReader(statA))
	b, _ := parseStat(strings.NewReader(statB))
	if boot.Unix() != 1766131200 || a.total != 1000 || a.busy != 200 {
		t.Fatalf("stat: %+v %v", a, boot)
	}
	prev := counters{at: time.Unix(0, 0), cpu: a, net: parseNetDev(strings.NewReader(netDevA))}
	cur := counters{at: time.Unix(10, 0), cpu: b, net: parseNetDev(strings.NewReader(netDevB)), synCookies: 40, listenDrops: 7}
	if prev.net.rxBytes != 10000 {
		t.Fatalf("lo and docker0 must not count: %+v", prev.net)
	}
	var m = sampleOf(cur, prev)
	// busy +100 of total +200
	if m.CPU != 50 || m.RxBps != 2000 || m.TxPps != 40 || m.SynCookies != 4 || m.ListenDrops != 0.7 {
		t.Fatalf("rates: %+v", m)
	}
	// a counter that went back (reboot) gives no rate, not a huge one
	back := counters{at: time.Unix(20, 0), cpu: a, net: prev.net}
	if m := sampleOf(back, cur); m.RxBps != 0 || m.CPU != 0 || math.IsNaN(m.CPU) {
		t.Fatalf("reset counters: %+v", m)
	}

	tcp := parseProtoTable(strings.NewReader(snmp))["Tcp"]
	if tcp["CurrEstab"] != 42 || tcp["MaxConn"] != -1 {
		t.Fatalf("snmp: %v", tcp)
	}
	mem := parseMeminfo(strings.NewReader("MemTotal:        1000 kB\nMemAvailable:     250 kB\nHugePages_Total:       0\n"))
	if mem["MemTotal"] != 1000<<10 || mem["MemAvailable"] != 250<<10 || mem["HugePages_Total"] != 0 {
		t.Fatalf("meminfo: %v", mem)
	}
	if l := parseLoadavg(strings.NewReader("0.52 0.40 0.31 1/123 4567\n")); l != [3]float64{0.52, 0.40, 0.31} {
		t.Fatalf("loadavg: %v", l)
	}
	if os := parseOSRelease(strings.NewReader("NAME=\"Debian GNU/Linux\"\nPRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\n")); os != "Debian GNU/Linux 13 (trixie)" {
		t.Fatalf("os-release: %q", os)
	}
}

func TestCollectorOnFakeProc(t *testing.T) {
	root := t.TempDir()
	write := func(p, body string) {
		full := filepath.Join(root, p)
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte(body), 0o644)
	}
	write("proc/stat", statA)
	write("proc/net/dev", netDevA)
	write("proc/net/netstat", netstat)
	write("proc/net/snmp", snmp)
	write("proc/meminfo", "MemTotal: 1000 kB\nMemAvailable: 400 kB\nSwapTotal: 100 kB\nSwapFree: 100 kB\n")
	write("proc/loadavg", "1.00 0.50 0.25 1/1 1\n")
	write("proc/sys/net/netfilter/nf_conntrack_count", "123\n")
	write("proc/sys/net/netfilter/nf_conntrack_max", "65536\n")
	old := procRoot
	procRoot = root + "/"
	defer func() { procRoot = old }()

	c := &Collector{Mode: "manage"}
	c.Sample(time.Unix(0, 0))
	write("proc/stat", statB)
	write("proc/net/dev", netDevB)
	m := c.Sample(time.Unix(10, 0))
	if m.CPU != 50 || m.MemUsed != 600<<10 || m.Conntrack != 123 || m.ConntrackMax != 65536 || m.TCPEstab != 42 || m.RxPps != 20 {
		t.Fatalf("sample: %+v", m)
	}
}

func TestCheckPanel(t *testing.T) {
	for in, ok := range map[string]bool{
		"https://rules.example.com/":    true,
		"https://rules.example.com/sub": true,
		"http://127.0.0.1:18090":        true,
		"http://localhost:8080":         true,
		"http://rules.example.com":      false,
		"ftp://x":                       false,
		"https://user:pw@x.com":         false,
		"rules.example.com":             false,
	} {
		if _, err := CheckPanel(in); (err == nil) != ok {
			t.Errorf("CheckPanel(%q) err = %v", in, err)
		}
	}
	if got, _ := CheckPanel("https://rules.example.com/"); got != "https://rules.example.com" {
		t.Errorf("trailing slash kept: %s", got)
	}
}

func TestConfigRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.yaml")
	c := &Config{Panel: "https://rules.example.com", NodeID: "n1", Token: "mrn_x", Mode: "manage"}
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig(path)
	if err != nil || !reflect.DeepEqual(got, c) {
		t.Fatalf("load: %+v %v", got, err)
	}
}
