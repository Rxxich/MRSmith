package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// A new node in place of one that is there already: made by hand, by
// remnanode-tools, or by the agent under another name. Its folder is moved
// aside and stays as a copy; if the install fails, everything goes back.
//
// Containers of docker compose are removed and made again from their files:
// compose knows them by the labels of the project, not by name, so a renamed
// one would be taken for a container of the new node and replaced. Others are
// renamed and removed when the new node runs.

type oldContainer struct {
	name string
	ran  bool
	gone bool // stopped and removed or renamed

	project, service string
	files            []string
	image, ref       string // the image by id and as the file names it
}

func (c *oldContainer) compose() bool { return c.project != "" }

type oldNode struct {
	foreign    bool // not made by the agent: replaced only when asked to
	containers []*oldContainer
	dirs       []string
	stamp      string

	moved   []string // dirs that are aside now
	newDir  string   // the folder of the new node, when there was none
	state   []byte   // node.json before
	core    string   // the core binary, once replaced
	started bool
}

func (o *oldNode) aside(dir string) string   { return dir + ".old-" + o.stamp }
func (o *oldNode) asideName(n string) string { return n + "-old-" + o.stamp }

// findOldNode looks for a node in the way of l; nil when there is none or it
// is the same node of the agent, which is simply set up again.
func findOldNode(ctx context.Context, l layout) *oldNode {
	cur, state := currentLayout()
	if state != nil && state.Base == l.Base {
		return nil
	}
	o := &oldNode{stamp: time.Now().Format("20060102-150405")}
	names := []string{cur.NodeName, cur.NginxName, l.NodeName, l.NginxName}
	for _, d := range []string{cur.NodeDir, l.NodeDir} {
		if !slices.Contains(o.dirs, d) && exists(composeFile(d)) {
			o.dirs = append(o.dirs, d)
			o.foreign = o.foreign || state == nil || d != cur.NodeDir
		}
	}
	out, _ := runCmd(ctx, 15*time.Second, "docker", "ps", "-a", "--format",
		`{{.Names}}|{{.State}}|{{.Label "com.docker.compose.project.working_dir"}}|{{.Label "com.docker.compose.project"}}|{{.Label "com.docker.compose.service"}}|{{.Label "com.docker.compose.project.config_files"}}`)
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimSpace(line), "|")
		if len(f) != 6 || f[0] == "" {
			continue
		}
		in := slices.ContainsFunc(o.dirs, func(d string) bool { return f[2] == d || strings.HasPrefix(f[2], d+"/") })
		if !in && !slices.Contains(names, f[0]) {
			continue
		}
		c := &oldContainer{name: f[0], ran: f[1] == "running" || f[1] == "restarting", project: f[3], service: f[4]}
		for _, p := range strings.Split(f[5], ",") {
			if p != "" && !strings.HasPrefix(p, "/") {
				p = f[2] + "/" + p
			}
			if p != "" {
				c.files = append(c.files, p)
			}
		}
		o.containers = append(o.containers, c)
		o.foreign = o.foreign || state == nil
	}
	if len(o.dirs) == 0 && len(o.containers) == 0 {
		return nil
	}
	return o
}

func (o *oldNode) title() string {
	if len(o.dirs) > 0 {
		return strings.Join(o.dirs, ", ")
	}
	return "контейнер " + o.containers[0].name
}

// check says whether the old node could be put back at all.
func (o *oldNode) check() error {
	for _, c := range o.containers {
		if !c.compose() {
			continue
		}
		lost := len(c.files) == 0
		for _, f := range c.files {
			lost = lost || !exists(rooted(f))
		}
		if lost {
			return fmt.Errorf("контейнер %s создан из файла docker compose, которого на сервере нет: вернуть его при неудаче не выйдет. Удалите его сами (docker rm -f %s) и запустите установку снова", c.name, c.name)
		}
	}
	return nil
}

// putAside stops the old node. The images of the new one are pulled first: a
// wrong tag or a dead registry must not cost the old node a second.
func (o *oldNode) putAside(ctx context.Context, sp *nodeproto.InstallSpec, l layout) (string, error) {
	for _, c := range o.containers {
		// A pull may move the tag: the id brings back the very same image.
		out, err := runCmd(ctx, 15*time.Second, "docker", "inspect", "--type", "container", "--format", "{{.Image}}|{{.Config.Image}}", c.name)
		if err != nil {
			return "", err
		}
		c.image, c.ref, _ = strings.Cut(strings.TrimSpace(out), "|")
	}
	for _, img := range []string{nodeproto.NodeImageOf(sp.Image) + ":" + sp.Version, "nginx:latest"} {
		if _, err := runCmd(ctx, 15*time.Minute, "docker", "pull", img); err != nil {
			return "", err
		}
	}
	o.started = true
	o.state, _ = os.ReadFile(rooted(nodeStateFile))
	if !exists(rooted(l.NodeDir)) {
		o.newDir = l.NodeDir
	}
	for _, c := range o.containers {
		if c.ran {
			if _, err := runCmd(ctx, time.Minute, "docker", "stop", c.name); err != nil {
				return "", err
			}
		}
		args := []string{"rename", c.name, o.asideName(c.name)}
		if c.compose() {
			args = []string{"rm", "-f", c.name}
		}
		if _, err := runCmd(ctx, time.Minute, "docker", args...); err != nil {
			return "", err
		}
		c.gone = true
	}
	var notes []string
	for _, d := range o.dirs {
		if err := os.Rename(rooted(d), rooted(o.aside(d))); err != nil {
			return "", err
		}
		o.moved = append(o.moved, d)
		notes = append(notes, "прежняя папка: "+o.aside(d))
	}
	if err := portsFree(ctx, 80, 443, sp.NodePort); err != nil {
		return "", err
	}
	if d := acmeInto(l.NginxDir); d != "" {
		notes = append(notes, "acme.sh на сервере всё ещё кладёт сюда свой сертификат: отключите командой /root/.acme.sh/acme.sh --remove -d "+d)
	}
	return strings.Join(notes, "; "), nil
}

// putBack undoes putAside and what was installed since.
func (o *oldNode) putBack(ctx context.Context, l layout) (string, error) {
	ctx = context.WithoutCancel(ctx)
	var errs []error
	keep := func(name string) bool {
		return slices.ContainsFunc(o.containers, func(c *oldContainer) bool { return c.name == name && !c.gone })
	}
	for _, n := range []string{l.NodeName, l.NginxName} {
		if !keep(n) && containerState(ctx, n) != "" {
			_, err := runCmd(ctx, time.Minute, "docker", "rm", "-f", n)
			errs = append(errs, err)
		}
	}
	if o.newDir != "" {
		errs = append(errs, os.RemoveAll(rooted(o.newDir)))
	}
	for _, d := range o.moved {
		// What is there now was written by this install.
		if err := os.RemoveAll(rooted(d)); err != nil {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, os.Rename(rooted(o.aside(d)), rooted(d)))
	}
	if o.core != "" && exists(rooted(o.core+".prev")) {
		errs = append(errs, os.Rename(rooted(o.core+".prev"), rooted(o.core)))
	}
	if o.state != nil {
		errs = append(errs, putFile(nodeStateFile, o.state, 0o600))
	} else if err := os.Remove(rooted(nodeStateFile)); err != nil && !os.IsNotExist(err) {
		errs = append(errs, err)
	}
	for _, c := range o.containers {
		switch {
		case c.gone && c.compose():
			if c.image != "" && c.ref != "" && !strings.Contains(c.ref, "@") && !strings.HasPrefix(c.ref, "sha256:") {
				_, err := runCmd(ctx, 30*time.Second, "docker", "tag", c.image, c.ref)
				errs = append(errs, err)
			}
			args := []string{"compose", "-p", c.project}
			for _, f := range c.files {
				args = append(args, "-f", rooted(f))
			}
			args = append(args, "up", "-d", "--no-deps")
			if !c.ran {
				args = append(args, "--no-start")
			}
			_, err := runCmd(ctx, 5*time.Minute, "docker", append(args, c.service)...)
			errs = append(errs, err)
			continue
		case c.gone:
			_, err := runCmd(ctx, 30*time.Second, "docker", "rename", o.asideName(c.name), c.name)
			errs = append(errs, err)
		}
		if c.ran {
			_, err := runCmd(ctx, time.Minute, "docker", "start", c.name)
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return "", fmt.Errorf("вернулось не всё, проверьте docker ps -a и /opt на сервере: %w", err)
	}
	return "", nil
}

// drop removes the renamed containers; the folder stays as a copy.
func (o *oldNode) drop(ctx context.Context) {
	for _, c := range o.containers {
		if c.gone && !c.compose() {
			_, _ = runCmd(ctx, time.Minute, "docker", "rm", "-f", o.asideName(c.name))
		}
	}
}

// portsFree says which program holds a port the node needs.
func portsFree(ctx context.Context, ports ...int) error {
	for _, p := range ports {
		if !portBusy(p) {
			continue
		}
		who := "другой программой"
		out, _ := runCmd(ctx, 15*time.Second, "ss", "-Hltnp", fmt.Sprintf("sport = :%d", p))
		if _, rest, ok := strings.Cut(out, `(("`); ok {
			if name, _, ok := strings.Cut(rest, `"`); ok && name != "" {
				who = "программой " + name
			}
		}
		return fmt.Errorf("порт %d занят %s: остановите её и запустите установку снова", p, who)
	}
	return nil
}

// acmeInto finds the domain whose certificate acme.sh of root installs into
// dir, as remnanode-tools sets it up.
func acmeInto(dir string) string {
	files, _ := filepath.Glob(rooted("/root/.acme.sh") + "/*/*.conf")
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil || !strings.Contains(string(raw), "="+"'"+dir+"/") {
			continue
		}
		if d := strings.TrimSuffix(filepath.Base(f), ".conf"); nodeproto.DomainRe.MatchString(d) {
			return d
		}
	}
	return ""
}
