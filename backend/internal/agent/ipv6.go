package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"mrsmith/internal/nodeproto"
)

// IPv6 off the way remnanode-tools does it (modules/ipv6.sh). The sysctl
// alone breaks things: ifup fails on the inet6 parts of
// /etc/network/interfaces and takes networking.service with it, services on
// ::1 fail, and systemd-networkd turns IPv6 on again. So ::1 stays, the
// inet6 parts move to a copy, netplan gets a file without IPv6, and the
// agent watches (keep.go). ipv6.disable=1 would be shorter, but then nginx
// cannot even open "listen [::]:443".

const (
	ip6Conf    = "/proc/sys/net/ipv6/conf/"
	ip6Sysctl  = "/etc/sysctl.d/zz-mrsmith-ipv6.conf"
	ip6Netplan = "/etc/netplan/90-mrsmith-no-ipv6.yaml"
	ip6Backup  = "/var/lib/mrsmith-agent/ipv6"
	ip6Rule    = `# MRSmith: IPv6 выключен, ::1 работает
net.ipv6.conf.all.disable_ipv6 = 1
net.ipv6.conf.default.disable_ipv6 = 1
net.ipv6.conf.lo.disable_ipv6 = 0
`
	rntIP6Backup  = "/var/lib/remnanode-tools/ipv6"
	rntIP6Netplan = "/etc/netplan/90-remnanode-tools-no-ipv6.yaml"
)

// An interface may have dots in its name, so these are not sysctl keys.
func ip6Path(iface string) string {
	return procRoot + strings.TrimPrefix(ip6Conf, "/") + iface + "/disable_ipv6"
}

func ip6Get(iface string) string {
	raw, _ := os.ReadFile(ip6Path(iface))
	return strings.TrimSpace(string(raw))
}

func ip6Set(iface string, off bool) error {
	v := "0\n"
	if off {
		v = "1\n"
	}
	return os.WriteFile(ip6Path(iface), []byte(v), 0o644)
}

// ip6Kernel: the kernel has IPv6 at all.
func ip6Kernel() bool { return exists(procRoot + "proc/net/if_inet6") }

// ip6Links are the interfaces to the outside: network cards and the one with
// the default route. Docker's bridges and tunnels are not: they set IPv6 for
// themselves.
func ip6Links() []string {
	wan := wanIface()
	dirs, _ := filepath.Glob(procRoot + strings.TrimPrefix(ip6Conf, "/") + "*")
	var out []string
	for _, d := range dirs {
		n := filepath.Base(d)
		if n != "all" && n != "default" && n != "lo" && (n == wan || exists(filepath.Join(rooted("/sys/class/net"), n, "device"))) {
			out = append(out, n)
		}
	}
	return out
}

// ip6Live are the outer interfaces with IPv6 on.
func ip6Live() []string {
	var out []string
	for _, n := range ip6Links() {
		if ip6Get(n) == "0" {
			out = append(out, n)
		}
	}
	return out
}

func ipv6Status(ctx context.Context) *nodeproto.IPv6Status {
	st := &nodeproto.IPv6Status{
		State: "on", Ours: exists(rooted(ip6Sysctl)), Foreign: rntIPv6Off(),
	}
	if !ip6Kernel() {
		st.State, st.NoLoopback = "kernel", true
		st.Broken = len(ifacesWithIPv6()) > 0
		return st
	}
	live := ip6Live()
	switch {
	case len(live) == 0 && ip6Get("all") == "1", len(live) == 0 && len(ip6Links()) > 0:
		st.State = "off"
	case ip6Get("all") == "1" || st.Ours:
		st.State, st.Live = "partial", live
	}
	if st.State == "on" {
		st.Addrs = ip6Addrs()
		return st
	}
	st.NoLoopback = ip6Get("lo") == "1"
	st.Broken = len(ifacesWithIPv6()) > 0
	return st
}

// ip6Addrs are the public IPv6 addresses of the server.
func ip6Addrs() []string {
	links := ip6Links()
	var out []string
	for _, line := range strings.Split(string(readProc("/proc/net/if_inet6")), "\n") {
		f := strings.Fields(line)
		if len(f) != 6 || f[3] != "00" || !slices.Contains(links, f[5]) || len(out) == 4 {
			continue
		}
		if raw, err := hex.DecodeString(f[0]); err == nil {
			if ip, ok := netip.AddrFromSlice(raw); ok && !ip.IsPrivate() {
				out = append(out, ip.String())
			}
		}
	}
	return out
}

func rntIPv6Off() bool {
	m, _ := filepath.Glob(rooted(rntIP6Backup) + "/*.orig")
	return len(m) > 0 || exists(rooted(rntIP6Netplan))
}

func (a *Agent) ipv6(ctx context.Context, sp *nodeproto.IPv6Spec, st *stepper) error {
	if sp == nil {
		return errors.New("не сказано, выключить IPv6 или включить")
	}
	if os.Geteuid() != 0 && rootDir == "/" {
		return errors.New("агент работает не от root")
	}
	if rntIPv6Off() {
		return errors.New("IPv6 выключал remnanode-tools, копии настроек сети у него: управляйте им там же (rnt → IPv6)")
	}
	if sp.Off {
		return a.ipv6Off(ctx, st)
	}
	return ipv6On(ctx, st)
}

// dial4 checks that an address answers over IPv4; tests replace it.
var dial4 = func(ctx context.Context, addr string) error {
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp4", addr)
	if err != nil {
		return err
	}
	return conn.Close()
}

// panelOver4: the agent reaches the panel without IPv6.
func (a *Agent) panelOver4(ctx context.Context) error {
	u, err := url.Parse(a.cfg.Panel)
	if err != nil {
		return err
	}
	host, port := u.Hostname(), u.Port()
	if ip, err := netip.ParseAddr(host); host == "localhost" || err == nil && ip.IsLoopback() {
		return nil
	}
	if port == "" {
		port = map[bool]string{true: "443", false: "80"}[u.Scheme == "https"]
	}
	return dial4(ctx, net.JoinHostPort(host, port))
}

// onlyIPv6DNS: /etc/resolv.conf names IPv6 servers and no other.
func onlyIPv6DNS() bool {
	v4, v6 := 0, 0
	raw, _ := os.ReadFile(rooted("/etc/resolv.conf"))
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "nameserver" {
			continue
		}
		host, _, _ := strings.Cut(f[1], "%")
		if ip, err := netip.ParseAddr(host); err != nil || ip.Is4() || ip.IsLoopback() {
			v4++
		} else {
			v6++
		}
	}
	return v6 > 0 && v4 == 0
}

func (a *Agent) ipv6Off(ctx context.Context, st *stepper) error {
	ifaces, wgs, plan := ifacesWithIPv6(), wgWithIPv6(), netplanUsed()
	steps := [][2]string{
		{"check", "Проверка: IPv4, DNS и связь с панелью"},
		{"off", "Выключение IPv6, ::1 остаётся"},
	}
	if len(ifaces) > 0 {
		steps = append(steps, [2]string{"ifaces", "IPv6 из /etc/network/interfaces — в копию"})
	}
	if plan {
		steps = append(steps, [2]string{"netplan", "netplan без IPv6"})
	}
	if len(wgs) > 0 {
		steps = append(steps, [2]string{"wg", "IPv6 из настроек WireGuard — в копию"})
	}
	steps = append(steps, [2]string{"service", "Служба networking"})
	st.plan(steps...)

	if err := st.do("check", func() (string, error) {
		switch {
		case wanIface() == "":
			return "", errors.New("у сервера нет маршрута IPv4: без IPv6 он остался бы без сети")
		case onlyIPv6DNS():
			return "", errors.New("в /etc/resolv.conf только IPv6-серверы DNS: добавьте IPv4, например 1.1.1.1, иначе имена перестанут находиться")
		}
		if err := a.panelOver4(ctx); err != nil {
			return "", fmt.Errorf("панель не отвечает по IPv4, без IPv6 агент потерял бы с ней связь: %v", err)
		}
		return "", nil
	}); err != nil {
		return err
	}
	if err := st.do("off", func() (string, error) {
		if !ip6Kernel() {
			return "уже выключен в ядре параметром ipv6.disable=1", errSkip
		}
		was := ip6Live()
		if err := putFile(ip6Sysctl, []byte(ip6Rule), 0o644); err != nil {
			return "", err
		}
		// "all" takes ::1 along, "lo" brings it back.
		_ = ip6Set("all", true)
		_ = ip6Set("default", true)
		_ = ip6Set("lo", false)
		for _, n := range ip6Live() {
			_ = ip6Set(n, true)
		}
		// Connections to the panel over IPv6 are dead now.
		a.client.http.CloseIdleConnections()
		var err error
		if live := ip6Live(); len(live) > 0 {
			err = fmt.Errorf("ядро не дало выключить IPv6 на %s (так бывает в контейнерах)", strings.Join(live, ", "))
		} else if err = a.panelOver4(ctx); err != nil {
			err = fmt.Errorf("без IPv6 панель перестала отвечать, IPv6 включён обратно: %v", err)
		}
		if err != nil {
			_ = os.Remove(rooted(ip6Sysctl))
			ip6AllOn(was)
			return "", err
		}
		return "", nil
	}); err != nil {
		return err
	}
	// From here on IPv6 is off and the server is reachable: what fails now
	// does not undo that and does not stop the rest, but the job says so.
	var errs []error
	if len(ifaces) > 0 {
		errs = append(errs, st.do("ifaces", func() (string, error) { return cleanIfaces(ctx, ifaces) }))
	}
	if plan {
		errs = append(errs, st.do("netplan", func() (string, error) { return netplanOff(ctx) }))
	}
	if len(wgs) > 0 {
		errs = append(errs, st.do("wg", func() (string, error) { return cleanWG(wgs) }))
	}
	errs = append(errs, st.do("service", func() (string, error) { return networkingReset(ctx) }))
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("IPv6 выключен, но не всё получилось: %w", err)
	}
	return nil
}

// networkingReset clears the mark of a networking.service that failed only
// because of IPv6. It is not restarted: that could cut the server off.
func networkingReset(ctx context.Context) (string, error) {
	const unit = "networking.service"
	if _, err := runCmd(ctx, 15*time.Second, "systemctl", "is-failed", "--quiet", unit); err != nil {
		return "сбоев нет", errSkip
	}
	out, _ := runCmd(ctx, 30*time.Second, "journalctl", "-b", "-u", unit, "--no-pager")
	if !strings.Contains(out, "IPv6 is disabled") {
		return "в сбое, но не из-за IPv6: причина в journalctl -b -u networking", errSkip
	}
	if len(ifacesWithIPv6()) > 0 {
		return "", errors.New("networking.service падает из-за inet6 в /etc/network/interfaces")
	}
	_, _ = runCmd(ctx, 15*time.Second, "systemctl", "reset-failed", unit)
	return "падала из-за IPv6 в interfaces: причина убрана, отметка о сбое снята", nil
}

// ip6AllOn turns IPv6 on for every interface.
func ip6AllOn(links []string) {
	for _, n := range append([]string{"all", "default", "lo"}, links...) {
		_ = ip6Set(n, false)
	}
}

func ipv6On(ctx context.Context, st *stepper) error {
	saved, _ := filepath.Glob(rooted(ip6Backup) + "/*.orig")
	plan := exists(rooted(ip6Netplan))
	steps := [][2]string{{"rules", "Запреты в sysctl"}, {"on", "Включение IPv6"}}
	if len(saved) > 0 {
		steps = append(steps, [2]string{"files", "Возврат настроек сети из копии"})
	}
	if plan {
		steps = append(steps, [2]string{"netplan", "netplan снова с IPv6"})
	}
	st.plan(steps...)
	if err := st.do("rules", func() (string, error) {
		if !ip6Kernel() {
			return "", errors.New("IPv6 выключен в ядре параметром ipv6.disable=1: уберите его из /etc/default/grub, выполните update-grub и перезагрузите сервер")
		}
		_ = os.Remove(rooted(ip6Sysctl))
		return dropIPv6Rules()
	}); err != nil {
		return err
	}
	if err := st.do("on", func() (string, error) {
		ip6AllOn(ip6Links())
		if len(ip6Links()) > 0 && len(ip6Live()) == 0 {
			return "", errors.New("ядро не дало включить IPv6 (так бывает в контейнерах)")
		}
		return "адреса, прописанные вручную, вернутся после перезагрузки", nil
	}); err != nil {
		return err
	}
	var errs []error
	if len(saved) > 0 {
		errs = append(errs, st.do("files", restoreIPv6))
	}
	if plan {
		errs = append(errs, st.do("netplan", func() (string, error) {
			_ = os.Remove(rooted(ip6Netplan))
			_, err := runCmd(ctx, time.Minute, "netplan", "generate")
			return "", err
		}))
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("IPv6 включён, но не всё получилось: %w", err)
	}
	return nil
}

// ---- files --------------------------------------------------------------------

var ip6OffLine = regexp.MustCompile(`(?m)^[ \t]*-?net[./]ipv6[./]conf[./][^=\n]*disable_ipv6[ \t]*=[ \t]*1[ \t]*(\n|$)`)

// dropIPv6Rules takes "disable_ipv6 = 1" out of the other sysctl files.
func dropIPv6Rules() (string, error) {
	files, _ := filepath.Glob(rooted("/etc/sysctl.d/*.conf"))
	files = append(files, rooted("/etc/sysctl.conf"))
	var done []string
	for _, f := range files {
		real, err := filepath.EvalSymlinks(f)
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(real)
		if err != nil || !ip6OffLine.Match(raw) {
			continue
		}
		if err := saveCopy(real, ".sysctl", raw); err != nil {
			return "", err
		}
		if err := rewrite(real, ip6OffLine.ReplaceAll(raw, nil)); err != nil {
			return "", err
		}
		done = append(done, unrooted(real))
	}
	if len(done) == 0 {
		return "", nil
	}
	return "запрет убран и из " + strings.Join(done, ", ") + ", копии в " + ip6Backup, nil
}

// copyPath is where the copy of a file goes: its path with % for /.
func copyPath(file, ext string) string {
	return filepath.Join(rooted(ip6Backup), strings.ReplaceAll(unrooted(file), "/", "%")+ext)
}

func saveCopy(file, ext string, data []byte) error {
	// WireGuard files hold keys: nobody else may read the copies.
	if err := os.MkdirAll(rooted(ip6Backup), 0o700); err != nil {
		return err
	}
	return writeFile(copyPath(file, ext), data, 0o600, false)
}

// rewrite changes a file in place: its owner, mode and links stay.
func rewrite(file string, data []byte) error {
	fi, err := os.Stat(file)
	if err != nil {
		return err
	}
	return writeFile(file, data, fi.Mode().Perm(), true)
}

func fileSum(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

// moveOut puts the cleaned text into the file, keeps the original and the sum
// of what was written: a file changed since then is not overwritten later.
func moveOut(file string, orig, text []byte) error {
	// A copy of an earlier switch-off is kept under another name.
	if old, err := os.ReadFile(copyPath(file, ".orig")); err == nil && !bytes.Equal(old, orig) {
		if err := os.Rename(copyPath(file, ".orig"), copyPath(file, ".old-"+fileSum(old)[:8])); err != nil {
			return err
		}
	}
	if err := saveCopy(file, ".orig", orig); err != nil {
		return err
	}
	if err := saveCopy(file, ".sha", []byte(fileSum(text))); err != nil {
		return err
	}
	return rewrite(file, text)
}

func forgetCopy(file string) {
	_ = os.Remove(copyPath(file, ".orig"))
	_ = os.Remove(copyPath(file, ".sha"))
}

// restoreIPv6 puts the originals back.
func restoreIPv6() (string, error) {
	saved, _ := filepath.Glob(rooted(ip6Backup) + "/*.orig")
	var back, left []string
	for _, c := range saved {
		file := rooted(strings.ReplaceAll(strings.TrimSuffix(filepath.Base(c), ".orig"), "%", "/"))
		orig, err := os.ReadFile(c)
		if err != nil {
			return "", err
		}
		sum, _ := os.ReadFile(copyPath(file, ".sha"))
		if now, err := os.ReadFile(file); err != nil || fileSum(now) != string(sum) {
			left = append(left, unrooted(file))
			continue
		}
		if err := rewrite(file, orig); err != nil {
			return "", err
		}
		forgetCopy(file)
		back = append(back, unrooted(file))
	}
	note := ""
	if len(back) > 0 {
		note = "возвращено: " + strings.Join(back, ", ")
	}
	if len(left) > 0 {
		return note, fmt.Errorf("%s: изменён после выключения, оставлен как есть; прежний вариант в %s", strings.Join(left, ", "), ip6Backup)
	}
	return note, nil
}

// cleaned is a file and what it should become.
type cleaned struct {
	path       string
	orig, text []byte
}

func paths(list []cleaned) string {
	out := make([]string, len(list))
	for i, c := range list {
		out[i] = unrooted(c.path)
	}
	return strings.Join(out, ", ")
}

// ---- ifupdown -----------------------------------------------------------------

func ifaceFiles() []string {
	files, _ := filepath.Glob(rooted("/etc/network/interfaces.d/*"))
	return append([]string{rooted("/etc/network/interfaces")}, files...)
}

// ifacesWithIPv6 are the files of ifupdown that would fail without IPv6.
func ifacesWithIPv6() []cleaned {
	if _, ok := lookPath("ifup"); !ok {
		return nil
	}
	var all []cleaned
	v6, other := map[string]bool{}, map[string]bool{}
	for _, f := range ifaceFiles() {
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		all = append(all, cleaned{path: f, orig: raw})
		for _, line := range strings.Split(string(raw), "\n") {
			if w := strings.Fields(line); len(w) >= 3 && w[0] == "iface" {
				if w[2] == "inet6" {
					v6[w[1]] = w[1] != "lo"
				} else {
					other[w[1]] = true
				}
			}
		}
	}
	// An interface left with no part at all must leave "auto" too, or
	// "ifup -a" fails on it.
	only := map[string]bool{}
	for n, yes := range v6 {
		only[n] = yes && !other[n]
	}
	var out []cleaned
	for _, c := range all {
		if c.text = []byte(ifaceClean(string(c.orig), only)); !bytes.Equal(c.text, c.orig) {
			out = append(out, c)
		}
	}
	return out
}

var (
	ifaceStanza = regexp.MustCompile(`^(iface|auto|mapping|source|source-directory|rename|no-auto-down|no-scripts|allow-.+)$`)
	ifaceHook   = regexp.MustCompile(`^(up|down|pre-up|post-up|pre-down|post-down)$`)
	// An IPv6 command: "-6", inet6, "::" or a full address. A MAC has six
	// groups, not eight.
	ip6Text = regexp.MustCompile(`[ \t]-6([ \t]|$)|inet6|::|([0-9a-fA-F]+:){7}[0-9a-fA-F]+`)
)

// ifaceClean takes the inet6 parts (but lo's) and the IPv6 commands out of an
// interfaces file; only are the interfaces that have nothing else.
func ifaceClean(text string, only map[string]bool) string {
	var out []string
	skip := false
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		from := i
		for strings.HasSuffix(lines[i], "\\") && i+1 < len(lines) {
			i++
		}
		whole := lines[from : i+1]
		f := strings.Fields(strings.Join(whole, "\n"))
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			out = append(out, whole...)
			continue
		}
		if ifaceStanza.MatchString(f[0]) {
			skip = f[0] == "iface" && len(f) >= 3 && f[2] == "inet6" && f[1] != "lo"
		}
		if f[0] == "auto" || strings.HasPrefix(f[0], "allow-") {
			keep := slices.DeleteFunc(slices.Clone(f[1:]), func(n string) bool { return only[n] })
			if len(keep) == len(f)-1 {
				out = append(out, whole...)
			} else if len(keep) > 0 {
				out = append(out, f[0]+" "+strings.Join(keep, " "))
			}
			continue
		}
		if skip || ifaceHook.MatchString(f[0]) && ip6Text.MatchString(strings.Join(whole, "\n")) {
			continue
		}
		out = append(out, whole...)
	}
	return strings.Join(out, "\n")
}

// cleanIfaces changes the files and has ifquery read them; what it refuses
// goes back.
func cleanIfaces(ctx context.Context, list []cleaned) (string, error) {
	_, err := runCmd(ctx, 15*time.Second, "ifquery", "-l")
	valid := err == nil
	for i, c := range list {
		if err := moveOut(c.path, c.orig, c.text); err != nil {
			undo(list[:i+1])
			return "", err
		}
	}
	if valid {
		if _, err := runCmd(ctx, 15*time.Second, "ifquery", "-l"); err != nil {
			undo(list)
			return "", fmt.Errorf("ifquery не принял файлы без IPv6, вернул как было: networking.service упадёт при загрузке: %v", err)
		}
	}
	return paths(list) + ", копия в " + ip6Backup, nil
}

func undo(list []cleaned) {
	for _, c := range list {
		_ = rewrite(c.path, c.orig)
		forgetCopy(c.path)
	}
}

// ---- netplan ------------------------------------------------------------------

func netplanUsed() bool {
	if _, ok := lookPath("netplan"); !ok {
		return false
	}
	files, _ := filepath.Glob(rooted("/etc/netplan/*.yaml"))
	return slices.ContainsFunc(files, func(f string) bool { return unrooted(f) != ip6Netplan })
}

// netplanKinds are the sections whose interfaces systemd-networkd sets up.
var netplanKinds = []string{"ethernets", "bonds", "bridges", "vlans"}

// netplanOff writes a file that turns off link-local, RA and DHCPv6 on every
// interface of netplan. An address set by hand cannot be taken away that way
// (netplan joins the lists of all files): the agent turns IPv6 off again
// after the boot.
func netplanOff(ctx context.Context) (string, error) {
	_ = os.Remove(rooted(ip6Netplan))
	out, err := runCmd(ctx, 30*time.Second, "netplan", "get", "all")
	if err != nil {
		return "", err
	}
	var in struct {
		Network map[string]yaml.Node `yaml:"network"`
	}
	if err := yaml.Unmarshal([]byte(out), &in); err != nil {
		return "", fmt.Errorf("ответ netplan не разобран: %v", err)
	}
	type noIPv6 struct {
		LinkLocal []string `yaml:"link-local"`
		AcceptRA  bool     `yaml:"accept-ra"`
		DHCP6     bool     `yaml:"dhcp6"`
	}
	conf := map[string]any{"version": 2}
	var static []string
	for _, kind := range netplanKinds {
		node, ok := in.Network[kind]
		var links map[string]struct {
			Addresses []yaml.Node `yaml:"addresses"`
		}
		if !ok || node.Decode(&links) != nil || len(links) == 0 {
			continue
		}
		part := map[string]noIPv6{}
		for name, l := range links {
			part[name] = noIPv6{LinkLocal: []string{}}
			if slices.ContainsFunc(l.Addresses, netplanV6) {
				static = append(static, name)
			}
		}
		conf[kind] = part
	}
	if len(conf) == 1 {
		return "интерфейсов в netplan нет", errSkip
	}
	body, err := yaml.Marshal(map[string]any{"network": conf})
	if err != nil {
		return "", err
	}
	if err := putFile(ip6Netplan, body, 0o600); err != nil {
		return "", err
	}
	if _, err := runCmd(ctx, time.Minute, "netplan", "generate"); err != nil {
		_ = os.Remove(rooted(ip6Netplan))
		_, _ = runCmd(ctx, time.Minute, "netplan", "generate")
		return "", fmt.Errorf("netplan не принял файл, убрал его; IPv6 после загрузки выключит агент: %v", err)
	}
	if len(static) > 0 {
		slices.Sort(static)
		return "у " + strings.Join(static, ", ") + " адрес IPv6 прописан вручную: после загрузки его выключит агент", nil
	}
	return ip6Netplan, nil
}

// netplanV6: an entry of "addresses" ("2001:db8::5/64", or a map with it as
// the key) is IPv6.
func netplanV6(n yaml.Node) bool {
	if n.Kind == yaml.MappingNode && len(n.Content) > 0 {
		n = *n.Content[0]
	}
	return strings.Count(n.Value, ":") >= 2
}

// ---- WireGuard ----------------------------------------------------------------

// wgWithIPv6 are the files wg-quick would fail on: it cannot give a tunnel an
// IPv6 address or route, and takes the whole tunnel down.
func wgWithIPv6() []cleaned {
	var out []cleaned
	for _, dir := range []string{"/etc/wireguard", "/etc/amnezia/amneziawg"} {
		files, _ := filepath.Glob(rooted(dir) + "/*.conf")
		for _, f := range files {
			raw, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			if text, ok := wgClean(string(raw)); ok && text != string(raw) {
				out = append(out, cleaned{path: f, orig: raw, text: []byte(text)})
			}
		}
	}
	return out
}

// wgHook6 is an "ip -6" command of PostUp and the like: it fails without IPv6.
var wgHook6 = regexp.MustCompile(`^\s*ip\s+-6\s[^&|]*$`)

// wgClean drops IPv6 from Address, AllowedIPs and DNS, and "ip -6" commands.
// ok is false for a tunnel that has nothing but IPv6.
func wgClean(text string) (string, bool) {
	var out []string
	had, left := false, false
	for _, line := range strings.Split(text, "\n") {
		key, val, ok := strings.Cut(line, "=")
		name := strings.ToLower(strings.TrimSpace(key))
		switch name {
		case "preup", "postup", "predown", "postdown":
			cmds := strings.Split(val, ";")
			keep := slices.DeleteFunc(slices.Clone(cmds), wgHook6.MatchString)
			if len(keep) == len(cmds) {
				out = append(out, line)
			} else if rest := strings.TrimSpace(strings.Join(keep, ";")); rest != "" {
				out = append(out, strings.TrimRight(key, " \t")+" = "+rest)
			}
			continue
		}
		if !ok || name != "address" && name != "allowedips" && name != "dns" {
			out = append(out, line)
			continue
		}
		var keep []string
		for _, v := range strings.Split(val, ",") {
			if v = strings.TrimSpace(v); v != "" && strings.Count(v, ":") < 2 {
				keep = append(keep, v)
			}
		}
		if name == "address" {
			had, left = true, left || len(keep) > 0
		}
		switch {
		case strings.Count(val, ":") < 2:
			out = append(out, line)
		case len(keep) > 0:
			out = append(out, strings.TrimRight(key, " \t")+" = "+strings.Join(keep, ", "))
		}
	}
	return strings.Join(out, "\n"), left || !had
}

func cleanWG(list []cleaned) (string, error) {
	for i, c := range list {
		if err := moveOut(c.path, c.orig, c.text); err != nil {
			undo(list[:i+1])
			return "", err
		}
	}
	return paths(list) + ", копия в " + ip6Backup + "; туннели не перезапускал", nil
}
