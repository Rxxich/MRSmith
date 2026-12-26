package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"mrsmith/internal/nodeproto"
)

// CrowdSec the way remnanode-tools sets it up (modules/crowdsec.sh): the
// CrowdSec repository with its key checked against the pinned fingerprint,
// crowdsec and the nftables bouncer, the sshd and linux collections, a
// whitelist, and bans on the SSH ports only unless asked for all ports.

const (
	crowdsecKeyFP  = "6A89E3C2303A901A889971D3376ED5326E93CD0C"
	csKeyring      = "/etc/apt/keyrings/crowdsec-archive-keyring.gpg"
	csList         = "/etc/apt/sources.list.d/crowdsec.list"
	csBouncerYAML  = "/etc/crowdsec/bouncers/crowdsec-firewall-bouncer.yaml"
	csBouncerUnit  = "crowdsec-firewall-bouncer"
	csAcqSSH       = "/etc/crowdsec/acquis.d/mrsmith-sshd.yaml"
	csWhitelist    = "/etc/crowdsec/parsers/s02-enrich/mrsmith-whitelist.yaml"
	csScopeNFT     = "/etc/mrsmith-agent/crowdsec-scope.nft"
	csScopeUnit    = "/etc/systemd/system/mrsmith-crowdsec-scope.service"
	csScopeUnitRef = "mrsmith-crowdsec-scope.service"
)

func (a *Agent) installCrowdSec(ctx context.Context, sp *nodeproto.CrowdSecSpec, st *stepper) error {
	if sp == nil || (sp.Scope != "ssh" && sp.Scope != "all") {
		return errors.New("выберите, где блокировать: только SSH или все порты")
	}
	for _, e := range sp.Whitelist {
		if _, err := parseNet(e); err != nil {
			return fmt.Errorf("белый список: %q — не адрес и не сеть", e)
		}
	}
	_, there := lookPath("cscli")
	l, state := currentLayout()
	hasNginx := state != nil || containerState(ctx, l.NginxName) != ""
	steps := [][2]string{
		{"repo", "Репозиторий CrowdSec (ключ по отпечатку)"},
		{"install", "crowdsec и bouncer nftables"},
		{"whitelist", "Белый список"},
		{"reload", "Перезагрузка конфигурации"},
		{"tune", "Настройка для маленькой ноды: память и CPU"},
	}
	if sp.Scope == "ssh" {
		steps = append(steps, [2]string{"scope", "Блокировать только на SSH"})
	} else {
		steps = append(steps, [2]string{"scope", "Блокировать на всех портах"})
	}
	if hasNginx {
		steps = append(steps, [2]string{"nginx", "Логи nginx ноды"})
	}
	if sp.Enroll != "" {
		steps = append(steps, [2]string{"enroll", "Подключение к консоли CrowdSec"})
	}
	defer a.cs.dirty.Store(true)
	st.plan(steps...)
	if err := st.do("repo", func() (string, error) { return crowdsecRepo(ctx) }); err != nil {
		return err
	}
	if err := st.do("install", func() (string, error) { return crowdsecPackages(ctx) }); err != nil {
		return err
	}
	if err := st.do("whitelist", func() (string, error) { return crowdsecWhitelist(sp.Whitelist) }); err != nil {
		return err
	}
	if err := st.do("reload", func() (string, error) { return "", crowdsecReload(ctx) }); err != nil {
		return err
	}
	_ = st.do("tune", func() (string, error) { return crowdsecApplyTune(ctx) })
	if sp.Scope == "ssh" {
		// As in the script: if the SSH scope does not come up, CrowdSec
		// keeps working on all ports, and the step says so.
		_ = st.do("scope", func() (string, error) { return crowdsecScopeSSH(ctx, sp.Whitelist) })
	} else if err := st.do("scope", func() (string, error) {
		if !sshScoped() {
			return "", bouncerUp(ctx)
		}
		crowdsecUnscope(ctx)
		return "ограничение «только SSH» снято", bouncerUp(ctx)
	}); err != nil {
		return err
	}
	if hasNginx {
		_ = st.do("nginx", func() (string, error) {
			state := readNodeState()
			spec := &nodeproto.InstallSpec{XHTTPPath: nodeproto.DefaultXHTTPPath, GRPCPath: nodeproto.DefaultGRPCPath}
			if state != nil {
				spec.XHTTPPath, spec.GRPCPath = state.XHTTPPath, state.GRPCPath
			}
			return crowdsecNginx(ctx, spec, l)
		})
	}
	if sp.Enroll != "" {
		if err := st.do("enroll", func() (string, error) { return crowdsecEnroll(ctx, sp.Enroll, sp.Name) }); err != nil {
			return err
		}
	}
	if there {
		return nil
	}
	// The agent reads bans and alerts with keys it makes itself; a new
	// CrowdSec numbers its alerts from one again.
	a.cs.anew.Store(true)
	return nil
}

// crowdsecRepo adds the repository: first the "any any" suite, then the
// system's own.
func crowdsecRepo(ctx context.Context) (string, error) {
	if _, ok := lookPath("cscli"); ok {
		return "CrowdSec уже стоит", errSkip
	}
	key, err := download(ctx, "https://packagecloud.io/crowdsec/crowdsec/gpgkey", 1<<20)
	if err != nil {
		return "", fmt.Errorf("ключ CrowdSec недоступен: %v", err)
	}
	if err := ensureGPG(ctx); err != nil {
		return "", err
	}
	if err := importPinnedKey(ctx, key, crowdsecKeyFP, csKeyring); err != nil {
		return "", err
	}
	o := parseOSID(readProc("/etc/os-release"))
	only := []string{"-o", "Dir::Etc::sourcelist=" + rooted(csList), "-o", "Dir::Etc::sourceparts=-", "-o", "APT::Get::List-Cleanup=0"}
	for _, cand := range [][2]string{{"any", "any"}, {o.id, o.codename}} {
		line := fmt.Sprintf("deb [signed-by=%s] https://packagecloud.io/crowdsec/crowdsec/%s %s main\n", csKeyring, cand[0], cand[1])
		if err := putFile(csList, []byte(line), 0o644); err != nil {
			return "", err
		}
		if _, err := runCmd(ctx, 5*time.Minute, "apt-get", append(append(aptOpts, "update"), only...)...); err == nil {
			_, _ = runCmd(ctx, 5*time.Minute, "apt-get", append(aptOpts, "update")...)
			return cand[0] + " " + cand[1], nil
		}
	}
	_ = os.Remove(rooted(csList))
	return "", errors.New("репозиторий CrowdSec не отвечает")
}

// ensureGPG installs gpg: a clean Debian 13 has none.
func ensureGPG(ctx context.Context) error {
	if _, ok := lookPath("gpg"); ok {
		return nil
	}
	_, _ = runCmd(ctx, 5*time.Minute, "apt-get", append(aptOpts, "update")...)
	if _, err := runCmd(ctx, 5*time.Minute, "apt-get", append(append(aptOpts, "install", "--no-install-recommends"), "gnupg")...); err != nil {
		return fmt.Errorf("gpg не ставится, ключ репозитория не проверить: %v", err)
	}
	return nil
}

// importPinnedKey checks a repository key against its fingerprint and
// installs it as an apt keyring.
func importPinnedKey(ctx context.Context, key []byte, fp, keyring string) error {
	tmp, err := os.CreateTemp("", "repo-key-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	tmp.Write(key)
	tmp.Close()
	home, err := os.MkdirTemp("", "gnupg-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	out, err := runCmd(ctx, 30*time.Second, "gpg", "--homedir", home, "--batch", "--show-keys", "--with-colons", tmp.Name())
	if err != nil {
		return err
	}
	if fps := primaryFingerprints(out); len(fps) != 1 || fps[0] != fp {
		return fmt.Errorf("ключ репозитория не совпал с отпечатком %s", fp)
	}
	if err := os.MkdirAll(rooted("/etc/apt/keyrings"), 0o755); err != nil {
		return err
	}
	if _, err := runCmd(ctx, 30*time.Second, "gpg", "--homedir", home, "--batch", "--yes", "--dearmor", "-o", rooted(keyring), tmp.Name()); err != nil {
		return err
	}
	_ = os.Chmod(rooted(keyring), 0o644)
	return nil
}

func crowdsecApt(ctx context.Context) error {
	for _, pkg := range []string{"crowdsec", "crowdsec-firewall-bouncer-nftables"} {
		if _, err := runCmd(ctx, 15*time.Minute, "apt-get", append(append(aptOpts, "install", "--no-install-recommends"), pkg)...); err != nil {
			return err
		}
	}
	_, _ = runCmd(ctx, 3*time.Minute, "cscli", "hub", "update")
	return nil
}

func crowdsecPackages(ctx context.Context) (string, error) {
	// A change of settings is no reason to upgrade the packages.
	note := ""
	if _, ok := lookPath("cscli"); ok && exists(rooted(csBouncerYAML)) {
		note = "уже установлены"
	} else if err := crowdsecApt(ctx); err != nil {
		return "", err
	}
	_, _ = runCmd(ctx, 3*time.Minute, "cscli", "collections", "install", "crowdsecurity/linux", "crowdsecurity/sshd")
	// Without /var/log/auth.log sshd logs only to journald. CrowdSec 1.8
	// sets that up itself ("cscli setup"): a second source would count
	// every line twice.
	if sshAcquired() {
		_ = os.Remove(rooted(csAcqSSH))
		return note, nil
	}
	if fi, err := os.Stat(rooted("/var/log/auth.log")); err != nil || fi.Size() == 0 {
		acq := "source: journalctl\njournalctl_filter:\n  - \"_SYSTEMD_UNIT=ssh.service\"\nlabels:\n  type: syslog\n"
		if err := putFile(csAcqSSH, []byte(acq), 0o644); err != nil {
			return "", err
		}
		return "логи sshd из journald", nil
	}
	return note, nil
}

func crowdsecWhitelist(list []string) (string, error) {
	var ips, cidrs []string
	for _, e := range list {
		p, err := parseNet(e)
		if err != nil {
			continue
		}
		if p.IsSingleIP() {
			ips = append(ips, p.Addr().String())
		} else {
			cidrs = append(cidrs, p.String())
		}
	}
	if len(ips)+len(cidrs) == 0 {
		_ = os.Remove(rooted(csWhitelist))
		return "пусто", nil
	}
	sort.Strings(ips)
	sort.Strings(cidrs)
	var b strings.Builder
	b.WriteString("name: local/mrsmith-whitelist\ndescription: \"Адреса панели и администратора\"\nwhitelist:\n  reason: \"mrsmith allowlist\"\n")
	if len(ips) > 0 {
		b.WriteString("  ip:\n")
		for _, ip := range ips {
			fmt.Fprintf(&b, "    - %q\n", ip)
		}
	}
	if len(cidrs) > 0 {
		b.WriteString("  cidr:\n")
		for _, c := range cidrs {
			fmt.Fprintf(&b, "    - %q\n", c)
		}
	}
	if err := putFile(csWhitelist, []byte(b.String()), 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("записей: %d", len(ips)+len(cidrs)), nil
}

func crowdsecReload(ctx context.Context) error {
	if _, err := runCmd(ctx, time.Minute, "crowdsec", "-t"); err != nil {
		return fmt.Errorf("crowdsec -t: ошибка конфигурации: %v", err)
	}
	if _, err := runCmd(ctx, time.Minute, "systemctl", "reload", "crowdsec"); err != nil {
		_, err = runCmd(ctx, time.Minute, "systemctl", "restart", "crowdsec")
		return err
	}
	return nil
}

// bouncerNames reads the table and set names of the bouncer.
func bouncerNames() (t4, t6, s4, s6 string) {
	t4, t6, s4, s6 = "crowdsec", "crowdsec6", "crowdsec-blacklists", "crowdsec6-blacklists"
	raw, err := os.ReadFile(rooted(csBouncerYAML))
	if err != nil {
		return
	}
	var c struct {
		NFT struct {
			IPv4 struct {
				Table string `yaml:"table"`
			} `yaml:"ipv4"`
			IPv6 struct {
				Table string `yaml:"table"`
			} `yaml:"ipv6"`
		} `yaml:"nftables"`
		BL4 string `yaml:"blacklists_ipv4"`
		BL6 string `yaml:"blacklists_ipv6"`
	}
	if yaml.Unmarshal(raw, &c) != nil {
		return
	}
	pick := func(v, def string) string {
		if nftNameRe.MatchString(v) {
			return v
		}
		return def
	}
	return pick(c.NFT.IPv4.Table, t4), pick(c.NFT.IPv6.Table, t6), pick(c.BL4, s4), pick(c.BL6, s6)
}

var (
	nftNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	setOnlyRe = regexp.MustCompile(`(?m)^(\s+set-only:)\s*(true|false)\s*$`)
)

func setBouncerSetOnly(on bool) error {
	raw, err := os.ReadFile(rooted(csBouncerYAML))
	if err != nil {
		return err
	}
	if !setOnlyRe.Match(raw) {
		return errors.New("bouncer без set-only (старая версия)")
	}
	out := setOnlyRe.ReplaceAll(raw, []byte(fmt.Sprintf("${1} %v", on)))
	return putFile(csBouncerYAML, out, 0o600)
}

// crowdsecScopeSSH makes the bouncer only fill its sets, and an own table
// drops the banned addresses on the SSH ports only.
func crowdsecScopeSSH(ctx context.Context, whitelist []string) (string, error) {
	t4, t6, s4, s6 := bouncerNames()
	ssh := portList(sshPorts(ctx))
	wl4, wl6 := split4and6(whitelist)
	conf := fmt.Sprintf(`#!/usr/sbin/nft -f
table ip %[1]s {}
delete table ip %[1]s
table ip %[1]s {
    set %[3]s { type ipv4_addr; flags timeout; }
    set mrsmith_wl { type ipv4_addr; flags interval; auto-merge;%[5]s }
    chain mrsmith-scope {
        type filter hook input priority -10; policy accept;
        ip saddr @mrsmith_wl return
        tcp dport { %[7]s } ip saddr @%[3]s counter drop
    }
}
table ip6 %[2]s {}
delete table ip6 %[2]s
table ip6 %[2]s {
    set %[4]s { type ipv6_addr; flags timeout; }
    set mrsmith_wl { type ipv6_addr; flags interval; auto-merge;%[6]s }
    chain mrsmith-scope {
        type filter hook input priority -10; policy accept;
        ip6 saddr @mrsmith_wl return
        tcp dport { %[7]s } ip6 saddr @%[4]s counter drop
    }
}
`, t4, t6, s4, s6, elements(wl4), elements(wl6), ssh)
	if err := putFile(csScopeNFT+".new", []byte(conf), 0o600); err != nil {
		return "", err
	}
	if _, err := runCmd(ctx, 30*time.Second, "nft", "-c", "-f", rooted(csScopeNFT+".new")); err != nil {
		return "", fmt.Errorf("правила области не прошли проверку, CrowdSec блокирует на всех портах: %v", err)
	}
	_, _ = runCmd(ctx, time.Minute, "systemctl", "stop", csBouncerUnit)
	if err := os.Rename(rooted(csScopeNFT+".new"), rooted(csScopeNFT)); err != nil {
		return "", err
	}
	if err := setBouncerSetOnly(true); err != nil {
		_, _ = runCmd(ctx, time.Minute, "systemctl", "start", csBouncerUnit)
		return "", fmt.Errorf("%v: CrowdSec блокирует на всех портах", err)
	}
	unit := fmt.Sprintf(`[Unit]
Description=MRSmith: CrowdSec только на SSH (таблицы для bouncer в режиме set-only)
DefaultDependencies=no
After=local-fs.target nftables.service
Before=crowdsec-firewall-bouncer.service network-pre.target
Wants=network-pre.target

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/sbin/nft -f %s

[Install]
WantedBy=multi-user.target
`, csScopeNFT)
	if err := putFile(csScopeUnit, []byte(unit), 0o644); err != nil {
		return "", err
	}
	_, _ = runCmd(ctx, 30*time.Second, "systemctl", "daemon-reload")
	_, _ = runCmd(ctx, 30*time.Second, "systemctl", "enable", csScopeUnitRef)
	_, _ = runCmd(ctx, 30*time.Second, "systemctl", "stop", csScopeUnitRef)
	if _, err := runCmd(ctx, 30*time.Second, "systemctl", "start", csScopeUnitRef); err != nil {
		return "", crowdsecScopeAll(ctx, fmt.Errorf("таблицы области не загрузились: %v", err))
	}
	_, _ = runCmd(ctx, time.Minute, "systemctl", "start", csBouncerUnit)
	for i := 0; i < 10; i++ {
		if _, err := runCmd(ctx, 15*time.Second, "systemctl", "is-active", "--quiet", csBouncerUnit); err == nil {
			if _, err := runCmd(ctx, 15*time.Second, "nft", "list", "set", "ip", t4, s4); err == nil {
				return "SSH-порты: " + ssh, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(settle / 2):
		}
	}
	return "", crowdsecScopeAll(ctx, errors.New("bouncer не поднялся в режиме set-only"))
}

// bouncerUp starts the bouncer and waits for it. It may have given up while
// CrowdSec restarted; systemd starts it again after ten seconds.
func bouncerUp(ctx context.Context) error {
	_, _ = runCmd(ctx, time.Minute, "systemctl", "start", csBouncerUnit)
	for i := 0; i < 10; i++ {
		if bouncerRuns(ctx) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(settle):
		}
	}
	return errors.New("служба " + csBouncerUnit + " не запустилась, баны не применяются: причина в journalctl -u " + csBouncerUnit)
}

func bouncerRuns(ctx context.Context) bool {
	_, err := runCmd(ctx, 10*time.Second, "systemctl", "is-active", "--quiet", csBouncerUnit)
	return err == nil
}

// crowdsecScopeAll gives up the SSH scope and says why.
func crowdsecScopeAll(ctx context.Context, why error) error {
	crowdsecUnscope(ctx)
	return fmt.Errorf("%v — CrowdSec блокирует на всех портах", why)
}

// crowdsecUnscope returns the bouncer to blocking on all ports.
func crowdsecUnscope(ctx context.Context) {
	t4, t6, _, _ := bouncerNames()
	_, _ = runCmd(ctx, time.Minute, "systemctl", "stop", csBouncerUnit)
	_ = setBouncerSetOnly(false)
	_, _ = runCmd(ctx, 30*time.Second, "systemctl", "disable", csScopeUnitRef)
	_ = os.Remove(rooted(csScopeUnit))
	_ = os.Remove(rooted(csScopeNFT))
	_, _ = runCmd(ctx, 30*time.Second, "systemctl", "daemon-reload")
	_, _ = runCmd(ctx, 15*time.Second, "nft", "delete", "table", "ip", t4)
	_, _ = runCmd(ctx, 15*time.Second, "nft", "delete", "table", "ip6", t6)
	_, _ = runCmd(ctx, time.Minute, "systemctl", "start", csBouncerUnit)
}

// acquisFiles are the files that tell CrowdSec which logs to read.
func acquisFiles() []string {
	files := []string{rooted("/etc/crowdsec/acquis.yaml")}
	if m, err := filepath.Glob(rooted("/etc/crowdsec/acquis.d/*.yaml")); err == nil {
		files = append(files, m...)
	}
	return files
}

var nginxLogRe = regexp.MustCompile(`(?m)^\s+type:\s*["']?nginx["']?\s*$`)

// nginxAcquired: CrowdSec reads the logs of some nginx. The one of the node is
// put there by the agent; an nginx of the system is found by CrowdSec itself
// while it installs ("cscli setup").
func nginxAcquired() bool {
	return slices.ContainsFunc(acquisFiles(), func(f string) bool {
		raw, err := os.ReadFile(f)
		return err == nil && nginxLogRe.Match(raw)
	})
}

// sshAcquired: some other acquisition of CrowdSec reads the sshd logs.
func sshAcquired() bool {
	for _, f := range acquisFiles() {
		if filepath.Base(f) == filepath.Base(csAcqSSH) {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		t := string(raw)
		if strings.Contains(t, "ssh.service") || strings.Contains(t, "sshd.service") || strings.Contains(t, "/var/log/auth.log") {
			return true
		}
	}
	return false
}
