package agent

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"mrsmith/internal/nodeproto"
)

// Pending package updates. The list comes from a simulated upgrade, which
// changes nothing and does not go to the network. It is made again when the
// package lists or the installed packages change. The lists are fetched by
// the agent itself: the system's own timer does nothing on a Debian without
// unattended-upgrades, and once a day elsewhere.

const (
	pkgEvery = time.Minute
	pkgRetry = time.Hour
	// pkgFetch is how old the lists may get, up to an hour more: a fleet
	// must not ask its mirrors all at once.
	pkgFetch = 6 * time.Hour
	aptLists = "/var/lib/apt/lists"
	// aptStamp is when the agent itself fetched the lists: apt leaves no
	// trace when nothing was new. Inside are the repositories that did not
	// answer, a line each.
	aptStamp   = "/var/lib/mrsmith-agent/apt-update"
	dpkgStatus = "/var/lib/dpkg/status"
	rebootFlag = "/run/reboot-required"
)

type packages struct {
	look  sync.Mutex // one look at a time
	fetch sync.Mutex // held while the loop fetches the lists

	mu        sync.Mutex // guards the rest
	stop      func()     // ends that fetch
	failed    string     // why the last one brought nothing
	st        *nodeproto.PackagesStatus
	list      []nodeproto.PackageUpdate
	key       string // what the list was made from
	gen, sent int
}

// report is the summary, and the list while the panel has not got it.
func (p *packages) report() (*nodeproto.PackagesStatus, *nodeproto.PackageList, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.st == nil {
		return nil, nil, 0
	}
	st := *p.st
	if p.gen == p.sent {
		return &st, nil, p.gen
	}
	return &st, &nodeproto.PackageList{Items: p.list}, p.gen
}

func (p *packages) delivered(gen int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = max(p.sent, gen)
}

// packagesLoop looks again once the packages have stopped changing.
func (a *Agent) packagesLoop(ctx context.Context) {
	if _, ok := lookPath("apt-get"); !ok {
		return
	}
	last := packagesKey()
	every := pkgFetch + rand.N(time.Hour)
	next := a.now().Add(time.Minute + rand.N(4*time.Minute)) // the network may be coming up
	for {
		if now := a.now(); a.cfg.Mode == nodeproto.ModeManage && now.After(next) && listsOld(now, every) {
			a.fetchLists(ctx)
			next = a.now().Add(pkgRetry)
		}
		key := packagesKey()
		if key == last && !a.jobs.busy() && a.pkgs.stale(key, a.now()) {
			_, _ = a.lookPackages(ctx)
		}
		last = key
		select {
		case <-ctx.Done():
			return
		case <-time.After(pkgEvery):
		}
	}
}

// listsOld: the lists are older than that, or from a clock that ran ahead.
func listsOld(now time.Time, than time.Duration) bool {
	age := now.Sub(listsTime())
	return age > than || age < -time.Hour
}

// fetchLists gets fresh lists and tells the panel how that went. A job comes
// first: apt lets only one in.
func (a *Agent) fetchLists(ctx context.Context) {
	p := &a.pkgs
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	p.fetch.Lock()
	defer p.fetch.Unlock()
	p.mu.Lock()
	p.stop = cancel
	p.mu.Unlock()
	if a.jobs.busy() {
		return
	}
	_, err := refreshLists(ctx)
	if ctx.Err() != nil {
		return
	}
	p.mu.Lock()
	p.failed = ""
	if err != nil {
		p.failed = clean(err.Error(), 400)
		a.log.Warn("списки пакетов не обновились", "err", err)
	}
	p.mu.Unlock()
	_, _ = a.lookPackages(ctx)
}

// giveWay ends a fetch of the loop, for a job that may need apt.
func (p *packages) giveWay() {
	p.mu.Lock()
	stop := p.stop
	p.mu.Unlock()
	if stop != nil {
		stop()
	}
	p.fetch.Lock()
	defer p.fetch.Unlock()
}

func (p *packages) stale(key string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.st == nil || p.key != key || p.st.Error != "" && now.Sub(p.st.At) > pkgRetry
}

// packagesKey changes with the package lists and the installed packages.
func packagesKey() string {
	return fmt.Sprint(modTime(dpkgStatus).UnixNano(), " ", listsTime().UnixNano())
}

func modTime(p string) time.Time {
	fi, err := os.Stat(rooted(p))
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// listsTime is when the package lists were last fetched. The files in the
// folder keep the time of the repository, so the folder tells. ("partial"
// does not: it changes when nobody answered too.)
func listsTime() time.Time {
	if files, _ := filepath.Glob(rooted(aptLists) + "/*Release"); len(files) == 0 {
		return time.Time{}
	}
	var last time.Time
	for _, p := range []string{aptLists, aptStamp, "/var/lib/apt/periodic/update-stamp", "/var/lib/apt/periodic/update-success-stamp"} {
		if t := modTime(p); t.After(last) {
			last = t
		}
	}
	return last.UTC().Truncate(time.Second)
}

// lookPackages makes the list again.
func (a *Agent) lookPackages(ctx context.Context) ([]nodeproto.PackageUpdate, error) {
	p := &a.pkgs
	p.look.Lock()
	defer p.look.Unlock()
	key, lists := packagesKey(), listsTime()
	list, held, err := pendingPackages(ctx)
	st := &nodeproto.PackagesStatus{At: a.now().UTC().Truncate(time.Second), Lists: lists, Total: len(list), Held: held, Gone: goneRepos()}
	if a.cfg.Mode == nodeproto.ModeManage {
		st.Every = int(pkgFetch / time.Hour)
	}
	for _, u := range list {
		if u.Security {
			st.Security++
		}
	}
	if err != nil {
		st.Error = clean(err.Error(), 400)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	st.Failed = p.failed
	p.st, p.key = st, key
	if p.gen == 0 || !slices.Equal(p.list, list) {
		p.list = list
		p.gen++
	}
	return list, err
}

// pendingPackages asks apt what an upgrade without removals would bring. (A
// full upgrade may drop a package for the sake of another one, and its own
// update would then be missing here.) held are the updates apt keeps back.
func pendingPackages(ctx context.Context) (list []nodeproto.PackageUpdate, held []string, err error) {
	out, err := runCmd(ctx, 5*time.Minute, "apt-get", "-s", "upgrade", "--with-new-pkgs")
	if err != nil {
		return nil, nil, err
	}
	u := parseUpgrade(out)
	list = u.upgrades
	if len(u.held) > 0 {
		var more []nodeproto.PackageUpdate
		more, held = freeHeld(ctx, u.held[:min(len(u.held), 20)], list)
		list = append(list, more...)
	}
	if len(list) > nodeproto.MaxPackages {
		list = list[:nodeproto.MaxPackages]
	}
	markSkippedFixes(ctx, list)
	return list, held, nil
}

// freeHeld looks at the updates apt keeps back one by one: a package that
// stands in the way of another is kept back too, though it updates fine
// alone. What the owner put on hold stays so.
func freeHeld(ctx context.Context, names []string, list []nodeproto.PackageUpdate) (free []nodeproto.PackageUpdate, held []string) {
	out, err := runCmd(ctx, time.Minute, "apt-mark", "showhold")
	if err != nil {
		return nil, names
	}
	fixed := strings.Fields(out)
	known := map[string]bool{}
	for _, u := range list {
		known[u.Name] = true
	}
	for _, name := range names {
		if known[name] {
			continue // came along with one before
		}
		var u upgrade
		if !slices.Contains(fixed, name) {
			if out, err := runCmd(ctx, time.Minute, "apt-get", "-s", "install", "--only-upgrade", name); err == nil {
				u = parseUpgrade(out)
			}
		}
		if len(u.removed) > 0 || !slices.ContainsFunc(u.upgrades, func(p nodeproto.PackageUpdate) bool { return p.Name == name }) {
			held = append(held, name)
			continue
		}
		for _, p := range u.upgrades {
			if !known[p.Name] {
				known[p.Name] = true
				free = append(free, p)
			}
		}
	}
	return free, held
}

type upgrade struct {
	upgrades []nodeproto.PackageUpdate
	added    []string // new packages the upgrades need
	removed  []string
	held     []string // kept back: on hold, or another package would have to go
}

// instRe: Inst libc6 [2.41-1] (2.41-2 Debian:13.8/stable, Debian-Security:13/stable-security [amd64]) [...]
// The old version is missing when the package is new.
var instRe = regexp.MustCompile(`^Inst (\S+) (?:\[([^\]]+)\] )?\((\S+) ([^)]*)\)`)

func parseUpgrade(out string) upgrade {
	var u upgrade
	held := false
	for _, line := range strings.Split(out, "\n") {
		if held = held && strings.HasPrefix(line, "  ") || strings.HasSuffix(line, "kept back:"); held && line[0] == ' ' {
			u.held = append(u.held, strings.Fields(line)...)
			continue
		}
		if f := strings.Fields(line); len(f) > 1 && f[0] == "Remv" {
			u.removed = append(u.removed, f[1])
			continue
		}
		m := instRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if m[2] == "" {
			u.added = append(u.added, m[1])
			continue
		}
		origin := m[4]
		if i := strings.LastIndex(origin, " ["); i >= 0 {
			origin = origin[:i] // the architecture
		}
		source, _, _ := strings.Cut(origin, ":")
		u.upgrades = append(u.upgrades, nodeproto.PackageUpdate{
			Name: m[1], From: m[2], To: m[3], Effect: packageEffect(m[1]),
			Security: strings.Contains(strings.ToLower(origin), "-security"),
			Source:   strings.TrimSuffix(source, "-Security"),
		})
	}
	return u
}

func packageEffect(name string) string {
	name, _, _ = strings.Cut(name, ":")
	switch {
	case name == "docker-ce" || name == "docker.io" || name == "containerd.io" || name == "containerd":
		return nodeproto.EffectNode
	case name == "libc6" || strings.HasPrefix(name, "linux-image"):
		return nodeproto.EffectReboot
	}
	return ""
}

// securitySuite is the third column of "apt-cache madison":
// "https://security.debian.org/debian-security trixie-security/main amd64 Packages".
var securitySuite = regexp.MustCompile(`\s\S+-security/`)

// markSkippedFixes finds the fixes behind ordinary updates: 1.2 with a fix
// came from the security repository, then 1.3 from the main one. apt names
// only the source of 1.3, though the server goes without the fix as well.
func markSkippedFixes(ctx context.Context, list []nodeproto.PackageUpdate) {
	at := map[string]int{}
	args := []string{"madison"}
	for i, u := range list {
		if !u.Security {
			name, _, _ := strings.Cut(u.Name, ":")
			at[name] = i
			args = append(args, name)
		}
	}
	if len(at) == 0 {
		return
	}
	out, err := runCmd(ctx, time.Minute, "apt-cache", args...)
	if err != nil {
		return
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.SplitN(line, "|", 3)
		if len(f) != 3 || !securitySuite.MatchString(f[2]) {
			continue
		}
		i, ok := at[strings.TrimSpace(f[0])]
		if !ok || list[i].Security {
			continue
		}
		if _, err := runCmd(ctx, 10*time.Second, "dpkg", "--compare-versions", strings.TrimSpace(f[1]), "gt", list[i].From); err == nil {
			list[i].Security = true
		}
	}
}

var (
	fetchFailed = regexp.MustCompile(`(?m)^(?:[EW]: Failed to fetch|Err:\d+) (\S+)`)
	fetchDone   = regexp.MustCompile(`(?m)^(?:Hit|Get):\d+ (.+)`)
	// expired: a mirror that stopped following the others. apt takes nothing
	// from it any more and ends with an error, whatever the others gave.
	expired = regexp.MustCompile(`Release file for (\S+) is expired`)
)

// repoName is how a repository is named to people: its server. The images of
// some providers keep the mirrors in a file: "mirror+file:/etc/apt/mirrors/debian.list".
func repoName(uri string) string {
	if _, rest, ok := strings.Cut(uri, "://"); ok && !strings.HasPrefix(rest, "/") {
		host, _, _ := strings.Cut(rest, "/")
		return host[strings.LastIndexByte(host, '@')+1:] // a private one may have a password in it
	}
	_, path, _ := strings.Cut(uri, ":")
	if list, _, ok := strings.Cut(path, "/dists/"); ok {
		path = list
	}
	return filepath.Base(path)
}

func addRepo(l []string, uri string) []string {
	if name := repoName(uri); !slices.Contains(l, name) {
		l = append(l, name)
	}
	return l
}

// answered: some repository did. A list of mirrors read from the disk is none.
func answered(out string) bool {
	for _, m := range fetchDone.FindAllStringSubmatch(out, -1) {
		if !strings.Contains(m[1], " Mirrorlist") {
			return true
		}
	}
	return false
}

// refreshLists is "apt-get update". A repository that does not answer is
// only a warning to apt, even when none did; the note names it.
func refreshLists(ctx context.Context) (string, error) {
	// not -qq: that hides who answered
	out, err := runCmd(ctx, 5*time.Minute, "apt-get", "-q", "-o", aptLockTimeout, "update")
	if err != nil {
		if m := expired.FindStringSubmatch(out + "\n" + err.Error()); m != nil {
			return "", errors.New("зеркало " + repoName(m[1]) + " давно не обновлялось, apt больше не берёт с него обновления")
		}
		return "", err
	}
	var gone []string
	for _, m := range fetchFailed.FindAllStringSubmatch(out, -1) {
		gone = addRepo(gone, m[1])
	}
	if len(gone) > 0 && !answered(out) {
		return "", errors.New("ни один репозиторий не ответил: " + strings.Join(gone, ", "))
	}
	if err := putFile(aptStamp, []byte(strings.Join(gone, "\n")), 0o644); err != nil {
		return "", err
	}
	if len(gone) > 0 {
		return "не ответили: " + strings.Join(gone, ", ") + ", для них остались прежние списки", nil
	}
	return "", nil
}

// goneRepos are the repositories that did not answer the agent last time.
func goneRepos() []string {
	b, _ := os.ReadFile(rooted(aptStamp))
	return strings.Fields(string(b))
}

// updatePackages installs the chosen updates, or only looks for new ones.
// Nothing is ever removed, and Docker is touched only when it was chosen.
func (a *Agent) updatePackages(ctx context.Context, sp *nodeproto.PackagesSpec, st *stepper) error {
	if _, ok := lookPath("apt-get"); !ok {
		return errors.New("на этом сервере нет apt: пакеты обновляются только в Debian и Ubuntu")
	}
	if sp == nil || len(sp.Names) == 0 {
		st.plan([2]string{"lists", "Свежие списки пакетов"}, [2]string{"look", "Что можно обновить"})
		if err := st.do("lists", func() (string, error) { return refreshLists(ctx) }); err != nil {
			return err
		}
		return st.do("look", func() (string, error) { return a.pendingNote(ctx) })
	}

	l, _ := currentLayout()
	touchesNode := false
	for _, n := range sp.Names {
		touchesNode = touchesNode || packageEffect(n) == nodeproto.EffectNode
	}
	hasNode := touchesNode && exists(composeFile(l.NodeDir))
	steps := [][2]string{
		{"lists", "Свежие списки пакетов"},
		{"plan", "Проверка: что изменится"},
		{"download", "Скачивание"},
		{"install", "Установка"},
	}
	if hasNode {
		steps = append(steps, [2]string{"node", "Нода после перезапуска Docker"})
	}
	st.plan(append(steps, [2]string{"look", "Что осталось"})...)

	if err := st.do("lists", func() (string, error) {
		note, err := refreshLists(ctx)
		if err != nil {
			return "не обновились, ставлю по прежним: " + err.Error(), errSkip
		}
		return note, nil
	}); err != nil {
		return err
	}
	var names []string
	var plan upgrade
	if err := st.do("plan", func() (string, error) {
		list, err := a.lookPackages(ctx)
		if err != nil {
			return "", err
		}
		for _, u := range list {
			if slices.Contains(sp.Names, u.Name) {
				names = append(names, u.Name)
			}
		}
		if len(names) == 0 {
			return "из выбранного обновлять нечего", nil
		}
		out, err := runCmd(ctx, 5*time.Minute, "apt-get", append([]string{"-s", "install", "--only-upgrade"}, names...)...)
		if err != nil {
			return "", err
		}
		plan = parseUpgrade(out)
		if len(plan.removed) > 0 {
			return "", fmt.Errorf("обновление удалило бы пакеты: %s. Панель так не делает, решите на сервере: apt full-upgrade", strings.Join(plan.removed, ", "))
		}
		if !touchesNode {
			for _, u := range plan.upgrades {
				if u.Effect == nodeproto.EffectNode {
					return "", fmt.Errorf("вместе с выбранным обновился бы %s, а он перезапускает ноду: отметьте и его", u.Name)
				}
			}
		}
		note := fmt.Sprintf("обновится: %d", len(plan.upgrades))
		if len(plan.added) > 0 {
			note += ", добавится: " + strings.Join(plan.added, ", ")
		}
		return note, nil
	}); err != nil {
		return err
	}
	if len(names) == 0 {
		for _, s := range steps[2:] {
			st.skip(s[0], "")
		}
		return st.do("look", func() (string, error) { return a.pendingNote(ctx) })
	}

	// Whatever happens next, the panel gets the list as it is.
	done := false
	defer func() {
		if !done {
			_, _ = a.lookPackages(ctx)
		}
	}()
	install := append(slices.Clone(aptOpts), "install", "--only-upgrade", "--no-remove")
	// All files first: Docker is then down only while it is replaced.
	if err := st.do("download", func() (string, error) {
		_, err := runCmd(ctx, 30*time.Minute, "apt-get", append(append(slices.Clone(install), "--download-only"), names...)...)
		return "", err
	}); err != nil {
		return err
	}
	if err := st.do("install", func() (string, error) {
		keepDockerUp()
		if out, _ := runCmd(ctx, time.Minute, "dpkg", "--audit"); strings.TrimSpace(out) != "" {
			if _, err := runApart(ctx, 30*time.Minute, "dpkg", "--force-confdef", "--force-confold", "--configure", "-a"); err != nil {
				return "", fmt.Errorf("прошлая установка пакетов оборвалась и не доводится до конца: %v", err)
			}
		}
		if _, err := runApart(ctx, 40*time.Minute, "apt-get", append(install, names...)...); err != nil {
			return "", err
		}
		a.cs.dirty.Store(true)
		for _, u := range plan.upgrades {
			if u.Effect == nodeproto.EffectReboot {
				_ = putFile(rebootFlag, []byte("*** System restart required ***\n"), 0o644)
				return "нужна перезагрузка: обновились ядро или libc", nil
			}
		}
		return "", nil
	}); err != nil {
		return err
	}
	if hasNode {
		if err := st.do("node", func() (string, error) { return nodeBack(ctx, l) }); err != nil {
			return err
		}
	}
	done = true
	return st.do("look", func() (string, error) { return a.pendingNote(ctx) })
}

func (a *Agent) pendingNote(ctx context.Context) (string, error) {
	list, err := a.lookPackages(ctx)
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return "обновлений нет", nil
	}
	return fmt.Sprintf("обновлений: %d", len(list)), nil
}

// runApart runs a command as a unit of its own: dpkg must not be cut off
// halfway when the agent restarts or stops waiting.
func runApart(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	run := []string{"--quiet", "--wait", "--collect", "--pipe", "--unit=mrsmith-packages", "--nice=10",
		"--setenv=DEBIAN_FRONTEND=noninteractive", "--setenv=LC_ALL=C", name}
	return runCmd(ctx, timeout, "systemd-run", append(run, args...)...)
}

// keepDockerUp tells needrestart, where it is installed, to leave Docker
// running when only a library changed.
func keepDockerUp() {
	if exists(rooted("/etc/needrestart")) && !exists(rooted(nrConf)) {
		_ = putFile(nrConf, []byte(nrBody), 0o644)
	}
}

// nodeBack waits for the node after a restart of Docker and starts it when
// Docker did not.
func nodeBack(ctx context.Context, l layout) (string, error) {
	const wait = time.Minute
	note, err := waitRunning(ctx, l.NodeName, wait)
	if err == nil {
		return note, nil
	}
	for _, dir := range []string{l.NginxDir, l.NodeDir} {
		if exists(composeFile(dir)) {
			if _, err := runCmd(ctx, 5*time.Minute, "docker", "compose", "-f", composeFile(dir), "up", "-d"); err != nil {
				return "", err
			}
		}
	}
	if _, err := waitRunning(ctx, l.NodeName, wait); err != nil {
		return "", err
	}
	return "не поднялась сама, агент её запустил", nil
}
