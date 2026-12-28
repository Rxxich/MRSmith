package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// The core fork inside a node that runs it: a file of the host mounted over
// the core of the image. Another release takes its place only after it has read
// the very profile the node runs now; if Xray does not come up with it, the
// old one goes back.

// innerCore is where the new core lies in the container while it is tried:
// beside the real one, so it finds the same files.
const innerCore = "/usr/local/bin/mrsmith-core-test"

// coreMount is the file of the host mounted over the core of the node's
// image; empty when the node runs the core of its image.
func coreMount(d dockerInspect) string {
	for _, m := range d.Mounts {
		if m.Destination == "/usr/local/bin/xray" || m.Destination == "/usr/local/bin/rw-core" {
			return m.Source
		}
	}
	return ""
}

// coreIn asks the node's container for the version of its core, and whether
// it is a build of CoreRepo.
func coreIn(ctx context.Context, name string) (version string, fork bool) {
	out, err := runCmd(ctx, 15*time.Second, "docker", "exec", name, "xray", "version")
	if f := strings.Fields(out); err == nil && len(f) > 1 {
		owner, _, _ := strings.Cut(nodeproto.CoreRepo, "/")
		return f[1], strings.Contains(out, owner)
	}
	return "", false
}

// runningCore finds Xray among the processes of the container: its pid on the
// host and the arguments it reads the profile with. They hold a token of the
// node: not for logs.
func runningCore(ctx context.Context, name string) (pid string, args []string) {
	out, err := runCmd(ctx, 15*time.Second, "docker", "top", name, "-eo", "pid,args")
	if err != nil {
		return "", nil
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || !slices.Contains([]string{"rw-core", "xray"}, path.Base(f[1])) || !slices.Contains(f, "-config") {
			continue
		}
		args = f[2:]
		if args[0] == "run" {
			args = args[1:]
		}
		return f[0], args
	}
	return "", nil
}

var tokenRe = regexp.MustCompile(`token=[^\s&"\]]+`)

// coreRefusal is why the core did not take the profile, in its own words.
func coreRefusal(out string, err error) string {
	why := ""
	for _, line := range strings.Split(out, "\n") {
		if _, rest, ok := strings.Cut(line, "Failed to start: "); ok {
			why = rest
			// The first part names the address of the profile.
			if _, inner, ok := strings.Cut(rest, " > "); ok {
				why = inner
			}
		}
	}
	if why == "" {
		why = err.Error()
	}
	return clean(tokenRe.ReplaceAllString(why, "token=…"), 400)
}

// tryCore lets the core in file read the profile of the running node.
func tryCore(ctx context.Context, name, file string) (string, error) {
	pid, args := runningCore(ctx, name)
	if pid == "" {
		return "Xray на ноде не запущен: профиль проверить нельзя", errSkip
	}
	if _, err := runCmd(ctx, time.Minute, "docker", "cp", rooted(file), name+":"+innerCore); err != nil {
		return "", err
	}
	defer func() {
		_, _ = runCmd(context.WithoutCancel(ctx), 15*time.Second, "docker", "exec", name, "rm", "-f", innerCore)
	}()
	cmd := []string{"exec"}
	// How strictly it reads the profile is set in the environment.
	env, _ := os.ReadFile(filepath.Join(procRoot, pid, "environ"))
	for _, kv := range strings.Split(string(env), "\x00") {
		if strings.HasPrefix(kv, "XRAY_") && !strings.HasPrefix(kv, "XRAY_CORE_VERSION=") {
			cmd = append(cmd, "-e", kv)
		}
	}
	out, err := runCmd(ctx, time.Minute, "docker", append(append(cmd, name, innerCore, "run", "-test"), args...)...)
	if err != nil {
		return "", fmt.Errorf("новое ядро не принимает профиль ноды, оставлено прежнее. Его ответ: %s", coreRefusal(out, err))
	}
	return "профиль подходит", nil
}

// putCore puts the downloaded core in the place of the old one, which stays
// beside it as .prev.
func putCore(dst string) error {
	had := exists(rooted(dst))
	if had {
		if err := os.Rename(rooted(dst), rooted(dst+".prev")); err != nil {
			return err
		}
	}
	if err := os.Rename(rooted(dst+".new"), rooted(dst)); err != nil {
		if had {
			_ = os.Rename(rooted(dst+".prev"), rooted(dst))
		}
		return err
	}
	return nil
}

// coreWait is how long Xray may take to come up: the node waits for its
// profile from Remnawave. Tests shorten both.
var coreWait, corePoll = 90 * time.Second, 2 * time.Second

// nodeUp waits for the container and, if Xray ran in it before, for Xray too:
// a container runs on when the core has refused the profile.
func nodeUp(ctx context.Context, name string, xray bool) (string, error) {
	note, err := waitRunning(ctx, name, runWait)
	if err != nil || !xray {
		return note, err
	}
	last, same := "", 0
	for deadline := time.Now().Add(coreWait); time.Now().Before(deadline); {
		pid, _ := runningCore(ctx, name)
		if pid == "" || pid != last {
			last, same = pid, 0
		} else if same++; same >= 2 {
			return "Xray работает", nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(corePoll):
		}
	}
	return "", fmt.Errorf("Xray не запустился за %d секунд", int(coreWait.Seconds()))
}

// updateCore puts another release of the core fork into the node.
func (a *Agent) updateCore(ctx context.Context, sp *nodeproto.CoreSpec, st *stepper) error {
	tag := ""
	if sp != nil {
		tag = sp.Tag
	}
	if tag != "" && !nodeproto.CoreTagRe.MatchString(tag) {
		return errors.New("неверный тег ядра")
	}
	l, _ := currentLayout()
	bin := coreMount(inspect(ctx, l.NodeName))
	if bin == "" {
		return errors.New("на ноде нет кастомного ядра: она работает на ядре своего образа")
	}
	st.plan([2]string{"core", "Ядро Xray (" + nodeproto.CoreRepo + ")"}, [2]string{"test", "Проверка профиля новым ядром"},
		[2]string{"swap", "Замена ядра и перезапуск ноды"}, [2]string{"check", "Проверка Xray"})

	want, same := "", false
	if err := st.do("core", func() (string, error) {
		if tag == "" {
			var err error
			if tag, err = latestCoreTag(ctx); err != nil {
				return "", err
			}
		}
		if cur, _ := coreIn(ctx, l.NodeName); cur != "" && cur == strings.TrimPrefix(tag, "v") {
			same = true
			return "уже стоит " + cur, errSkip
		}
		ver, note, err := fetchCore(ctx, tag, bin)
		want = ver
		return ver + note, err
	}); err != nil {
		return err
	}
	if same {
		for _, s := range []string{"test", "swap", "check"} {
			st.skip(s, "")
		}
		return nil
	}
	defer os.Remove(rooted(bin + ".new"))
	if err := st.do("test", func() (string, error) { return tryCore(ctx, l.NodeName, bin+".new") }); err != nil {
		return err
	}

	// From here on the clients are cut off for some seconds.
	pid, _ := runningCore(ctx, l.NodeName)
	swapped := false
	restart := func(ctx context.Context) error {
		_, err := runCmd(ctx, 2*time.Minute, "docker", "restart", l.NodeName)
		return err
	}
	err := st.do("swap", func() (string, error) {
		if err := putCore(bin); err != nil {
			return "", err
		}
		swapped = true
		return "", restart(ctx)
	})
	if err == nil {
		err = st.do("check", func() (string, error) {
			note, err := nodeUp(ctx, l.NodeName, pid != "")
			if err != nil {
				return "", err
			}
			if cur, _ := coreIn(ctx, l.NodeName); cur != want {
				return "", fmt.Errorf("в ноде ядро %q, а не %s", cur, want)
			}
			return note, nil
		})
	}
	if err == nil || !swapped || !exists(rooted(bin+".prev")) {
		return err
	}
	st.plan([2]string{"back", "Возврат прежнего ядра"})
	if berr := st.do("back", func() (string, error) {
		ctx := context.WithoutCancel(ctx)
		if err := os.Rename(rooted(bin+".prev"), rooted(bin)); err != nil {
			return "", err
		}
		if err := restart(ctx); err != nil {
			return "", err
		}
		return nodeUp(ctx, l.NodeName, pid != "")
	}); berr != nil {
		return fmt.Errorf("%w. Прежнее ядро возвращено, но нода не поднялась и с ним: %v. Проверьте, видит ли её панель Remnawave", err, berr)
	}
	return fmt.Errorf("%w. Прежнее ядро возвращено, нода работает", err)
}
