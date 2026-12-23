package agent

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

const bouncerYAML = `mode: nftables
nftables:
  ipv4:
    enabled: true
    set-only: false
    table: crowdsec
    chain: crowdsec-chain
  ipv6:
    enabled: true
    set-only: false
    table: crowdsec6
blacklists_ipv4: crowdsec-blacklists
blacklists_ipv6: crowdsec6-blacklists
`

type csHost struct {
	mu         sync.Mutex
	cmds       []string
	bouncerUp  bool
	upAfter    int // checks until a bouncer that is down comes up (0: never)
	wrongKeyFP bool
}

func (h *csHost) run(_ context.Context, _ time.Duration, name string, args ...string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	line := name + " " + strings.Join(args, " ")
	h.cmds = append(h.cmds, line)
	switch {
	case name == "gpg" && strings.Contains(line, "--show-keys"):
		fp := crowdsecKeyFP
		if h.wrongKeyFP {
			fp = "0000000000000000000000000000000000000000"
		}
		return "pub:-:4096:1:X:1::::::scESC:\nfpr:::::::::" + fp + ":\n", nil
	case name == "systemctl" && len(args) > 0 && args[0] == "is-active":
		if !h.bouncerUp {
			if h.upAfter > 0 {
				h.upAfter--
				h.bouncerUp = h.upAfter == 0
			}
			return "", errors.New("inactive")
		}
	case name == "sshd":
		return "port 22\nport 2200\n", nil
	case name == "docker":
		return "", errors.New("no docker")
	}
	return "", nil
}

func setupCS(t *testing.T) (*Agent, *csHost) {
	t.Helper()
	oldRoot, oldProc, oldRun, oldDL, oldLook, oldSettle := rootDir, procRoot, runCmd, download, lookPath, settle
	rootDir = t.TempDir()
	procRoot = rootDir + "/"
	t.Cleanup(func() {
		rootDir, procRoot, runCmd, download, lookPath, settle = oldRoot, oldProc, oldRun, oldDL, oldLook, oldSettle
	})
	os.MkdirAll(filepath.Join(rootDir, "etc/crowdsec/bouncers"), 0o755)
	os.WriteFile(filepath.Join(rootDir, "etc/os-release"), []byte("ID=debian\nVERSION_CODENAME=trixie\n"), 0o644)
	os.WriteFile(filepath.Join(rootDir, "etc/crowdsec/bouncers/crowdsec-firewall-bouncer.yaml"), []byte(bouncerYAML), 0o600)
	h := &csHost{bouncerUp: true}
	runCmd, settle = h.run, time.Millisecond
	download = func(context.Context, string, int64) ([]byte, error) { return []byte("key"), nil }
	lookPath = func(n string) (string, bool) { return "/usr/bin/" + n, n != "cscli" }
	return New(&Config{Panel: "http://127.0.0.1:1", Token: "t", Mode: "manage"}, slog.New(slog.NewTextHandler(io.Discard, nil))), h
}

func runCS(a *Agent, sp *nodeproto.CrowdSecSpec) (*nodeproto.JobState, error) {
	j := newJobs(true, time.Now, a.log)
	f := &jobFile{State: nodeproto.JobState{ID: strings.Repeat("d", 32), Kind: nodeproto.JobCrowdSec, Status: nodeproto.JobRunning}}
	err := a.installCrowdSec(context.Background(), sp, &stepper{j: j, f: f})
	return &f.State, err
}

func TestInstallCrowdSec(t *testing.T) {
	a, h := setupCS(t)
	st, err := runCS(a, &nodeproto.CrowdSecSpec{Scope: "ssh", Whitelist: []string{"203.0.113.10", "198.51.100.0/24"}})
	if err != nil {
		t.Fatalf("install: %v %+v", err, st.Steps)
	}
	for _, s := range st.Steps {
		if s.Status != nodeproto.StepOK {
			t.Errorf("step %s: %s %s", s.Name, s.Status, s.Note)
		}
	}
	all := strings.Join(h.cmds, "\n")
	for _, want := range []string{"apt-get -y -qq -o DPkg::Lock::Timeout=180 -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold install --no-install-recommends crowdsec-firewall-bouncer-nftables",
		"cscli collections install crowdsecurity/linux crowdsecurity/sshd", "crowdsec -t", "systemctl enable mrsmith-crowdsec-scope.service", "systemctl restart crowdsec"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}
	read := func(p string) string { b, _ := os.ReadFile(filepath.Join(rootDir, p)); return string(b) }
	if !strings.Contains(read("etc/apt/sources.list.d/crowdsec.list"), "packagecloud.io/crowdsec/crowdsec/any any main") {
		t.Error("repository line")
	}
	wl := read("etc/crowdsec/parsers/s02-enrich/mrsmith-whitelist.yaml")
	if !strings.Contains(wl, `- "203.0.113.10"`) || !strings.Contains(wl, `cidr:`) {
		t.Errorf("whitelist:\n%s", wl)
	}
	if !strings.Contains(read("etc/crowdsec/bouncers/crowdsec-firewall-bouncer.yaml"), "set-only: true") {
		t.Error("bouncer not set-only")
	}
	scope := read("etc/mrsmith-agent/crowdsec-scope.nft")
	if !strings.Contains(scope, "tcp dport { 22, 2200 } ip saddr @crowdsec-blacklists counter drop") || !strings.Contains(scope, "elements = { 203.0.113.10, 198.51.100.0/24 }") {
		t.Errorf("scope:\n%s", scope)
	}
	if !strings.Contains(read("etc/crowdsec/feature.yaml"), "- re2_disable_grok_support") || !strings.Contains(read("etc/systemd/system/crowdsec.service.d/50-mrsmith.conf"), "CPUWeight=50") {
		t.Error("CrowdSec not tuned for a small node")
	}
	if !strings.Contains(read("etc/crowdsec/acquis.d/mrsmith-sshd.yaml"), "journalctl") {
		t.Error("no journald acquisition without auth.log")
	}

	// CrowdSec 1.8 reads sshd by itself ("cscli setup"): no second source
	os.WriteFile(filepath.Join(rootDir, "etc/crowdsec/acquis.d/setup.sshd.yaml"), []byte("source: journalctl\njournalctl_filter:\n  - _SYSTEMD_UNIT=ssh.service\n"), 0o644)
	if _, err := runCS(a, &nodeproto.CrowdSecSpec{Scope: "all"}); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(rootDir, "etc/crowdsec/acquis.d/mrsmith-sshd.yaml")) {
		t.Error("sshd logs acquired twice")
	}
	// ... and "all ports" after "SSH only" lifts the limit
	if !strings.Contains(read("etc/crowdsec/bouncers/crowdsec-firewall-bouncer.yaml"), "set-only: false") || sshScoped() {
		t.Error("still limited to SSH")
	}

	// "all ports" is not done until the bouncer runs
	h.bouncerUp, h.upAfter = false, 3
	if st, err := runCS(a, &nodeproto.CrowdSecSpec{Scope: "all"}); err != nil || !h.bouncerUp {
		t.Fatalf("a late bouncer was not waited for: %v %+v", err, st.Steps)
	}
	h.bouncerUp = false
	if _, err := runCS(a, &nodeproto.CrowdSecSpec{Scope: "all"}); err == nil || !strings.Contains(err.Error(), "не запустилась") {
		t.Fatalf("a dead bouncer passed for a working one: %v", err)
	}

	// a bouncer that does not come up in set-only: back to all ports
	h.bouncerUp = false
	st, err = runCS(a, &nodeproto.CrowdSecSpec{Scope: "ssh"})
	if err != nil {
		t.Fatalf("scope failure stopped the install: %v", err)
	}
	var scopeStep nodeproto.JobStep
	for _, s := range st.Steps {
		if s.Name == "scope" {
			scopeStep = s
		}
	}
	if scopeStep.Status != nodeproto.StepFail || !strings.Contains(scopeStep.Note, "всех портах") {
		t.Fatalf("scope step: %+v", scopeStep)
	}
	if !strings.Contains(read("etc/crowdsec/bouncers/crowdsec-firewall-bouncer.yaml"), "set-only: false") || exists(filepath.Join(rootDir, "etc/mrsmith-agent/crowdsec-scope.nft")) {
		t.Error("not rolled back to all ports")
	}

	// a key that is not CrowdSec's stops everything
	h.wrongKeyFP = true
	if _, err := runCS(a, &nodeproto.CrowdSecSpec{Scope: "all"}); err == nil || !strings.Contains(err.Error(), "отпечатком") {
		t.Fatalf("wrong key: %v", err)
	}
	if _, err := runCS(a, &nodeproto.CrowdSecSpec{Scope: "everywhere"}); err == nil {
		t.Fatal("bad scope accepted")
	}
}
