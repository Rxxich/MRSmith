package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

const ifacesText = `# The loopback network interface
auto lo
iface lo inet loopback
iface lo inet6 loopback

auto eth0 he-ipv6
allow-hotplug eth0
iface eth0 inet static
	address 192.0.2.10/24
	gateway 192.0.2.1
	hwaddress ether 02:00:00:aa:bb:cc
	post-up ip -6 route add default via fe80::1 \
		dev eth0
	post-up ip route add 198.51.100.0/24 via 192.0.2.1

# second address
iface eth0 inet6 static
	address 2001:db8::10/64
	gateway 2001:db8::1

iface he-ipv6 inet6 v4tunnel
	endpoint 203.0.113.1
`

const ifacesClean = `# The loopback network interface
auto lo
iface lo inet loopback
iface lo inet6 loopback

auto eth0
allow-hotplug eth0
iface eth0 inet static
	address 192.0.2.10/24
	gateway 192.0.2.1
	hwaddress ether 02:00:00:aa:bb:cc
	post-up ip route add 198.51.100.0/24 via 192.0.2.1

# second address

`

const wgText = `[Interface]
PrivateKey = AAAA
Address = 172.16.0.2/32, 2606:4700:110::2/128
DNS = 1.1.1.1,2606:4700:4700::1111
PostUp = iptables -A FORWARD -i %i -j ACCEPT; ip -6 rule add from 2606:4700:110::2 table 5
PostUp = ip -6 route add default dev %i table 5

[Peer]
AllowedIPs = 0.0.0.0/0
AllowedIPs = ::/0
Endpoint = 192.0.2.7:2408
`

const wgCleaned = `[Interface]
PrivateKey = AAAA
Address = 172.16.0.2/32
DNS = 1.1.1.1
PostUp = iptables -A FORWARD -i %i -j ACCEPT

[Peer]
AllowedIPs = 0.0.0.0/0
Endpoint = 192.0.2.7:2408
`

// setupIPv6 is a server with IPv6 in every file the switch looks at.
func setupIPv6(t *testing.T) (*Agent, *sysHost, func(string, string)) {
	t.Helper()
	a, h := setupSys(t)
	put := func(p, body string) {
		t.Helper()
		full := filepath.Join(rootDir, p)
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"all", "default", "lo", "eth0", "docker0"} {
		put("proc/sys/net/ipv6/conf/"+n+"/disable_ipv6", "0\n")
	}
	put("proc/net/if_inet6", "20010db8000000000000000000000010 02 40 00 80 eth0\nfe800000000000000000000000000001 02 40 20 80 eth0\n")
	put("etc/network/interfaces", ifacesText)
	put("etc/netplan/50-cloud-init.yaml", "network: {}\n")
	put("etc/wireguard/warp.conf", wgText)
	put("etc/sysctl.d/99-old.conf", "vm.swappiness = 10\nnet.ipv6.conf.all.disable_ipv6 = 1\n")
	runCmd = func(ctx context.Context, d time.Duration, name string, args ...string) (string, error) {
		out, err := h.run(ctx, d, name, args...)
		switch line := name + " " + strings.Join(args, " "); {
		case line == "netplan get all":
			return "network:\n  version: 2\n  ethernets:\n    eth0:\n      dhcp4: true\n      addresses:\n      - \"2001:db8::10/64\"\n  vlans:\n    vlan5:\n      id: 5\n      link: eth0\n", nil
		case strings.HasPrefix(line, "journalctl -b -u networking"):
			return "ifup[1]: Error: ipv6: IPv6 is disabled on this device.\n", nil
		}
		return out, err
	}
	return a, h, put
}

func ipv6Job(a *Agent, off bool) (*nodeproto.JobState, error) {
	return runSysJob(a, nodeproto.Job{Kind: nodeproto.JobIPv6, IPv6: &nodeproto.IPv6Spec{Off: off}})
}

func TestIPv6OffAndOn(t *testing.T) {
	a, h, put := setupIPv6(t)
	ctx := context.Background()
	if v := ipv6Status(ctx); v.State != "on" || strings.Join(v.Addrs, " ") != "2001:db8::10" || v.Broken {
		t.Fatalf("before: %+v", v)
	}

	st, err := ipv6Job(a, true)
	if err != nil {
		t.Fatalf("off: %v %+v", err, st.Steps)
	}
	for n, want := range map[string]string{"all": "1", "default": "1", "eth0": "1", "lo": "0"} {
		if got := ip6Get(n); got != want {
			t.Errorf("%s: disable_ipv6 = %s, want %s", n, got, want)
		}
	}
	if got := readRoot("etc/network/interfaces"); got != ifacesClean {
		t.Errorf("interfaces:\n%s", got)
	}
	if got := readRoot("etc/wireguard/warp.conf"); got != wgCleaned {
		t.Errorf("wireguard:\n%s", got)
	}
	plan := readRoot("etc/netplan/90-mrsmith-no-ipv6.yaml")
	for _, want := range []string{"eth0:", "vlan5:", "link-local: []", "accept-ra: false", "dhcp6: false"} {
		if !strings.Contains(plan, want) {
			t.Errorf("netplan: no %q in\n%s", want, plan)
		}
	}
	if !h.ran("netplan generate") || h.ran("netplan apply") || h.ran("restart networking") {
		t.Error("the network must be checked, not restarted")
	}
	if !h.ran("systemctl reset-failed networking.service") {
		t.Error("networking.service left failed")
	}
	if v := ipv6Status(ctx); v.State != "off" || !v.Ours || v.Broken || v.NoLoopback {
		t.Fatalf("after off: %+v", v)
	}

	// networkd turns it on again after a reboot
	put("proc/sys/net/ipv6/conf/eth0/disable_ipv6", "0\n")
	put("proc/sys/net/ipv6/conf/lo/disable_ipv6", "1\n")
	if v := ipv6Status(ctx); v.State != "partial" || strings.Join(v.Live, "") != "eth0" || !v.NoLoopback {
		t.Fatalf("back on: %+v", v)
	}
	a.keepIPv6()
	if v := ipv6Status(ctx); v.State != "off" || v.NoLoopback {
		t.Fatalf("not kept off: %+v", v)
	}
	if ip6Get("docker0") != "0" {
		t.Error("a bridge of Docker is not ours to change")
	}

	// a second run changes nothing and keeps the copies
	if st, err := ipv6Job(a, true); err != nil {
		t.Fatalf("off again: %v %+v", err, st.Steps)
	}
	if got := readRoot("var/lib/mrsmith-agent/ipv6/%etc%network%interfaces.orig"); got != ifacesText {
		t.Error("the copy of interfaces is lost")
	}

	st, err = ipv6Job(a, false)
	if err != nil {
		t.Fatalf("on: %v %+v", err, st.Steps)
	}
	if readRoot("etc/network/interfaces") != ifacesText || readRoot("etc/wireguard/warp.conf") != wgText {
		t.Error("files not restored")
	}
	if exists(rooted(ip6Sysctl)) || exists(rooted(ip6Netplan)) {
		t.Error("the agent's files left")
	}
	if got := readRoot("etc/sysctl.d/99-old.conf"); got != "vm.swappiness = 10\n" {
		t.Errorf("the old ban is still there: %q", got)
	}
	if v := ipv6Status(ctx); v.State != "on" || v.Ours {
		t.Fatalf("after on: %+v", v)
	}
	a.keepIPv6()
	if ip6Get("eth0") != "0" {
		t.Error("turned off again though it is meant to be on")
	}
}

func TestIPv6OffRefused(t *testing.T) {
	a, _, put := setupIPv6(t)
	old := dial4
	defer func() { dial4 = old }()
	untouched := func(what string) {
		t.Helper()
		if ip6Get("eth0") != "0" || exists(rooted(ip6Sysctl)) || readRoot("etc/network/interfaces") != ifacesText {
			t.Fatalf("%s: the server was changed", what)
		}
	}
	a.cfg.Panel = "https://panel.example"
	var asked string
	dial4 = func(_ context.Context, addr string) error { asked = addr; return errors.New("no route") }
	if _, err := ipv6Job(a, true); err == nil || asked != "panel.example:443" {
		t.Fatalf("panel out of reach: %v, asked %q", err, asked)
	}
	untouched("panel out of reach")

	// the panel answers until IPv6 is off: back on
	n := 0
	dial4 = func(context.Context, string) error {
		if n++; n > 1 {
			return errors.New("no such host")
		}
		return nil
	}
	if _, err := ipv6Job(a, true); err == nil || !strings.Contains(err.Error(), "включён обратно") {
		t.Fatalf("lost the panel: %v", err)
	}
	untouched("lost the panel")
	dial4 = func(context.Context, string) error { return nil }

	put("etc/resolv.conf", "nameserver 2001:4860:4860::8888\n")
	if _, err := ipv6Job(a, true); err == nil || !strings.Contains(err.Error(), "DNS") {
		t.Fatalf("IPv6-only DNS: %v", err)
	}
	put("etc/resolv.conf", "nameserver 127.0.0.53\n")
	route := readRoot("proc/net/route")
	put("proc/net/route", "Iface\tDestination\n")
	if _, err := ipv6Job(a, true); err == nil || !strings.Contains(err.Error(), "маршрута IPv4") {
		t.Fatalf("no IPv4: %v", err)
	}
	untouched("no IPv4")
	put("proc/net/route", route)

	// remnanode-tools has the copies: hands off
	put("var/lib/remnanode-tools/ipv6/%etc%network%interfaces.orig", "x")
	for _, off := range []bool{true, false} {
		if _, err := ipv6Job(a, off); err == nil || !strings.Contains(err.Error(), "remnanode-tools") {
			t.Fatalf("foreign, off=%v: %v", off, err)
		}
	}
	untouched("foreign")
}

// Files the switch cannot finish: IPv6 goes off, the job says what is wrong.
func TestIPv6FilesRefused(t *testing.T) {
	a, _, put := setupIPv6(t)
	run, calls := runCmd, 0
	runCmd = func(ctx context.Context, d time.Duration, name string, args ...string) (string, error) {
		if name == "ifquery" {
			if calls++; calls > 1 {
				return "", errors.New("syntax error")
			}
		}
		return run(ctx, d, name, args...)
	}
	_, err := ipv6Job(a, true)
	if err == nil || !strings.Contains(err.Error(), "IPv6 выключен, но не всё получилось") {
		t.Fatalf("err: %v", err)
	}
	if readRoot("etc/network/interfaces") != ifacesText {
		t.Error("refused interfaces not put back")
	}
	if v := ipv6Status(context.Background()); v.State != "off" || !v.Broken {
		t.Errorf("status: %+v", v)
	}
	if !exists(rooted(ip6Netplan)) || readRoot("etc/wireguard/warp.conf") != wgCleaned {
		t.Error("the other files were left out")
	}

	// a file changed by hand since then is not overwritten
	runCmd = run
	put("etc/wireguard/warp.conf", wgCleaned+"# mine\n")
	if _, err := ipv6Job(a, false); err == nil || !strings.Contains(err.Error(), "warp.conf") {
		t.Fatalf("on over a changed file: %v", err)
	}
	if readRoot("etc/wireguard/warp.conf") != wgCleaned+"# mine\n" {
		t.Error("the owner's change is lost")
	}
}

func TestKeepTuningAfterReboot(t *testing.T) {
	a, h := setupSys(t)
	ctx := context.Background()
	put := func(p, body string) {
		full := filepath.Join(rootDir, p)
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte(body), 0o644)
	}
	boot := func(id string, at time.Time) {
		put("proc/sys/kernel/random/boot_id", id+"\n")
		put("proc/stat", fmt.Sprintf("cpu  1 2 3 4\nbtime %d\n", at.Unix()))
	}
	boot("boot-1", time.Now().Add(-time.Hour))
	if _, err := runSysJob(a, nodeproto.Job{Kind: nodeproto.JobOptimize}); err != nil {
		t.Fatal(err)
	}
	// applied since the boot: a value changed by hand stays
	sysctlSet("net.core.somaxconn", "1024")
	a.keepTuning(ctx)
	if v, _ := sysctlGet("net.core.somaxconn"); v != "1024" || a.systemInfo(ctx).Kept != nil {
		t.Fatalf("touched before a reboot: %s", v)
	}

	// an older agent's file name, and a reboot that lost two values
	os.Rename(rooted(optSysctl), rooted(optSysctlOld))
	boot("boot-2", time.Now().Add(time.Hour))
	sysctlSet("net.ipv4.tcp_congestion_control", "cubic")
	if sys := a.systemInfo(ctx); !sys.Optimized {
		t.Error("the old file name is not seen")
	}
	a.keepName()
	if exists(rooted(optSysctlOld)) || !exists(rooted(optSysctl)) {
		t.Fatal("not renamed")
	}
	a.keepTuning(ctx)
	if v, _ := sysctlGet("net.ipv4.tcp_congestion_control"); v != "bbr" {
		t.Errorf("congestion: %s", v)
	}
	a.sysDirty.Store(true)
	k := a.systemInfo(ctx).Kept
	if k == nil || k.Boot != "boot-2" || !strings.Contains(strings.Join(k.Fixed, ";"), "tcp_congestion_control") || !strings.Contains(strings.Join(k.Fixed, ";"), "somaxconn") {
		t.Fatalf("report: %+v", k)
	}

	// once per boot
	n := len(h.cmds)
	sysctlSet("net.core.somaxconn", "1024")
	a.keepTuning(ctx)
	if v, _ := sysctlGet("net.core.somaxconn"); v != "1024" || len(h.cmds) != n {
		t.Error("checked twice in one boot")
	}
}
