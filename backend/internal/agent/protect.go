package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"mrsmith/internal/nodeproto"
)

// The agent's protection: the nftables guard of remnanode-tools
// (modules/protect.sh) built from the panel's profile. The agent renders
// the table, loads it with a systemd safety timer that takes it off unless
// the panel is still reachable, keeps the open ports in sync and loads the
// block lists the panel hands out.

const (
	guardFile     = "/etc/mrsmith-agent/guard.nft"
	guardUnit     = "/etc/systemd/system/mrsmith-guard.service"
	guardSafety   = "mrsmith-guard-safety"
	listsDir      = "/var/lib/mrsmith-agent/lists"
	portsFile     = "/var/lib/mrsmith-agent/ports.json"
	guardState    = "/var/lib/mrsmith-agent/guard-state.json"
	safetyAfter   = 150 // seconds
	portsEvery    = time.Minute
	portsSticky   = 24 * time.Hour
	rntGuardUnit  = "/etc/systemd/system/remnanode-tools-guard.service"
	listChunkSize = 1000
	listsRetry    = 5 * time.Minute
	goneRetry     = 5 * time.Minute
	sshEvery      = 10 * time.Minute
)

type protector struct {
	a       *Agent
	applied string // spec version in force and confirmed
	shape   string // version without list contents
	lists   map[string]string
	pending string // applied, waiting for a sync to confirm
	failed  string // a version the safety timer took off: not retried
	err     string
	portsAt time.Time
	portsOn string
	listsAt time.Time // no list is tried again before
	goneAt  time.Time // when the table was last found missing
	// ssh is what sshPorts found while the ports of sshOn were listening:
	// sshd and ss are asked again when those change.
	ssh   []int
	sshOn string
	sshAt time.Time
	// refresh asks for the ports at the next sample (SSH moved).
	refresh atomic.Bool
	// started: lists were refilled after this agent started (the table
	// survives an agent restart, its list sets do not survive a reboot).
	started bool
}

type protectorState struct {
	Applied string            `json:"applied"`
	Pending string            `json:"pending,omitempty"`
	Shape   string            `json:"shape"`
	Lists   map[string]string `json:"lists"`
	Failed  string            `json:"failed,omitempty"`
}

func newProtector(a *Agent) *protector {
	p := &protector{a: a, lists: map[string]string{}}
	if raw, err := os.ReadFile(rooted(guardState)); err == nil {
		var st protectorState
		if json.Unmarshal(raw, &st) == nil {
			p.applied, p.pending, p.shape, p.failed = st.Applied, st.Pending, st.Shape, st.Failed
			if st.Lists != nil {
				p.lists = st.Lists
			}
		}
	}
	return p
}

func (p *protector) save() {
	if p.applied == "" && p.pending == "" && p.failed == "" {
		_ = os.Remove(rooted(guardState))
		return
	}
	raw, _ := json.Marshal(protectorState{Applied: p.applied, Pending: p.pending, Shape: p.shape, Lists: p.lists, Failed: p.failed})
	if err := os.MkdirAll(filepath.Dir(rooted(guardState)), 0o700); err == nil {
		_ = os.WriteFile(rooted(guardState), raw, 0o600)
	}
}

func (p *protector) table() (family, name string) {
	f, n, _ := strings.Cut(nodeproto.ManagedTable, " ")
	return f, n
}

// there says whether the table is loaded; an error means nft did not answer.
func (p *protector) there(ctx context.Context) (bool, error) {
	f, n := p.table()
	return hasTable(ctx, f, n)
}

// foreign: remnanode-tools protects this server; two guards would fight.
func foreignGuard(ctx context.Context) bool {
	if exists(rooted(rntGuardUnit)) {
		return true
	}
	have, _ := hasTable(ctx, "inet", "remnanode_tools")
	return have
}

// state sums up what the panel is told, to notice a change.
func (p *protector) state() string { return p.applied + "|" + p.pending + "|" + p.err }

// status says how the protection stands, for the next sync.
func (p *protector) status(st *nodeproto.GuardStatus) {
	st.Applied, st.Pending, st.Error = p.applied, p.pending, p.err
	st.Managed = p.applied != "" || p.pending != ""
}

// confirm is called after a good sync: the panel is reachable, so the
// safety timer goes.
func (p *protector) confirm(ctx context.Context) {
	if p.pending == "" {
		return
	}
	_, _ = runCmd(ctx, 15*time.Second, "systemctl", "stop", guardSafety+".timer")
	// The timer may have fired before this sync: handle tells about it then.
	if have, err := p.there(ctx); err != nil || !have {
		return
	}
	p.applied, p.pending = p.pending, ""
	p.save()
}

// handle brings the protection to the spec from the panel.
func (p *protector) handle(ctx context.Context, sp *nodeproto.GuardSpec) {
	if sp == nil {
		return
	}
	have := false
	if p.applied != "" || p.pending != "" {
		var err error
		if have, err = p.there(ctx); err != nil {
			p.err = "nft не отвечает: " + err.Error()
			return
		}
	}
	// The safety timer took the table off after an apply: report it once.
	if p.pending != "" && !have {
		p.failed, p.pending, p.applied = p.pending, "", ""
		p.err = "защита снята сейф-таймером: после применения агент не смог связаться с панелью"
		p.save()
		return
	}
	if !sp.Enabled {
		if p.applied != "" || p.pending != "" || exists(rooted(guardFile)) {
			p.remove(ctx)
		}
		return
	}
	if p.a.cfg.Mode != nodeproto.ModeManage {
		p.err = "агент в режиме «только наблюдать»: защиту ставить нельзя"
		return
	}
	if err := checkGuardSpec(sp); err != nil {
		p.err = err.Error()
		return
	}
	// Another program emptied nftables (a restart of its service does), or
	// the server was rebooted: the table is put back. Not at every sync, for
	// that program may do it again and again.
	if p.applied != "" && !have {
		if time.Since(p.goneAt) < goneRetry {
			return
		}
		p.goneAt = time.Now()
		p.a.log.Warn("таблицы защиты нет в nftables, ставлю её заново")
		p.applied, p.shape = "", ""
	}
	first := !p.started
	p.started = true
	// The same profile is applied again only when this agent builds the
	// table differently from the one in force.
	if sp.Version == p.applied && p.shape == shapeOf(sp) {
		if first { // after a reboot the table is there with empty lists
			p.lists = map[string]string{}
			p.portsAt = time.Time{}
		}
		p.fillLists(ctx, sp)
		return
	}
	if sp.Version == p.pending || sp.Version == p.failed {
		return
	}
	if err := p.apply(ctx, sp); err != nil {
		p.err = err.Error()
		p.a.log.Warn("защита не применена", "err", err)
		return
	}
	p.err = ""
}

// fillLists loads the lists the table has not got in this version. One that
// fails is tried again in a few minutes.
func (p *protector) fillLists(ctx context.Context, sp *nodeproto.GuardSpec) {
	if time.Now().Before(p.listsAt) {
		return
	}
	p.err = ""
	moved := false
	for _, l := range sp.Lists {
		if p.lists[l.ID] == l.Version {
			continue
		}
		b, err := p.listBody(ctx, l)
		if err == nil {
			err = p.loadList(ctx, b)
		}
		if err != nil {
			p.err = fmt.Sprintf("блок-лист %s не загружен: %v", l.ID, err)
			p.a.log.Warn("блок-лист не загружен", "list", l.ID, "err", err)
			p.listsAt = time.Now().Add(listsRetry)
			continue
		}
		p.lists[l.ID], moved = l.Version, true
	}
	if moved {
		p.save()
	}
}

// guardRender changes when the agent builds the table differently: a node
// with the old table gets the new one at the next start.
// 2: hit sets renewed by every packet ("update"), for the time of the last hit.
// 3: the anti-scan counts ports, not packets.
const guardRender = "3"

// shapeOf is the spec without the list contents: a change in it reloads
// the table, a change in a list only refills its sets.
func shapeOf(sp *nodeproto.GuardSpec) string {
	c := *sp
	c.Version = ""
	c.Lists = nil
	for _, l := range sp.Lists {
		c.Lists = append(c.Lists, nodeproto.GuardList{ID: l.ID})
	}
	raw, _ := json.Marshal(c)
	h := sha256.Sum256(append([]byte(guardRender+"|"), raw...))
	return hex.EncodeToString(h[:8])
}

func (p *protector) apply(ctx context.Context, sp *nodeproto.GuardSpec) error {
	if foreignGuard(ctx) {
		return errors.New("на сервере стоит защита другого скрипта: снимите её там же (или переустановите ноду), чтобы защитой управляла панель")
	}
	if _, ok := lookPath("nft"); !ok {
		if _, err := runCmd(ctx, 5*time.Minute, "apt-get", append(aptOpts, "install", "nftables")...); err != nil {
			return fmt.Errorf("nftables не установился: %v", err)
		}
	}
	// Lists first: a table must not wait for the network half-loaded.
	bodies := map[string]*nodeproto.ListBody{}
	for _, l := range sp.Lists {
		b, err := p.listBody(ctx, l)
		if err != nil {
			return fmt.Errorf("блок-лист %s: %v", l.ID, err)
		}
		bodies[l.ID] = b
	}
	shape := shapeOf(sp)
	if shape == p.shape && p.applied != "" { // handle has seen the table
		// Only list contents changed: refill those sets.
		for _, l := range sp.Lists {
			if p.lists[l.ID] != l.Version {
				if err := p.loadList(ctx, bodies[l.ID]); err != nil {
					return err
				}
				p.lists[l.ID] = l.Version
			}
		}
		p.applied = sp.Version
		p.save()
		return nil
	}

	conf := renderGuard(sp, sshPorts(ctx), p.openPorts())
	tmp := rooted(guardFile + ".new")
	if err := putFile(guardFile+".new", []byte(conf), 0o600); err != nil {
		return err
	}
	if _, err := runCmd(ctx, 30*time.Second, "nft", "-c", "-f", tmp); err != nil {
		return fmt.Errorf("nft -c не принял правила: %v", err)
	}
	bans := p.currentBans(ctx)
	// The safety timer runs in systemd: it works even if the agent dies.
	f, n := p.table()
	_, _ = runCmd(ctx, 15*time.Second, "systemctl", "stop", guardSafety+".timer")
	_, _ = runCmd(ctx, 15*time.Second, "systemctl", "reset-failed", guardSafety+".service")
	safe := fmt.Sprintf("/usr/sbin/nft delete table %s %s 2>/dev/null; systemctl disable mrsmith-guard.service; logger -t mrsmith-agent 'защита снята: после применения не было связи с панелью'", f, n)
	if _, err := runCmd(ctx, 15*time.Second, "systemd-run", "--quiet", "--unit="+guardSafety, fmt.Sprintf("--on-active=%ds", safetyAfter), "/bin/sh", "-c", safe); err != nil {
		return fmt.Errorf("сейф-таймер не поставлен, защита не применена: %v", err)
	}
	if err := os.Rename(tmp, rooted(guardFile)); err != nil {
		return err
	}
	// Bans and lists come with the table: while its sets are empty, even for a
	// moment, those they stop get in, and an open connection stays.
	full := []string{conf, p.banScript(bans)}
	for _, l := range sp.Lists {
		full = append(full, p.listScript(bodies[l.ID]))
	}
	p.lists = map[string]string{}
	if err := nftLoad(ctx, 2*time.Minute, strings.Join(full, "")); err == nil {
		for _, l := range sp.Lists {
			p.lists[l.ID] = l.Version
		}
	} else {
		p.a.log.Warn("защита не загрузилась целиком, ставлю по частям", "err", err)
		if _, err := runCmd(ctx, time.Minute, "nft", "-f", rooted(guardFile)); err != nil {
			_, _ = runCmd(ctx, 15*time.Second, "systemctl", "stop", guardSafety+".timer")
			return fmt.Errorf("таблица не загрузилась: %v", err)
		}
		if err := nftScript(ctx, p.banScript(bans)); err != nil {
			p.a.log.Warn("прежние баны не перенесены в новую таблицу", "err", err)
		}
		for _, l := range sp.Lists {
			if err := p.loadList(ctx, bodies[l.ID]); err != nil {
				p.a.log.Warn("блок-лист не загружен", "list", l.ID, "err", err)
				continue
			}
			p.lists[l.ID] = l.Version
		}
	}
	unit := fmt.Sprintf(`[Unit]
Description=MRSmith: защита nftables (таблица %s)
DefaultDependencies=no
After=local-fs.target nftables.service
Before=network-pre.target
Wants=network-pre.target

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/sbin/nft -f %s
ExecStop=/bin/sh -c '/usr/sbin/nft delete table %s 2>/dev/null || true'

[Install]
WantedBy=multi-user.target
`, nodeproto.ManagedTable, guardFile, nodeproto.ManagedTable)
	if err := putFile(guardUnit, []byte(unit), 0o644); err == nil {
		_, _ = runCmd(ctx, 30*time.Second, "systemctl", "daemon-reload")
		_, _ = runCmd(ctx, 30*time.Second, "systemctl", "enable", "mrsmith-guard.service")
	}
	p.shape, p.pending, p.failed = shape, sp.Version, ""
	p.portsAt = time.Now()
	p.save()
	return nil
}

func (p *protector) remove(ctx context.Context) {
	f, n := p.table()
	_, _ = runCmd(ctx, 15*time.Second, "systemctl", "stop", guardSafety+".timer")
	_, _ = runCmd(ctx, 30*time.Second, "systemctl", "disable", "mrsmith-guard.service")
	_, _ = runCmd(ctx, 15*time.Second, "nft", "delete", "table", f, n)
	_ = os.Remove(rooted(guardUnit))
	_ = os.Remove(rooted(guardFile))
	_ = os.RemoveAll(rooted(listsDir))
	_, _ = runCmd(ctx, 30*time.Second, "systemctl", "daemon-reload")
	p.applied, p.pending, p.shape, p.err, p.failed = "", "", "", "", ""
	p.lists = map[string]string{}
	p.save()
}

func checkGuardSpec(sp *nodeproto.GuardSpec) error {
	for _, f := range sp.Features {
		if !slices.Contains(nodeproto.GuardFeatures, f) {
			return fmt.Errorf("неизвестная функция защиты %q", f)
		}
	}
	switch {
	case !nodeproto.BanTimeRe.MatchString(sp.BanTime):
		return errors.New("неверный срок бана")
	case sp.SSHRate < 1 || sp.SSHRate > 1000, sp.ScanRate < 1 || sp.ScanRate > 1000, sp.SYNRate < 10 || sp.SYNRate > 100000:
		return errors.New("неверные лимиты")
	case sp.ConnLimit < 0 || sp.ConnLimit > 1000000:
		return errors.New("неверный лимит соединений")
	}
	for _, list := range [][]string{sp.Whitelist, sp.Exclude} {
		for _, e := range list {
			if _, err := parseNet(e); err != nil {
				return fmt.Errorf("не адрес и не сеть: %q", e)
			}
		}
	}
	for _, l := range sp.Lists {
		if !nodeproto.ListIDRe.MatchString(l.ID) {
			return fmt.Errorf("неверный код списка %q", l.ID)
		}
	}
	return nil
}

func parseNet(v string) (netip.Prefix, error) {
	if a, err := netip.ParseAddr(v); err == nil {
		a = a.Unmap()
		return netip.PrefixFrom(a, a.BitLen()), nil
	}
	p, err := netip.ParsePrefix(v)
	return p.Masked(), err
}

// split4and6 separates networks by family, as nft wants them.
func split4and6(list []string) (v4, v6 []string) {
	for _, e := range list {
		p, err := parseNet(e)
		if err != nil {
			continue
		}
		s := p.String()
		if p.IsSingleIP() {
			s = p.Addr().String()
		}
		if p.Addr().Is4() {
			v4 = append(v4, s)
		} else {
			v6 = append(v6, s)
		}
	}
	return v4, v6
}

func elements(list []string) string {
	if len(list) == 0 {
		return ""
	}
	return " elements = { " + strings.Join(list, ", ") + " }"
}

func portList(ports []int) string {
	s := make([]string, len(ports))
	for i, p := range ports {
		s[i] = strconv.Itoa(p)
	}
	return strings.Join(s, ", ")
}

const (
	// Services that answer a small forged question with a large reply:
	// quote of the day, chargen, DNS, portmap, NTP, NetBIOS, SNMP, LDAP, SLP,
	// SSDP, Apple Remote Desktop, WS-Discovery, CoAP, Ubiquiti, memcached.
	reflectPorts = "17, 19, 53, 111, 123, 137, 161, 389, 427, 1900, 3283, 3702, 5683, 10001, 11211"
	// New UDP flows a second from one address and from all of them.
	udpPerIP = 200
	udpAll   = 3000
	strayAll = 500
)

// renderGuard is the table of remnanode-tools' guard_render, with the
// whitelist, exclusions and open ports filled in.
func renderGuard(sp *nodeproto.GuardSpec, ssh []int, open []portRange) string {
	has := func(f string) bool { return slices.Contains(sp.Features, f) }
	sr, sb := sp.SSHRate, sp.SSHRate+4
	scr, syr, syb := sp.ScanRate, sp.SYNRate, sp.SYNRate*2
	// Under suspicion fewer new ports are let pass: a slow scan is banned too.
	scx := max(scr/10, 1)
	wl4, wl6 := split4and6(sp.Whitelist)
	ex4, ex6 := split4and6(sp.Exclude)
	var b strings.Builder
	w := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	t := nodeproto.ManagedTable
	w("#!/usr/sbin/nft -f")
	w("table %s {}", t)
	w("delete table %s", t)
	w("table %s {", t)
	for _, v := range []string{"4", "6"} {
		typ := "ipv4_addr"
		wl, ex := wl4, ex4
		if v == "6" {
			typ, wl, ex = "ipv6_addr", wl6, ex6
		}
		w("    set wl%s { type %s; flags interval; auto-merge;%s }", v, typ, elements(wl))
		w("    set ban%s { type %s; size 65536; flags dynamic,timeout; timeout %s; }", v, typ, sp.BanTime)
		w("    set sus%s { type %s; size 65536; flags dynamic,timeout; timeout 1h; }", v, typ)
		if has(nodeproto.FeatScan) {
			w("    set knock%s { type %s . inet_service; size 65536; flags dynamic,timeout; timeout 10m; }", v, typ)
		}
		for _, m := range []string{"m_ssh", "m_sshx", "m_scan", "m_scanx"} {
			w("    set %s%s { type %s; size 65536; flags dynamic,timeout; timeout 10m; }", m, v, typ)
		}
		w("    set m_syn%s { type %s; size 65536; flags dynamic,timeout; timeout 1m; }", v, typ)
		w("    set m_icmp%s { type %s; size 65536; flags dynamic,timeout; timeout 1m; }", v, typ)
		if has(nodeproto.FeatFlood) {
			w("    set m_udp%s { type %s; size 65536; flags dynamic,timeout; timeout 1m; }", v, typ)
		}
		if has(nodeproto.FeatConn) {
			w("    set m_conn%s { type %s; size 65536; flags dynamic; }", v, typ)
		}
		if has(nodeproto.FeatBL) {
			w("    set blx%s { type %s; flags interval; auto-merge;%s }", v, typ, elements(ex))
			for _, l := range sp.Lists {
				w("    set bl_%s_%s { type %s; flags interval; auto-merge; }", l.ID, v, typ)
				w("    set hit_%s_%s { type %s; size 65536; flags dynamic,timeout; timeout 1d; }", l.ID, v, typ)
			}
		}
	}
	if has(nodeproto.FeatBL) {
		for _, l := range sp.Lists {
			w("    counter c_bl_%s {}", l.ID)
		}
	}
	openEl := ""
	if len(open) > 0 {
		openEl = " elements = { " + rangeList(open) + " }"
	}
	w("    set open_tcp { type inet_service; flags interval; auto-merge;%s }", openEl)
	w("    set ssh_tcp { type inet_service; flags interval; auto-merge; elements = { %s } }", portList(ssh))
	w("")
	for _, c := range []string{"c_badflags", "c_invalid", "c_ban", "c_scan", "c_ssh", "c_synflood", "c_icmp", "c_connlimit"} {
		w("    counter %s {}", c)
	}
	if has(nodeproto.FeatFlood) {
		for _, c := range []string{"c_stray", "c_reflect", "c_udpflood"} {
			w("    counter %s {}", c)
		}
		// Before connection tracking: refusing a banned address here costs a
		// fraction of what it does in the input chain. Only the first packet of
		// a connection from outside is looked at, so what the node itself opened
		// to such an address keeps working.
		w(`
    chain early {
        type filter hook prerouting priority -300; policy accept;
        iif "lo" accept
        iifname "docker*" accept
        iifname "br-*" accept
        iifname "veth*" accept
        tcp flags & (fin|syn|rst|ack) == syn jump early_syn
    }

    chain early_syn {
        ip saddr @wl4 return
        ip6 saddr @wl6 return
        ip saddr @ban4 counter name c_ban drop
        ip6 saddr @ban6 counter name c_ban drop`)
		if has(nodeproto.FeatBL) {
			w("        jump blocklists")
		}
		w("    }")
	}
	w(`
    chain input {
        type filter hook input priority -5; policy accept;
        iif "lo" accept
        iifname "docker*" accept
        iifname "br-*" accept
        iifname "veth*" accept

        tcp flags & (fin|syn|rst|psh|ack|urg) == 0x0 counter name c_badflags drop
        tcp flags & (fin|psh|urg) == fin|psh|urg counter name c_badflags drop
        tcp flags & (syn|fin) == syn|fin counter name c_badflags drop
        tcp flags & (syn|rst) == syn|rst counter name c_badflags drop
        tcp flags & (fin|rst) == fin|rst counter name c_badflags drop`)
	if has(nodeproto.FeatICMP) {
		w(`
        icmp type echo-request ip saddr != @wl4 update @m_icmp4 { ip saddr limit rate over 10/second burst 20 packets } counter name c_icmp drop
        icmpv6 type echo-request ip6 saddr != @wl6 update @m_icmp6 { ip6 saddr limit rate over 10/second burst 20 packets } counter name c_icmp drop`)
	}
	w(`
        ct state established,related accept
        ct state invalid counter name c_invalid drop

        ip saddr @wl4 accept
        ip6 saddr @wl6 accept
        ip saddr @ban4 counter name c_ban drop
        ip6 saddr @ban6 counter name c_ban drop`)
	if has(nodeproto.FeatBL) {
		w("        jump blocklists")
	}
	if has(nodeproto.FeatFlood) {
		// Answers of open servers sent to a forged address come from these
		// ports; an answer the node waits for is accepted above. Connection
		// tracking keeps nothing of a packet dropped here, so the limits on new
		// UDP flows also keep its table from filling up. TCP out of the blue:
		// some of it is normal after a restart, a flood is not.
		w(`
        udp sport { %s } ct state new counter name c_reflect drop
        meta l4proto udp ct state new update @m_udp4 { ip saddr limit rate over %d/second burst %d packets } counter name c_udpflood drop
        meta l4proto udp ct state new update @m_udp6 { ip6 saddr limit rate over %d/second burst %d packets } counter name c_udpflood drop
        meta l4proto udp ct state new limit rate over %d/second burst %d packets counter name c_udpflood drop
        tcp flags & (fin|syn|rst|ack) != syn ct state new limit rate over %d/second burst %d packets counter name c_stray drop`,
			reflectPorts, udpPerIP, udpPerIP*2, udpPerIP, udpPerIP*2, udpAll, udpAll*2, strayAll, strayAll*2)
	}
	if has(nodeproto.FeatSSH) {
		w(`
        tcp dport @ssh_tcp ct state new update @m_ssh4 { ip saddr limit rate over %d/minute burst %d packets } jump ssh_over
        tcp dport @ssh_tcp ct state new update @m_ssh6 { ip6 saddr limit rate over %d/minute burst %d packets } jump ssh_over`, sr, sb, sr, sb)
	}
	if has(nodeproto.FeatScan) {
		w(`
        tcp flags & (fin|syn|rst|ack) == syn tcp dport != @open_tcp tcp dport != @ssh_tcp jump scan`)
	}
	if has(nodeproto.FeatSYN) {
		w(`
        tcp flags & (fin|syn|rst|ack) == syn tcp dport @open_tcp update @m_syn4 { ip saddr limit rate over %d/second burst %d packets } counter name c_synflood drop
        tcp flags & (fin|syn|rst|ack) == syn tcp dport @open_tcp update @m_syn6 { ip6 saddr limit rate over %d/second burst %d packets } counter name c_synflood drop`, syr, syb, syr, syb)
	}
	if has(nodeproto.FeatConn) && sp.ConnLimit > 0 {
		w(`
        tcp dport @open_tcp ct state new add @m_conn4 { ip saddr ct count over %d } counter name c_connlimit drop
        tcp dport @open_tcp ct state new add @m_conn6 { ip6 saddr ct count over %d } counter name c_connlimit drop`, sp.ConnLimit, sp.ConnLimit)
	}
	w(`    }

    chain ssh_over {
        ip saddr @sus4 update @m_sshx4 { ip saddr limit rate over %d/minute burst %d packets } add @ban4 { ip saddr } counter name c_ssh drop
        ip6 saddr @sus6 update @m_sshx6 { ip6 saddr limit rate over %d/minute burst %d packets } add @ban6 { ip6 saddr } counter name c_ssh drop
        meta nfproto ipv4 add @sus4 { ip saddr } counter name c_ssh drop
        meta nfproto ipv6 add @sus6 { ip6 saddr } counter name c_ssh drop
    }

    chain scan_over {
        ip saddr @sus4 update @m_scanx4 { ip saddr limit rate over %d/minute burst %d packets } add @ban4 { ip saddr } counter name c_scan drop
        ip6 saddr @sus6 update @m_scanx6 { ip6 saddr limit rate over %d/minute burst %d packets } add @ban6 { ip6 saddr } counter name c_scan drop
        meta nfproto ipv4 add @sus4 { ip saddr } counter name c_scan
        meta nfproto ipv6 add @sus6 { ip6 saddr } counter name c_scan
    }`, sr, sb*3, sr, sb*3, scx, scr*2, scx, scr*2)
	if has(nodeproto.FeatScan) {
		// A port counts once in ten minutes. Members of a download knock for
		// hours at the one port a client had there, many times a minute, and
		// clients of the node may come from the same address. When the memory of
		// ports is full, every packet counts.
		w(`
    chain scan {
        ip saddr . tcp dport @knock4 return
        ip6 saddr . tcp dport @knock6 return
        add @knock4 { ip saddr . tcp dport }
        add @knock6 { ip6 saddr . tcp dport }
        update @m_scan4 { ip saddr limit rate over %d/minute burst %d packets } jump scan_over
        update @m_scan6 { ip6 saddr limit rate over %d/minute burst %d packets } jump scan_over
    }`, scr, scr, scr, scr)
	}
	if has(nodeproto.FeatBL) {
		w("")
		w("    chain blocklists {")
		w("        ip saddr @blx4 return")
		w("        ip6 saddr @blx6 return")
		for _, l := range sp.Lists {
			w("        ip saddr @bl_%s_4 update @hit_%s_4 { ip saddr }", l.ID, l.ID)
			w("        ip saddr @bl_%s_4 counter name c_bl_%s drop", l.ID, l.ID)
			w("        ip6 saddr @bl_%s_6 update @hit_%s_6 { ip6 saddr }", l.ID, l.ID)
			w("        ip6 saddr @bl_%s_6 counter name c_bl_%s drop", l.ID, l.ID)
		}
		w("    }")
	}
	w("}")
	return b.String()
}

// listBody returns a list from the cache, or from the panel when the
// version moved.
func (p *protector) listBody(ctx context.Context, l nodeproto.GuardList) (*nodeproto.ListBody, error) {
	path := rooted(filepath.Join(listsDir, l.ID+".json"))
	if raw, err := os.ReadFile(path); err == nil {
		var b nodeproto.ListBody
		if json.Unmarshal(raw, &b) == nil && b.Version == l.Version {
			return &b, nil
		}
	}
	b, err := p.a.client.List(ctx, l.ID)
	if err != nil {
		return nil, err
	}
	if b.ID != l.ID {
		return nil, errors.New("панель прислала другой список")
	}
	raw, _ := json.Marshal(b)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
		_ = os.WriteFile(path, raw, 0o600)
	}
	return b, nil
}

// listScript puts a list into its sets, in chunks.
func (p *protector) listScript(b *nodeproto.ListBody) string {
	f, n := p.table()
	var out strings.Builder
	for v, list := range map[string][]string{"4": b.V4, "6": b.V6} {
		good := make([]string, 0, len(list))
		for _, e := range list {
			if _, err := parseNet(e); err == nil {
				good = append(good, e)
			}
		}
		out.WriteString(addElements(f, n, "bl_"+b.ID+"_"+v, good))
	}
	return out.String()
}

// loadList refills the sets of one list, both at once.
func (p *protector) loadList(ctx context.Context, b *nodeproto.ListBody) error {
	f, n := p.table()
	flush := fmt.Sprintf("flush set %s %s bl_%s_4\nflush set %s %s bl_%s_6\n", f, n, b.ID, f, n, b.ID)
	if err := nftLoad(ctx, 2*time.Minute, flush+p.listScript(b)); err != nil {
		return fmt.Errorf("список %s не загрузился: %v", b.ID, err)
	}
	return nil
}

// currentBans reads the bans to carry over a reload of the table.
func (p *protector) currentBans(ctx context.Context) []nodeproto.GuardEntry {
	f, n := p.table()
	var out []nodeproto.GuardEntry
	for _, set := range []string{"ban4", "ban6"} {
		raw, err := runCmd(ctx, 15*time.Second, "nft", "-j", "list", "set", f, n, set)
		if err != nil {
			continue
		}
		out = append(out, parseSetElems([]byte(raw), time.Now())...)
	}
	return out
}

// banScript puts the bans back for the time they have left.
func (p *protector) banScript(bans []nodeproto.GuardEntry) string {
	f, n := p.table()
	now := time.Now()
	by := map[string][]string{}
	for _, e := range bans {
		left := int(e.Until.Sub(now).Seconds())
		if left < 60 {
			continue
		}
		set := "ban4"
		if strings.Contains(e.IP, ":") {
			set = "ban6"
		}
		by[set] = append(by[set], fmt.Sprintf("%s timeout %ds", e.IP, left))
	}
	return addElements(f, n, "ban4", by["ban4"]) + addElements(f, n, "ban6", by["ban6"])
}

// ---- open ports ------------------------------------------------------------

// portRange is a run of ports; a single port has lo == hi.
type portRange struct{ lo, hi int }

// joinRanges sorts the ranges and joins those that overlap or touch.
func joinRanges(list []portRange) []portRange {
	slices.SortFunc(list, func(a, b portRange) int { return a.lo - b.lo })
	var out []portRange
	for _, r := range list {
		if n := len(out); n > 0 && r.lo <= out[n-1].hi+1 {
			out[n-1].hi = max(out[n-1].hi, r.hi)
			continue
		}
		out = append(out, r)
	}
	return out
}

func rangeList(list []portRange) string {
	s := make([]string, len(list))
	for i, r := range list {
		if s[i] = strconv.Itoa(r.lo); r.hi > r.lo {
			s[i] += "-" + strconv.Itoa(r.hi)
		}
	}
	return strings.Join(s, ", ")
}

// openPorts are the TCP ports clients use: listening ones (not on
// loopback), 80, 443, the node port, kept for a day after they were last
// seen, so a restarting service is not taken for a scan target, and those
// ufw allows.
func (p *protector) openPorts() []portRange {
	now := time.Now()
	saved := map[int]time.Time{}
	if raw, err := os.ReadFile(rooted(portsFile)); err == nil {
		_ = json.Unmarshal(raw, &saved)
	}
	moved := false
	for port, t := range saved {
		if port < 1 || port > 65535 || now.Sub(t) >= portsSticky {
			delete(saved, port)
			moved = true
		}
	}
	cur := listeningPorts(false)
	cur[80], cur[443] = true, true
	if s := readNodeState(); s != nil && s.NodePort > 0 {
		cur[s.NodePort] = true
	}
	for port := range cur {
		// Within the hour is close enough for a day: the file is not written
		// again every minute.
		if t, ok := saved[port]; !ok || now.Sub(t) > time.Hour {
			saved[port], moved = now, true
		}
	}
	if moved {
		raw, _ := json.Marshal(saved)
		if err := os.MkdirAll(filepath.Dir(rooted(portsFile)), 0o700); err == nil {
			_ = os.WriteFile(rooted(portsFile), raw, 0o600)
		}
	}
	out := ufwPorts()
	for port := range saved {
		out = append(out, portRange{port, port})
	}
	return joinRanges(out)
}

// ufwPorts are the TCP ports ufw allows ("### tuple ### allow tcp 443 ...").
func ufwPorts() []portRange {
	var out []portRange
	for _, f := range []string{"/etc/ufw/user.rules", "/etc/ufw/user6.rules"} {
		raw, err := os.ReadFile(rooted(f))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(raw), "\n") {
			fl := strings.Fields(line)
			if len(fl) < 6 || fl[0] != "###" || fl[1] != "tuple" || (fl[3] != "allow" && fl[3] != "limit") || (fl[4] != "tcp" && fl[4] != "any") {
				continue
			}
			for _, part := range strings.Split(fl[5], ",") {
				lo, hi, rng := strings.Cut(part, ":")
				if !rng {
					hi = lo
				}
				a, err1 := strconv.Atoi(lo)
				b, err2 := strconv.Atoi(hi)
				if err1 == nil && err2 == nil && a >= 1 && a <= b && b <= 65535 {
					out = append(out, portRange{a, b})
				}
			}
		}
	}
	return joinRanges(out)
}

// syncPorts refreshes the open ports of a protection in force, once a minute.
func (p *protector) syncPorts(ctx context.Context) {
	if p.applied == "" && p.pending == "" {
		return
	}
	moved := p.refresh.Swap(false)
	if !moved && time.Since(p.portsAt) < portsEvery {
		return
	}
	p.portsAt = time.Now()
	if on := fmt.Sprint(listeningPorts(true)); moved || on != p.sshOn || time.Since(p.sshAt) > sshEvery {
		p.ssh, p.sshOn, p.sshAt = sshPorts(ctx), on, time.Now()
	}
	open, ssh := rangeList(p.openPorts()), portList(p.ssh)
	key := open + "|" + ssh
	if key == p.portsOn {
		return
	}
	f, n := p.table()
	script := fmt.Sprintf("flush set %s %s open_tcp\nadd element %s %s open_tcp { %s }\n", f, n, f, n, open)
	script += fmt.Sprintf("flush set %s %s ssh_tcp\nadd element %s %s ssh_tcp { %s }\n", f, n, f, n, ssh)
	if err := nftScript(ctx, script); err == nil {
		p.portsOn = key
	}
}
