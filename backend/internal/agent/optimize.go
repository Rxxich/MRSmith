package agent

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// Network and kernel tuning the way remnanode-tools does it
// (modules/optimize.sh): BBR and fq, socket buffers and queues by the amount
// of RAM, conntrack, file limits, a bounded journal, RPS when the network
// card has fewer queues than the server has cores, and a swap file on small
// servers. The values the files change are saved before the first apply, so
// a rollback puts them back without a reboot.

const (
	optStateDir = "/var/lib/mrsmith-agent/optimize"
	// The last file wins at boot. 99-mrsmith.conf, its name before 1.1.3,
	// came before 99-sysctl.conf (/etc/sysctl.conf on Debian 12 and Ubuntu).
	optSysctl    = "/etc/sysctl.d/zz-mrsmith.conf"
	optSysctlOld = "/etc/sysctl.d/99-mrsmith.conf"
	optModLoad   = "/etc/modules-load.d/mrsmith.conf"
	optModProbe  = "/etc/modprobe.d/mrsmith-conntrack.conf"
	optLimits    = "/etc/security/limits.d/99-mrsmith.conf"
	optSystemd   = "/etc/systemd/system.conf.d/99-mrsmith.conf"
	optJournal   = "/etc/systemd/journald.conf.d/99-mrsmith.conf"
	optRPSBin    = "/usr/local/sbin/mrsmith-rps"
	optRPSUnit   = "/etc/systemd/system/mrsmith-rps.service"
	optRPSRef    = "mrsmith-rps.service"
	optSwapFile  = "/swapfile"
	rntSysctl    = "/etc/sysctl.d/99-remnanode-tools.conf"
)

// host is what the tuning depends on.
type host struct {
	memMB, swapMB, cpus, rxq int
	wan, virt                string
	container                bool
}

func (a *Agent) detectHost(ctx context.Context) host {
	mem := parseMeminfo(bytes.NewReader(readProc("/proc/meminfo")))
	h := host{memMB: int(mem["MemTotal"] >> 20), swapMB: int(mem["SwapTotal"] >> 20), cpus: runtime.NumCPU(), wan: wanIface(), rxq: 1}
	if h.memMB == 0 {
		h.memMB = 1024
	}
	if h.wan != "" {
		if m, _ := filepath.Glob(rooted("/sys/class/net/" + h.wan + "/queues/rx-*")); len(m) > 0 {
			h.rxq = len(m)
		}
	}
	h.virt = a.virtKind(ctx)
	switch h.virt {
	case "openvz", "lxc", "lxc-libvirt", "docker", "podman", "systemd-nspawn", "wsl", "rkt":
		h.container = true
	}
	return h
}

// plan is the tuning for this server, fitted to its last check.
func (h host) plan() nodeproto.OptimizePlan {
	p := nodeproto.PlanFor(h.memMB, h.swapMB, h.cpus, h.rxq, h.container)
	p.Tailor(readProbe(optProbe))
	return p
}

// virtKind asks systemd-detect-virt once (it answers "none" with exit 1).
func (a *Agent) virtKind(ctx context.Context) string {
	a.virtOnce.Do(func() {
		out, _ := runCmd(ctx, 10*time.Second, "systemd-detect-virt")
		a.virt = strings.TrimSpace(out)
		if a.virt == "" || strings.ContainsAny(a.virt, " \n") {
			a.virt = "none"
		}
	})
	return a.virt
}

// wanIface is the interface of the default IPv4 route.
func wanIface() string {
	sc := bufio.NewScanner(bytes.NewReader(readProc("/proc/net/route")))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) >= 8 && f[1] == "00000000" && f[7] == "00000000" && nftNameRe.MatchString(f[0]) {
			return f[0]
		}
	}
	return ""
}

// renderSysctl is the sysctl file of optimize.sh for this plan.
func renderSysctl(p nodeproto.OptimizePlan, cc string, reserved []int) string {
	var b strings.Builder
	fmt.Fprintf(&b, `# MRSmith: оптимизация сети и ядра (как в remnanode-tools), RAM %d МБ, уровень %d
net.core.default_qdisc = fq
net.core.somaxconn = 65535
net.core.netdev_max_backlog = %d
net.core.netdev_budget = %d
net.core.netdev_budget_usecs = 8000
net.core.rmem_default = %d
net.core.wmem_default = %d
net.core.rmem_max = %d
net.core.wmem_max = %d
net.core.optmem_max = 65536

net.ipv4.tcp_congestion_control = %s
net.ipv4.tcp_rmem = 4096 131072 %d
net.ipv4.tcp_wmem = 4096 65536 %d
net.ipv4.tcp_notsent_lowat = 131072
net.ipv4.tcp_fastopen = 3
net.ipv4.tcp_slow_start_after_idle = 0
net.ipv4.tcp_mtu_probing = 1
net.ipv4.tcp_min_snd_mss = 512
net.ipv4.tcp_sack = 1
net.ipv4.tcp_window_scaling = 1
net.ipv4.tcp_no_metrics_save = 1
net.ipv4.tcp_ecn = 2
net.ipv4.tcp_tw_reuse = 1
net.ipv4.tcp_fin_timeout = 15
net.ipv4.tcp_keepalive_time = 1200
net.ipv4.tcp_keepalive_intvl = 30
net.ipv4.tcp_keepalive_probes = 5
net.ipv4.tcp_max_syn_backlog = %d
net.ipv4.tcp_max_tw_buckets = %d
net.ipv4.ip_local_port_range = 10000 65535
net.ipv4.udp_rmem_min = 16384
net.ipv4.udp_wmem_min = 16384

net.ipv4.tcp_syncookies = 1
net.ipv4.tcp_synack_retries = 2
net.ipv4.tcp_syn_retries = 3
net.ipv4.tcp_rfc1337 = 1
net.ipv4.conf.all.rp_filter = 2
net.ipv4.conf.default.rp_filter = 2
net.ipv4.conf.all.accept_source_route = 0
net.ipv4.conf.default.accept_source_route = 0
net.ipv4.conf.all.accept_redirects = 0
net.ipv4.conf.default.accept_redirects = 0
net.ipv4.conf.all.secure_redirects = 0
net.ipv4.conf.all.send_redirects = 0
net.ipv4.conf.default.send_redirects = 0
net.ipv4.icmp_echo_ignore_broadcasts = 1
net.ipv4.icmp_ignore_bogus_error_responses = 1
net.ipv6.conf.all.accept_redirects = 0
net.ipv6.conf.default.accept_redirects = 0
net.ipv6.conf.all.accept_source_route = 0

net.netfilter.nf_conntrack_max = %d
net.netfilter.nf_conntrack_tcp_timeout_established = 7440
net.netfilter.nf_conntrack_tcp_timeout_time_wait = 30

vm.swappiness = 10
vm.dirty_ratio = 10
vm.dirty_background_ratio = 5
vm.max_map_count = 262144
fs.file-max = 2097152
fs.nr_open = 2097152
fs.inotify.max_user_watches = 524288
fs.inotify.max_user_instances = 8192

kernel.panic = 10
kernel.panic_on_oops = 1
`, p.MemMB, p.Tier, p.Backlog, p.Budget, p.SockDef, p.SockDef, p.SockMax, p.SockMax, cc, p.SockMax, p.SockMax, p.SynBacklog, p.TimeWait, p.Conntrack)
	if p.TCPMem != "" {
		fmt.Fprintf(&b, "net.ipv4.tcp_mem = %s\n", p.TCPMem)
	}
	if len(reserved) > 0 {
		parts := make([]string, len(reserved))
		for i, port := range reserved {
			parts[i] = strconv.Itoa(port)
		}
		fmt.Fprintf(&b, "net.ipv4.ip_local_reserved_ports = %s\n", strings.Join(parts, ","))
	}
	return b.String()
}

// sysctlKeys reads "key = value" lines of a sysctl file.
func sysctlKeys(conf string) (keys []string, want map[string]string) {
	want = map[string]string{}
	for _, line := range strings.Split(conf, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.Join(strings.Fields(v), " ")
		if _, seen := want[k]; !seen {
			keys = append(keys, k)
		}
		want[k] = v
	}
	return keys, want
}

var sysctlKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z0-9_-]+)+$`)

func sysctlPath(key string) string { return "/proc/sys/" + strings.ReplaceAll(key, ".", "/") }

// unrooted is the path on the server of a path under the agent's root.
func unrooted(p string) string {
	rel, err := filepath.Rel(rootDir, p)
	if err != nil {
		return p
	}
	return "/" + filepath.ToSlash(rel)
}

// sysctlGet reads a kernel value with its whitespace squeezed ("", false when
// the kernel has no such key).
func sysctlGet(key string) (string, bool) {
	raw, err := os.ReadFile(procRoot + strings.TrimPrefix(sysctlPath(key), "/"))
	if err != nil {
		return "", false
	}
	return strings.Join(strings.Fields(string(raw)), " "), true
}

func sysctlSet(key, value string) error {
	return os.WriteFile(procRoot+strings.TrimPrefix(sysctlPath(key), "/"), []byte(value+"\n"), 0o644)
}

// verifySysctl compares the kernel with a sysctl file.
func verifySysctl(conf string) (ok, total int, bad []string) {
	keys, want := sysctlKeys(conf)
	for _, k := range keys {
		got, has := sysctlGet(k)
		if !has {
			continue
		}
		total++
		if got == want[k] {
			ok++
		} else {
			bad = append(bad, fmt.Sprintf("%s=%s (ждали %s)", k, got, want[k]))
		}
	}
	return ok, total, bad
}

// reservedPorts are services on ports of the local range (10000+): the
// kernel must not hand them out to outgoing connections.
func reservedPorts() []int {
	set := map[int]bool{}
	for _, p := range boundPorts() {
		if p >= 10000 {
			set[p] = true
		}
	}
	if s := readNodeState(); s != nil && s.NodePort >= 10000 {
		set[s.NodePort] = true
	}
	out := make([]int, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Ints(out)
	return out
}

// boundPorts are TCP ports in LISTEN and bound UDP ports, loopback included
// (as "ss -lntu" lists them).
func boundPorts() []int {
	set := map[int]bool{}
	for f, state := range map[string]string{"/proc/net/tcp": "0A", "/proc/net/tcp6": "0A", "/proc/net/udp": "07", "/proc/net/udp6": "07"} {
		sc := bufio.NewScanner(bytes.NewReader(readProc(f)))
		sc.Scan()
		for sc.Scan() {
			fl := strings.Fields(sc.Text())
			if len(fl) < 4 || fl[3] != state {
				continue
			}
			if _, port, ok := strings.Cut(fl[1], ":"); ok {
				if n, err := strconv.ParseUint(port, 16, 16); err == nil && n > 0 {
					set[int(n)] = true
				}
			}
		}
	}
	out := make([]int, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	return out
}

func (a *Agent) optimize(ctx context.Context, sp *nodeproto.OptimizeSpec, st *stepper) error {
	if sp == nil {
		sp = &nodeproto.OptimizeSpec{}
	}
	if sp.Rollback {
		return optRollback(ctx, st)
	}
	h := a.detectHost(ctx)
	p := h.plan()
	steps := [][2]string{
		{"check", "Проверка сервера"},
		{"modules", "Модули ядра (tcp_bbr, nf_conntrack)"},
		{"sysctl", "Параметры ядра (sysctl)"},
		{"limits", "Лимиты файловых дескрипторов"},
		{"journal", "Ограничение журнала systemd"},
		{"rps", "RPS/RFS"},
		{"qdisc", "Очередь fq на " + map[bool]string{true: h.wan, false: "интерфейсе"}[h.wan != ""]},
	}
	swap := sp.Swap && p.SwapMB > 0
	if swap {
		steps = append(steps, [2]string{"swap", fmt.Sprintf("Своп-файл %s, %d ГБ", optSwapFile, p.SwapMB/1024)})
	}
	_, hasCS := lookPath("cscli")
	if hasCS {
		steps = append(steps, [2]string{"crowdsec", "CrowdSec: память и CPU для маленькой ноды"})
	}
	st.plan(steps...)
	if err := st.do("check", func() (string, error) {
		if os.Geteuid() != 0 && rootDir == "/" {
			return "", errors.New("агент работает не от root")
		}
		if exists(rooted(rntSysctl)) {
			return "", errors.New("здесь уже стоит оптимизация remnanode-tools: откатите её в rnt (Оптимизация → Откатить), чтобы управляла панель")
		}
		note := fmt.Sprintf("RAM %d МБ (уровень %d), ядер %d, сеть %s", h.memMB, p.Tier, h.cpus, orDash(h.wan))
		if h.container {
			note += "; контейнер " + h.virt + ": ядро общее с хостом, часть параметров не применится"
		}
		return note, nil
	}); err != nil {
		return err
	}
	if err := st.do("modules", func() (string, error) { return optModules(ctx, p) }); err != nil {
		return err
	}
	if err := st.do("sysctl", func() (string, error) { return optApplySysctl(ctx, p) }); err != nil {
		return err
	}
	if err := st.do("limits", func() (string, error) { return optApplyLimits(ctx) }); err != nil {
		return err
	}
	if err := st.do("journal", func() (string, error) { return optApplyJournal(ctx, p) }); err != nil {
		return err
	}
	if err := st.do("rps", func() (string, error) { return optApplyRPS(ctx, h, p) }); err != nil {
		return err
	}
	if err := st.do("qdisc", func() (string, error) { return optApplyQdisc(ctx, h.wan) }); err != nil {
		return err
	}
	if swap {
		if err := st.do("swap", func() (string, error) { return optMakeSwap(ctx, p.SwapMB) }); err != nil {
			return err
		}
	}
	if hasCS {
		return st.do("crowdsec", func() (string, error) { return crowdsecTune(ctx) })
	}
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func optModules(ctx context.Context, p nodeproto.OptimizePlan) (string, error) {
	if err := putFile(optModLoad, []byte("tcp_bbr\nnf_conntrack\n"), 0o644); err != nil {
		return "", err
	}
	_, _ = runCmd(ctx, 30*time.Second, "modprobe", "tcp_bbr")
	_, _ = runCmd(ctx, 30*time.Second, "modprobe", "nf_conntrack")
	hs := p.Conntrack / 4
	if err := putFile(optModProbe, fmt.Appendf(nil, "options nf_conntrack hashsize=%d\n", hs), 0o644); err != nil {
		return "", err
	}
	_ = os.WriteFile(rooted("/sys/module/nf_conntrack/parameters/hashsize"), []byte(strconv.Itoa(hs)), 0o644)
	if v, _ := sysctlGet("net.ipv4.tcp_available_congestion_control"); !strings.Contains(" "+v+" ", " bbr ") {
		return "BBR в этом ядре нет — будет cubic", nil
	}
	return "", nil
}

func optApplySysctl(ctx context.Context, p nodeproto.OptimizePlan) (string, error) {
	cc := "cubic"
	if v, _ := sysctlGet("net.ipv4.tcp_available_congestion_control"); strings.Contains(" "+v+" ", " bbr ") {
		cc = "bbr"
	}
	conf := renderSysctl(p, cc, reservedPorts())
	if err := optSnapshot(conf); err != nil {
		return "", fmt.Errorf("исходные значения не сохранены, ничего не менял: %v", err)
	}
	if err := putFile(optSysctl, []byte(conf), 0o644); err != nil {
		return "", err
	}
	_ = os.Remove(rooted(optSysctlOld))
	_ = os.Remove(rooted(optKept)) // these values have not been through a reboot
	// -e skips keys this kernel lacks; a container refuses some: the check
	// below says which.
	_, _ = runCmd(ctx, time.Minute, "sysctl", "-e", "-p", rooted(optSysctl))
	ok, total, _ := verifySysctl(conf)
	return fmt.Sprintf("применено %d из %d, %s", ok, total, cc), nil
}

// optSnapshot saves the kernel values before the first apply.
func optSnapshot(conf string) error {
	orig := filepath.Join(rooted(optStateDir), "sysctl.orig")
	if exists(orig) {
		return nil
	}
	keys, _ := sysctlKeys(conf)
	var b strings.Builder
	for _, k := range keys {
		if v, ok := sysctlGet(k); ok && v != "" {
			fmt.Fprintf(&b, "%s\t%s\n", k, v)
		}
	}
	if wan := wanIface(); wan != "" {
		m, _ := filepath.Glob(rooted("/sys/class/net/" + wan + "/queues/rx-*/rps_cpus"))
		var rb strings.Builder
		for _, q := range m {
			if raw, err := os.ReadFile(q); err == nil {
				fmt.Fprintf(&rb, "%s\t%s\n", unrooted(q), strings.TrimSpace(string(raw)))
			}
		}
		if rb.Len() > 0 {
			if err := putFile(optStateDir+"/rps.orig", []byte(rb.String()), 0o600); err != nil {
				return err
			}
		}
	}
	return putFile(optStateDir+"/sysctl.orig", []byte(b.String()), 0o600)
}

func optApplyLimits(ctx context.Context) (string, error) {
	limits := "*    soft nofile 1048576\n*    hard nofile 1048576\nroot soft nofile 1048576\nroot hard nofile 1048576\n"
	if err := putFile(optLimits, []byte(limits), 0o644); err != nil {
		return "", err
	}
	if err := putFile(optSystemd, []byte("[Manager]\nDefaultLimitNOFILE=1048576:1048576\n"), 0o644); err != nil {
		return "", err
	}
	_, _ = runCmd(ctx, time.Minute, "systemctl", "daemon-reexec")
	return "nofile 1 048 576", nil
}

func optApplyJournal(ctx context.Context, p nodeproto.OptimizePlan) (string, error) {
	conf := fmt.Sprintf("[Journal]\nSystemMaxUse=%dM\nSystemMaxFileSize=64M\nRuntimeMaxUse=64M\nMaxRetentionSec=1month\n", p.JournalMB)
	if err := putFile(optJournal, []byte(conf), 0o644); err != nil {
		return "", err
	}
	_, _ = runCmd(ctx, time.Minute, "systemctl", "restart", "systemd-journald")
	return fmt.Sprintf("не больше %d МБ", p.JournalMB), nil
}

// rpsScript spreads the packets of the network card over all cores at boot.
const rpsScript = `#!/bin/sh
# MRSmith: RPS/RFS — раскидать входящие пакеты по всем ядрам
nic="$1"
[ -n "$nic" ] || nic=$(ip -4 route show default | awk '{for(i=1;i<NF;i++) if($i=="dev"){print $(i+1); exit}}')
[ -d "/sys/class/net/$nic/queues" ] || exit 0
n=$(nproc)
mask=$(awk -v n="$n" 'BEGIN{ s=""; while (n > 0) { b = (n >= 32 ? 32 : n); v = (b == 32 ? 4294967295 : 2^b - 1); s = (s == "" ? sprintf("%x", v) : sprintf("%x,%s", v, s)); n -= b } print s }')
echo 32768 > /proc/sys/net/core/rps_sock_flow_entries
for q in /sys/class/net/"$nic"/queues/rx-*; do
    echo "$mask" > "$q/rps_cpus" 2>/dev/null
    echo 4096 > "$q/rps_flow_cnt" 2>/dev/null
done
echo "mrsmith-rps: $nic mask=$mask"
`

func optApplyRPS(ctx context.Context, h host, p nodeproto.OptimizePlan) (string, error) {
	if !p.RPS || h.wan == "" {
		if exists(rooted(optRPSUnit)) {
			_, _ = runCmd(ctx, 30*time.Second, "systemctl", "disable", "--now", optRPSRef)
		}
		_ = os.Remove(rooted(optRPSUnit))
		_ = os.Remove(rooted(optRPSBin))
		return fmt.Sprintf("не нужен: ядер %d, очередей сетевой карты %d", h.cpus, h.rxq), errSkip
	}
	if err := putFile(optRPSBin, []byte(rpsScript), 0o755); err != nil {
		return "", err
	}
	unit := fmt.Sprintf(`[Unit]
Description=MRSmith: RPS/RFS on %[1]s
After=network-online.target
Wants=network-online.target

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=%[2]s %[1]s

[Install]
WantedBy=multi-user.target
`, h.wan, optRPSBin)
	if err := putFile(optRPSUnit, []byte(unit), 0o644); err != nil {
		return "", err
	}
	_, _ = runCmd(ctx, 30*time.Second, "systemctl", "daemon-reload")
	_, _ = runCmd(ctx, 30*time.Second, "systemctl", "enable", optRPSRef)
	if _, err := runCmd(ctx, 30*time.Second, "systemctl", "restart", optRPSRef); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s, %d ядер", h.wan, h.cpus), nil
}

// optApplyQdisc puts fq on a single-queue card now (default_qdisc covers
// interfaces made later).
func optApplyQdisc(ctx context.Context, wan string) (string, error) {
	if wan == "" {
		return "нет маршрута по умолчанию", errSkip
	}
	out, err := runCmd(ctx, 15*time.Second, "tc", "qdisc", "show", "dev", wan, "root")
	if err != nil {
		return "нет tc", errSkip
	}
	root := ""
	if f := strings.Fields(out); len(f) > 1 {
		root = f[1]
	}
	txq, _ := filepath.Glob(rooted("/sys/class/net/" + wan + "/queues/tx-*"))
	if root == "fq" || root == "mq" || len(txq) > 1 {
		return "уже " + orDash(root), errSkip
	}
	if _, err := runCmd(ctx, 15*time.Second, "tc", "qdisc", "replace", "dev", wan, "root", "fq"); err != nil {
		return "", err
	}
	return "fq вместо " + orDash(root), nil
}

func optMakeSwap(ctx context.Context, sizeMB int) (string, error) {
	if exists(rooted(optSwapFile)) {
		return optSwapFile + " уже есть", errSkip
	}
	total, used := diskUsage(rootDir)
	if free := int((total - used) >> 20); total > 0 && free < sizeMB+1024 {
		return "", fmt.Errorf("на диске свободно %d МБ, нужно %d", free, sizeMB+1024)
	}
	f := rooted(optSwapFile)
	if _, err := runCmd(ctx, 5*time.Minute, "fallocate", "-l", fmt.Sprintf("%dM", sizeMB), f); err != nil {
		if _, err := runCmd(ctx, 15*time.Minute, "dd", "if=/dev/zero", "of="+f, "bs=1M", fmt.Sprintf("count=%d", sizeMB), "status=none"); err != nil {
			_ = os.Remove(f)
			return "", err
		}
	}
	_ = os.Chmod(f, 0o600)
	for _, c := range [][]string{{"mkswap", f}, {"swapon", f}} {
		if _, err := runCmd(ctx, 2*time.Minute, c[0], c[1:]...); err != nil {
			_ = os.Remove(f)
			return "", err
		}
	}
	fstab, _ := os.ReadFile(rooted("/etc/fstab"))
	if !swapInFstab(string(fstab)) {
		line := optSwapFile + " none swap sw 0 0\n"
		if len(fstab) > 0 && !bytes.HasSuffix(fstab, []byte("\n")) {
			line = "\n" + line
		}
		if err := putFile("/etc/fstab", append(fstab, line...), 0o644); err != nil {
			return "", err
		}
	}
	if err := putFile(optStateDir+"/swap.ours", []byte(optSwapFile+"\n"), 0o600); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d МБ", sizeMB), nil
}

func swapInFstab(fstab string) bool {
	for _, line := range strings.Split(fstab, "\n") {
		if f := strings.Fields(line); len(f) > 0 && f[0] == optSwapFile {
			return true
		}
	}
	return false
}

func optRollback(ctx context.Context, st *stepper) error {
	orig := filepath.Join(rooted(optStateDir), "sysctl.orig")
	if !exists(rooted(optSysctl)) && !exists(rooted(optSysctlOld)) && !exists(orig) {
		return errors.New("оптимизация агентом не применялась — откатывать нечего")
	}
	st.plan(
		[2]string{"sysctl", "Исходные значения ядра"},
		[2]string{"files", "Лимиты, журнал, модули"},
		[2]string{"rps", "RPS"},
		[2]string{"swap", "Своп-файл"},
	)
	if err := st.do("sysctl", func() (string, error) {
		for _, f := range []string{optSysctl, optSysctlOld, optKept} {
			_ = os.Remove(rooted(f))
		}
		raw, err := os.ReadFile(orig)
		if err != nil {
			return "исходные значения не сохранялись", nil
		}
		n, failed := 0, 0
		for _, line := range strings.Split(string(raw), "\n") {
			k, v, ok := strings.Cut(line, "\t")
			if !ok || !sysctlKeyRe.MatchString(k) {
				continue
			}
			if sysctlSet(k, v) == nil {
				n++
			} else {
				failed++
			}
		}
		_ = os.Remove(orig)
		if failed > 0 {
			return fmt.Sprintf("возвращены исходные значения: %d, не удалось: %d", n, failed), nil
		}
		return fmt.Sprintf("возвращены исходные значения: %d", n), nil
	}); err != nil {
		return err
	}
	if err := st.do("files", func() (string, error) {
		for _, f := range []string{optLimits, optSystemd, optJournal, optModLoad, optModProbe} {
			_ = os.Remove(rooted(f))
		}
		crowdsecUntune(ctx)
		_, _ = runCmd(ctx, time.Minute, "systemctl", "daemon-reexec")
		_, _ = runCmd(ctx, time.Minute, "systemctl", "restart", "systemd-journald")
		return "", nil
	}); err != nil {
		return err
	}
	if err := st.do("rps", func() (string, error) {
		if !exists(rooted(optRPSUnit)) {
			_ = os.Remove(filepath.Join(rooted(optStateDir), "rps.orig"))
			return "не включался", errSkip
		}
		_, _ = runCmd(ctx, 30*time.Second, "systemctl", "disable", "--now", optRPSRef)
		_ = os.Remove(rooted(optRPSUnit))
		_ = os.Remove(rooted(optRPSBin))
		_, _ = runCmd(ctx, 30*time.Second, "systemctl", "daemon-reload")
		if raw, err := os.ReadFile(filepath.Join(rooted(optStateDir), "rps.orig")); err == nil {
			for _, line := range strings.Split(string(raw), "\n") {
				q, v, ok := strings.Cut(line, "\t")
				if ok && strings.HasPrefix(q, "/sys/class/net/") && strings.HasSuffix(q, "/rps_cpus") && !strings.Contains(q, "..") {
					_ = os.WriteFile(rooted(q), []byte(v), 0o644)
				}
			}
			_ = os.Remove(filepath.Join(rooted(optStateDir), "rps.orig"))
		}
		return "", nil
	}); err != nil {
		return err
	}
	return st.do("swap", func() (string, error) {
		mark := filepath.Join(rooted(optStateDir), "swap.ours")
		if !exists(mark) {
			return "агент своп не создавал", errSkip
		}
		_, _ = runCmd(ctx, 5*time.Minute, "swapoff", rooted(optSwapFile))
		if fstab, err := os.ReadFile(rooted("/etc/fstab")); err == nil && swapInFstab(string(fstab)) {
			var keep []string
			for _, line := range strings.Split(string(fstab), "\n") {
				if f := strings.Fields(line); len(f) > 0 && f[0] == optSwapFile {
					continue
				}
				keep = append(keep, line)
			}
			if err := putFile("/etc/fstab", []byte(strings.Join(keep, "\n")), 0o644); err != nil {
				return "", err
			}
		}
		_ = os.Remove(rooted(optSwapFile))
		_ = os.Remove(mark)
		return "", nil
	})
}
