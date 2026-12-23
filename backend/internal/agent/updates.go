package agent

import (
	"context"
	"os"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// Automatic security updates as in remnanode-tools (action_auto_updates):
// unattended-upgrades installs CVE fixes by itself; Docker and containerd
// are left out, so the node never restarts on its own, and there are no
// automatic reboots.

const (
	uuAuto  = "/etc/apt/apt.conf.d/20auto-upgrades"
	uuConf  = "/etc/apt/apt.conf.d/52mrsmith-unattended"
	uuBlock = "/etc/apt/apt.conf.d/99-node-no-unattended"
	nrConf  = "/etc/needrestart/conf.d/50-mrsmith.conf"
	nrBody  = "$nrconf{override_rc}{qr(^docker)} = 0;\n$nrconf{override_rc}{qr(^containerd)} = 0;\n"
)

func autoUpdates(ctx context.Context, sp *nodeproto.UpdatesSpec, st *stepper) error {
	if sp != nil && sp.Off {
		st.plan([2]string{"config", "Выключить автообновления"})
		return st.do("config", func() (string, error) {
			if err := putFile(uuAuto, []byte("APT::Periodic::Update-Package-Lists \"1\";\nAPT::Periodic::Unattended-Upgrade \"0\";\n"), 0o644); err != nil {
				return "", err
			}
			_ = os.Remove(rooted(uuConf))
			_ = os.Remove(rooted(nrConf))
			return "списки пакетов обновляются, сами пакеты — нет", nil
		})
	}
	st.plan(
		[2]string{"packages", "Пакет unattended-upgrades"},
		[2]string{"config", "Настройки: без Docker и перезагрузок"},
		[2]string{"timers", "Таймеры apt"},
	)
	if err := st.do("packages", func() (string, error) {
		if _, ok := lookPath("unattended-upgrade"); ok {
			return "уже стоит", errSkip
		}
		if _, err := runCmd(ctx, 5*time.Minute, "apt-get", append(aptOpts, "update")...); err != nil {
			return "", err
		}
		_, err := runCmd(ctx, 10*time.Minute, "apt-get", append(append(aptOpts, "install", "--no-install-recommends"), "unattended-upgrades")...)
		return "", err
	}); err != nil {
		return err
	}
	if err := st.do("config", func() (string, error) {
		if err := putFile(uuAuto, []byte("APT::Periodic::Update-Package-Lists \"1\";\nAPT::Periodic::Unattended-Upgrade \"1\";\n"), 0o644); err != nil {
			return "", err
		}
		conf := "// MRSmith: Docker не обновляется сам, чтобы нода не перезапускалась; перезагрузки — только вручную\n" +
			"Unattended-Upgrade::Package-Blacklist {\n    \"^docker-\";\n    \"^docker\\.io$\";\n    \"^containerd\";\n};\n" +
			"Unattended-Upgrade::Automatic-Reboot \"false\";\n"
		if err := putFile(uuConf, []byte(conf), 0o644); err != nil {
			return "", err
		}
		if exists(rooted("/etc/needrestart")) {
			if err := putFile(nrConf, []byte(nrBody), 0o644); err != nil {
				return "", err
			}
		}
		return "", nil
	}); err != nil {
		return err
	}
	return st.do("timers", func() (string, error) {
		_ = os.Remove(rooted(uuBlock))
		units := []string{"apt-daily.timer", "apt-daily-upgrade.timer", "unattended-upgrades.service"}
		_, _ = runCmd(ctx, 30*time.Second, "systemctl", append([]string{"unmask"}, units...)...)
		_, err := runCmd(ctx, time.Minute, "systemctl", append([]string{"enable", "--now"}, units...)...)
		return "", err
	})
}

// updatesState: "" off, "agent" set up by the agent, "os" on as the image
// has it (as uu_state in protect.sh).
func updatesState(ctx context.Context) string {
	if _, ok := lookPath("unattended-upgrade"); !ok {
		return ""
	}
	if _, err := runCmd(ctx, 10*time.Second, "systemctl", "is-enabled", "--quiet", "apt-daily-upgrade.timer"); err != nil {
		return ""
	}
	out, err := runCmd(ctx, 10*time.Second, "apt-config", "shell", "V", "APT::Periodic::Unattended-Upgrade")
	if err != nil {
		return ""
	}
	v := strings.Trim(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(out), "V=")), `'"`)
	if v == "" || v == "0" {
		return ""
	}
	if exists(rooted(uuConf)) {
		return "agent"
	}
	return "os"
}
