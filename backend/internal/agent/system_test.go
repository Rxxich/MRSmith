package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// sysHost plays a Debian server: sysctl writes /proc/sys, sshd reads the
// agent's drop-in, a reload makes sshd listen on its ports.
type sysHost struct {
	mu        sync.Mutex
	cmds      []string
	sshdTFail bool
	noListen  bool
	ufw       bool
	oldSSH    bool // OpenSSH before 8.7
}

func (h *sysHost) run(_ context.Context, _ time.Duration, name string, args ...string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	line := name + " " + strings.Join(args, " ")
	h.cmds = append(h.cmds, line)
	switch {
	case name == "systemd-detect-virt":
		return "kvm\n", nil
	case name == "sysctl" && len(args) == 3 && args[1] == "-p":
		raw, _ := os.ReadFile(args[2])
		keys, want := sysctlKeys(string(raw))
		for _, k := range keys {
			if _, ok := sysctlGet(k); ok {
				sysctlSet(k, want[k])
			}
		}
	case name == "tc" && args[1] == "show":
		return "qdisc pfifo_fast 0: root refcnt 2 bands 3\n", nil
	case name == "sshd" && args[0] == "-t":
		raw, _ := os.ReadFile(rooted(sshdDropIn))
		if h.sshdTFail {
			return "Bad configuration option: Nonsense", errors.New("exit status 255")
		}
		if h.oldSSH && strings.Contains(string(raw), "KbdInteractiveAuthentication") {
			return "/etc/ssh/sshd_config.d/00-mrsmith.conf: line 10: Bad configuration option: KbdInteractiveAuthentication", errors.New("exit status 255")
		}
	case name == "sshd" && args[0] == "-T":
		return h.effective(), nil
	case name == "systemctl" && args[0] == "is-active" && slices.Contains(args, "ssh.socket"):
		return "", errors.New("inactive")
	case name == "systemctl" && args[0] == "reload":
		if !h.noListen {
			h.listen()
		}
	case name == "ufw" && args[0] == "status":
		if h.ufw {
			return "Status: active\n", nil
		}
		return "Status: inactive\n", nil
	}
	return "", nil
}

// effective is "sshd -T" for the drop-in on disk.
func (h *sysHost) effective() string {
	ports := dropInPorts()
	if len(ports) == 0 {
		ports = []int{22}
	}
	pw, root, grace, tries := "yes", "yes", "120", "6"
	raw, _ := os.ReadFile(rooted(sshdDropIn))
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		switch f[0] {
		case "PasswordAuthentication":
			pw = f[1]
		case "PermitRootLogin":
			root = f[1]
		case "LoginGraceTime":
			grace = f[1]
		case "MaxAuthTries":
			tries = f[1]
		}
	}
	var b strings.Builder
	for _, p := range ports {
		fmt.Fprintf(&b, "port %d\n", p)
	}
	fmt.Fprintf(&b, "passwordauthentication %s\npermitrootlogin %s\nlogingracetime %s\nmaxauthtries %s\n", pw, root, grace, tries)
	return b.String()
}

// listen makes sshd listen on the ports of the drop-in.
func (h *sysHost) listen() {
	ports := dropInPorts()
	if len(ports) == 0 {
		ports = []int{22}
	}
	writeListen(ports...)
}

func writeListen(ports ...int) {
	var b strings.Builder
	b.WriteString("  sl  local_address rem_address   st\n")
	for i, p := range ports {
		fmt.Fprintf(&b, "   %d: 00000000:%04X 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 1\n", i, p)
	}
	os.MkdirAll(filepath.Join(rootDir, "proc/net"), 0o755)
	os.WriteFile(filepath.Join(rootDir, "proc/net/tcp"), []byte(b.String()), 0o644)
}

func (h *sysHost) ran(sub string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.cmds {
		if strings.Contains(c, sub) {
			return true
		}
	}
	return false
}

func setupSys(t *testing.T) (*Agent, *sysHost) {
	t.Helper()
	oldRoot, oldProc, oldRun, oldLook, oldWait := rootDir, procRoot, runCmd, lookPath, sshdWait
	rootDir = t.TempDir()
	procRoot = rootDir + "/"
	t.Cleanup(func() { rootDir, procRoot, runCmd, lookPath, sshdWait = oldRoot, oldProc, oldRun, oldLook, oldWait })
	h := &sysHost{}
	runCmd, sshdWait = h.run, 50*time.Millisecond
	lookPath = func(n string) (string, bool) { return "/usr/bin/" + n, true }
	put := func(p, body string) {
		full := filepath.Join(rootDir, p)
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, []byte(body), 0o644)
	}
	put("proc/meminfo", "MemTotal:        1000000 kB\nMemAvailable:     500000 kB\nSwapTotal:             0 kB\n")
	put("proc/net/route", "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\n eth0\t00000000\t0102A8C0\t0003\t0\t0\t0\t00000000\n")
	put("sys/class/net/eth0/queues/rx-0/rps_cpus", "0\n")
	put("sys/class/net/eth0/queues/tx-0/xps_cpus", "0\n")
	put("proc/sys/net/core/somaxconn", "4096\n")
	put("proc/sys/net/core/default_qdisc", "pfifo_fast\n")
	put("proc/sys/net/ipv4/tcp_congestion_control", "cubic\n")
	put("proc/sys/net/ipv4/tcp_available_congestion_control", "reno cubic bbr\n")
	put("proc/sys/net/ipv4/tcp_rmem", "4096\t131072\t6291456\n")
	put("proc/sys/net/netfilter/nf_conntrack_max", "262144\n")
	put("etc/fstab", "UUID=abc / ext4 errors=remount-ro 0 1\n")
	put("etc/ssh/sshd_config", "Include /etc/ssh/sshd_config.d/*.conf\n#Port 22\nPermitRootLogin yes\n")
	writeListen(22)
	return New(&Config{Panel: "http://127.0.0.1:1", Token: "t", Mode: "manage"}, slog.New(slog.NewTextHandler(io.Discard, nil))), h
}

func runSysJob(a *Agent, job nodeproto.Job) (*nodeproto.JobState, error) {
	j := newJobs(true, time.Now, a.log)
	f := &jobFile{State: nodeproto.JobState{ID: strings.Repeat("e", 32), Kind: job.Kind, Status: nodeproto.JobRunning}}
	err := a.runJob(context.Background(), job, &stepper{j: j, f: f})
	return &f.State, err
}

func readRoot(p string) string { b, _ := os.ReadFile(filepath.Join(rootDir, p)); return string(b) }

func TestPlanFor(t *testing.T) {
	p := nodeproto.PlanFor(976, 0, 1, 1, false)
	// an eighth of RAM in 320-byte entries
	if p.Tier != 1 || p.SockMax != 16<<20 || p.Conntrack != 399769 || p.SwapMB != 1024 || p.RPS || p.JournalMB != 300 {
		t.Fatalf("1 GB: %+v", p)
	}
	p = nodeproto.PlanFor(16000, 0, 8, 2, false)
	if p.Tier != 4 || p.SwapMB != 0 || !p.RPS || p.JournalMB != 800 || p.Conntrack != 2000000 {
		t.Fatalf("16 GB: %+v", p)
	}
	if p := nodeproto.PlanFor(150, 0, 2, 2, true); p.SwapMB != 0 || p.RPS || p.Conntrack != 65536 {
		t.Fatalf("container: %+v", p)
	}
}

func TestOptimizeAndRollback(t *testing.T) {
	a, h := setupSys(t)
	st, err := runSysJob(a, nodeproto.Job{Kind: nodeproto.JobOptimize, Optimize: &nodeproto.OptimizeSpec{Swap: true}})
	if err != nil {
		t.Fatalf("optimize: %v %+v", err, st.Steps)
	}
	conf := readRoot("etc/sysctl.d/zz-mrsmith.conf")
	for _, want := range []string{"net.ipv4.tcp_congestion_control = bbr", "net.core.rmem_max = 16777216", "net.netfilter.nf_conntrack_max = 399769", "net.ipv4.ip_local_port_range = 10000 65535"} {
		if !strings.Contains(conf, want) {
			t.Errorf("sysctl: no %q", want)
		}
	}
	if v, _ := sysctlGet("net.core.somaxconn"); v != "65535" {
		t.Errorf("somaxconn not applied: %s", v)
	}
	if !strings.Contains(readRoot("var/lib/mrsmith-agent/optimize/sysctl.orig"), "net.core.somaxconn\t4096") {
		t.Error("original values not saved")
	}
	if !strings.Contains(readRoot("etc/systemd/journald.conf.d/99-mrsmith.conf"), "SystemMaxUse=300M") {
		t.Error("journal limit")
	}
	if !strings.Contains(readRoot("etc/fstab"), "/swapfile none swap sw 0 0") || !h.ran("swapon") {
		t.Error("swap file")
	}
	if !h.ran("tc qdisc replace dev eth0 root fq") {
		t.Error("fq not put on eth0")
	}
	if !strings.Contains(readRoot("etc/crowdsec/feature.yaml"), "re2_disable_grok_support") || !h.ran("systemctl restart crowdsec") {
		t.Error("CrowdSec kept RE2")
	}
	if drop := readRoot("etc/systemd/system/crowdsec.service.d/50-mrsmith.conf"); !strings.Contains(drop, "CPUWeight=50") ||
		strings.Contains(drop, "GOMAXPROCS=2") != (runtime.NumCPU() == 1) {
		t.Errorf("drop-in:\n%s", drop)
	}
	rps := exists(filepath.Join(rootDir, "etc/systemd/system/mrsmith-rps.service"))
	if rps != (runtime.NumCPU() > 1) {
		t.Errorf("rps unit: %v with %d cores", rps, runtime.NumCPU())
	}
	sys := a.systemInfo(context.Background())
	if !sys.Optimized || sys.SysctlTotal == 0 || sys.SysctlOK != sys.SysctlTotal || sys.Congestion != "bbr" || sys.Plan.Tier != 1 {
		t.Errorf("status: %+v", sys)
	}

	st, err = runSysJob(a, nodeproto.Job{Kind: nodeproto.JobOptimize, Optimize: &nodeproto.OptimizeSpec{Rollback: true}})
	if err != nil {
		t.Fatalf("rollback: %v %+v", err, st.Steps)
	}
	if v, _ := sysctlGet("net.core.somaxconn"); v != "4096" {
		t.Errorf("somaxconn not restored: %s", v)
	}
	if v, _ := sysctlGet("net.ipv4.tcp_rmem"); v != "4096 131072 6291456" {
		t.Errorf("tcp_rmem not restored: %q", v)
	}
	for _, f := range []string{"etc/sysctl.d/zz-mrsmith.conf", "etc/security/limits.d/99-mrsmith.conf", "etc/systemd/system/mrsmith-rps.service",
		"var/lib/mrsmith-agent/optimize/swap.ours", "var/lib/mrsmith-agent/optimize/rps.orig", "var/lib/mrsmith-agent/optimize/sysctl.orig"} {
		if exists(filepath.Join(rootDir, f)) {
			t.Errorf("%s left after rollback", f)
		}
	}
	if exists(filepath.Join(rootDir, "etc/crowdsec/feature.yaml")) || exists(filepath.Join(rootDir, "etc/systemd/system/crowdsec.service.d/50-mrsmith.conf")) {
		t.Error("CrowdSec tuning left after rollback")
	}
	if strings.Contains(readRoot("etc/fstab"), "swapfile") || !strings.Contains(readRoot("etc/fstab"), "UUID=abc") {
		t.Errorf("fstab: %q", readRoot("etc/fstab"))
	}
	if _, err := runSysJob(a, nodeproto.Job{Kind: nodeproto.JobOptimize, Optimize: &nodeproto.OptimizeSpec{Rollback: true}}); err == nil {
		t.Error("second rollback had something to do")
	}

	// remnanode-tools tuned the server: hands off
	os.WriteFile(filepath.Join(rootDir, "etc/sysctl.d/99-remnanode-tools.conf"), []byte("x = 1\n"), 0o644)
	if _, err := runSysJob(a, nodeproto.Job{Kind: nodeproto.JobOptimize}); err == nil || !strings.Contains(err.Error(), "другого скрипта") {
		t.Fatalf("foreign: %v", err)
	}
}

func TestSSHHarden(t *testing.T) {
	a, h := setupSys(t)
	h.ufw = true
	ssh := func(sp nodeproto.SSHSpec) (*nodeproto.JobState, error) {
		return runSysJob(a, nodeproto.Job{Kind: nodeproto.JobSSH, SSH: &sp})
	}

	// no keys: key-only would lock the server
	if _, err := ssh(nodeproto.SSHSpec{KeyOnly: true}); err == nil || !strings.Contains(err.Error(), "ключей нет") {
		t.Fatalf("key-only without keys: %v", err)
	}
	if exists(filepath.Join(rootDir, "etc/ssh/sshd_config.d/00-mrsmith.conf")) {
		t.Fatal("drop-in written after a failed check")
	}
	os.MkdirAll(filepath.Join(rootDir, "root/.ssh"), 0o700)
	os.WriteFile(filepath.Join(rootDir, "root/.ssh/authorized_keys"), []byte("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIExample me@pc\n"), 0o600)

	// limits and key-only, the port as it is
	st, err := ssh(nodeproto.SSHSpec{KeyOnly: true})
	if err != nil {
		t.Fatalf("harden: %v %+v", err, st.Steps)
	}
	drop := readRoot("etc/ssh/sshd_config.d/00-mrsmith.conf")
	for _, want := range []string{"LoginGraceTime 30", "MaxAuthTries 4", "PasswordAuthentication no", "KbdInteractiveAuthentication no", "PermitRootLogin prohibit-password"} {
		if !strings.Contains(drop, want) {
			t.Errorf("drop-in: no %q", want)
		}
	}
	if strings.Contains(drop, "Port ") {
		t.Error("drop-in sets a port nobody asked for")
	}
	s := sshStatus(context.Background())
	if !s.Hardened || s.PasswordAuth || !slices.Equal(s.Ports, []int{22}) || !slices.Equal(s.KeyUsers, []string{"root"}) || s.PortsFrom != "" {
		t.Errorf("status: %+v", s)
	}

	// a port jump in one step is refused, the old drop-in stays
	if _, err := ssh(nodeproto.SSHSpec{KeyOnly: true, Ports: []int{2233}}); err == nil || !strings.Contains(err.Error(), "сначала добавьте порт") {
		t.Fatalf("port jump: %v", err)
	}
	if readRoot("etc/ssh/sshd_config.d/00-mrsmith.conf") != drop {
		t.Fatal("drop-in changed by a refused job")
	}

	// step 1: the new port next to the old one
	if st, err := ssh(nodeproto.SSHSpec{KeyOnly: true, Ports: []int{22, 2233}}); err != nil {
		t.Fatalf("add port: %v %+v", err, st.Steps)
	}
	if !h.ran("ufw allow 2233/tcp") || !listeningPorts(true)[2233] {
		t.Fatal("new port not open or not listening")
	}
	// step 2: the old port goes
	if st, err := ssh(nodeproto.SSHSpec{KeyOnly: true, Ports: []int{2233}}); err != nil {
		t.Fatalf("close old: %v %+v", err, st.Steps)
	}
	if !h.ran("ufw delete allow 22/tcp") || listeningPorts(true)[22] {
		t.Fatal("old port still open")
	}
	if s := sshStatus(context.Background()); !slices.Equal(s.ManagedPorts, []int{2233}) || !slices.Equal(s.Ports, []int{2233}) {
		t.Fatalf("after move: %+v", s)
	}

	// sshd does not come up on the port: the old settings come back
	h.noListen = true
	before := readRoot("etc/ssh/sshd_config.d/00-mrsmith.conf")
	if _, err := ssh(nodeproto.SSHSpec{Ports: []int{2233, 2244}}); err == nil || !strings.Contains(err.Error(), "не слушает 2244") {
		t.Fatalf("not listening: %v", err)
	}
	if readRoot("etc/ssh/sshd_config.d/00-mrsmith.conf") != before {
		t.Fatal("drop-in not restored")
	}
	h.noListen = false

	// sshd -t fails: nothing changes
	h.sshdTFail = true
	if _, err := ssh(nodeproto.SSHSpec{Ports: []int{2233}}); err == nil || !strings.Contains(err.Error(), "sshd -t") {
		t.Fatalf("sshd -t: %v", err)
	}
	if readRoot("etc/ssh/sshd_config.d/00-mrsmith.conf") != before {
		t.Fatal("drop-in not restored after sshd -t")
	}
	h.sshdTFail = false

	// a port another program holds
	writeListen(2233, 8080)
	if _, err := ssh(nodeproto.SSHSpec{Ports: []int{2233, 8080}}); err == nil || !strings.Contains(err.Error(), "занят другой программой") {
		t.Fatalf("busy port: %v", err)
	}
	writeListen(2233)

	// rollback: the drop-in goes, sshd is back on 22 and ufw lets it in
	if st, err := ssh(nodeproto.SSHSpec{Rollback: true}); err != nil {
		t.Fatalf("rollback: %v %+v", err, st.Steps)
	}
	if exists(filepath.Join(rootDir, "etc/ssh/sshd_config.d/00-mrsmith.conf")) || !listeningPorts(true)[22] || !h.ran("ufw delete allow 2233/tcp") {
		t.Fatal("rollback incomplete")
	}

	// the port set in sshd_config itself cannot be managed
	os.WriteFile(filepath.Join(rootDir, "etc/ssh/sshd_config"), []byte("Include /etc/ssh/sshd_config.d/*.conf\nPort 22\n"), 0o644)
	if _, err := ssh(nodeproto.SSHSpec{Ports: []int{22, 2233}}); err == nil || !strings.Contains(err.Error(), "/etc/ssh/sshd_config") {
		t.Fatalf("port in sshd_config: %v", err)
	}
}

func TestSSHOldOpenSSH(t *testing.T) {
	a, h := setupSys(t)
	h.oldSSH = true
	os.MkdirAll(filepath.Join(rootDir, "home/admin/.ssh"), 0o700)
	os.WriteFile(filepath.Join(rootDir, "home/admin/.ssh/authorized_keys"), []byte("ssh-rsa AAAAB3NzaC1yc2E admin\n"), 0o600)
	os.WriteFile(filepath.Join(rootDir, "etc/ssh/sshd_config"), []byte("Include /etc/ssh/sshd_config.d/*.conf\nPermitRootLogin no\nMaxAuthTries 3\n"), 0o644)
	// the system is stricter on root and tries: the drop-in must not loosen it
	h.effectiveOverride(t)
	if st, err := runSysJob(a, nodeproto.Job{Kind: nodeproto.JobSSH, SSH: &nodeproto.SSHSpec{KeyOnly: true}}); err != nil {
		t.Fatalf("harden: %v %+v", err, st.Steps)
	}
	drop := readRoot("etc/ssh/sshd_config.d/00-mrsmith.conf")
	if !strings.Contains(drop, "ChallengeResponseAuthentication no") || strings.Contains(drop, "KbdInteractive") {
		t.Errorf("old OpenSSH: %s", drop)
	}
	if strings.Contains(drop, "PermitRootLogin") || strings.Contains(drop, "MaxAuthTries") {
		t.Errorf("drop-in loosens the system: %s", drop)
	}
}

// effectiveOverride makes sshd -T answer as a system with PermitRootLogin no
// and MaxAuthTries 3 in sshd_config.
func (h *sysHost) effectiveOverride(t *testing.T) {
	prev := runCmd
	runCmd = func(ctx context.Context, d time.Duration, name string, args ...string) (string, error) {
		out, err := prev(ctx, d, name, args...)
		if name == "sshd" && len(args) > 0 && args[0] == "-T" {
			out = strings.Replace(out, "permitrootlogin yes", "permitrootlogin no", 1)
			out = strings.Replace(out, "maxauthtries 6", "maxauthtries 3", 1)
		}
		return out, err
	}
	t.Cleanup(func() { runCmd = prev })
}

func TestAutoUpdates(t *testing.T) {
	a, h := setupSys(t)
	os.MkdirAll(filepath.Join(rootDir, "etc/needrestart"), 0o755)
	os.WriteFile(filepath.Join(rootDir, "etc/apt/apt.conf.d/99-node-no-unattended"), []byte("x"), 0o644)
	if st, err := runSysJob(a, nodeproto.Job{Kind: nodeproto.JobUpdates, Updates: &nodeproto.UpdatesSpec{}}); err != nil {
		t.Fatalf("on: %v %+v", err, st.Steps)
	}
	if !strings.Contains(readRoot("etc/apt/apt.conf.d/52mrsmith-unattended"), `"^containerd";`) || !strings.Contains(readRoot("etc/apt/apt.conf.d/20auto-upgrades"), `Unattended-Upgrade "1"`) {
		t.Error("config")
	}
	if exists(filepath.Join(rootDir, "etc/apt/apt.conf.d/99-node-no-unattended")) || !exists(filepath.Join(rootDir, "etc/needrestart/conf.d/50-mrsmith.conf")) {
		t.Error("blocker left or needrestart not told")
	}
	if !h.ran("systemctl enable --now apt-daily.timer apt-daily-upgrade.timer unattended-upgrades.service") {
		t.Error("timers")
	}
	if st, err := runSysJob(a, nodeproto.Job{Kind: nodeproto.JobUpdates, Updates: &nodeproto.UpdatesSpec{Off: true}}); err != nil {
		t.Fatalf("off: %v %+v", err, st.Steps)
	}
	if !strings.Contains(readRoot("etc/apt/apt.conf.d/20auto-upgrades"), `Unattended-Upgrade "0"`) || exists(filepath.Join(rootDir, "etc/apt/apt.conf.d/52mrsmith-unattended")) {
		t.Error("off")
	}
}

func TestCleanup(t *testing.T) {
	a, h := setupSys(t)
	old := time.Now().Add(-10 * 24 * time.Hour)
	files := map[string]bool{ // path → should be removed
		"var/log/syslog.2.gz":                  true,
		"var/log/nginx/error.log.1":            true,
		"var/log/syslog.1":                     false, // rotated yesterday: kept
		"var/log/syslog":                       false, // live log
		"var/log/remnanode/access.log.1":       false, // the node's own retention
		"var/log/journal/abc/system@x.journal": false,
	}
	for f, gone := range files {
		full := filepath.Join(rootDir, f)
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, make([]byte, 2048), 0o644)
		if gone || f == "var/log/remnanode/access.log.1" || f == "var/log/journal/abc/system@x.journal" {
			os.Chtimes(full, old, old)
		}
	}
	os.MkdirAll(filepath.Join(rootDir, "proc/sys/vm"), 0o755)
	st, err := runSysJob(a, nodeproto.Job{Kind: nodeproto.JobCleanup, Cleanup: &nodeproto.CleanupSpec{Packages: true, Docker: true, Caches: true}})
	if err != nil {
		t.Fatalf("cleanup: %v %+v", err, st.Steps)
	}
	for f, gone := range files {
		if exists(filepath.Join(rootDir, f)) == gone {
			t.Errorf("%s: removed %v, want %v", f, !exists(filepath.Join(rootDir, f)), gone)
		}
	}
	for _, want := range []string{"apt-get clean", "autoremove --purge", "journalctl --vacuum-time=7d", "systemctl start systemd-tmpfiles-clean.service", "docker image prune -a -f"} {
		if !h.ran(want) {
			t.Errorf("no %q", want)
		}
	}
	if readRoot("proc/sys/vm/drop_caches") != "3\n" {
		t.Error("page cache not dropped")
	}
	// the safe part only
	h.cmds = nil
	if st, err := runSysJob(a, nodeproto.Job{Kind: nodeproto.JobCleanup, Cleanup: &nodeproto.CleanupSpec{}}); err != nil || len(st.Steps) != 4 {
		t.Fatalf("safe cleanup: %v %+v", err, st)
	}
	if h.ran("autoremove") || h.ran("docker") {
		t.Error("asked-for parts ran without asking")
	}
}

func TestMemoryStatus(t *testing.T) {
	setupSys(t)
	put := func(pid, name string, kb int) {
		os.MkdirAll(filepath.Join(rootDir, "proc", pid), 0o755)
		body := "Name:\t" + name + "\n"
		if kb > 0 {
			body += fmt.Sprintf("VmRSS:\t%8d kB\n", kb)
		}
		os.WriteFile(filepath.Join(rootDir, "proc", pid, "status"), []byte(body), 0o644)
	}
	put("100", "crowdsec", 276000)
	put("200", "nginx", 3000)
	put("201", "nginx", 2000)
	put("300", "kthreadd", 0)
	os.WriteFile(filepath.Join(rootDir, "proc/meminfo"), []byte("MemTotal: 991152 kB\nMemAvailable: 261408 kB\nBuffers: 8596 kB\nCached: 278736 kB\nShmem: 732 kB\nSReclaimable: 24148 kB\nSUnreclaim: 40040 kB\nKernelStack: 3104 kB\nPageTables: 6652 kB\n"), 0o644)
	m := memoryStatus()
	if len(m.Top) != 2 || m.Top[0].Name != "crowdsec" || m.Top[1].Name != "nginx" || m.Top[1].N != 2 || m.Top[1].RSS != 5000<<10 {
		t.Fatalf("top: %+v", m.Top)
	}
	if m.Cache != (8596+278736+24148-732)<<10 || m.Kernel != (40040+3104+6652)<<10 || m.Available != 261408<<10 {
		t.Fatalf("split: %+v", m)
	}
	// CrowdSec without the agent's tuning costs memory and CPU; the optimization says so
	if !crowdsecUntuned() {
		t.Fatal("untuned CrowdSec not noticed")
	}
	os.MkdirAll(filepath.Join(rootDir, "etc/crowdsec"), 0o755)
	os.WriteFile(filepath.Join(rootDir, "etc/crowdsec/feature.yaml"), []byte("- re2_disable_grok_support\n"), 0o644)
	if !crowdsecUntuned() {
		t.Fatal("the drop-in is missing, yet CrowdSec counts as tuned")
	}
	os.MkdirAll(filepath.Join(rootDir, "etc/systemd/system/crowdsec.service.d"), 0o755)
	os.WriteFile(filepath.Join(rootDir, "etc/systemd/system/crowdsec.service.d/50-mrsmith.conf"), []byte(csDropInBody()), 0o644)
	if crowdsecUntuned() {
		t.Fatal("tuning not read")
	}
}

func TestNginxLimitsAndCounters(t *testing.T) {
	for _, stub := range []string{nodeproto.StubStatic, nodeproto.StubApp, nodeproto.StubNone} {
		conf := nginxConf(&nodeproto.InstallSpec{Domain: "de.example.com", Stub: stub, AppPort: 9977, XHTTPPath: "/xh/", GRPCPath: "/gr"})
		for _, want := range []string{
			"limit_req_zone $binary_remote_addr zone=mrsmith_req:10m rate=20r/s;",
			`"~^429:.*00$" 1;`,
			"access_log /var/log/nginx/access.log main_real if=$mrsmith_log;",
			// "return" would answer before limit_req: the redirect is a named location
			"try_files /.mrsmith-none @https;",
			"listen unix:/dev/shm/mrsmith-nginx-status.sock;",
			"stub_status;",
		} {
			if !strings.Contains(conf, want) {
				t.Errorf("%s: no %q", stub, want)
			}
		}
		// VPN paths: neither limited nor logged
		xh := conf[strings.Index(conf, "location ^~ /xh/"):strings.Index(conf, "location ^~ /gr")]
		if !strings.Contains(xh, "access_log off;") || strings.Contains(xh, "limit_req") {
			t.Errorf("%s: transport location:\n%s", stub, xh)
		}
		if strings.Count(conf, "limit_req zone=mrsmith_req") < 2 {
			t.Errorf("%s: the stub is not limited:\n%s", stub, conf)
		}
	}
}

func TestStubStatus(t *testing.T) {
	a, r, ok := parseStubStatus(strings.NewReader("Active connections: 7 \nserver accepts handled requests\n 120 120 4521 \nReading: 0 Writing: 1 Waiting: 6 \n"))
	if !ok || a != 7 || r != 4521 {
		t.Fatalf("%d %d %v", a, r, ok)
	}
	if _, _, ok := parseStubStatus(strings.NewReader("nonsense")); ok {
		t.Fatal("nonsense parsed")
	}
}

func TestRefreshNginxConf(t *testing.T) {
	setupSys(t)
	l := newLayout("remnanode", false, "remnawave/node:latest")
	os.MkdirAll(filepath.Join(rootDir, "opt/remnanode/nginx"), 0o755)
	os.WriteFile(filepath.Join(rootDir, "opt/remnanode/nginx/nginx.conf"), []byte("old config"), 0o644)
	if _, err := refreshNginxConf(context.Background(), l, nil); !errors.Is(err, errSkip) {
		t.Fatalf("a node not installed by the agent: %v", err)
	}
	state := &nodeState{layout: l, Domain: "de.example.com", Stub: nodeproto.StubStatic, XHTTPPath: "/xh/", GRPCPath: "/gr"}
	os.MkdirAll(filepath.Join(rootDir, "etc/crowdsec/acquis.d"), 0o755)
	os.WriteFile(filepath.Join(rootDir, "etc/crowdsec/acquis.d/nginx-docker.yaml"), []byte("source: docker"), 0o644)
	if note, err := refreshNginxConf(context.Background(), l, state); err != nil || !strings.Contains(note, "HTTP-флуда") {
		t.Fatalf("%q %v", note, err)
	}
	// CrowdSec bans the address nginx keeps refusing
	if !strings.Contains(readRoot("etc/crowdsec/scenarios/mrsmith-http-flood.yaml"), "evt.Meta.http_status == '429'") {
		t.Fatal("no flood scenario")
	}
	if !strings.Contains(readRoot("opt/remnanode/nginx/nginx.conf"), "mrsmith_req") {
		t.Fatal("config not rewritten")
	}
	if _, err := refreshNginxConf(context.Background(), l, state); !errors.Is(err, errSkip) {
		t.Fatalf("same config written again: %v", err)
	}
}
