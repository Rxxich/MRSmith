package agent

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func TestCPUDetails(t *testing.T) {
	a, _ := parseStat(strings.NewReader(`cpu  100 0 100 700 100 0 0 0 0 0
cpu0 50 0 50 400 0 0 0 0 0 0
cpu1 50 0 50 300 100 0 0 0 0 0
`))
	b, _ := parseStat(strings.NewReader(`cpu  200 0 150 750 100 10 10 20 0 0
cpu0 150 0 50 400 0 0 0 0 0 0
cpu1 50 0 100 350 100 10 10 20 0 0
`))
	m := sampleOf(counters{at: time.Unix(10, 0), cpu: b}, counters{at: time.Unix(0, 0), cpu: a})
	// +100 user, +50 system, +50 idle, +20 irq, +20 steal of +240
	p := m.CPUParts
	if p == nil || p.User != 41.7 || p.System != 20.8 || p.IRQ != 8.4 || p.Steal != 8.3 || p.IOWait != 0 {
		t.Fatalf("parts: %+v", p)
	}
	// core 0: +100 busy of +100; core 1: +90 busy of +140
	if len(m.Cores) != 2 || m.Cores[0] != 100 || m.Cores[1] != 64.3 {
		t.Fatalf("cores: %v", m.Cores)
	}
}

func TestCPUInfo(t *testing.T) {
	model, cores := parseCPUInfo(strings.NewReader(`processor	: 0
model name	: AMD EPYC   7543 32-Core Processor
physical id	: 0
core id		: 0

processor	: 1
model name	: AMD EPYC   7543 32-Core Processor
physical id	: 0
core id		: 0

processor	: 2
physical id	: 0
core id		: 1
`))
	if model != "AMD EPYC 7543 32-Core Processor" || cores != 2 {
		t.Fatalf("%q %d", model, cores)
	}
}

func TestDiskAndIfaces(t *testing.T) {
	disks := `   8       0 sda 100 0 2000 0 50 0 4000 0 0 0 0
   8       1 sda1 100 0 2000 0 50 0 4000 0 0 0 0
   7       0 loop0 9 0 9999 0 0 0 0 0 0 0 0
`
	whole := func(n string) bool { return n == "sda" }
	d := parseDiskstats(strings.NewReader(disks), whole)
	if d.read != 2000*512 || d.written != 4000*512 {
		t.Fatalf("disk: %+v", d)
	}
	prev := counters{at: time.Unix(0, 0), ifaces: parseIfaces(strings.NewReader(netDevA)), disk: diskCounters{}}
	cur := counters{at: time.Unix(10, 0), ifaces: parseIfaces(strings.NewReader(netDevB)), disk: d}
	m := sampleOf(cur, prev)
	if len(m.Ifaces) != 1 || m.Ifaces["eth0"] != (nodeproto.IfaceRate{Rx: 2000, Tx: 4000}) {
		t.Fatalf("ifaces: %v", m.Ifaces)
	}
	if m.DiskRead != 102400 || m.DiskWrite != 204800 {
		t.Fatalf("disk rate: %v %v", m.DiskRead, m.DiskWrite)
	}
}

// Traffic of a bond, a VLAN or a tunnel has passed through a card already.
func TestOwnTraffic(t *testing.T) {
	old := procRoot
	t.Cleanup(func() { procRoot = old })
	for _, c := range []struct {
		name  string
		links map[string]string // interface -> what is in its folder
		want  []string
	}{
		{"cards under a bond with a VLAN", map[string]string{"eth0": "device", "eth1": "device", "bond0": "lower_eth0", "bond0.100": "lower_bond0"}, []string{"eth0", "eth1"}},
		{"a tunnel next to a card", map[string]string{"ens3": "device", "warp": "", "awg0": ""}, []string{"ens3"}},
		{"a container", map[string]string{"eth0": ""}, []string{"eth0"}},
	} {
		procRoot = t.TempDir() + "/"
		m := map[string]netCounters{}
		for n, sub := range c.links {
			if err := os.MkdirAll(filepath.Join(procRoot, "sys/class/net", n, sub), 0o755); err != nil {
				t.Fatal(err)
			}
			m[n] = netCounters{rxBytes: 1}
		}
		if got := slices.Sorted(maps.Keys(ownTraffic(m))); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
