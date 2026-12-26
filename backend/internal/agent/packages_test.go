package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

const aptUpgrade = `Reading package lists...
The following packages will be upgraded:
  docker-ce libssl3t64 libsmartcols1 linux-image-amd64 bash
The following packages have been kept back:
  nginx nginx-common
  php8.4
5 upgraded, 1 newly installed, 0 to remove and 3 not upgraded.
Inst libsmartcols1 [2.41-5] (2.41.5-0+deb13u1 Debian:13.8/stable, Debian-Security:13/stable-security [amd64]) [util-linux:amd64 on libsmartcols1:amd64] [mount:amd64 ]
Inst libssl3t64 [3.5.6-1~deb13u1] (3.5.9-1~deb13u1 Debian:13.8/stable [amd64])
Inst docker-ce [5:29.9.2-1~debian.13~trixie] (5:29.10.0-1~debian.13~trixie Docker CE:trixie [amd64])
Inst linux-image-6.12.57+deb13-amd64 (6.12.57-1 Debian:13.8/stable [amd64])
Inst linux-image-amd64 [6.12.48-1] (6.12.57-1 Debian:13.8/stable [amd64])
Inst bash [5.2.37-2+b9] (5.2.37-2+b10 Debian:13.8/stable [amd64])
Conf bash (5.2.37-2+b10 Debian:13.8/stable [amd64])
`

const aptMadison = `libssl3t64 | 3.5.9-1~deb13u1 | https://deb.debian.org/debian trixie/main amd64 Packages
libssl3t64 | 3.5.7-1~deb13u3 | https://security.debian.org/debian-security trixie-security/main amd64 Packages
      bash | 5.2.37-2+b10 | https://deb.debian.org/debian trixie/main amd64 Packages
      bash | 5.2.36-1 | https://security.debian.org/debian-security trixie-security/main amd64 Packages
`

func TestParseUpgrade(t *testing.T) {
	u := parseUpgrade(aptUpgrade + "Remv old-lib [1.0]\n")
	if len(u.upgrades) != 5 || strings.Join(u.added, " ") != "linux-image-6.12.57+deb13-amd64" || strings.Join(u.removed, " ") != "old-lib" || strings.Join(u.held, " ") != "nginx nginx-common php8.4" {
		t.Fatalf("%+v", u)
	}
	want := []nodeproto.PackageUpdate{
		{Name: "libsmartcols1", From: "2.41-5", To: "2.41.5-0+deb13u1", Security: true, Source: "Debian"},
		{Name: "libssl3t64", From: "3.5.6-1~deb13u1", To: "3.5.9-1~deb13u1", Source: "Debian"},
		{Name: "docker-ce", From: "5:29.9.2-1~debian.13~trixie", To: "5:29.10.0-1~debian.13~trixie", Effect: "node", Source: "Docker CE"},
		{Name: "linux-image-amd64", From: "6.12.48-1", To: "6.12.57-1", Effect: "reboot", Source: "Debian"},
	}
	for i, w := range want {
		if u.upgrades[i] != w {
			t.Errorf("got %+v, want %+v", u.upgrades[i], w)
		}
	}
}

// aptHost answers like apt with the updates above until they are installed.
type aptHost struct {
	*sysHost
	sim, install string // the answers of "-s upgrade" and "-s install"
	after        string // "-s upgrade" after the install
	broken       string // a command that fails
	update       string // the answer of "update"
}

func setupPackages(t *testing.T) (*Agent, *aptHost) {
	a, sys := setupSys(t)
	h := &aptHost{sysHost: sys, sim: aptUpgrade, install: aptUpgrade}
	runCmd = func(ctx context.Context, d time.Duration, name string, args ...string) (string, error) {
		out, err := h.run(ctx, d, name, args...)
		line := name + " " + strings.Join(args, " ")
		switch {
		case h.broken != "" && strings.Contains(line, h.broken):
			return "E: broken", errors.New("E: broken")
		case strings.HasSuffix(line, " update"):
			return h.update, err
		case line == "apt-get -s upgrade --with-new-pkgs":
			return h.sim, nil
		case line == "apt-get -s install --only-upgrade nginx": // goes alone
			return "Inst nginx [1.0-1] (1.0-1+deb13u1 Debian-Security:13/stable-security [amd64])\n", nil
		case line == "apt-get -s install --only-upgrade nginx-common":
			return "Remv apache2 [2.4]\nInst nginx-common [1.0-1] (2.0-1 Debian:13.8/stable [amd64])\n", nil
		case line == "apt-mark showhold":
			return "php8.4\n", nil
		case strings.HasPrefix(line, "apt-get -s install"):
			return h.install, nil
		case name == "apt-cache":
			return aptMadison, nil
		case strings.HasPrefix(line, "dpkg --compare-versions"):
			if args[1] == "3.5.7-1~deb13u3" {
				return "", nil
			}
			return "", errors.New("exit status 1")
		case name == "systemd-run":
			h.sim = h.after
		case strings.HasPrefix(line, "docker inspect"):
			return "running 0", nil
		}
		return out, err
	}
	for _, p := range []string{aptLists + "/deb.debian.org_InRelease", dpkgStatus} {
		full := filepath.Join(rootDir, p)
		os.MkdirAll(filepath.Dir(full), 0o755)
		os.WriteFile(full, nil, 0o644)
	}
	return a, h
}

func packagesJob(a *Agent, names ...string) (*nodeproto.JobState, error) {
	return runSysJob(a, nodeproto.Job{Kind: nodeproto.JobPackages, Packages: &nodeproto.PackagesSpec{Names: names}})
}

func TestPackagesList(t *testing.T) {
	a, h := setupPackages(t)
	if st, list, _ := a.pkgs.report(); st != nil || list != nil {
		t.Fatal("a report before the first look")
	}
	a.lookPackages(context.Background())
	st, list, gen := a.pkgs.report()
	if st == nil || st.Total != 6 || st.Security != 3 || strings.Join(st.Held, " ") != "nginx-common php8.4" || st.Lists.IsZero() || list == nil {
		t.Fatalf("%+v %+v", st, list)
	}
	// the fix behind an ordinary update counts, an older one does not
	for _, u := range list.Items {
		if u.Security != (u.Name == "libssl3t64" || u.Name == "libsmartcols1" || u.Name == "nginx") {
			t.Errorf("security of %+v", u)
		}
	}
	a.pkgs.delivered(gen)
	a.lookPackages(context.Background())
	if _, list, _ := a.pkgs.report(); list != nil {
		t.Fatal("the same list sent twice")
	}
	if h.ran("only-upgrade php8.4") {
		t.Fatal("a package on hold was looked at")
	}
	h.sim = ""
	a.lookPackages(context.Background())
	if st, list, _ := a.pkgs.report(); st.Total != 0 || list == nil || len(list.Items) != 0 {
		t.Fatalf("the list is empty now: %+v %+v", st, list)
	}
	// looked at again only after a change
	key := packagesKey()
	if a.pkgs.stale(key, time.Now()) {
		t.Fatal("stale without a change")
	}
	later := time.Now().Add(time.Hour)
	os.Chtimes(rooted(dpkgStatus), later, later)
	if !a.pkgs.stale(packagesKey(), time.Now()) {
		t.Fatal("not stale after an install")
	}
}

func TestPackagesInstall(t *testing.T) {
	a, h := setupPackages(t)
	h.after = "Inst bash [5.2.37-2+b9] (5.2.37-2+b10 Debian:13.8/stable [amd64])\n"
	os.MkdirAll(rooted("/etc/needrestart"), 0o755)
	st, err := packagesJob(a, "libsmartcols1", "libssl3t64", "linux-image-amd64", "docker-ce", "not-on-the-list")
	if err != nil {
		t.Fatalf("%v %+v", err, st.Steps)
	}
	i := slices.IndexFunc(h.cmds, func(c string) bool { return strings.HasPrefix(c, "systemd-run") })
	if i < 0 || !strings.Contains(h.cmds[i], "apt-get") || !strings.HasSuffix(h.cmds[i], "install --only-upgrade --no-remove libsmartcols1 libssl3t64 docker-ce linux-image-amd64") {
		t.Fatalf("install: %q", h.cmds)
	}
	if !strings.Contains(h.cmds[i-2], "--download-only") {
		t.Fatalf("nothing downloaded first: %q", h.cmds)
	}
	if h.ran("not-on-the-list") {
		t.Fatal("a package that is not on the list went to apt")
	}
	if !exists(rooted(rebootFlag)) || readRoot(nrConf) != nrBody {
		t.Fatal("no reboot flag or needrestart may restart Docker")
	}
	if s, _, _ := a.pkgs.report(); s.Total != 1 {
		t.Fatalf("the list after the job: %+v", s)
	}
}

func TestPackagesRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		install, broken, names, want string
	}{
		"removal":      {install: aptUpgrade + "Remv nginx [1.0]\n", names: "bash", want: "nginx"},
		"docker aside": {install: aptUpgrade, names: "bash", want: "docker-ce"},
		"apt broken":   {install: aptUpgrade, broken: "-s upgrade", names: "bash", want: "broken"},
		"no download":  {install: aptUpgrade, broken: "--download-only", names: "docker-ce", want: "broken"},
	} {
		t.Run(name, func(t *testing.T) {
			a, h := setupPackages(t)
			h.install, h.broken = c.install, c.broken
			_, err := packagesJob(a, c.names)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v", err)
			}
			if h.ran("systemd-run") {
				t.Fatal("something was installed")
			}
		})
	}
	// what is up to date already is no failure
	a, h := setupPackages(t)
	if st, err := packagesJob(a, "htop"); err != nil || h.ran("systemd-run") {
		t.Fatalf("%v %+v", err, st.Steps)
	}
}

func TestPackagesCheckOnly(t *testing.T) {
	a, h := setupPackages(t)
	st, err := packagesJob(a)
	if err != nil || len(st.Steps) != 2 || !h.ran("apt-get -q ") || h.ran("systemd-run") || h.ran("--download-only") {
		t.Fatalf("%v %+v %q", err, st.Steps, h.cmds)
	}
	if listsTime().Before(modTime(aptStamp).Add(-2 * time.Second)) {
		t.Fatal("the agent's own refresh does not count")
	}
	// Every repository down is a failure, one of them is a note.
	old := time.Now().Add(-8 * time.Hour)
	for _, p := range []string{aptLists, aptStamp} {
		os.Chtimes(rooted(p), old, old)
	}
	h.update = "Err:1 https://deb.debian.org/debian trixie InRelease\nW: Failed to fetch https://deb.debian.org/debian/dists/trixie/InRelease  Could not resolve\n"
	a.fetchLists(context.Background())
	if s, _, _ := a.pkgs.report(); !strings.Contains(s.Failed, "deb.debian.org") || !listsOld(time.Now(), pkgFetch) || s.Every != 6 {
		t.Fatalf("nobody answered: %+v", s)
	}
	h.update += "Hit:2 https://security.debian.org/debian-security trixie-security InRelease\n"
	a.fetchLists(context.Background())
	if s, _, _ := a.pkgs.report(); s.Failed != "" || strings.Join(s.Gone, " ") != "deb.debian.org" || listsOld(time.Now(), pkgFetch) {
		t.Fatalf("one did: %+v", s)
	}
	h.update = "Hit:1 https://deb.debian.org/debian trixie InRelease\n"
	a.fetchLists(context.Background())
	if s, _, _ := a.pkgs.report(); len(s.Gone) > 0 {
		t.Fatalf("all did: %+v", s)
	}
	os.Remove(rooted(aptLists + "/deb.debian.org_InRelease"))
	if !listsTime().IsZero() {
		t.Fatal("a server without lists has a time of them")
	}
}

// Servers take packages from the mirrors of their provider: the names, the
// ways to list them and a mirror left behind.
func TestPackagesMirrors(t *testing.T) {
	const list = "Get:1 file:/etc/apt/mirrors/debian.list Mirrorlist [30 B]\nGet:2 file:/etc/apt/mirrors/debian-security.list Mirrorlist [39 B]\n"
	for name, c := range map[string]struct{ out, gone, failed string }{
		"a mirror of the provider": {out: "Hit:1 http://mirror.provider.example/debian trixie InRelease\nGet:2 http://mirror.provider.example/debian-security trixie-security InRelease [43.4 kB]\n"},
		"mirrors listed in a file": {out: list + "Hit:3 https://deb.debian.org/debian trixie InRelease\n"},
		"nobody but that file": {
			out:    list + "Err:3 https://deb.debian.org/debian trixie InRelease\n  Could not resolve 'deb.debian.org'\nW: Failed to fetch mirror+file:/etc/apt/mirrors/debian.list/dists/trixie/InRelease  Could not resolve 'deb.debian.org'\n",
			failed: "ни один репозиторий не ответил: deb.debian.org, debian.list",
		},
		"one of two": {
			out:  "Hit:1 http://mirror.provider.example/debian trixie InRelease\nErr:2 https://user:secret@packages.example.com/apt stable InRelease\n  401  Unauthorized\nW: Failed to fetch https://user:secret@packages.example.com/apt/dists/stable/InRelease  401  Unauthorized\n",
			gone: "packages.example.com",
		},
	} {
		a, h := setupPackages(t)
		old := time.Now().Add(-8 * time.Hour)
		for _, p := range []string{aptLists, aptStamp} {
			os.Chtimes(rooted(p), old, old)
		}
		h.update = c.out
		a.fetchLists(context.Background())
		s, _, _ := a.pkgs.report()
		if strings.Join(s.Gone, " ") != c.gone || s.Failed != c.failed || listsOld(time.Now(), pkgFetch) != (c.failed != "") {
			t.Errorf("%s: %+v", name, s)
		}
	}

	a, h := setupPackages(t)
	run := runCmd
	runCmd = func(ctx context.Context, d time.Duration, name string, args ...string) (string, error) {
		if args[len(args)-1] == "update" {
			return "", errors.New("apt-get: exit status 100: E: Release file for http://mirror.provider.example/debian/dists/trixie-updates/InRelease is expired (invalid since 6d 14h). Updates for this repository will not be applied.")
		}
		return run(ctx, d, name, args...)
	}
	a.fetchLists(context.Background())
	if s, _, _ := a.pkgs.report(); !strings.Contains(s.Failed, "зеркало mirror.provider.example давно не обновлялось") || s.Total == 0 || !h.ran("-s upgrade") {
		t.Errorf("a mirror left behind: %+v", s)
	}
}

// A job stops a fetch of the lists: apt lets only one in, and a job must not
// wait for a mirror that does not answer.
func TestPackagesFetchGivesWay(t *testing.T) {
	a, h := setupPackages(t)
	run, began := runCmd, make(chan struct{})
	runCmd = func(ctx context.Context, d time.Duration, name string, args ...string) (string, error) {
		if args[len(args)-1] == "update" {
			close(began)
			<-ctx.Done()
			return "", ctx.Err()
		}
		return run(ctx, d, name, args...)
	}
	done := make(chan struct{})
	go func() { a.fetchLists(context.Background()); close(done) }()
	<-began
	a.pkgs.giveWay()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the fetch goes on")
	}
	if st, _, _ := a.pkgs.report(); st != nil || h.ran("-s upgrade") {
		t.Fatalf("a stopped fetch was reported: %+v", st)
	}
}
