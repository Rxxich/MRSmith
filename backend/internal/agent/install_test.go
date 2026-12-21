package agent

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// fakeHost stands in for the commands and downloads of a Debian server.
type fakeHost struct {
	mu       sync.Mutex
	cmds     []string
	running  map[string]bool
	failOn   string
	docker   bool
	files    map[string][]byte
	installs int
}

func (h *fakeHost) run(_ context.Context, _ time.Duration, name string, args ...string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	line := name + " " + strings.Join(args, " ")
	h.cmds = append(h.cmds, line)
	if h.failOn != "" && strings.Contains(line, h.failOn) {
		return "boom output", errors.New(line + ": boom")
	}
	switch {
	case strings.HasSuffix(name, "xray") && len(args) == 1 && args[0] == "version":
		return "Xray 26.7.29 (Xray, Penetrates Everything.)", nil
	case name == "gpg" && args[0] != "--homedir":
		return "", errors.New("gpg without --homedir: the agent's home is read-only")
	case name == "gpg" && args[3] == "--show-keys":
		return "pub:-:4096:1:8D81803C0EBFCD88:1487788586:::-:::scESA::::::23::0:\nfpr:::::::::" + dockerKeyFP + ":\nsub:-:4096:1:7EA0A9C3F273FCD8::::::\nfpr:::::::::D3306A018370199E527AE7997EA0A9C3F273FCD8:\n", nil
	case name == "dpkg":
		return "amd64\n", nil
	case name == "apt-get" && len(args) > 0 && strings.Contains(line, "docker-ce"):
		h.docker = true
	case name == "docker" && len(args) > 1 && args[0] == "compose" && args[1] == "version":
		if !h.docker {
			return "", errors.New("no compose")
		}
	case name == "docker" && args[0] == "version":
		return "27.3.1\n", nil
	case name == "docker" && args[0] == "inspect":
		c := args[len(args)-1]
		if h.running[c] {
			return "running 0\n", nil
		}
		return "", errors.New("no such container")
	case name == "docker" && args[0] == "compose" && strings.Contains(line, "up -d"):
		for _, a := range args {
			if strings.HasSuffix(a, "nginx"+string(filepath.Separator)+"docker-compose.yml") || strings.HasSuffix(a, "nginx/docker-compose.yml") {
				h.running["remnanode-proxy"], h.running["webcache-proxy"] = true, true
			} else if strings.HasSuffix(a, "docker-compose.yml") {
				h.running["remnanode"], h.running["webcache"] = true, true
			}
		}
	}
	return "", nil
}

func (h *fakeHost) download(_ context.Context, url string, _ int64) ([]byte, error) {
	for k, v := range h.files {
		if strings.HasSuffix(url, k) {
			return v, nil
		}
	}
	return nil, errors.New("404 " + url)
}

func coreZip(t *testing.T) ([]byte, string) {
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	w, _ := zw.Create("xray")
	w.Write([]byte("#!/bin/true\n"))
	w2, _ := zw.Create("geoip.dat")
	w2.Write([]byte("x"))
	zw.Close()
	sum := sha256.Sum256(b.Bytes())
	return b.Bytes(), "MD5= 00\nSHA2-256= " + hex.EncodeToString(sum[:]) + "\n"
}

func templatesTarball(t *testing.T) []byte {
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	add := func(name, body string, typ byte) {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: typ, Linkname: "/etc/passwd"})
		tw.Write([]byte(body))
	}
	add("node-templates-main/", "", tar.TypeDir)
	add("node-templates-main/neon-site/", "", tar.TypeDir)
	add("node-templates-main/neon-site/index.html", "<h1>hi</h1>", tar.TypeReg)
	add("node-templates-main/neon-site/css/app.css", "body{}", tar.TypeReg)
	add("node-templates-main/neon-site/evil", "", tar.TypeSymlink)
	add("node-templates-main/neon-site/../../escape.txt", "x", tar.TypeReg)
	add("node-templates-main/other/index.html", "no", tar.TypeReg)
	tw.Close()
	gz.Close()
	return b.Bytes()
}

func setupInstall(t *testing.T) (*Agent, *fakeHost, nodeproto.InstallSpec) {
	t.Helper()
	chain, key, fp := testCert(t, "de.example.com")
	srv := fakePanel(t, map[string]nodeproto.CertBundle{"c1": {ID: "c1", Fingerprint: fp, Chain: chain, Key: key}})
	oldRoot, oldProc, oldRun, oldDL, oldLook, oldBusy, oldSettle := rootDir, procRoot, runCmd, download, lookPath, portBusy, settle
	rootDir = t.TempDir()
	procRoot = rootDir + "/"
	t.Cleanup(func() {
		rootDir, procRoot, runCmd, download, lookPath, portBusy, settle = oldRoot, oldProc, oldRun, oldDL, oldLook, oldBusy, oldSettle
	})
	os.MkdirAll(filepath.Join(rootDir, "etc"), 0o755)
	os.WriteFile(filepath.Join(rootDir, "etc/os-release"), []byte("PRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\nID=debian\nVERSION_CODENAME=trixie\n"), 0o644)
	zipData, dgst := coreZip(t)
	h := &fakeHost{running: map[string]bool{}, files: map[string][]byte{
		"/linux/debian/gpg":         []byte("-----BEGIN PGP PUBLIC KEY BLOCK-----"),
		"/releases/latest":          []byte(`{"tag_name":"v26.7.29"}`),
		"/Xray-linux-64.zip":        zipData,
		"/Xray-linux-arm64-v8a.zip": zipData,
		"/Xray-linux-64.zip.dgst":   []byte(dgst),
		"/tar.gz/refs/heads/main":   templatesTarball(t),
	}}
	runCmd, download, settle = h.run, h.download, time.Millisecond
	lookPath = func(name string) (string, bool) {
		if name == "docker" {
			return "/usr/bin/docker", h.docker
		}
		return "/usr/bin/" + name, name == "apt-get"
	}
	portBusy = func(int) bool { return false }
	a := New(&Config{Panel: srv.URL, Token: "tok", Mode: "manage"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	sp := nodeproto.InstallSpec{
		Domain: "de.example.com", CertID: "c1", SecretKey: "eyJub2RlQ2VydFBlbSI6Ik1JSUJ", Version: "latest", NodePort: 2222,
		Stub: nodeproto.StubStatic, Template: "neon-site", XHTTPPath: "/xh/", GRPCPath: "/gr",
		Core: true, Logs: true, LogDays: 7, Firewall: true, PanelIPs: []string{"203.0.113.10"},
	}
	return a, h, sp
}

func runInstall(t *testing.T, a *Agent, sp nodeproto.InstallSpec) (*nodeproto.JobState, error) {
	t.Helper()
	j := newJobs(true, time.Now, a.log)
	f := &jobFile{State: nodeproto.JobState{ID: strings.Repeat("a", 32), Kind: nodeproto.JobInstall, Status: nodeproto.JobRunning}}
	err := a.install(context.Background(), &sp, &stepper{j: j, f: f})
	return &f.State, err
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(rootDir, p))
	if err != nil {
		t.Fatalf("%s: %v", p, err)
	}
	return string(b)
}

func TestInstallRemnanode(t *testing.T) {
	a, h, sp := setupInstall(t)
	st, err := runInstall(t, a, sp)
	if err != nil {
		t.Fatalf("install: %v; steps %+v", err, st.Steps)
	}
	for _, s := range st.Steps {
		if s.Status != nodeproto.StepOK {
			t.Errorf("step %s: %s %s", s.Name, s.Status, s.Note)
		}
	}
	names := []string{}
	for _, s := range st.Steps {
		names = append(names, s.Name)
	}
	if strings.Join(names, ",") != "check,packages,docker,cert,core,logs,stub,nginx,node,firewall,finish" {
		t.Fatalf("steps: %v", names)
	}

	conf := read(t, "opt/remnanode/nginx/nginx.conf")
	for _, want := range []string{"server_name de.example.com;", "location ^~ /xh/ {", "location ^~ /gr {", "root /var/www/site;", "proxy_pass http://unix:/dev/shm/xrxh.socket;"} {
		if !strings.Contains(conf, want) {
			t.Errorf("nginx.conf lacks %q", want)
		}
	}
	nc := read(t, "opt/remnanode/nginx/docker-compose.yml")
	if !strings.Contains(nc, "container_name: remnanode-proxy") || !strings.Contains(nc, "/opt/remnanode/site:/var/www/site:ro") {
		t.Errorf("nginx compose:\n%s", nc)
	}
	node := read(t, "opt/remnanode/docker-compose.yml")
	for _, want := range []string{"image: remnawave/node:latest", "- NODE_PORT=2222", "- SECRET_KEY=" + sp.SecretKey,
		"/var/log/remnanode:/var/log/remnanode", "/var/lib/remnanode/xray:/usr/local/bin/xray", "cap_add:"} {
		if !strings.Contains(node, want) {
			t.Errorf("node compose lacks %q:\n%s", want, node)
		}
	}
	if fi, _ := os.Stat(filepath.Join(rootDir, "opt/remnanode/docker-compose.yml")); fi.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Errorf("node compose with the secret is %v", fi.Mode())
	}
	if !strings.Contains(read(t, "opt/remnanode/nginx/privkey.key"), "PRIVATE KEY") || read(t, "var/lib/remnanode/xray") == "" {
		t.Error("key or core missing")
	}
	if !strings.Contains(read(t, "etc/logrotate.d/remnanode"), "rotate 7") {
		t.Error("logrotate")
	}
	if read(t, "opt/remnanode/site/index.html") != "<h1>hi</h1>" || read(t, "opt/remnanode/site/robots.txt") == "" {
		t.Error("template not unpacked")
	}
	for _, bad := range []string{"opt/remnanode/site/evil", "opt/escape.txt", "escape.txt"} {
		if _, err := os.Lstat(filepath.Join(rootDir, bad)); err == nil {
			t.Errorf("%s was written", bad)
		}
	}
	if !strings.Contains(read(t, "etc/apt/sources.list.d/docker.list"), "https://download.docker.com/linux/debian trixie stable") {
		t.Error("docker repo")
	}
	if s := readNodeState(); s == nil || s.Base != "remnanode" || s.Domain != "de.example.com" || !s.Core {
		t.Errorf("state: %+v", s)
	}
	all := strings.Join(h.cmds, "\n")
	for _, want := range []string{"ufw allow 22/tcp", "ufw allow from 203.0.113.10 to any port 2222 proto tcp", "ufw --force enable", "docker exec remnanode-proxy nginx -t"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}
	if strings.Contains(all, "ufw allow 2222/tcp") {
		t.Error("node port opened to all despite panel IPs")
	}
	if remnanodeBase() != "remnanode" {
		t.Error("base")
	}

	// Installed by the agent: installing again is allowed.
	if _, err := runInstall(t, a, sp); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
}

func TestInstallStealthAndChecks(t *testing.T) {
	a, h, sp := setupInstall(t)
	sp.Stealth, sp.BaseName = true, "webcache"
	sp.Stub, sp.Template, sp.Service, sp.AppPort = nodeproto.StubApp, "", "memos", 9977
	sp.Core, sp.Logs, sp.Firewall = false, false, false
	if _, err := runInstall(t, a, sp); err != nil {
		t.Fatalf("stealth: %v", err)
	}
	node := read(t, "opt/webcache/docker-compose.yml")
	if !strings.Contains(node, "container_name: webcache") || !strings.Contains(node, "image: webcache:stable") || strings.Contains(node, "/usr/local/bin/xray") {
		t.Errorf("stealth compose:\n%s", node)
	}
	if !strings.Contains(read(t, "opt/webcache/nginx/nginx.conf"), "proxy_pass http://127.0.0.1:9977;") {
		t.Error("service stub location")
	}
	if !strings.Contains(read(t, "opt/memos/docker-compose.yml"), `"127.0.0.1:9977:5230"`) {
		t.Error("service compose")
	}
	all := strings.Join(h.cmds, "\n")
	if !strings.Contains(all, "docker pull remnawave/node:latest") || !strings.Contains(all, "docker tag remnawave/node:latest webcache:stable") {
		t.Errorf("image alias:\n%s", all)
	}

	// A remnanode-tools node is not overwritten.
	os.MkdirAll(filepath.Join(rootDir, "opt/remnanode"), 0o755)
	os.WriteFile(filepath.Join(rootDir, "opt/remnanode/docker-compose.yml"), []byte("x"), 0o600)
	sp2 := sp
	sp2.Stealth, sp2.BaseName = false, ""
	if _, err := runInstall(t, a, sp2); err == nil || !strings.Contains(err.Error(), "не агентом") {
		t.Fatalf("overwrote a foreign node: %v", err)
	}

	// A failing step stops the install and says why.
	h.failOn = "nginx -t"
	st, err := runInstall(t, a, sp)
	if err == nil {
		t.Fatal("nginx failure ignored")
	}
	var nginx nodeproto.JobStep
	for _, s := range st.Steps {
		if s.Name == "nginx" {
			nginx = s
		}
	}
	if nginx.Status != nodeproto.StepFail || !strings.Contains(nginx.Note, "nginx не принял конфиг") {
		t.Fatalf("nginx step: %+v", nginx)
	}

	for _, bad := range []func(*nodeproto.InstallSpec){
		func(s *nodeproto.InstallSpec) { s.Domain = "bad domain" },
		func(s *nodeproto.InstallSpec) { s.SecretKey = "short" },
		func(s *nodeproto.InstallSpec) { s.Version = "1.0; rm -rf /" },
		func(s *nodeproto.InstallSpec) { s.XHTTPPath = "no-slash" },
		func(s *nodeproto.InstallSpec) { s.BaseName = "Bad_Name" },
		func(s *nodeproto.InstallSpec) { s.Service = "unknown" },
		func(s *nodeproto.InstallSpec) { s.PanelIPs = []string{"not-an-ip"} },
	} {
		s := sp
		bad(&s)
		if checkSpec(&s) == nil {
			t.Errorf("accepted %+v", s)
		}
	}
}

func TestJobsRunOnceAndSurviveRestart(t *testing.T) {
	old := rootDir
	rootDir = t.TempDir()
	defer func() { rootDir = old }()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	block := make(chan struct{})
	runs := 0
	j := newJobs(true, time.Now, log)
	j.run = func(ctx context.Context, job nodeproto.Job, st *stepper) error {
		runs++
		st.plan([2]string{"a", "Шаг"})
		return st.do("a", func() (string, error) { <-block; return "готово", nil })
	}
	id := strings.Repeat("b", 32)
	j.take(context.Background(), &nodeproto.Job{ID: id, Kind: nodeproto.JobRestart})
	j.take(context.Background(), &nodeproto.Job{ID: id, Kind: nodeproto.JobRestart})
	time.Sleep(20 * time.Millisecond)
	if r := j.report(); r == nil || r.Status != nodeproto.JobRunning || len(r.Steps) != 1 || r.Steps[0].Status != nodeproto.StepRun {
		t.Fatalf("running: %+v", r)
	}
	// the agent restarts mid-job: the job has failed, it is not run again
	j2 := newJobs(true, time.Now, log)
	j2.run = j.run
	if r := j2.report(); r == nil || r.Status != nodeproto.JobFailed || !strings.Contains(r.Error, "перезапустился") {
		t.Fatalf("after restart: %+v", r)
	}
	j2.take(context.Background(), &nodeproto.Job{ID: id, Kind: nodeproto.JobRestart})
	close(block)
	time.Sleep(20 * time.Millisecond)
	if runs != 1 {
		t.Fatalf("ran %d times", runs)
	}
	r := j2.report()
	j2.sent(r)
	if j2.report() != nil || j2.busy() {
		t.Fatal("a delivered job is reported again")
	}

	// an observe-mode agent refuses jobs
	obs := newJobs(false, time.Now, log)
	obs.take(context.Background(), &nodeproto.Job{ID: strings.Repeat("c", 32), Kind: nodeproto.JobInstall})
	if r := obs.report(); r == nil || r.Status != nodeproto.JobFailed || !strings.Contains(r.Error, "наблюдать") {
		t.Fatalf("observe: %+v", r)
	}
}
