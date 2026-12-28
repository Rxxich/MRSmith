package agent

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// coreHost is a server with a node: its core is a file of the host, read when
// the container starts.
type coreHost struct {
	bin     string          // the mounted file; empty: the core of the image
	runs    string          // the version the container started with
	stopped bool            // the node runs, Xray in it does not
	refuses map[string]bool // versions that do not take the profile
	dead    map[string]bool // versions that take it and do not come up
	cmds    []string
	tried   string
	left    bool // the tried core still lies in the container
}

func (h *coreHost) onDisk(p string) string {
	b, _ := os.ReadFile(rooted(p))
	return strings.TrimSpace(string(b))
}

func (h *coreHost) run(_ context.Context, _ time.Duration, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	h.cmds = append(h.cmds, line)
	banner := func(v string) string {
		return "Xray " + v + " (Xray, Penetrates Everything.(Jolymmiles)) v" + v + " (go1.27.5 linux/amd64)\n"
	}
	switch {
	case len(args) == 1 && args[0] == "version":
		b, _ := os.ReadFile(name)
		return banner(string(b)), nil
	case name != "docker":
	case args[0] == "inspect" && strings.Contains(line, ".Mounts"):
		out := "running|0|2026-12-28T10:00:00Z|remnawave/node:latest|/var/log/remnanode>/var/log/remnanode"
		if h.bin != "" {
			out += "|" + h.bin + ">/usr/local/bin/xray"
		}
		return out + "\n", nil
	case args[0] == "inspect":
		return "running 0\n", nil
	case args[0] == "top":
		out := "PID COMMAND\n1 /package/admin/s6/command/s6-svscan -d4 -- /run/service\n77 node dist/src/main\n"
		if !h.stopped && !h.dead[h.runs] {
			out += "1498 /usr/local/bin/rw-core -config @rwint-abc:/internal/get-config?token=SECRETTOKEN -format json\n"
		}
		return out, nil
	case args[0] == "cp":
		b, _ := os.ReadFile(args[1])
		h.tried, h.left = string(b), true
	case args[0] == "exec" && strings.Contains(line, " rm -f "+innerCore):
		h.left = false
	case args[0] == "exec" && strings.Contains(line, innerCore+" run -test "):
		if h.refuses[h.tried] {
			out := banner(h.tried) + "A unified platform for anti-censorship.\nFailed to start: main: failed to load config files: [@rwint-abc:/internal/get-config?token=SECRETTOKEN] > infra/conf: failed to build outbound handler for protocol vless > the feature \"settings.vnext\" has been removed\n"
			return out, errors.New("docker exec -e: exit status 23: " + out)
		}
		return "Configuration OK.\n", nil
	case args[0] == "exec" && strings.HasSuffix(line, "xray version"):
		return banner(h.runs), nil
	case args[0] == "restart":
		h.runs = h.onDisk(h.bin)
	}
	return "", nil
}

func (h *coreHost) ran(sub string) bool { return strings.Contains(strings.Join(h.cmds, "\n"), sub) }

// quick is the settle of tests: waitRunning looks every settle and a second.
const quick = 10*time.Millisecond - time.Second

func setupCore(t *testing.T) (*Agent, *coreHost) {
	t.Helper()
	oldRoot, oldProc, oldRun, oldDL, oldSettle, oldWait, oldPoll := rootDir, procRoot, runCmd, download, settle, coreWait, corePoll
	t.Cleanup(func() {
		rootDir, procRoot, runCmd, download, settle, coreWait, corePoll = oldRoot, oldProc, oldRun, oldDL, oldSettle, oldWait, oldPoll
	})
	rootDir = t.TempDir()
	procRoot = rootDir + "/proc/"
	settle, coreWait, corePoll = quick, 200*time.Millisecond, 5*time.Millisecond
	h := &coreHost{bin: "/var/lib/remnanode/xray", runs: "26.11.10-1249", refuses: map[string]bool{}, dead: map[string]bool{}}
	for p, b := range map[string]string{
		"opt/remnanode/docker-compose.yml": "x", "var/lib/remnanode/xray": h.runs,
		"proc/1498/environ": "SECRET_KEY=topsecret\x00XRAY_CORE_VERSION=Xray 1\x00XRAY_JSON_STRICT=true\x00",
	} {
		f := filepath.Join(rootDir, p)
		os.MkdirAll(filepath.Dir(f), 0o755)
		os.WriteFile(f, []byte(b), 0o755)
	}
	runCmd = h.run
	download = func(_ context.Context, url string, _ int64) ([]byte, error) {
		if strings.HasSuffix(url, "/releases/latest") {
			return []byte(`{"tag_name":"v26.12.23-1733"}`), nil
		}
		// …/releases/download/v26.12.23-1733/Xray-linux-64.zip[.dgst]
		tag := filepath.Base(filepath.Dir(url))
		if tag == "v1.0.0" {
			return nil, errors.New("404 " + url)
		}
		var b bytes.Buffer
		zw := zip.NewWriter(&b)
		w, _ := zw.CreateHeader(&zip.FileHeader{Name: "xray"})
		io.WriteString(w, strings.TrimPrefix(tag, "v"))
		zw.Close()
		if strings.HasSuffix(url, ".dgst") {
			sum := sha256.Sum256(b.Bytes())
			return []byte("SHA2-256= " + hex.EncodeToString(sum[:]) + "\n"), nil
		}
		return b.Bytes(), nil
	}
	return New(&Config{Panel: "https://panel.example.com", Token: "tok", Mode: "manage"}, slog.New(slog.NewTextHandler(io.Discard, nil))), h
}

func runCore(a *Agent, tag string) (*nodeproto.JobState, error) {
	return runSysJob(a, nodeproto.Job{Kind: nodeproto.JobCore, Core: &nodeproto.CoreSpec{Tag: tag}})
}

func TestCoreUpdate(t *testing.T) {
	a, h := setupCore(t)
	st, err := runCore(a, "")
	if err != nil {
		t.Fatalf("update: %v; %+v", err, st.Steps)
	}
	for _, s := range st.Steps {
		if s.Status != nodeproto.StepOK {
			t.Errorf("step %s: %s %s", s.Name, s.Status, s.Note)
		}
	}
	if h.runs != "26.12.23-1733" || h.onDisk(h.bin+".prev") != "26.11.10-1249" || exists(rooted(h.bin+".new")) || h.left {
		t.Errorf("runs %q, before %q, left in the container: %v", h.runs, h.onDisk(h.bin+".prev"), h.left)
	}
	// Read as strictly as the node does, and without its secrets.
	if !h.ran("docker exec -e XRAY_JSON_STRICT=true remnanode "+innerCore+" run -test -config @rwint-abc:/internal/get-config?token=SECRETTOKEN -format json") || h.ran("topsecret") {
		t.Errorf("commands:\n%s", strings.Join(h.cmds, "\n"))
	}

	// The same release again: nothing is downloaded or restarted.
	h.cmds = nil
	if st, err = runCore(a, "v26.12.23-1733"); err != nil || h.ran("restart") || h.ran("docker cp") || !strings.Contains(stepOf(st, "core").Note, "уже стоит") {
		t.Errorf("same release: %v %+v", err, st.Steps)
	}

	// An older one, by its tag, while Xray waits for its profile.
	h.stopped = true
	if st, err = runCore(a, "v26.10.6-2241"); err != nil || h.runs != "26.10.6-2241" || stepOf(st, "test").Status != nodeproto.StepSkip {
		t.Errorf("older release: %v, runs %s, %+v", err, h.runs, st.Steps)
	}
}

func TestCoreRefused(t *testing.T) {
	a, h := setupCore(t)
	h.refuses["26.12.23-1733"] = true
	st, err := runCore(a, "")
	if err == nil || !strings.Contains(err.Error(), "settings.vnext") || !strings.Contains(err.Error(), "оставлено прежнее") {
		t.Fatalf("refused profile: %v", err)
	}
	if h.ran("restart") || h.onDisk(h.bin) != "26.11.10-1249" || h.left || exists(rooted(h.bin+".new")) {
		t.Errorf("the node was touched: %s", strings.Join(h.cmds, "\n"))
	}
	if raw := err.Error() + stepOf(st, "test").Note; strings.Contains(raw, "SECRETTOKEN") {
		t.Errorf("the token got out: %s", raw)
	}

	for tag, want := range map[string]string{"v1.0.0": "404", "../../x": "неверный тег"} {
		if _, err := runCore(a, tag); err == nil || !strings.Contains(err.Error(), want) || h.ran("restart") {
			t.Errorf("%s: %v", tag, err)
		}
	}
	h.bin = ""
	if _, err := runCore(a, ""); err == nil || !strings.Contains(err.Error(), "нет кастомного ядра") {
		t.Errorf("the core of the image: %v", err)
	}
}

func TestCorePutBack(t *testing.T) {
	a, h := setupCore(t)
	h.dead["26.12.23-1733"] = true
	st, err := runCore(a, "")
	if err == nil || !strings.Contains(err.Error(), "нода работает") {
		t.Fatalf("a core that does not start: %v", err)
	}
	if h.runs != "26.11.10-1249" || h.onDisk(h.bin) != "26.11.10-1249" || stepOf(st, "check").Status != nodeproto.StepFail || stepOf(st, "back").Status != nodeproto.StepOK {
		t.Errorf("runs %s: %+v", h.runs, st.Steps)
	}
	// It does not come up with the old one either: said plainly.
	h.dead["26.11.10-1249"] = true
	h.runs = "26.10.6-2241"
	os.WriteFile(rooted(h.bin), []byte("26.11.10-1249"), 0o755)
	if _, err = runCore(a, ""); err == nil || !strings.Contains(err.Error(), "не поднялась и с ним") {
		t.Errorf("both cores fail: %v", err)
	}
}

func TestCustomCoreStatus(t *testing.T) {
	_, h := setupCore(t)
	old := lookPath
	t.Cleanup(func() { lookPath = old })
	lookPath = func(name string) (string, bool) { return "/usr/bin/" + name, name == "docker" }
	if st := (&nodeWatch{}).status(context.Background()); !st.CustomCore || st.Core != h.runs || st.Setup != nil {
		t.Errorf("mounted core: %+v", st)
	}
	h.bin = ""
	if st := (&nodeWatch{}).status(context.Background()); st.CustomCore {
		t.Error("the core of the image taken for a mounted one")
	}
}

func TestInstallLegiz(t *testing.T) {
	a, h, sp := setupInstall(t)
	sp.Image, sp.Version, sp.Core = nodeproto.ImageLegiz, "v3.4.6-26.12.23-1733", false
	if _, err := runInstall(t, a, sp); err != nil {
		t.Fatalf("install: %v", err)
	}
	if node := read(t, "opt/remnanode/docker-compose.yml"); !strings.Contains(node, "image: ghcr.io/legiz-ru/remnanode-smux:v3.4.6-26.12.23-1733\n") || strings.Contains(node, "/usr/local/bin/xray") {
		t.Errorf("node compose:\n%s", node)
	}
	s := readNodeState()
	if s == nil || s.setup().Image != nodeproto.ImageLegiz || s.setup().Template != "neon-site" || s.setup().LogDays != 7 || s.setup().XHTTPPath != "/xh/" {
		t.Fatalf("state: %+v", s)
	}

	// Hidden, and updated: the same image is pulled again.
	sp.Stealth, sp.BaseName, sp.Version = true, "webcache", "latest"
	if _, err := runInstall(t, a, sp); err != nil {
		t.Fatalf("stealth: %v", err)
	}
	h.cmds = nil
	if _, err := runSysJob(a, nodeproto.Job{Kind: nodeproto.JobUpdate}); err != nil {
		t.Fatalf("update: %v", err)
	}
	if all := strings.Join(h.cmds, "\n"); !strings.Contains(all, "docker pull ghcr.io/legiz-ru/remnanode-smux:latest") || !strings.Contains(all, "docker tag ghcr.io/legiz-ru/remnanode-smux:latest webcache:stable") {
		t.Errorf("update:\n%s", all)
	}

	for _, bad := range []func(*nodeproto.InstallSpec){
		func(s *nodeproto.InstallSpec) { s.Image = "evil.example.com/x" },
		func(s *nodeproto.InstallSpec) { s.Core = true },
	} {
		s := sp
		if bad(&s); checkSpec(&s) == nil {
			t.Errorf("accepted %+v", s)
		}
	}
}
