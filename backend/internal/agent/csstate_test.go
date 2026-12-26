package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// The answers of cscli 1.8.3, shortened.
const (
	csVersionOut = "version: v1.8.3-debian-pragmatic-amd64-8a7a1774\nCodename: alphaga\n"
	csCollOut    = `{"collections": [{"name": "crowdsecurity/sshd", "status": "enabled"}, {"name": "crowdsecurity/linux", "status": "enabled,update-available"}, {"name": "x/off", "status": "disabled"}]}`
	csMetricsOut = `time="2026-12-22" level=info msg="loading"
{"decisions": {
  "ssh:bruteforce": {"CAPI": {"ban": 2000}, "crowdsec": {"ban": 3}},
  "http:scan": {"CAPI": {"ban": 1000}},
  "firehol_greensnow": {"lists": {"ban": 1880}},
  "cruzit": {"lists:firehol_cruzit": {"ban": 13200}}
}}`
	csConsoleOut = `{"console": {"authenticated": true, "enrolled": ENROLLED, "plan": "COMMUNITY", "registered": true}, "sharing_options": {}}`
)

func TestCrowdSecFacts(t *testing.T) {
	a, h := setupCS(t)
	lookPath = func(n string) (string, bool) { return "/usr/bin/" + n, true }
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	a.cs.now = func() time.Time { return now }
	enrolled := "false"
	var cmds []string
	runCmd = func(ctx context.Context, d time.Duration, name string, args ...string) (string, error) {
		line := name + " " + strings.Join(args, " ")
		cmds = append(cmds, line)
		switch {
		case line == "cscli version":
			return csVersionOut, nil
		case strings.HasPrefix(line, "cscli collections list"):
			return csCollOut, nil
		case strings.HasPrefix(line, "cscli metrics"):
			return csMetricsOut, nil
		case strings.HasPrefix(line, "cscli console status"):
			return strings.Replace(csConsoleOut, "ENROLLED", enrolled, 1), nil
		case strings.HasPrefix(line, "cscli console enroll") && strings.Contains(line, "badkey"):
			return "", errors.New("cscli console enroll --overwrite: exit status 1: key badkey123 unknown")
		}
		return h.run(ctx, d, name, args...)
	}
	ctx := context.Background()
	a.cs.facts(ctx)
	st := a.cs.full()
	if !st.Installed || st.Version != "1.8.3" || st.Scope != "all" || !st.Bouncer || st.Community != 3000 || st.Enrolled || st.Plan != "COMMUNITY" ||
		strings.Join(st.Collections, ",") != "crowdsecurity/linux,crowdsecurity/sshd" ||
		len(st.Lists) != 2 || st.Lists[0] != (nodeproto.CrowdSecList{Name: "firehol_cruzit", Count: 13200}) || st.Lists[1].Name != "firehol_greensnow" {
		t.Fatalf("facts: %+v", st)
	}
	// not asked again right away, but the scope is always fresh
	n := len(cmds)
	os.MkdirAll(filepath.Join(rootDir, "etc/mrsmith-agent"), 0o755)
	os.WriteFile(filepath.Join(rootDir, "etc/mrsmith-agent/crowdsec-scope.nft"), nil, 0o600)
	now = now.Add(time.Minute)
	a.cs.facts(ctx)
	if len(cmds) != n || a.cs.full().Scope != "ssh" {
		t.Fatalf("asked again: %v; scope %s", cmds[n:], a.cs.full().Scope)
	}
	// a bouncer that was down is asked about every time, cscli is not
	a.cs.about.Bouncer, h.bouncerUp, h.upAfter = false, false, 1
	a.cs.facts(ctx)
	if a.cs.full().Bouncer {
		t.Fatal("the bouncer is not up yet")
	}
	a.cs.facts(ctx)
	if !a.cs.full().Bouncer || strings.Contains(strings.Join(cmds[n:], ";"), "cscli") {
		t.Fatalf("the bouncer is up: %+v, asked %v", a.cs.full(), cmds[n:])
	}
	n = len(cmds)
	// a job changed something: at once
	a.cs.dirty.Store(true)
	a.cs.facts(ctx)
	if len(cmds) == n {
		t.Fatal("not read after a job")
	}
	// the community blocklist is waited for with a look a minute
	a.cs.about.Community = 0
	n = len(cmds)
	now = now.Add(time.Minute)
	a.cs.facts(ctx)
	if len(cmds) == n || a.cs.full().Community != 3000 {
		t.Fatal("the first lists were not looked for")
	}
	n = len(cmds)
	now = now.Add(time.Minute)
	a.cs.facts(ctx)
	if len(cmds) != n {
		t.Fatal("still asked every minute")
	}

	// joining the console: the key shows up nowhere
	if _, err := crowdsecEnroll(ctx, "badkey123", ""); err == nil || strings.Contains(err.Error(), "badkey123") {
		t.Fatalf("refused key: %v", err)
	}
	if _, err := crowdsecEnroll(ctx, "--overwrite", ""); err == nil {
		t.Fatal("a flag went for a key")
	}
	if _, err := crowdsecEnroll(ctx, "abcdef1234567", "France 1"); err != nil {
		t.Fatal(err)
	}
	if last := cmds[len(cmds)-1]; last != "cscli console enroll --overwrite --name=France 1 abcdef1234567" {
		t.Fatalf("command: %s", last)
	}
	stamp := now
	os.Chtimes(rooted(csEnrollMark), stamp, stamp)
	now = now.Add(2 * time.Minute)
	a.cs.facts(ctx)
	if !a.cs.full().EnrollPending || a.cs.full().Enrolled {
		t.Fatalf("waiting for the owner: %+v", a.cs.full())
	}
	// accepted: CrowdSec restarts once to get the lists
	enrolled = "true"
	now = now.Add(2 * time.Minute)
	a.cs.facts(ctx)
	if st := a.cs.full(); !st.Enrolled || st.EnrollPending || cmds[len(cmds)-1] != "systemctl restart crowdsec" {
		t.Fatalf("accepted: %+v, last %s", st, cmds[len(cmds)-1])
	}
	n = len(cmds)
	now = now.Add(11 * time.Minute)
	a.cs.facts(ctx)
	if strings.Contains(strings.Join(cmds[n:], ";"), "restart") {
		t.Fatal("restarted again")
	}
}

// Whose nginx it is does not matter: CrowdSec finds the one of the system by
// itself, under a file name of its own.
func TestNginxAcquired(t *testing.T) {
	old := rootDir
	rootDir = t.TempDir()
	defer func() { rootDir = old }()
	dir := filepath.Join(rootDir, "etc/crowdsec/acquis.d")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "setup.sshd.yaml"), []byte("# nginx is not here\njournalctl_filter:\n  - _SYSTEMD_UNIT=ssh.service\nlabels:\n  type: syslog\nsource: journalctl\n"), 0o644)
	if nginxAcquired() {
		t.Fatal("no nginx is read")
	}
	for name, body := range map[string]string{
		"nginx-docker.yaml": "source: docker\ncontainer_name:\n  - remnanode-proxy\nlabels:\n  type: nginx\n",
		"setup.nginx.yaml":  "filenames:\n  - /var/log/nginx/*.log\nlabels:\n  type: \"nginx\"\nsource: file\n",
	} {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(body), 0o644)
		if !nginxAcquired() {
			t.Errorf("%s: not seen", name)
		}
		os.Remove(p)
	}
}
