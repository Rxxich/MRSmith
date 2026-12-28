package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// runJob does one job from the panel.
func (a *Agent) runJob(ctx context.Context, job nodeproto.Job, st *stepper) error {
	a.pkgs.giveWay()
	switch job.Kind {
	case nodeproto.JobInstall:
		return a.install(ctx, job.Install, st)
	case nodeproto.JobRestart:
		return a.restartNode(ctx, st)
	case nodeproto.JobUpdate:
		return a.updateNode(ctx, st)
	case nodeproto.JobLogs:
		return a.nodeLogs(ctx, st)
	case nodeproto.JobCrowdSec:
		return a.installCrowdSec(ctx, job.CrowdSec, st)
	case nodeproto.JobOptimize:
		a.tuning.Lock()
		defer a.tuning.Unlock()
		return a.optimize(ctx, job.Optimize, st)
	case nodeproto.JobIPv6:
		a.tuning.Lock()
		defer a.tuning.Unlock()
		return a.ipv6(ctx, job.IPv6, st)
	case nodeproto.JobProbe:
		return a.probe(ctx, job.Probe, st)
	case nodeproto.JobSSH:
		return a.hardenSSH(ctx, job.SSH, st)
	case nodeproto.JobUpdates:
		return autoUpdates(ctx, job.Updates, st)
	case nodeproto.JobPackages:
		return a.updatePackages(ctx, job.Packages, st)
	case nodeproto.JobCleanup:
		return a.cleanup(ctx, job.Cleanup, st)
	case nodeproto.JobCore:
		return a.updateCore(ctx, job.Core, st)
	case nodeproto.JobImages:
		return a.updateImages(ctx, job.Images, st)
	case nodeproto.JobAgent:
		return a.selfUpdate(ctx, st)
	}
	return fmt.Errorf("неизвестное задание %q", job.Kind)
}

// currentLayout is the node on this server: installed by the agent, or the
// remnanode-tools layout.
func currentLayout() (layout, *nodeState) {
	if s := readNodeState(); s != nil {
		return s.layout, s
	}
	base := remnanodeBase()
	return newLayout(base, base != "remnanode", nodeproto.NodeImage+":latest"), nil
}

func composeFile(dir string) string { return rooted(dir + "/docker-compose.yml") }

func (a *Agent) restartNode(ctx context.Context, st *stepper) error {
	l, _ := currentLayout()
	if !exists(composeFile(l.NodeDir)) {
		return errors.New("Remnanode не найдена: нет " + l.NodeDir + "/docker-compose.yml")
	}
	st.plan([2]string{"nginx", "Перезапуск " + l.NginxName}, [2]string{"node", "Перезапуск " + l.NodeName}, [2]string{"check", "Проверка ноды"})
	if err := st.do("nginx", func() (string, error) {
		if !exists(composeFile(l.NginxDir)) {
			return "нет " + l.NginxDir + "/docker-compose.yml", errSkip
		}
		_, err := runCmd(ctx, 3*time.Minute, "docker", "compose", "-f", composeFile(l.NginxDir), "restart")
		return "", err
	}); err != nil {
		return err
	}
	if err := st.do("node", func() (string, error) {
		_, err := runCmd(ctx, 3*time.Minute, "docker", "compose", "-f", composeFile(l.NodeDir), "restart")
		return "", err
	}); err != nil {
		return err
	}
	return st.do("check", func() (string, error) { return waitRunning(ctx, l.NodeName, 30*time.Second) })
}

// imageID is the image a container runs now.
func imageID(ctx context.Context, name string) string {
	out, err := runCmd(ctx, 15*time.Second, "docker", "inspect", "-f", "{{.Image}}", name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// updateNode pulls fresh nginx and node images and starts them. A node
// pinned to a version tag stays on it, as in remnanode-tools.
func (a *Agent) updateNode(ctx context.Context, st *stepper) error {
	l, state := currentLayout()
	if !exists(composeFile(l.NodeDir)) {
		return errors.New("Remnanode не найдена: нет " + l.NodeDir + "/docker-compose.yml")
	}
	st.plan([2]string{"config", "Конфиг nginx: лимиты и счётчики"}, [2]string{"nginx", "Обновление nginx"}, [2]string{"node", "Обновление Remnanode"}, [2]string{"check", "Проверка ноды"})
	if err := st.do("config", func() (string, error) { return refreshNginxConf(ctx, l, state) }); err != nil {
		return err
	}
	if err := st.do("nginx", func() (string, error) {
		if !exists(composeFile(l.NginxDir)) {
			return "нет " + l.NginxDir + "/docker-compose.yml", errSkip
		}
		old := imageID(ctx, l.NginxName)
		if _, err := runCmd(ctx, 10*time.Minute, "docker", "compose", "-f", composeFile(l.NginxDir), "pull"); err != nil {
			return "", err
		}
		if _, err := runCmd(ctx, 5*time.Minute, "docker", "compose", "-f", composeFile(l.NginxDir), "up", "-d"); err != nil {
			return "", err
		}
		cur := imageID(ctx, l.NginxName)
		dropImage(ctx, old, cur)
		return changed(old, cur), nil
	}); err != nil {
		return err
	}
	pid, _ := runningCore(ctx, l.NodeName)
	if err := st.do("node", func() (string, error) {
		version := "latest"
		stealth := false
		if state != nil {
			version, stealth = state.Version, state.Stealth
		}
		if version != "latest" && version != "dev" {
			return "закреплена версия " + version + ": не обновляется", errSkip
		}
		old := imageID(ctx, l.NodeName)
		if stealth {
			if err := pullHidden(ctx, state.source(), l.Image); err != nil {
				return "", err
			}
		} else if _, err := runCmd(ctx, 15*time.Minute, "docker", "compose", "-f", composeFile(l.NodeDir), "pull"); err != nil {
			return "", err
		}
		if _, err := runCmd(ctx, 5*time.Minute, "docker", "compose", "-f", composeFile(l.NodeDir), "up", "-d"); err != nil {
			return "", err
		}
		cur := imageID(ctx, l.NodeName)
		dropImage(ctx, old, cur)
		return changed(old, cur), nil
	}); err != nil {
		return err
	}
	// The image of legiz brings another core along, which may refuse the profile.
	own := state != nil && state.ImageKind == nodeproto.ImageLegiz && pid != ""
	return st.do("check", func() (string, error) { return nodeUp(ctx, l.NodeName, own) })
}

// dropImage removes the image an update replaced; Docker keeps it when
// another container uses it.
func dropImage(ctx context.Context, old, cur string) {
	if old != "" && cur != "" && old != cur {
		_, _ = runCmd(ctx, time.Minute, "docker", "rmi", old)
	}
}

func changed(old, cur string) string {
	switch {
	case cur == "":
		return "контейнер не запущен"
	case old == cur:
		return "уже последняя версия"
	}
	return "обновлено"
}

// nodeLogs collects the last lines of the node and nginx containers.
func (a *Agent) nodeLogs(ctx context.Context, st *stepper) error {
	l, _ := currentLayout()
	st.plan([2]string{"logs", "Логи " + l.NodeName + " и " + l.NginxName})
	return st.do("logs", func() (string, error) {
		var b strings.Builder
		for _, name := range []string{l.NodeName, l.NginxName} {
			out, err := runCmd(ctx, 30*time.Second, "docker", "logs", "--tail", "200", "--timestamps", name)
			fmt.Fprintf(&b, "==== %s ====\n", name)
			if err != nil && out == "" {
				b.WriteString(err.Error() + "\n")
			}
			b.WriteString(out)
			b.WriteString("\n")
		}
		text := b.String()
		if len(text) > 120<<10 {
			text = text[len(text)-120<<10:]
		}
		st.output(cleanLog(text))
		return "", nil
	})
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// cleanLog drops colour codes and control characters but keeps lines.
func cleanLog(s string) string {
	s = ansiRe.ReplaceAllString(strings.ToValidUTF8(s, ""), "")
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

// nodeWatch looks at the node containers; slow facts are cached.
type nodeWatch struct {
	coreAt  time.Time
	coreOf  time.Time // the start of the container it was read from
	core    string
	fork    bool // it is a build of CoreRepo
	docker  string
	checked time.Time
}

func (w *nodeWatch) status(ctx context.Context) *nodeproto.RemnanodeStatus {
	if _, ok := lookPath("docker"); !ok {
		if s := readNodeState(); s != nil {
			return &nodeproto.RemnanodeStatus{Installed: true, ByAgent: true, Base: s.Base, Domain: s.Domain, Note: "docker не найден"}
		}
		return nil
	}
	l, state := currentLayout()
	st := &nodeproto.RemnanodeStatus{Base: l.Base, CanReplace: true}
	if state != nil {
		st.ByAgent, st.Domain, st.Stealth, st.Setup = true, state.Domain, state.Stealth, state.setup()
	}
	d := inspect(ctx, l.NodeName)
	if d.State.Status != "" {
		st.Installed, st.State, st.Image, st.Restarts = true, d.State.Status, d.Config.Image, d.RestartCount
		if t, err := time.Parse(time.RFC3339Nano, d.State.StartedAt); err == nil && t.Year() > 2000 {
			st.StartedAt = t.UTC()
		}
	} else if exists(composeFile(l.NodeDir)) {
		st.Installed, st.State = true, "нет контейнера"
	}
	if !st.Installed {
		return nil
	}
	st.Proxy = inspect(ctx, l.NginxName).State.Status
	now := time.Now()
	if st.State == "running" && (now.Sub(w.coreAt) > 10*time.Minute || !st.StartedAt.Equal(w.coreOf)) {
		if v, fork := coreIn(ctx, l.NodeName); v != "" {
			w.core, w.fork = v, fork
		}
		w.coreAt, w.coreOf = now, st.StartedAt
	}
	if now.Sub(w.checked) > 10*time.Minute {
		if v, err := runCmd(ctx, 15*time.Second, "docker", "version", "--format", "{{.Server.Version}}"); err == nil {
			w.docker = strings.TrimSpace(v)
		}
		w.checked = now
	}
	st.Core, st.Docker = w.core, w.docker
	st.CustomCore = coreMount(d) != "" && (w.fork || state != nil && state.Core)
	return st
}

// refreshNginxConf writes the nginx config of a node the agent installed
// as this agent builds it (new limits, counters), checks and reloads it.
// The file is mounted into the container on its own, so it is rewritten in
// place; a config nginx refuses is put back.
func refreshNginxConf(ctx context.Context, l layout, state *nodeState) (string, error) {
	if state == nil {
		return "нода поставлена не агентом: её конфиг не трогаю", errSkip
	}
	p := rooted(l.NginxDir + "/nginx.conf")
	old, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	appPort := state.AppPort
	if appPort == 0 {
		appPort = nodeproto.DefaultAppPort
	}
	conf := []byte(nginxConf(&nodeproto.InstallSpec{Domain: state.Domain, Stub: state.Stub, AppPort: appPort, XHTTPPath: state.XHTTPPath, GRPCPath: state.GRPCPath}))
	if bytes.Equal(old, conf) {
		return "уже новый", errSkip
	}
	if err := writeFile(p, conf, 0o644, true); err != nil {
		return "", err
	}
	if _, err := runCmd(ctx, 30*time.Second, "docker", "exec", l.NginxName, "nginx", "-t"); err != nil {
		_ = writeFile(p, old, 0o644, true)
		return "", fmt.Errorf("nginx не принял новый конфиг, прежний на месте: %v", err)
	}
	if _, err := runCmd(ctx, 30*time.Second, "docker", "exec", l.NginxName, "nginx", "-s", "reload"); err != nil {
		return "", err
	}
	note := "лимит запросов с адреса, VPN-пути без лога, счётчики для графика"
	if changed, err := crowdsecFloodScenario(ctx); err == nil && changed {
		_ = crowdsecReload(ctx)
		note += ", сценарий HTTP-флуда в CrowdSec"
	}
	return note, nil
}
