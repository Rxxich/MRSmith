package agent

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// logsHost is a server with a node of the agent whose log folder holds files.
func logsHost(t *testing.T, conf string, files map[string]string) (*Agent, string) {
	t.Helper()
	oldRoot, oldRun, oldMax := rootDir, runCmd, logMax
	rootDir = t.TempDir()
	t.Cleanup(func() { rootDir, runCmd, logMax = oldRoot, oldRun, oldMax })
	a := New(&Config{Panel: "http://127.0.0.1:1", Token: "tok", Mode: nodeproto.ModeManage}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	st, _ := json.Marshal(nodeState{layout: newLayout("remnanode", false, "remnawave/node:latest"), Logs: true})
	dir := filepath.Join(rootDir, "var/log/remnanode")
	os.MkdirAll(dir, 0o755)
	if err := putFile(nodeStateFile, st, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := putFile("/etc/logrotate.d/remnanode", []byte(conf), 0o644); err != nil {
		t.Fatal(err)
	}
	yesterday := time.Now().Add(-20 * time.Hour)
	for name, text := range files {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(name, ".log") {
			os.Chtimes(p, yesterday, yesterday)
		}
	}
	return a, dir
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestLogrotateIsRenewed(t *testing.T) {
	const dir = "/var/log/remnanode"
	a, full := logsHost(t, oldLogrotateConf(dir, 30), map[string]string{
		"access.log": "a", "access.log-20261225": "b", "access.log-20261224.gz": "c", "other.txt": "d",
	})
	var cmds []string
	runCmd = func(_ context.Context, _ time.Duration, name string, args ...string) (string, error) {
		cmds = append(cmds, name+" "+filepath.Base(args[len(args)-1]))
		return "", nil
	}
	a.keepXrayLogs(context.Background())
	if got := read(t, "etc/logrotate.d/remnanode"); got != logrotateConf(dir, 30) || !strings.Contains(got, "maxage 30\n") || strings.Contains(got, "delaycompress") {
		t.Fatalf("config:\n%s", got)
	}
	if got := names(t, full); !slices.Equal(got, []string{"access.log", "access.log-2026122400.gz", "access.log-2026122500", "other.txt"}) {
		t.Fatalf("files %v", got)
	}
	if !slices.Equal(cmds, []string{"gzip access.log-2026122500", "logrotate remnanode"}) {
		t.Fatalf("commands %v", cmds)
	}
	cmds = nil
	a.keepXrayLogs(context.Background())
	if len(cmds) != 0 {
		t.Fatalf("called again within the hour: %v", cmds)
	}
	// Grown too big: no waiting for the hour.
	logMax = 0
	a.keepXrayLogs(context.Background())
	if !slices.Contains(cmds, "logrotate remnanode") {
		t.Fatalf("a big log: %v", cmds)
	}

	// A config changed by the admin is theirs.
	own := strings.Replace(oldLogrotateConf(dir, 30), "daily", "weekly", 1)
	a, _ = logsHost(t, own, map[string]string{"access.log": "a"})
	logMax = 0
	runCmd = func(context.Context, time.Duration, string, ...string) (string, error) {
		t.Error("a command for the admin's own config")
		return "", nil
	}
	a.keepXrayLogs(context.Background())
	if read(t, "etc/logrotate.d/remnanode") != own {
		t.Fatal("the admin's config was changed")
	}
}

func TestLogsOnDiskAreReported(t *testing.T) {
	const dir = "/var/log/remnanode"
	a, _ := logsHost(t, logrotateConf(dir, 14), map[string]string{"access.log": "12345", "access.log-2026122500.gz": "123", "notes.txt": "1"})
	st := a.xrayStatus()
	if st.LogBytes != 8 || st.LogDays != 14 || st.Rotate != "/etc/logrotate.d/remnanode" {
		t.Fatalf("%+v", st)
	}
	for conf, want := range map[string]string{
		"/var/log/remnanode/*.log {\n weekly\n}\n":        "/etc/logrotate.d/remnanode",
		"\"/var/log/*/access.log\" /x.log {\n daily\n}\n": "/etc/logrotate.d/remnanode",
		"# /var/log/remnanode/*.log\n/var/log/x.log {}\n": "",
	} {
		putFile("/etc/logrotate.d/remnanode", []byte(conf), 0o644)
		if f, days := findRotation(dir); f != want || days != 0 {
			t.Errorf("%q: %q, %d days", conf, f, days)
		}
	}
}

// The real logrotate, where there is one: files of the old settings, a turn,
// a second turn on the same day, and old logs going away.
func TestRealLogrotate(t *testing.T) {
	bin, err := exec.LookPath("logrotate")
	if err != nil || os.PathSeparator != '/' {
		t.Skip("no logrotate here")
	}
	const dir = "/var/log/remnanode"
	a, full := logsHost(t, oldLogrotateConf(dir, 7), map[string]string{
		"access.log": strings.Repeat("today\n", 1000), "error.log": "", "access.log-20261224": strings.Repeat("before\n", 1000),
	})
	tmp := t.TempDir()
	oldRun := runCmd
	runCmd = func(ctx context.Context, d time.Duration, name string, args ...string) (string, error) {
		if name == "logrotate" {
			conf, err := os.ReadFile(args[0])
			if err != nil {
				return "", err
			}
			text := strings.ReplaceAll(strings.ReplaceAll(string(conf), dir, full), "maxsize 500M", "maxsize 1k")
			p := filepath.Join(tmp, "conf")
			os.WriteFile(p, []byte(text), 0o644)
			args, name = []string{"-s", filepath.Join(tmp, "state"), p}, bin
		}
		out, err := oldRun(ctx, d, name, args...)
		if err != nil {
			t.Errorf("%s %v: %v %s", name, args, err, out)
		}
		return out, err
	}
	hour := time.Now().Format("2006010215")
	a.keepXrayLogs(context.Background())
	if h := time.Now().Format("2006010215"); h != hour {
		t.Skip("the hour turned over in the middle")
	}
	logMax = 1000
	got := names(t, full)
	if !slices.Contains(got, "access.log-"+hour+".gz") || slices.Contains(got, "access.log-"+hour) || slices.Contains(got, "access.log-20261224") {
		t.Fatalf("after a turn: %v", got)
	}
	f, err := os.Open(filepath.Join(full, "access.log-"+hour+".gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := io.ReadAll(gz); string(text) != strings.Repeat("today\n", 1000) {
		t.Fatalf("%d bytes in the archive", len(text))
	}
	if fi, _ := os.Stat(filepath.Join(full, "access.log")); fi.Size() != 0 {
		t.Fatalf("access.log still has %d bytes", fi.Size())
	}

	// An hour later the log is big again; an archive older than the days
	// kept goes away.
	os.Rename(filepath.Join(full, "access.log-"+hour+".gz"), filepath.Join(full, "access.log-2026010100.gz"))
	old := time.Now().Add(-8 * 24 * time.Hour)
	os.Chtimes(filepath.Join(full, "access.log-2026010100.gz"), old, old)
	os.WriteFile(filepath.Join(full, "access.log"), []byte(strings.Repeat("later\n", 1000)), 0o644)
	a.keepXrayLogs(context.Background())
	got = names(t, full)
	if !slices.Contains(got, "access.log-"+hour+".gz") || slices.Contains(got, "access.log-2026010100.gz") {
		t.Fatalf("after the second turn: %v", got)
	}
}
