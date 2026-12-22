package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func testSpec() *nodeproto.GuardSpec {
	return &nodeproto.GuardSpec{
		Enabled: true, Version: "v1", Features: []string{"scan", "ssh", "syn", "icmp", "bl"}, BanTime: "1d",
		SSHRate: 10, ScanRate: 20, SYNRate: 200, Whitelist: []string{"203.0.113.10", "2001:db8::/32"},
		Exclude: []string{"1.1.1.1"}, Lists: []nodeproto.GuardList{{ID: "gov", Version: "g1"}},
	}
}

func TestRenderGuard(t *testing.T) {
	sp := testSpec()
	conf := renderGuard(sp, []int{22, 2200}, []int{80, 443, 2222})
	for _, want := range []string{
		"table inet mrsmith_guard {",
		"set wl4 { type ipv4_addr; flags interval; auto-merge; elements = { 203.0.113.10 } }",
		"set wl6 { type ipv6_addr; flags interval; auto-merge; elements = { 2001:db8::/32 } }",
		"set ban4 { type ipv4_addr; size 65536; flags dynamic,timeout; timeout 1d; }",
		"set blx4 { type ipv4_addr; flags interval; auto-merge; elements = { 1.1.1.1 } }",
		"set bl_gov_4 {", "counter c_bl_gov {}",
		"set open_tcp { type inet_service; flags interval; auto-merge; elements = { 80, 443, 2222 } }",
		"set ssh_tcp { type inet_service; flags interval; auto-merge; elements = { 22, 2200 } }",
		"limit rate over 10/minute burst 14 packets } jump ssh_over",
		"limit rate over 200/second burst 400 packets } counter name c_synflood drop",
		"icmp type echo-request",
		"jump blocklists", "ip saddr @bl_gov_4 counter name c_bl_gov drop",
		// every packet renews the hit: the panel knows the last one
		"ip saddr @bl_gov_4 update @hit_gov_4 { ip saddr }",
		"ct state established,related accept",
	} {
		if !strings.Contains(conf, want) {
			t.Errorf("no %q in\n%s", want, conf)
		}
	}
	if strings.Contains(conf, "m_conn4") || strings.Contains(conf, "c_connlimit drop") {
		t.Error("connection limit without the feature")
	}
	// established traffic is accepted before any ban or list
	if strings.Index(conf, "ct state established,related accept") > strings.Index(conf, "jump blocklists") {
		t.Error("lists before established connections")
	}
	sp.Features = []string{"conn"}
	sp.ConnLimit = 500
	conf = renderGuard(sp, []int{22}, nil)
	if !strings.Contains(conf, "ct count over 500 } counter name c_connlimit drop") || strings.Contains(conf, "jump blocklists") || strings.Contains(conf, "jump ssh_over") {
		t.Errorf("conn only:\n%s", conf)
	}
}

// fakeNode records the commands of the protector.
type fakeNode struct {
	mu      sync.Mutex
	cmds    []string
	table   bool
	foreign bool
	failOn  string
}

func (f *fakeNode) run(_ context.Context, _ time.Duration, name string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := name + " " + strings.Join(args, " ")
	f.cmds = append(f.cmds, line)
	if f.failOn != "" && strings.Contains(line, f.failOn) {
		return "", errors.New("boom")
	}
	switch {
	case name == "nft" && len(args) >= 3 && args[0] == "list" && args[1] == "table":
		if args[3] == "remnanode_tools" {
			if f.foreign {
				return "table", nil
			}
			return "", errors.New("no table")
		}
		if f.table {
			return "table", nil
		}
		return "", errors.New("no table")
	case name == "nft" && len(args) == 2 && args[0] == "-f" && strings.HasSuffix(args[1], "guard.nft"):
		f.table = true
	case name == "nft" && args[0] == "delete" && args[1] == "table":
		f.table = false
	case name == "nft" && args[0] == "-j" && args[len(args)-1] == "ban6":
		return `{"nftables":[{"set":{"name":"ban6","timeout":86400}}]}`, nil
	case name == "nft" && args[0] == "-j":
		return `{"nftables":[{"set":{"name":"ban4","timeout":86400,"elem":[{"elem":{"val":"6.6.6.6","expires":3600}}]}}]}`, nil
	}
	return "", nil
}

func (f *fakeNode) hasLine(line string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.cmds, line)
}

func (f *fakeNode) count(sub string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.cmds {
		if strings.Contains(c, sub) {
			n++
		}
	}
	return n
}

func TestProtector(t *testing.T) {
	lists := map[string]nodeproto.ListBody{"gov": {ID: "gov", Version: "g1", V4: []string{"95.173.0.0/16", "bogus"}, V6: []string{"2a00::/19"}}}
	var listCalls int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in nodeproto.ListRequest
		json.NewDecoder(r.Body).Decode(&in)
		mu.Lock()
		listCalls++
		b := lists[in.ID]
		mu.Unlock()
		json.NewEncoder(w).Encode(b)
	}))
	defer srv.Close()
	oldRoot, oldProc, oldRun, oldLook := rootDir, procRoot, runCmd, lookPath
	rootDir = t.TempDir()
	procRoot = rootDir + "/"
	defer func() { rootDir, procRoot, runCmd, lookPath = oldRoot, oldProc, oldRun, oldLook }()
	f := &fakeNode{}
	runCmd = f.run
	lookPath = func(string) (string, bool) { return "/usr/sbin/x", true }
	a := New(&Config{Panel: srv.URL, Token: "tok", Mode: "manage"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	p := a.protect
	ctx := context.Background()

	sp := testSpec()
	p.handle(ctx, sp)
	if p.err != "" || p.pending != "v1" || p.applied != "" || !f.table {
		t.Fatalf("apply: err %q pending %q table %v\n%s", p.err, p.pending, f.table, strings.Join(f.cmds, "\n"))
	}
	if f.count("nft -c -f") != 1 || f.count("systemd-run --quiet --unit=mrsmith-guard-safety --on-active=150s") != 1 || f.count("systemctl enable mrsmith-guard.service") != 1 {
		t.Fatalf("steps:\n%s", strings.Join(f.cmds, "\n"))
	}
	conf, _ := os.ReadFile(filepath.Join(rootDir, "etc/mrsmith-agent/guard.nft"))
	if !strings.Contains(string(conf), "bl_gov_4") {
		t.Fatal("rules not written")
	}
	// the safety timer is set before the table is loaded
	idxSafe, idxLoad := -1, -1
	for i, c := range f.cmds {
		if strings.HasPrefix(c, "systemd-run") && idxSafe < 0 {
			idxSafe = i
		}
		if strings.HasPrefix(c, "nft -f") && strings.HasSuffix(c, "guard.nft") {
			idxLoad = i
		}
	}
	if idxSafe < 0 || idxSafe > idxLoad {
		t.Fatal("table loaded before the safety timer")
	}
	// bans carried over the reload, list loaded (bad entries skipped)
	if f.count("add element inet mrsmith_guard ban4 { 6.6.6.6 timeout") != 1 {
		t.Fatalf("bans not restored:\n%s", strings.Join(f.cmds, "\n"))
	}

	// the same spec again does nothing; a good sync confirms it
	n := f.count("nft -c -f")
	p.handle(ctx, sp)
	if f.count("nft -c -f") != n {
		t.Fatal("re-applied the same spec")
	}
	p.confirm(ctx)
	if p.applied != "v1" || p.pending != "" || f.count("systemctl stop mrsmith-guard-safety.timer") < 2 {
		t.Fatalf("confirm: %+v", p)
	}

	// the agent restarts: it remembers the protection and only refills the lists
	p2 := newProtector(a)
	loadsBefore, listsBefore := f.count("guard.nft"), f.count("mrsmith-list-")
	p2.handle(ctx, sp)
	if p2.applied != "v1" || f.count("guard.nft") != loadsBefore || f.count("mrsmith-list-") != listsBefore+1 {
		t.Fatalf("restart: applied %q\n%s", p2.applied, strings.Join(f.cmds, "\n"))
	}

	// an agent that builds the table differently reloads it once, same profile
	p3 := newProtector(a)
	p3.shape = "built-by-an-older-agent"
	checks := f.count("nft -c -f")
	p3.handle(ctx, sp)
	if p3.pending != "v1" || f.count("nft -c -f") != checks+1 {
		t.Fatalf("old render kept: pending %q err %q", p3.pending, p3.err)
	}
	p3.confirm(ctx)
	p3b := newProtector(a)
	checks = f.count("nft -c -f")
	p3b.handle(ctx, sp)
	if f.count("nft -c -f") != checks {
		t.Fatal("reloaded again after the new render was in force")
	}

	// only a list changed: its sets refill, the table stays
	lists["gov"] = nodeproto.ListBody{ID: "gov", Version: "g2", V4: []string{"95.174.0.0/16"}}
	sp2 := testSpec()
	sp2.Version, sp2.Lists = "v2", []nodeproto.GuardList{{ID: "gov", Version: "g2"}}
	loads := f.count("guard.nft")
	p.handle(ctx, sp2)
	if p.applied != "v2" || f.count("guard.nft") != loads || p.err != "" {
		t.Fatalf("list update reloaded the table or failed: %q\n%s", p.err, strings.Join(f.cmds, "\n"))
	}

	// a new profile while the panel is gone: the safety timer takes the table off
	sp3 := testSpec()
	sp3.Version, sp3.BanTime = "v3", "7d"
	sp3.Lists = sp2.Lists
	p.handle(ctx, sp3)
	if p.pending != "v3" {
		t.Fatalf("v3 not applied: %q", p.err)
	}
	f.table = false // what the timer does
	p.handle(ctx, sp3)
	if p.pending != "" || p.failed != "v3" || !strings.Contains(p.err, "сейф-таймером") {
		t.Fatalf("safety: %+v", p)
	}
	p.handle(ctx, sp3)
	if f.table {
		t.Fatal("a version the timer took off was applied again")
	}

	// off
	p.handle(ctx, &nodeproto.GuardSpec{Enabled: false})
	if p.applied != "" || !f.hasLine("systemctl disable mrsmith-guard.service") || exists(filepath.Join(rootDir, "etc/mrsmith-agent/guard.nft")) {
		t.Fatalf("remove: %+v", p)
	}

	// remnanode-tools protects the server: the agent keeps off
	f.foreign = true
	sp4 := testSpec()
	sp4.Version = "v4"
	p.handle(ctx, sp4)
	if p.pending != "" || !strings.Contains(p.err, "remnanode-tools") {
		t.Fatalf("foreign: %+v", p)
	}
	// observe mode never applies
	obs := New(&Config{Panel: srv.URL, Token: "tok", Mode: "observe"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	obs.protect.handle(ctx, sp4)
	if !strings.Contains(obs.protect.err, "наблюдать") {
		t.Fatalf("observe: %q", obs.protect.err)
	}
}

func TestOpenPorts(t *testing.T) {
	oldRoot, oldProc := rootDir, procRoot
	rootDir = t.TempDir()
	procRoot = rootDir + "/"
	defer func() { rootDir, procRoot = oldRoot, oldProc }()
	os.MkdirAll(filepath.Join(rootDir, "proc/net"), 0o755)
	os.MkdirAll(filepath.Join(rootDir, "etc/ufw"), 0o755)
	// :2222 on all, :8081 on 127.0.0.1, :22 established (not listening), :443 on [::]
	os.WriteFile(filepath.Join(rootDir, "proc/net/tcp"), []byte(`  sl  local_address rem_address   st
   0: 00000000:08AE 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0
   1: 0100007F:1F91 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0
   2: 0E01A8C0:0016 0F01A8C0:D431 01 00000000:00000000 00:00000000 00000000     0
`), 0o644)
	os.WriteFile(filepath.Join(rootDir, "proc/net/tcp6"), []byte(`  sl  local_address                         remote_address                        st
   0: 00000000000000000000000000000000:01BB 00000000000000000000000000000000:0000 0A
   1: 00000000000000000000000001000000:1F92 00000000000000000000000000000000:0000 0A
`), 0o644)
	os.WriteFile(filepath.Join(rootDir, "etc/ufw/user.rules"), []byte("### tuple ### allow tcp 8443 0.0.0.0/0 any 0.0.0.0/0 in\n### tuple ### allow udp 53 0.0.0.0/0 any 0.0.0.0/0 in\n### tuple ### allow any 10000:10002 0.0.0.0/0 any 0.0.0.0/0 in\n"), 0o644)
	got := listeningPorts()
	sortInts(got)
	if !slices.Equal(got, []int{443, 2222}) {
		t.Fatalf("listening: %v", got)
	}
	if u := ufwPorts(); !slices.Equal(u, []int{8443, 10000, 10001, 10002}) {
		t.Fatalf("ufw: %v", u)
	}
	p := newProtector(&Agent{})
	open := p.openPorts(context.Background())
	for _, want := range []int{80, 443, 2222, 8443} {
		if !slices.Contains(open, want) {
			t.Fatalf("open ports %v lack %d", open, want)
		}
	}
	// a port that stopped listening stays for a day
	os.WriteFile(filepath.Join(rootDir, "proc/net/tcp"), []byte("header\n"), 0o644)
	if open := p.openPorts(context.Background()); !slices.Contains(open, 2222) {
		t.Fatalf("sticky port gone: %v", open)
	}
}

func TestRenderFlood(t *testing.T) {
	sp := testSpec()
	if conf := renderGuard(sp, []int{22}, []int{443}); strings.Contains(conf, "chain early") || strings.Contains(conf, "c_udpflood") {
		t.Fatalf("flood rules without the feature:\n%s", conf)
	}
	sp.Features = append(sp.Features, nodeproto.FeatFlood)
	conf := renderGuard(sp, []int{22}, []int{443})
	early, input, _ := strings.Cut(conf, "chain input {")
	for _, want := range []string{
		"type filter hook prerouting priority -300; policy accept;",
		"tcp flags & (fin|syn|rst|ack) == syn jump early_syn",
		"ip saddr @wl4 return", "ip saddr @ban4 counter name c_ban drop", "jump blocklists",
		"counter c_stray {}", "counter c_reflect {}", "counter c_udpflood {}",
	} {
		if !strings.Contains(early, want) {
			t.Errorf("no %q before the input chain", want)
		}
	}
	est := strings.Index(input, "ct state established,related accept")
	wl := strings.Index(input, "ip6 saddr @wl6 accept")
	for _, want := range []string{"counter name c_reflect drop", "counter name c_udpflood drop", "counter name c_stray drop"} {
		// What the node waits for and trusts never meets these limits.
		if i := strings.Index(input, want); i < est || i < wl {
			t.Errorf("%q at %d, established at %d, whitelist at %d", want, i, est, wl)
		}
	}
	// For a check by nft itself: MRSMITH_GUARD_OUT=/tmp/g.nft go test -run RenderFlood
	if out := os.Getenv("MRSMITH_GUARD_OUT"); out != "" {
		sp.Features, sp.ConnLimit = nodeproto.GuardFeatures, 1000
		if err := os.WriteFile(out, []byte(renderGuard(sp, []int{22}, []int{80, 443})), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
