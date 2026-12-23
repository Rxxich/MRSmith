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
	"slices"
	"strconv"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// SSH hardening as in remnanode-tools (action_ssh_harden in protect.sh): a
// drop-in in sshd_config.d with tighter limits and, if asked and keys are
// there, login by key only. On top of it the agent can move SSH to another
// port in two steps: the new port first comes next to the old one, and the
// old one goes only when the owner says the new one works.

const (
	sshdConfig   = "/etc/ssh/sshd_config"
	sshdDropIn   = "/etc/ssh/sshd_config.d/00-mrsmith.conf"
	rntSSHDropIn = "/etc/ssh/sshd_config.d/00-remnanode-tools.conf"
)

// sshdWait is how long sshd has to start listening after a reload.
var sshdWait = 10 * time.Second

var (
	sshdIncludeRe = regexp.MustCompile(`(?mi)^[ \t]*Include[ \t]+/etc/ssh/sshd_config\.d/\*\.conf`)
	sshKeyRe      = regexp.MustCompile(`(?m)^[^#\n]*(ssh-(rsa|ed25519|dss)|ecdsa-sha2-nistp[0-9]+|sk-(ssh-ed25519|ecdsa-sha2-nistp256)@openssh\.com) AAAA`)
	sshdPortRe    = regexp.MustCompile(`(?mi)^[ \t]*(Port[ \t]+[0-9]+|ListenAddress[ \t]+\S*:[0-9]+)[ \t]*$`)
	userNameRe    = regexp.MustCompile(`^[a-z_][a-z0-9_.-]{0,31}$`)
)

func sshdHasInclude() bool {
	raw, err := os.ReadFile(rooted(sshdConfig))
	return err == nil && sshdIncludeRe.Match(raw)
}

// sshKeyUsers are the users with a key in authorized_keys: root and /home/*.
func sshKeyUsers() []string {
	var out []string
	has := func(f string) bool {
		raw, err := os.ReadFile(rooted(f))
		return err == nil && sshKeyRe.Match(raw)
	}
	if has("/root/.ssh/authorized_keys") {
		out = append(out, "root")
	}
	homes, _ := os.ReadDir(rooted("/home"))
	for _, h := range homes {
		if h.IsDir() && userNameRe.MatchString(h.Name()) && has("/home/"+h.Name()+"/.ssh/authorized_keys") {
			out = append(out, h.Name())
			if len(out) >= 10 {
				break
			}
		}
	}
	return out
}

// sshdPortsFrom names a file other than the agent's that sets the port.
func sshdPortsFrom() string {
	files := []string{rooted(sshdConfig)}
	if m, err := filepath.Glob(rooted("/etc/ssh/sshd_config.d/*.conf")); err == nil {
		files = append(files, m...)
	}
	for _, f := range files {
		if filepath.Base(f) == filepath.Base(sshdDropIn) {
			continue
		}
		if raw, err := os.ReadFile(f); err == nil && sshdPortRe.Match(raw) {
			return unrooted(f)
		}
	}
	return ""
}

// sshdEffective is "sshd -T": the settings sshd runs with, keys lowercase.
func sshdEffective(ctx context.Context) (map[string][]string, error) {
	// sshd refuses to check without its privilege separation directory, and
	// a socket-activated sshd that has not run yet has none.
	_ = os.MkdirAll(rooted("/run/sshd"), 0o755)
	out, err := runCmd(ctx, 15*time.Second, "sshd", "-T")
	if err != nil {
		return nil, err
	}
	m := map[string][]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			m[strings.ToLower(k)] = append(m[strings.ToLower(k)], strings.TrimSpace(v))
		}
	}
	return m, nil
}

func first(m map[string][]string, k string) string {
	if v := m[k]; len(v) > 0 {
		return v[0]
	}
	return ""
}

func effPorts(m map[string][]string) []int {
	var out []int
	for _, v := range m["port"] {
		if p, err := strconv.Atoi(v); err == nil && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	sortInts(out)
	return out
}

// dropInPorts reads the Port lines of the agent's drop-in.
func dropInPorts() []int {
	raw, err := os.ReadFile(rooted(sshdDropIn))
	if err != nil {
		return nil
	}
	var out []int
	for _, line := range strings.Split(string(raw), "\n") {
		if f := strings.Fields(line); len(f) == 2 && strings.EqualFold(f[0], "Port") {
			if p, err := strconv.Atoi(f[1]); err == nil {
				out = append(out, p)
			}
		}
	}
	return out
}

// renderSSHDropIn writes the drop-in. A setting the system has stricter
// already is left out: the agent's file comes first and would win.
func renderSSHDropIn(sp *nodeproto.SSHSpec, eff map[string][]string, kbd string) string {
	var b strings.Builder
	b.WriteString("# MRSmith: укрепление SSH (как в remnanode-tools). Файл пишет агент, правки сотрутся.\n")
	if v, err := strconv.Atoi(first(eff, "logingracetime")); err != nil || v == 0 || v > 30 {
		b.WriteString("LoginGraceTime 30\n")
	}
	b.WriteString("MaxStartups 10:30:60\n")
	if v, err := strconv.Atoi(first(eff, "maxauthtries")); err != nil || v > 4 {
		b.WriteString("MaxAuthTries 4\n")
	}
	b.WriteString("PermitEmptyPasswords no\nX11Forwarding no\nClientAliveInterval 300\nClientAliveCountMax 3\n")
	if sp.KeyOnly {
		b.WriteString("PasswordAuthentication no\n")
		fmt.Fprintf(&b, "%s no\n", kbd)
		if first(eff, "permitrootlogin") != "no" {
			b.WriteString("PermitRootLogin prohibit-password\n")
		}
	}
	for _, p := range sp.Ports {
		fmt.Fprintf(&b, "Port %d\n", p)
	}
	return b.String()
}

// tcpListening are the TCP ports in LISTEN, loopback included.
func tcpListening() map[int]bool {
	set := map[int]bool{}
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
					set[int(n)] = true
				}
			}
		}
	}
	return set
}

// checkSSHSpec repeats the panel's checks against this server.
func checkSSHSpec(sp *nodeproto.SSHSpec, current []int) error {
	if len(sp.Ports) > nodeproto.MaxSSHPorts {
		return fmt.Errorf("не больше %d портов SSH", nodeproto.MaxSSHPorts)
	}
	nodePort := 0
	if s := readNodeState(); s != nil {
		nodePort = s.NodePort
	}
	busy := tcpListening()
	seen := map[int]bool{}
	for _, p := range sp.Ports {
		switch {
		case p < 1 || p > 65535:
			return fmt.Errorf("порт %d: нужен от 1 до 65535", p)
		case p == 80 || p == 443:
			return fmt.Errorf("порт %d занят nginx ноды", p)
		case p == nodePort:
			return fmt.Errorf("порт %d — порт Remnanode", p)
		case seen[p]:
			return fmt.Errorf("порт %d указан дважды", p)
		case busy[p] && !slices.Contains(current, p):
			return fmt.Errorf("порт %d занят другой программой", p)
		}
		seen[p] = true
	}
	return nil
}

// checkNewKey: the key is one, its user exists, and sshd would take it.
func checkNewKey(sp *nodeproto.SSHSpec, eff map[string][]string) error {
	if _, _, err := nodeproto.ParseSSHKey(sp.AddKey); err != nil {
		return err
	}
	if _, err := findSSHUser(sp.KeyUser); err != nil {
		return err
	}
	if sp.KeyUser == "root" && first(eff, "permitrootlogin") == "no" {
		return errors.New("root по SSH не входит (PermitRootLogin no): укажите пользователя, под которым вы входите")
	}
	if files := first(eff, "authorizedkeysfile"); files != "" && !strings.Contains(files, ".ssh/authorized_keys") {
		return fmt.Errorf("sshd берёт ключи не из ~/.ssh/authorized_keys, а из %s", files)
	}
	return nil
}

func (a *Agent) hardenSSH(ctx context.Context, sp *nodeproto.SSHSpec, st *stepper) error {
	if sp == nil {
		return errors.New("нет параметров SSH")
	}
	title := "Настройки sshd"
	if sp.Rollback {
		title = "Убрать настройки агента"
	}
	if sp.KeyUser == "" {
		sp.KeyUser = "root"
	}
	st.plan([2]string{"check", "Проверка sshd"})
	if sp.AddKey != "" && !sp.Rollback {
		st.plan([2]string{"key", "Ключ SSH для " + sp.KeyUser})
	}
	st.plan(
		[2]string{"config", title + " (sshd -t)"},
		[2]string{"firewall", "Порты SSH в ufw"},
		[2]string{"reload", "Перезагрузка sshd"},
		[2]string{"cleanup", "Старые порты, защита, CrowdSec"},
	)
	var before map[string][]string
	if err := st.do("check", func() (string, error) {
		if os.Geteuid() != 0 && rootDir == "/" {
			return "", errors.New("агент работает не от root")
		}
		eff, err := sshdEffective(ctx)
		if err != nil {
			return "", fmt.Errorf("sshd -T не сработал: %v", err)
		}
		before = eff
		if sp.Rollback {
			if !exists(rooted(sshdDropIn)) {
				return "", errors.New("настроек агента в sshd нет — убирать нечего")
			}
			return "", nil
		}
		if !sshdHasInclude() {
			return "", errors.New(sshdConfig + " не подключает sshd_config.d: настроить без правки основного файла нельзя")
		}
		if exists(rooted(rntSSHDropIn)) {
			return "", errors.New("SSH уже укреплён remnanode-tools: снимите его настройки в rnt (Защита → Снять защиту → Настройки sshd), чтобы управляла панель")
		}
		users := sshKeyUsers()
		if sp.AddKey != "" {
			if err := checkNewKey(sp, eff); err != nil {
				return "", err
			}
		} else if sp.KeyOnly && len(users) == 0 {
			return "", errors.New("SSH-ключей нет ни у root, ни у пользователей в /home: вход только по ключу запер бы сервер")
		}
		cur := effPorts(eff)
		if len(sp.Ports) > 0 {
			if from := sshdPortsFrom(); from != "" {
				return "", fmt.Errorf("порт SSH задан в %s: уберите там строку Port, чтобы порт менялся из панели", from)
			}
		}
		if err := checkSSHSpec(sp, cur); err != nil {
			return "", err
		}
		note := fmt.Sprintf("сейчас порты %s", portList(cur))
		if len(users) > 0 {
			note += ", ключи у " + strings.Join(users, ", ")
		}
		return note, nil
	}); err != nil {
		return err
	}
	if sp.AddKey != "" && !sp.Rollback {
		if err := st.do("key", func() (string, error) { return authorizeKey(ctx, sp.KeyUser, sp.AddKey) }); err != nil {
			return err
		}
	}
	old, oldErr := os.ReadFile(rooted(sshdDropIn))
	restore := func() {
		if oldErr == nil {
			_ = putFile(sshdDropIn, old, 0o644)
		} else {
			_ = os.Remove(rooted(sshdDropIn))
		}
	}
	var after map[string][]string
	if err := st.do("config", func() (string, error) {
		if sp.Rollback {
			_ = os.Remove(rooted(sshdDropIn))
		} else {
			conf := renderSSHDropIn(sp, before, "KbdInteractiveAuthentication")
			if err := putFile(sshdDropIn, []byte(conf), 0o644); err != nil {
				return "", err
			}
			// OpenSSH before 8.7 knows the setting by its old name.
			if out, err := runCmd(ctx, 15*time.Second, "sshd", "-t"); err != nil && sp.KeyOnly && strings.Contains(out, "KbdInteractiveAuthentication") {
				conf = renderSSHDropIn(sp, before, "ChallengeResponseAuthentication")
				if err := putFile(sshdDropIn, []byte(conf), 0o644); err != nil {
					restore()
					return "", err
				}
			}
		}
		if _, err := runCmd(ctx, 15*time.Second, "sshd", "-t"); err != nil {
			restore()
			return "", fmt.Errorf("sshd -t нашёл ошибку, прежние настройки на месте: %v", err)
		}
		eff, err := sshdEffective(ctx)
		if err != nil {
			restore()
			return "", err
		}
		// Never all ports at once: the new one may be shut by the hoster.
		if !sp.Rollback && len(intersect(effPorts(before), effPorts(eff))) == 0 {
			restore()
			return "", fmt.Errorf("новые порты %s не пересекаются со старыми %s: сначала добавьте порт, войдите по нему, потом закройте старый", portList(effPorts(eff)), portList(effPorts(before)))
		}
		if sp.KeyOnly && first(eff, "passwordauthentication") != "no" {
			restore()
			return "", errors.New("PasswordAuthentication задан в sshd_config раньше Include: вход по паролю так не выключить")
		}
		after = eff
		return sshSummary(eff), nil
	}); err != nil {
		return err
	}
	ports := effPorts(after)
	ufw := ufwActive(ctx)
	if err := st.do("firewall", func() (string, error) {
		if !ufw {
			return "ufw выключен", errSkip
		}
		for _, p := range ports {
			if _, err := runCmd(ctx, 30*time.Second, "ufw", "allow", fmt.Sprintf("%d/tcp", p)); err != nil {
				restore()
				return "", err
			}
		}
		return "открыты " + portList(ports), nil
	}); err != nil {
		return err
	}
	if err := st.do("reload", func() (string, error) {
		socket, err := reloadSSHD(ctx)
		if err == nil {
			if missing := waitListening(ctx, ports); len(missing) > 0 {
				err = fmt.Errorf("sshd не слушает %s", portList(missing))
			}
		}
		if err != nil {
			restore()
			_, _ = reloadSSHD(ctx)
			return "", fmt.Errorf("%v — прежние настройки возвращены", err)
		}
		if socket {
			return "ssh.socket перезапущен, текущие сеансы не рвутся", nil
		}
		return "текущие сеансы не рвутся", nil
	}); err != nil {
		return err
	}
	return st.do("cleanup", func() (string, error) {
		gone := subtract(effPorts(before), ports)
		if slices.Equal(effPorts(before), ports) {
			return "порты не менялись", errSkip
		}
		var notes []string
		if ufw && len(gone) > 0 {
			for _, p := range gone {
				_, _ = runCmd(ctx, 30*time.Second, "ufw", "delete", "allow", fmt.Sprintf("%d/tcp", p))
			}
			notes = append(notes, "ufw закрыл "+portList(gone))
		}
		a.protect.refresh.Store(true)
		if n, err := crowdsecScopePorts(ctx, ports); err != nil {
			notes = append(notes, err.Error())
		} else if n != "" {
			notes = append(notes, n)
		}
		return strings.Join(notes, "; "), nil
	})
}

func sshSummary(eff map[string][]string) string {
	pw := "по паролю можно"
	if first(eff, "passwordauthentication") == "no" {
		pw = "только по ключу"
	}
	return fmt.Sprintf("порты %s, вход %s, root: %s", portList(effPorts(eff)), pw, orDash(first(eff, "permitrootlogin")))
}

func intersect(a, b []int) []int {
	var out []int
	for _, x := range a {
		if slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

func subtract(a, b []int) []int {
	var out []int
	for _, x := range a {
		if !slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

func ufwActive(ctx context.Context) bool {
	out, err := runCmd(ctx, 15*time.Second, "ufw", "status")
	return err == nil && strings.Contains(out, "Status: active")
}

// reloadSSHD applies the config: a socket-activated sshd (Ubuntu 24.04)
// takes its ports from the socket, which the generator rebuilds.
func reloadSSHD(ctx context.Context) (socket bool, err error) {
	if _, err := runCmd(ctx, 15*time.Second, "systemctl", "is-active", "--quiet", "ssh.socket"); err == nil {
		_, _ = runCmd(ctx, 30*time.Second, "systemctl", "daemon-reload")
		_, err = runCmd(ctx, 30*time.Second, "systemctl", "restart", "ssh.socket")
		return true, err
	}
	if _, err = runCmd(ctx, 30*time.Second, "systemctl", "reload", "ssh"); err != nil {
		_, err = runCmd(ctx, 30*time.Second, "systemctl", "reload", "sshd")
	}
	return false, err
}

// waitListening waits for the ports to show up in LISTEN; it returns those
// that did not.
func waitListening(ctx context.Context, ports []int) []int {
	deadline := time.Now().Add(sshdWait)
	for {
		have := tcpListening()
		var missing []int
		for _, p := range ports {
			if !have[p] {
				missing = append(missing, p)
			}
		}
		if len(missing) == 0 || time.Now().After(deadline) {
			return missing
		}
		select {
		case <-ctx.Done():
			return missing
		case <-time.After(300 * time.Millisecond):
		}
	}
}

var scopePortsRe = regexp.MustCompile(`tcp dport \{ [^}]* \} (ip6? saddr @)`)

// crowdsecScopePorts moves the "SSH only" scope of CrowdSec to new ports.
// The table is made anew, so the bouncer restarts to fill its sets again.
func crowdsecScopePorts(ctx context.Context, ports []int) (string, error) {
	raw, err := os.ReadFile(rooted(csScopeNFT))
	if err != nil || len(ports) == 0 {
		return "", nil
	}
	out := scopePortsRe.ReplaceAll(raw, []byte("tcp dport { "+portList(ports)+" } ${1}"))
	if bytes.Equal(out, raw) {
		return "", nil
	}
	if err := putFile(csScopeNFT+".new", out, 0o600); err != nil {
		return "", err
	}
	if _, err := runCmd(ctx, 30*time.Second, "nft", "-c", "-f", rooted(csScopeNFT+".new")); err != nil {
		_ = os.Remove(rooted(csScopeNFT + ".new"))
		return "", fmt.Errorf("CrowdSec остался на старых портах SSH: %v", err)
	}
	if err := os.Rename(rooted(csScopeNFT+".new"), rooted(csScopeNFT)); err != nil {
		return "", err
	}
	if _, err := runCmd(ctx, 30*time.Second, "nft", "-f", rooted(csScopeNFT)); err != nil {
		return "", fmt.Errorf("CrowdSec: таблица области не загрузилась: %v", err)
	}
	_, _ = runCmd(ctx, time.Minute, "systemctl", "restart", csBouncerUnit)
	return "CrowdSec банит на " + portList(ports), nil
}

// sshStatus is sshd as it runs now.
func sshStatus(ctx context.Context) *nodeproto.SSHStatus {
	st := &nodeproto.SSHStatus{
		Hardened: exists(rooted(sshdDropIn)), Foreign: exists(rooted(rntSSHDropIn)),
		NoInclude: !sshdHasInclude(), KeyUsers: sshKeyUsers(), CanAddKey: true, ManagedPorts: dropInPorts(), PortsFrom: sshdPortsFrom(),
	}
	if _, err := runCmd(ctx, 10*time.Second, "systemctl", "is-active", "--quiet", "ssh.socket"); err == nil {
		st.Socket = true
	}
	eff, err := sshdEffective(ctx)
	if err != nil {
		st.Note = "sshd -T не сработал: " + tail(err.Error(), 2)
		return st
	}
	st.Ports = effPorts(eff)
	st.PasswordAuth = first(eff, "passwordauthentication") != "no"
	st.RootLogin = first(eff, "permitrootlogin")
	return st
}
