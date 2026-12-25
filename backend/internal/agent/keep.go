package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// A reboot reads the tuning from files again, and other programs have their
// say after that: another sysctl file, ufw, systemd-networkd (it turns IPv6
// on again). The agent looks once after each boot and puts back what was
// lost; IPv6 that is meant to be off it checks all the time.

const (
	optKept = optStateDir + "/kept.json"
	// keepAfter lets Docker, ufw and the network come up first.
	keepAfter = time.Minute
	keepEvery = 5 * time.Minute
)

func (a *Agent) keepLoop(ctx context.Context) {
	if a.cfg.Mode != nodeproto.ModeManage {
		return
	}
	a.keepName()
	a.keepIPv6()
	go a.logsLoop(ctx)
	wait := keepAfter
	for first := true; ; first = false {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if first {
			a.keepTuning(ctx)
			wait = keepEvery
		}
		a.keepIPv6()
	}
}

// keepName gives the sysctl file of an older agent the name that wins.
func (a *Agent) keepName() {
	a.tuning.Lock()
	defer a.tuning.Unlock()
	if exists(rooted(optSysctlOld)) && !exists(rooted(optSysctl)) {
		if err := os.Rename(rooted(optSysctlOld), rooted(optSysctl)); err != nil {
			a.log.Warn("файл оптимизации не переименован", "err", err)
		}
	}
}

func bootID() string { return strings.TrimSpace(string(readProc("/proc/sys/kernel/random/boot_id"))) }

// keepTuning compares the kernel with the tuning once after a boot and puts
// back what differs.
func (a *Agent) keepTuning(ctx context.Context) {
	a.tuning.Lock()
	defer a.tuning.Unlock()
	fi, err := os.Stat(rooted(optSysctl))
	if err != nil {
		return
	}
	boot := bootID()
	_, started := parseStat(bytes.NewReader(readProc("/proc/stat")))
	// Applied since the boot: nothing has been through one yet.
	if boot == "" || started.IsZero() || !fi.ModTime().Before(started) {
		return
	}
	if k := readJSON[nodeproto.KeptStatus](optKept); k != nil && k.Boot == boot {
		return
	}
	raw, err := os.ReadFile(rooted(optSysctl))
	if err != nil {
		return
	}
	out := nodeproto.KeptStatus{Boot: boot, At: a.now().UTC()}
	if _, _, bad := verifySysctl(string(raw)); len(bad) > 0 {
		_, _ = runCmd(ctx, 30*time.Second, "modprobe", "tcp_bbr")
		_, _ = runCmd(ctx, 30*time.Second, "modprobe", "nf_conntrack")
		_, _ = runCmd(ctx, time.Minute, "sysctl", "-e", "-p", rooted(optSysctl))
		_, _, still := verifySysctl(string(raw))
		for _, b := range bad {
			if !slices.Contains(still, b) {
				got, _, _ := strings.Cut(b, " (")
				out.Fixed = append(out.Fixed, got)
			}
		}
	}
	wan := wanIface()
	if note, err := optApplyQdisc(ctx, wan); err == nil {
		out.Fixed = append(out.Fixed, "очередь "+wan+": "+note)
	}
	if exists(rooted(optRPSUnit)) && !rpsOn(wan) {
		if _, err := runCmd(ctx, 30*time.Second, "systemctl", "restart", optRPSRef); err == nil && rpsOn(wan) {
			out.Fixed = append(out.Fixed, "RPS на "+wan)
		}
	}
	if body, err := json.Marshal(out); err == nil {
		if err := putFile(optKept, body, 0o600); err != nil {
			a.log.Warn("проверка после перезагрузки не сохранена", "err", err)
		}
	}
	if len(out.Fixed) > 0 {
		a.log.Warn("после перезагрузки сбилась оптимизация, вернул", "keys", strings.Join(out.Fixed, "; "))
	}
	a.sysDirty.Store(true)
}

// rpsOn: the first queue of the card hands packets to other cores.
func rpsOn(wan string) bool {
	raw, err := os.ReadFile(filepath.Join(rooted("/sys/class/net"), wan, "queues/rx-0/rps_cpus"))
	return err == nil && len(bytes.Trim(raw, "0,\n ")) > 0
}

// keepIPv6 turns IPv6 off again where something turned it on.
func (a *Agent) keepIPv6() {
	a.tuning.Lock()
	defer a.tuning.Unlock()
	if !exists(rooted(ip6Sysctl)) {
		return
	}
	live := ip6Live()
	for _, n := range live {
		if err := ip6Set(n, true); err != nil {
			a.log.Warn("IPv6 не выключен", "iface", n, "err", err)
		}
	}
	if ip6Get("default") != "1" {
		_ = ip6Set("default", true)
	}
	if ip6Get("lo") != "0" {
		_ = ip6Set("lo", false)
	}
	if len(live) > 0 {
		a.log.Info(fmt.Sprintf("IPv6 снова включился на %s, выключил", strings.Join(live, ", ")))
		a.sysDirty.Store(true)
	}
}
