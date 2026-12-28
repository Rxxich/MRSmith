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
	"slices"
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
	// ps are the containers of a node that was there: name → "state|folder|
	// project|service|files"; made keeps what compose can make again.
	ps, made map[string]string
	retagged []string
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
	case name == "docker" && args[0] == "ps":
		var out []string
		for n, v := range h.ps {
			out = append(out, n+"|"+v)
		}
		return strings.Join(out, "\n") + "\n", nil
	case name == "docker" && h.ps != nil && (args[0] == "stop" || args[0] == "start"):
		if _, dir, ok := strings.Cut(h.ps[args[1]], "|"); ok {
			h.ps[args[1]] = map[string]string{"stop": "exited", "start": "running"}[args[0]] + "|" + dir
			break
		}
		return "", errors.New("no such container " + args[1])
	case name == "docker" && args[0] == "rename":
		if _, there := h.ps[args[2]]; there || h.ps[args[1]] == "" {
			return "", errors.New("cannot rename " + line)
		}
		h.ps[args[2]] = h.ps[args[1]]
		delete(h.ps, args[1])
	case name == "docker" && args[0] == "inspect" && strings.Contains(line, "{{.Image}}"):
		return "sha256:old-" + args[len(args)-1] + "|remnawave/node:2.8.8\n", nil
	case name == "docker" && args[0] == "tag":
		h.retagged = append(h.retagged, args[1])
	case name == "docker" && args[0] == "compose" && args[1] == "-p":
		for n, v := range h.made {
			f := strings.Split(v, "|")
			if f[2] == args[2] && f[3] == args[len(args)-1] {
				h.ps[n] = v
			}
		}
	case name == "docker" && args[0] == "rm":
		c := args[len(args)-1]
		delete(h.ps, c)
		delete(h.running, c)
	case name == "docker" && args[0] == "inspect":
		c := args[len(args)-1]
		if h.running[c] {
			return "running 0\n", nil
		}
		return "", errors.New("no such container")
	case name == "docker" && args[0] == "compose" && strings.Contains(line, "up -d"):
		// compose takes any container with the labels of the project for its own
		project := filepath.Base(filepath.Dir(args[2]))
		for n, v := range h.ps {
			if strings.Split(v, "|")[2] == project {
				delete(h.ps, n)
			}
		}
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
	runCmd, download, settle = h.run, h.download, quick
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
	if !strings.Contains(read(t, "etc/logrotate.d/remnanode"), "maxage 7\n") {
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

	// A remnanode-tools node is not overwritten unasked.
	os.MkdirAll(filepath.Join(rootDir, "opt/remnanode"), 0o755)
	os.WriteFile(filepath.Join(rootDir, "opt/remnanode/docker-compose.yml"), []byte("x"), 0o600)
	sp2 := sp
	sp2.Stealth, sp2.BaseName = false, ""
	if _, err := runInstall(t, a, sp2); err == nil || !strings.Contains(err.Error(), "не агент") {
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

const oldNodeUp = "running|/opt/remnanode|remnanode|remnanode|/opt/remnanode/docker-compose.yml"

// setupOldNode is a server with a node made by hand: its containers run and
// hold the ports.
func setupOldNode(t *testing.T) (*Agent, *fakeHost, nodeproto.InstallSpec) {
	t.Helper()
	a, h, sp := setupInstall(t)
	h.docker = true
	h.ps = map[string]string{
		"remnanode":       oldNodeUp,
		"remnanode-proxy": "running||||", // docker run, no compose
		"other":           "running|/opt/other|other|other|/opt/other/docker-compose.yml",
	}
	h.made = map[string]string{"remnanode": oldNodeUp}
	put := func(p, body string) {
		os.MkdirAll(filepath.Dir(filepath.Join(rootDir, p)), 0o755)
		os.WriteFile(filepath.Join(rootDir, p), []byte(body), 0o600)
	}
	put("opt/remnanode/docker-compose.yml", "image: remnawave/node:2.8.8\n")
	put("opt/remnanode/web/nginx.conf", "mine")
	put("var/lib/remnanode/xray", "old core")
	portBusy = func(p int) bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return p == 443 && strings.HasPrefix(h.ps["remnanode"], "running")
	}
	return a, h, sp
}

func stepOf(st *nodeproto.JobState, name string) nodeproto.JobStep {
	for _, s := range st.Steps {
		if s.Name == name {
			return s
		}
	}
	return nodeproto.JobStep{}
}

func TestInstallReplacesOldNode(t *testing.T) {
	a, h, sp := setupOldNode(t)
	if _, err := runInstall(t, a, sp); err == nil || !strings.Contains(err.Error(), "Заменить её") {
		t.Fatalf("replaced unasked: %v", err)
	}
	if h.ps["remnanode"] != oldNodeUp {
		t.Fatal("the old node was touched")
	}
	sp.Replace = true
	st, err := runInstall(t, a, sp)
	if err != nil {
		t.Fatalf("replace: %v %+v", err, st.Steps)
	}
	if len(h.ps) != 1 || h.ps["other"] == "" {
		t.Errorf("containers left: %v", h.ps)
	}
	if !strings.Contains(read(t, "opt/remnanode/docker-compose.yml"), "remnawave/node:latest") || exists(rooted("/opt/remnanode/web")) {
		t.Error("the new node is not in place")
	}
	copies, _ := filepath.Glob(rooted("/opt/remnanode.old-*/docker-compose.yml"))
	if len(copies) != 1 || !strings.Contains(stepOf(st, "old").Note, "/opt/remnanode.old-") {
		t.Errorf("copy: %v, note %q", copies, stepOf(st, "old").Note)
	}
	// the images come before the old node stops
	all := strings.Join(h.cmds, "\n")
	if strings.Index(all, "docker pull remnawave/node:latest") > strings.Index(all, "docker stop") {
		t.Error("stopped before the pull")
	}
	if s := readNodeState(); s == nil || s.Base != "remnanode" {
		t.Errorf("state: %+v", s)
	}

	// the agent's own node under another name goes without asking (its copy is
	// named by the second: the one above must not be in the way)
	os.RemoveAll(filepath.Dir(copies[0]))
	h.ps = map[string]string{"remnanode": oldNodeUp, "remnanode-proxy": "running|/opt/remnanode/nginx|nginx|nginx|/opt/remnanode/nginx/docker-compose.yml"}
	sp.Replace, sp.Stealth, sp.BaseName = false, true, "webcache"
	if st, err := runInstall(t, a, sp); err != nil || stepOf(st, "old").Status != nodeproto.StepOK {
		t.Fatalf("another name: %v %+v", err, st.Steps)
	}
	if exists(rooted("/opt/remnanode")) || len(h.ps) != 0 || readNodeState().Base != "webcache" {
		t.Errorf("the node under the old name is still there: %v", h.ps)
	}
}

func TestInstallPutsOldNodeBack(t *testing.T) {
	for _, fail := range []string{"docker pull remnawave/node", "docker rename remnanode-proxy ", "nginx -t", "remnanode/docker-compose.yml up -d", "ufw --force"} {
		t.Run(fail, func(t *testing.T) {
			a, h, sp := setupOldNode(t)
			sp.Replace = true
			h.failOn = fail
			if fail == "remnanode/docker-compose.yml up -d" {
				h.failOn = filepath.Join("remnanode", "docker-compose.yml") + " up -d --force-recreate"
			}
			st, err := runInstall(t, a, sp)
			if err == nil {
				t.Fatal("the failure is lost")
			}
			if fail != "docker pull remnawave/node" && !strings.Contains(err.Error(), "Прежняя нода возвращена") {
				t.Errorf("error: %v; %+v", err, st.Steps)
			}
			if len(h.ps) != 3 || h.ps["remnanode"] != oldNodeUp || h.ps["remnanode-proxy"] != "running||||" {
				t.Errorf("containers: %v", h.ps)
			}
			if !strings.HasPrefix(fail, "docker") && (len(h.retagged) != 1 || h.retagged[0] != "sha256:old-remnanode") {
				t.Errorf("not the same image: %v", h.retagged)
			}
			if h.running["remnanode"] || h.running["remnanode-proxy"] {
				t.Error("containers of the new node are left")
			}
			if read(t, "opt/remnanode/docker-compose.yml") != "image: remnawave/node:2.8.8\n" || read(t, "opt/remnanode/web/nginx.conf") != "mine" {
				t.Error("files not back")
			}
			if read(t, "var/lib/remnanode/xray") != "old core" {
				t.Error("core not back")
			}
			if copies, _ := filepath.Glob(rooted("/opt/*.old-*")); len(copies) > 0 {
				t.Errorf("left: %v", copies)
			}
			if readNodeState() != nil {
				t.Error("the old node passes for the agent's")
			}
		})
	}
}

func TestInstallPortTaken(t *testing.T) {
	a, h, sp := setupOldNode(t)
	sp.Replace = true
	portBusy = func(p int) bool { return p == 443 } // held by something else
	run := runCmd
	runCmd = func(ctx context.Context, d time.Duration, name string, args ...string) (string, error) {
		if name == "ss" {
			return `LISTEN 0 511 0.0.0.0:443 0.0.0.0:* users:(("caddy",pid=7,fd=6))`, nil
		}
		return run(ctx, d, name, args...)
	}
	if _, err := runInstall(t, a, sp); err == nil || !strings.Contains(err.Error(), "порт 443 занят программой caddy") {
		t.Fatalf("port: %v", err)
	}
	if h.ps["remnanode"] != oldNodeUp {
		t.Errorf("the old node is not back: %v", h.ps)
	}

	// made from a file that is gone: it could not be put back
	h.ps["remnanode-proxy"] = "running|/data/7|web|web|/data/7/docker-compose.yml"
	h.cmds = nil
	if _, err := runInstall(t, a, sp); err == nil || !strings.Contains(err.Error(), "docker rm -f remnanode-proxy") {
		t.Fatalf("lost compose file: %v", err)
	}
	if strings.Contains(strings.Join(h.cmds, "\n"), "docker stop") {
		t.Error("stopped a node that cannot be put back")
	}
}

// systemd listens for sshd on the ports of ssh.socket: the firewall must
// not close them.
func TestSSHPortsOfSocket(t *testing.T) {
	old := runCmd
	t.Cleanup(func() { runCmd = old })
	active := true
	runCmd = func(_ context.Context, _ time.Duration, name string, args ...string) (string, error) {
		switch {
		case name == "sshd":
			return "port 22\npermitrootlogin yes\n", nil
		case name == "ss":
			return `LISTEN 0 4096 0.0.0.0:2222 0.0.0.0:* users:(("systemd",pid=1,fd=60))`, nil
		case name == "systemctl" && args[0] == "is-active":
			if !active {
				return "", errors.New("exit status 3")
			}
		case name == "systemctl" && args[0] == "show":
			return "0.0.0.0:2222 (Stream)\n[::]:2222 (Stream)\n", nil
		}
		return "", nil
	}
	if got := sshPorts(t.Context()); !slices.Equal(got, []int{22, 2222}) {
		t.Fatalf("socket: %v", got)
	}
	active = false
	if got := sshPorts(t.Context()); !slices.Equal(got, []int{22}) {
		t.Fatalf("socket off: %v", got)
	}
}

// An install that broke at the containers may be run again.
func TestInstallAgainAfterFailure(t *testing.T) {
	a, h, sp := setupInstall(t)
	h.failOn = filepath.Join("remnanode", "docker-compose.yml") + " up -d"
	if _, err := runInstall(t, a, sp); err == nil {
		t.Fatal("no failure")
	}
	h.failOn = ""
	if _, err := runInstall(t, a, sp); err != nil {
		t.Fatalf("second try: %v", err)
	}
}
