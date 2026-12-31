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
	"strconv"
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
	conf := renderGuard(sp, []int{22, 2200}, []portRange{{80, 80}, {443, 443}, {2222, 2222}})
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
	if strings.Contains(conf, "knock") || strings.Contains(conf, "jump scan") {
		t.Errorf("anti-scan without the feature:\n%s", conf)
	}
}

// Members of a download knock at one closed port for hours: only an address
// that tries many ports is a scanner.
func TestRenderScanCountsPorts(t *testing.T) {
	sp := testSpec()
	conf := renderGuard(sp, []int{22}, []portRange{{443, 443}})
	input, rest, _ := strings.Cut(conf, "chain ssh_over {")
	if !strings.Contains(input, "== syn tcp dport != @open_tcp tcp dport != @ssh_tcp jump scan\n") || strings.Contains(input, "@m_scan") {
		t.Errorf("packets are counted before their port is looked at:\n%s", input)
	}
	_, scan, _ := strings.Cut(rest, "chain scan {")
	scan, _, _ = strings.Cut(scan, "}\n\n")
	for _, v := range []string{"4", "6"} {
		if !strings.Contains(conf, "set knock"+v+" { type ipv"+v+"_addr . inet_service; size 65536; flags dynamic,timeout; timeout 10m; }") {
			t.Errorf("no memory of ports for IPv%s", v)
		}
		known, add, count := strings.Index(scan, "@knock"+v+" return"), strings.Index(scan, "add @knock"+v), strings.Index(scan, "@m_scan"+v)
		if known < 0 || add < known || count < add {
			t.Errorf("IPv%s: a known port must leave first, then be noted, then counted: %d, %d, %d", v, known, add, count)
		}
	}
	for rate, want := range map[int][2]string{
		20: {"limit rate over 20/minute burst 20 packets } jump scan_over", "limit rate over 2/minute burst 40 packets } add @ban4"},
		5:  {"limit rate over 5/minute burst 5 packets } jump scan_over", "limit rate over 1/minute burst 10 packets } add @ban4"},
	} {
		sp.ScanRate = rate
		if conf := renderGuard(sp, []int{22}, nil); !strings.Contains(conf, want[0]) || !strings.Contains(conf, want[1]) {
			t.Errorf("%d ports a minute: no %q in\n%s", rate, want, conf)
		}
	}
}

const (
	wholeTable = "table inet mrsmith_guard {\n"
	refill     = "flush set inet mrsmith_guard bl_gov_4"
)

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
	script := ""
	if name == "nft" && args[0] == "-f" {
		raw, _ := os.ReadFile(args[1])
		script = string(raw)
		f.cmds = append(f.cmds, script)
	}
	if f.failOn != "" && strings.Contains(line+script, f.failOn) {
		return "", errors.New("boom")
	}
	switch {
	case line == "nft list tables":
		out := "table inet filter\n"
		if f.foreign {
			out += "table inet remnanode_tools\n"
		}
		if f.table {
			out += "table inet mrsmith_guard\n"
		}
		return out, nil
	case strings.Contains(script, wholeTable):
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
		if strings.Contains(c, wholeTable) {
			idxLoad = i
		}
	}
	if idxSafe < 0 || idxSafe > idxLoad {
		t.Fatal("table loaded before the safety timer")
	}
	// The bans of before and the list (bad entries skipped) come with the
	// table, in one transaction: not for a moment does it stand without them.
	if load := f.cmds[idxLoad]; !strings.Contains(load, "add element inet mrsmith_guard ban4 { 6.6.6.6 timeout") ||
		!strings.Contains(load, "add element inet mrsmith_guard bl_gov_4 { 95.173.0.0/16 }\n") || !strings.Contains(load, "add element inet mrsmith_guard bl_gov_6 { 2a00::/19 }\n") {
		t.Fatalf("the table came without its bans and lists:\n%s", load)
	}
	if f.count(wholeTable) != 1 || f.count(refill) != 0 || p.lists["gov"] != "g1" {
		t.Fatalf("loaded by parts: %v\n%s", p.lists, strings.Join(f.cmds, "\n"))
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
	loadsBefore, listsBefore := f.count("guard.nft"), f.count(refill)
	p2.handle(ctx, sp)
	if p2.applied != "v1" || f.count("guard.nft") != loadsBefore || f.count(refill) != listsBefore+1 {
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
	if p.pending != "" || !strings.Contains(p.err, "другого скрипта") {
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
	os.WriteFile(filepath.Join(rootDir, "etc/ufw/user.rules"), []byte("### tuple ### allow tcp 8443 0.0.0.0/0 any 0.0.0.0/0 in\n### tuple ### allow udp 53 0.0.0.0/0 any 0.0.0.0/0 in\n### tuple ### allow any 10000:10250 0.0.0.0/0 any 0.0.0.0/0 in\n"), 0o644)
	if got := listeningPorts(false); len(got) != 2 || !got[443] || !got[2222] {
		t.Fatalf("listening: %v", got)
	}
	if got := listeningPorts(true); len(got) != 4 || !got[8081] || !got[8082] {
		t.Fatalf("listening with loopback: %v", got)
	}
	if u := rangeList(ufwPorts()); u != "8443, 10000-10250" {
		t.Fatalf("ufw: %v", u)
	}
	p := newProtector(&Agent{})
	if open := rangeList(p.openPorts()); open != "80, 443, 2222, 8443, 10000-10250" {
		t.Fatalf("open ports: %s", open)
	}
	// a port that stopped listening stays for a day
	os.WriteFile(filepath.Join(rootDir, "proc/net/tcp"), []byte("header\n"), 0o644)
	if open := rangeList(p.openPorts()); !strings.Contains(open, "2222") {
		t.Fatalf("sticky port gone: %v", open)
	}
}

func TestRenderFlood(t *testing.T) {
	sp := testSpec()
	if conf := renderGuard(sp, []int{22}, []portRange{{443, 443}}); strings.Contains(conf, "chain early") || strings.Contains(conf, "c_udpflood") {
		t.Fatalf("flood rules without the feature:\n%s", conf)
	}
	sp.Features = append(sp.Features, nodeproto.FeatFlood)
	conf := renderGuard(sp, []int{22}, []portRange{{443, 443}})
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
		if err := os.WriteFile(out, []byte(renderGuard(sp, []int{22}, []portRange{{80, 80}, {443, 443}})), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// protectorAt is a protector over fake commands and a panel with one list.
func protectorAt(t *testing.T, lists map[string]nodeproto.ListBody) (*Agent, *fakeNode) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in nodeproto.ListRequest
		json.NewDecoder(r.Body).Decode(&in)
		b, ok := lists[in.ID]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(b)
	}))
	oldRoot, oldProc, oldRun, oldLook := rootDir, procRoot, runCmd, lookPath
	rootDir = t.TempDir()
	procRoot = rootDir + "/"
	f := &fakeNode{}
	runCmd = f.run
	lookPath = func(string) (string, bool) { return "/usr/sbin/x", true }
	t.Cleanup(func() {
		srv.Close()
		rootDir, procRoot, runCmd, lookPath = oldRoot, oldProc, oldRun, oldLook
	})
	return New(&Config{Panel: srv.URL, Token: "tok", Mode: "manage"}, slog.New(slog.NewTextHandler(io.Discard, nil))), f
}

func TestProtectorTimerAndRestart(t *testing.T) {
	a, f := protectorAt(t, map[string]nodeproto.ListBody{"gov": {ID: "gov", Version: "g1", V4: []string{"95.173.0.0/16"}}})
	p, ctx, sp := a.protect, context.Background(), testSpec()

	// The timer took the table off before the panel answered: the next good
	// sync must not call the protection applied.
	p.handle(ctx, sp)
	f.table = false
	p.confirm(ctx)
	p.handle(ctx, sp)
	if p.applied != "" || p.failed != "v1" || !strings.Contains(p.err, "сейф-таймером") {
		t.Fatalf("a table taken off counts as applied: %+v", p)
	}

	// The agent restarts between applying and the first good sync: it still
	// stops the timer.
	sp.Version = "v2"
	p.handle(ctx, sp)
	p = newProtector(a)
	if p.pending != "v2" {
		t.Fatalf("pending forgotten: %+v", p)
	}
	stops := f.count("systemctl stop mrsmith-guard-safety.timer")
	p.confirm(ctx)
	if p.applied != "v2" || p.pending != "" || f.count("systemctl stop mrsmith-guard-safety.timer") != stops+1 {
		t.Fatalf("confirm after a restart: %+v", p)
	}
	p.handle(ctx, sp)

	// nftables emptied by another program: put back once, then with a pause.
	f.table = false
	p.handle(ctx, sp)
	if !f.table || p.pending != "v2" {
		t.Fatalf("the table was not put back: %+v", p)
	}
	p.confirm(ctx)
	f.table = false
	loads := f.count("guard.nft")
	p.handle(ctx, sp)
	if f.table || f.count("guard.nft") != loads {
		t.Fatal("put back again at once")
	}
	p.goneAt = time.Now().Add(-time.Hour)
	p.handle(ctx, sp)
	if !f.table {
		t.Fatal("not put back later")
	}

	// nft does not answer: nothing is decided from that.
	p.confirm(ctx)
	f.failOn = "nft list tables"
	p.handle(ctx, sp)
	if p.applied != "v2" || !strings.Contains(p.err, "nft не отвечает") {
		t.Fatalf("nft silent: %+v", p)
	}
	f.failOn = ""
	p.handle(ctx, sp)
	if p.err != "" {
		t.Fatalf("the error stays: %q", p.err)
	}
}

func TestProtectorListRetry(t *testing.T) {
	a, f := protectorAt(t, map[string]nodeproto.ListBody{"gov": {ID: "gov", Version: "g1", V4: []string{"95.173.0.0/16"}}})
	p, ctx, sp := a.protect, context.Background(), testSpec()
	f.failOn = "add element inet mrsmith_guard bl_gov_4"
	p.handle(ctx, sp)
	if !f.table || p.pending != "v1" {
		t.Fatalf("a bad list cost the whole protection: %+v", p)
	}
	p.confirm(ctx)
	p.handle(ctx, sp)
	if p.applied != "v1" || !strings.Contains(p.err, "блок-лист gov") {
		t.Fatalf("a list that failed is not told about: %+v", p)
	}
	f.failOn = ""
	tries := f.count(refill)
	p.handle(ctx, sp)
	if f.count(refill) != tries {
		t.Fatal("tried again at once")
	}
	p.listsAt = time.Time{}
	p.handle(ctx, sp)
	if f.count(refill) != tries+1 || p.err != "" || p.lists["gov"] != "g1" {
		t.Fatalf("not loaded later: %+v", p)
	}

	// A code that is not one never becomes a path.
	bad := testSpec()
	bad.Version, bad.Lists = "v9", []nodeproto.GuardList{{ID: "../../x", Version: "1"}}
	p.handle(ctx, bad)
	if p.applied != "v1" || !strings.Contains(p.err, "неверный код списка") {
		t.Fatalf("bad list: %+v", p)
	}
}

func TestRestoreManyBans(t *testing.T) {
	a, _ := protectorAt(t, nil)
	var bans []nodeproto.GuardEntry
	for i := range 2500 {
		bans = append(bans, nodeproto.GuardEntry{IP: "9.9." + strconv.Itoa(i/250) + "." + strconv.Itoa(i%250), Until: time.Now().Add(time.Hour)})
	}
	bans = append(bans, nodeproto.GuardEntry{IP: "2a00::7", Until: time.Now().Add(time.Hour)}, nodeproto.GuardEntry{IP: "9.8.7.6", Until: time.Now().Add(time.Second)})
	got := a.protect.banScript(bans)
	if strings.Count(got, "add element inet mrsmith_guard ban4") != 3 || strings.Count(got, "timeout") != 2501 || !strings.Contains(got, "ban6 { 2a00::7 timeout") {
		t.Fatalf("the script:\n%.300s", got)
	}
}
