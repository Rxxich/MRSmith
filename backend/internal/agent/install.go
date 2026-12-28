package agent

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// The install follows the remnanode-tools wizard (modules/node.sh): the
// same folders, container names, nginx and compose files, so a node set up
// by the agent looks like one set up by the script.

const (
	dockerKeyFP    = "9DC858229FC7DD38854AE2D88D81803C0EBFCD88"
	nodeStateFile  = "/etc/mrsmith-agent/node.json"
	containerLogs  = "/var/log/remnanode"
	maxDownload    = 200 << 20
	aptLockTimeout = "DPkg::Lock::Timeout=180"
)

// settle is a pause for containers to start; tests shorten it.
var settle = 2 * time.Second

// runWait is how long a new container may take to run without restarting.
var runWait = 30 * time.Second

var aptOpts = []string{"-y", "-qq", "-o", aptLockTimeout, "-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold"}

// layout is where everything of a node lives.
type layout struct {
	Base      string `json:"base"`
	NodeDir   string `json:"nodeDir"`
	NginxDir  string `json:"nginxDir"`
	SiteDir   string `json:"siteDir"`
	AcmeDir   string `json:"acmeDir"`
	CoreDir   string `json:"coreDir"`
	CoreBin   string `json:"coreBin"`
	LogDir    string `json:"logDir"`
	NodeName  string `json:"nodeName"`
	NginxName string `json:"nginxName"`
	Image     string `json:"image"`
}

// newLayout is a node made of an image ("remnawave/node:latest").
func newLayout(base string, stealth bool, image string) layout {
	if base == "" {
		base = "remnanode"
	}
	l := layout{
		Base: base, NodeDir: "/opt/" + base, CoreDir: "/var/lib/" + base, LogDir: "/var/log/" + base,
		NodeName: base, NginxName: base + "-proxy",
	}
	l.NginxDir, l.SiteDir, l.AcmeDir = l.NodeDir+"/nginx", l.NodeDir+"/site", l.NodeDir+"/acme"
	l.CoreBin = l.CoreDir + "/xray"
	l.Image = image
	if stealth {
		l.CoreBin = l.CoreDir + "/" + base
		l.Image = base + ":stable"
	}
	return l
}

// nodeState is what the agent remembers about a node it installed.
type nodeState struct {
	layout
	Domain      string    `json:"domain"`
	ImageKind   string    `json:"imageKind,omitempty"` // InstallSpec.Image
	Version     string    `json:"version"`
	Digest      string    `json:"digest,omitempty"` // of the image in stealth mode, see pullHidden
	Stealth     bool      `json:"stealth,omitempty"`
	Core        bool      `json:"core,omitempty"`
	Logs        bool      `json:"logs,omitempty"`
	LogDays     int       `json:"logDays,omitempty"`
	Firewall    bool      `json:"firewall,omitempty"`
	NodePort    int       `json:"nodePort"`
	XHTTPPath   string    `json:"xhttpPath"`
	GRPCPath    string    `json:"grpcPath"`
	Stub        string    `json:"stub"`
	Template    string    `json:"template,omitempty"`
	Uniquify    bool      `json:"uniquify,omitempty"`
	Service     string    `json:"service,omitempty"`
	AppPort     int       `json:"appPort,omitempty"`
	InstalledAt time.Time `json:"installedAt"`
}

// source is the image the node was made of, with its tag.
func (s *nodeState) source() string { return nodeproto.NodeImageOf(s.ImageKind) + ":" + s.Version }

func (s *nodeState) setup() *nodeproto.RemnanodeSetup {
	return &nodeproto.RemnanodeSetup{
		Image: s.ImageKind, Version: s.Version, NodePort: s.NodePort, Stub: s.Stub, Template: s.Template, Uniquify: s.Uniquify, Service: s.Service, AppPort: s.AppPort,
		XHTTPPath: s.XHTTPPath, GRPCPath: s.GRPCPath, Core: s.Core, Logs: s.Logs, LogDays: s.LogDays, Firewall: s.Firewall,
	}
}

func readNodeState() *nodeState {
	raw, err := os.ReadFile(rooted(nodeStateFile))
	if err != nil {
		return nil
	}
	var s nodeState
	if json.Unmarshal(raw, &s) != nil || !nodeproto.BaseNameRe.MatchString(s.Base) || nodeproto.NodeImageOf(s.ImageKind) == "" {
		return nil
	}
	return &s
}

// checkSpec repeats the panel's checks: the agent trusts no input.
func checkSpec(sp *nodeproto.InstallSpec) error {
	switch {
	case sp == nil:
		return errors.New("нет параметров установки")
	case !nodeproto.DomainRe.MatchString(sp.Domain):
		return errors.New("неверный домен")
	case !nodeproto.ValidSecret(sp.SecretKey):
		return errors.New("нет SECRET_KEY: задайте его в «Настройках», вкладка «Ноды»")
	case nodeproto.NodeImageOf(sp.Image) == "":
		return errors.New("неизвестный образ ноды")
	case !nodeproto.VersionRe.MatchString(sp.Version):
		return errors.New("неверная версия образа")
	case sp.Core && sp.Image == nodeproto.ImageLegiz:
		return errors.New("в образе legiz уже есть кастомное ядро")
	case sp.NodePort < 1 || sp.NodePort > 65535:
		return errors.New("неверный порт ноды")
	case sp.Stealth && !nodeproto.BaseNameRe.MatchString(sp.BaseName):
		return errors.New("неверное базовое имя")
	case !nodeproto.URLPathRe.MatchString(sp.XHTTPPath) || !nodeproto.URLPathRe.MatchString(sp.GRPCPath):
		return errors.New("неверный путь XHTTP или gRPC")
	case sp.Core && sp.CoreTag != "" && !nodeproto.CoreTagRe.MatchString(sp.CoreTag):
		return errors.New("неверный тег ядра")
	}
	switch sp.Stub {
	case nodeproto.StubNone:
	case nodeproto.StubStatic:
		if !nodeproto.TemplateRe.MatchString(sp.Template) {
			return errors.New("не выбран шаблон заглушки")
		}
	case nodeproto.StubApp:
		if _, ok := nodeproto.FindService(sp.Service); !ok {
			return errors.New("неизвестный сервис заглушки")
		}
		if sp.AppPort < 1 || sp.AppPort > 65535 || sp.AppPort == sp.NodePort || sp.AppPort == 80 || sp.AppPort == 443 {
			return errors.New("неверный порт сервиса заглушки")
		}
	default:
		return errors.New("неизвестный тип заглушки")
	}
	for _, ip := range sp.PanelIPs {
		if _, err := netipPrefix(ip); err != nil {
			return fmt.Errorf("IP панели %q: не адрес и не сеть", ip)
		}
	}
	if sp.Logs && (sp.LogDays < 1 || sp.LogDays > 3650) {
		return errors.New("срок хранения логов: от 1 до 3650 дней")
	}
	return nil
}

func netipPrefix(v string) (string, error) {
	if ip := net.ParseIP(v); ip != nil {
		return ip.String(), nil
	}
	_, n, err := net.ParseCIDR(v)
	if err != nil {
		return "", err
	}
	return n.String(), nil
}

// install sets up Remnanode the way remnanode-tools does.
func (a *Agent) install(ctx context.Context, sp *nodeproto.InstallSpec, st *stepper) error {
	if err := checkSpec(sp); err != nil {
		return err
	}
	base := "remnanode"
	if sp.Stealth {
		base = sp.BaseName
	}
	l := newLayout(base, sp.Stealth, nodeproto.NodeImageOf(sp.Image)+":"+sp.Version)
	_, hasCS := lookPath("cscli")
	old := findOldNode(ctx, l)
	steps := [][2]string{
		{"check", "Проверка сервера"},
		{"packages", "Пакеты: curl, gnupg, logrotate" + map[bool]string{true: ", ufw", false: ""}[sp.Firewall]},
		{"docker", "Docker и docker compose"},
	}
	if old != nil {
		steps = append(steps, [2]string{"old", "Прежняя нода: остановка, папка — в копию"})
	}
	steps = append(steps, [2]string{"cert", "Сертификат " + sp.Domain})
	if sp.Core {
		steps = append(steps, [2]string{"core", "Ядро Xray (" + nodeproto.CoreRepo + ")"})
	}
	if sp.Logs {
		steps = append(steps, [2]string{"logs", "Логи Xray и logrotate"})
	}
	switch sp.Stub {
	case nodeproto.StubStatic:
		steps = append(steps, [2]string{"stub", "Заглушка: шаблон " + sp.Template})
	case nodeproto.StubApp:
		steps = append(steps, [2]string{"stub", "Заглушка: сервис " + sp.Service})
	}
	steps = append(steps, [2]string{"nginx", "nginx (" + l.NginxName + ")"}, [2]string{"node", "Remnanode (" + l.Image + ")"})
	if sp.Firewall {
		steps = append(steps, [2]string{"firewall", "Firewall (ufw)"})
	}
	if hasCS {
		steps = append(steps, [2]string{"crowdsec", "CrowdSec: логи nginx"})
	}
	steps = append(steps, [2]string{"finish", "Проверка ноды"})
	st.plan(steps...)

	if err := st.do("check", func() (string, error) { return a.installCheck(ctx, sp, l, old) }); err != nil {
		return err
	}
	if err := st.do("packages", func() (string, error) {
		if _, err := runCmd(ctx, 5*time.Minute, "apt-get", append(aptOpts, "update")...); err != nil {
			return "", err
		}
		pkgs := []string{"ca-certificates", "curl", "gnupg", "logrotate", "iproute2"}
		if sp.Firewall {
			pkgs = append(pkgs, "ufw")
		}
		_, err := runCmd(ctx, 10*time.Minute, "apt-get", append(append(aptOpts, "install", "--no-install-recommends"), pkgs...)...)
		return "", err
	}); err != nil {
		return err
	}
	if err := st.do("docker", func() (string, error) { return installDocker(ctx) }); err != nil {
		return err
	}
	if old == nil {
		return a.installNode(ctx, sp, l, nil, hasCS, st)
	}
	err := st.do("old", func() (string, error) { return old.putAside(ctx, sp, l) })
	if err == nil {
		err = a.installNode(ctx, sp, l, old, hasCS, st)
	}
	if err == nil || !old.started {
		return err
	}
	st.plan([2]string{"back", "Возврат прежней ноды"})
	if berr := st.do("back", func() (string, error) { return old.putBack(ctx, l) }); berr != nil {
		return fmt.Errorf("%w. Прежняя нода: %v", err, berr)
	}
	return fmt.Errorf("%w. Прежняя нода возвращена", err)
}

// installNode is the part of the install that takes the place of an old node.
func (a *Agent) installNode(ctx context.Context, sp *nodeproto.InstallSpec, l layout, old *oldNode, hasCS bool, st *stepper) error {
	if err := st.do("cert", func() (string, error) { return a.nodeCert(ctx, sp, l) }); err != nil {
		return err
	}
	if sp.Core {
		if err := st.do("core", func() (string, error) { return installCore(ctx, sp.CoreTag, l.CoreBin) }); err != nil {
			return err
		}
		if old != nil {
			old.core = l.CoreBin
		}
	}
	if sp.Logs {
		if err := st.do("logs", func() (string, error) { return setupLogs(l, sp.LogDays) }); err != nil {
			return err
		}
	}
	if sp.Stub != nodeproto.StubNone {
		if err := st.do("stub", func() (string, error) { return deployStub(ctx, sp, l) }); err != nil {
			return err
		}
	}
	if err := st.do("nginx", func() (string, error) { return deployNginx(ctx, sp, l) }); err != nil {
		return err
	}
	if err := st.do("node", func() (string, error) {
		// Written before the containers start: after a failure the agent still
		// knows this node as its own and may install it again.
		if err := saveNodeState(sp, l); err != nil {
			return "", err
		}
		return deployNode(ctx, sp, l)
	}); err != nil {
		return err
	}
	if sp.Firewall {
		if err := st.do("firewall", func() (string, error) { return setupFirewall(ctx, sp) }); err != nil {
			return err
		}
	}
	if hasCS {
		// As in the script: CrowdSec is a bonus, its failure is not the install's.
		_ = st.do("crowdsec", func() (string, error) { return crowdsecNginx(ctx, sp, l) })
	}
	return st.do("finish", func() (string, error) {
		note, err := waitRunning(ctx, l.NodeName, 30*time.Second)
		if err == nil && old != nil {
			old.drop(ctx)
		}
		return note, err
	})
}

func saveNodeState(sp *nodeproto.InstallSpec, l layout) error {
	raw, err := json.MarshalIndent(nodeState{
		layout: l, Domain: sp.Domain, ImageKind: sp.Image, Version: sp.Version, Stealth: sp.Stealth, Core: sp.Core, Logs: sp.Logs, LogDays: sp.LogDays,
		Firewall: sp.Firewall, NodePort: sp.NodePort, XHTTPPath: sp.XHTTPPath, GRPCPath: sp.GRPCPath,
		Stub: sp.Stub, Template: sp.Template, Uniquify: sp.Uniquify, Service: sp.Service, AppPort: sp.AppPort, InstalledAt: time.Now().UTC(),
	}, "", "  ")
	if err != nil {
		return err
	}
	return putFile(nodeStateFile, raw, 0o600)
}

var lookPath = func(name string) (string, bool) {
	p, err := exec.LookPath(name)
	return p, err == nil
}

// writeFile writes atomically under the agent's root.
func putFile(p string, data []byte, mode os.FileMode) error {
	full := rooted(p)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	tmp := full + ".mrsmith-tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return err
	}
	return os.Rename(tmp, full)
}

func (a *Agent) installCheck(ctx context.Context, sp *nodeproto.InstallSpec, l layout, old *oldNode) (string, error) {
	if os.Geteuid() != 0 && rootDir == "/" {
		return "", errors.New("агент работает не от root")
	}
	osName := parseOSID(readProc("/etc/os-release"))
	if osName.id != "debian" && osName.id != "ubuntu" {
		return "", fmt.Errorf("нужен Debian или Ubuntu, здесь %q", osName.id)
	}
	if _, ok := lookPath("apt-get"); !ok {
		return "", errors.New("нет apt-get")
	}
	if old != nil {
		// A node the agent did not make goes only when the owner said so.
		if old.foreign && !sp.Replace {
			return "", fmt.Errorf("на сервере уже стоит Remnanode, её ставил не агент (%s). Чтобы поставить новую вместо неё, включите «Заменить её» в окне установки", old.title())
		}
		if err := old.check(); err != nil {
			return "", err
		}
		return osName.pretty, nil // the ports are looked at once it is stopped
	}
	// Ports nginx and the node need, unless our own containers hold them.
	var need []int
	if containerState(ctx, l.NginxName) != "running" {
		need = append(need, 80, 443)
	}
	if containerState(ctx, l.NodeName) != "running" {
		need = append(need, sp.NodePort)
	}
	if err := portsFree(ctx, need...); err != nil {
		return "", err
	}
	return osName.pretty, nil
}

type osID struct{ id, codename, pretty string }

func parseOSID(raw []byte) osID {
	var o osID
	for _, line := range strings.Split(string(raw), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		v = strings.Trim(v, `"'`)
		switch k {
		case "ID":
			o.id = v
		case "VERSION_CODENAME":
			o.codename = v
		case "PRETTY_NAME":
			o.pretty = v
		}
	}
	return o
}

var portBusy = func(port int) bool {
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		return true
	}
	ln.Close()
	return false
}

// containerState is the state of a container ("" when there is none).
func containerState(ctx context.Context, name string) string {
	out, err := runCmd(ctx, 15*time.Second, "docker", "inspect", "-f", "{{.State.Status}}", name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// installDocker adds the Docker repository with the key checked against
// its pinned fingerprint, then installs Docker and compose.
func installDocker(ctx context.Context) (string, error) {
	if _, ok := lookPath("docker"); ok {
		if _, err := runCmd(ctx, 30*time.Second, "docker", "compose", "version"); err == nil {
			v, _ := runCmd(ctx, 15*time.Second, "docker", "version", "--format", "{{.Server.Version}}")
			return "уже стоит " + strings.TrimSpace(v), nil
		}
	}
	o := parseOSID(readProc("/etc/os-release"))
	if o.codename == "" {
		return "", errors.New("не удалось узнать версию системы (VERSION_CODENAME)")
	}
	key, err := download(ctx, "https://download.docker.com/linux/"+o.id+"/gpg", 1<<20)
	if err != nil {
		return "", fmt.Errorf("ключ Docker недоступен: %v", err)
	}
	tmp, err := os.CreateTemp("", "docker-key-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	tmp.Write(key)
	tmp.Close()
	// The agent's home is read-only (ProtectHome): gpg gets a temporary one.
	home, err := os.MkdirTemp("", "gnupg-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(home)
	out, err := runCmd(ctx, 30*time.Second, "gpg", "--homedir", home, "--batch", "--show-keys", "--with-colons", tmp.Name())
	if err != nil {
		return "", err
	}
	if fp := primaryFingerprints(out); len(fp) != 1 || fp[0] != dockerKeyFP {
		return "", fmt.Errorf("ключ Docker не совпал с отпечатком %s", dockerKeyFP)
	}
	keyring := "/etc/apt/keyrings/docker.gpg"
	if err := os.MkdirAll(rooted("/etc/apt/keyrings"), 0o755); err != nil {
		return "", err
	}
	if _, err := runCmd(ctx, 30*time.Second, "gpg", "--homedir", home, "--batch", "--yes", "--dearmor", "-o", rooted(keyring), tmp.Name()); err != nil {
		return "", err
	}
	_ = os.Chmod(rooted(keyring), 0o644)
	arch, err := runCmd(ctx, 15*time.Second, "dpkg", "--print-architecture")
	if err != nil {
		return "", err
	}
	list := fmt.Sprintf("deb [arch=%s signed-by=%s] https://download.docker.com/linux/%s %s stable\n", strings.TrimSpace(arch), keyring, o.id, o.codename)
	if err := putFile("/etc/apt/sources.list.d/docker.list", []byte(list), 0o644); err != nil {
		return "", err
	}
	if _, err := runCmd(ctx, 5*time.Minute, "apt-get", append(aptOpts, "update")...); err != nil {
		return "", err
	}
	pkgs := []string{"docker-ce", "docker-ce-cli", "containerd.io", "docker-buildx-plugin", "docker-compose-plugin"}
	if _, err := runCmd(ctx, 15*time.Minute, "apt-get", append(append(aptOpts, "install"), pkgs...)...); err != nil {
		return "", err
	}
	if _, err := runCmd(ctx, time.Minute, "systemctl", "enable", "--now", "docker"); err != nil {
		return "", err
	}
	v, _ := runCmd(ctx, 15*time.Second, "docker", "version", "--format", "{{.Server.Version}}")
	return "установлен " + strings.TrimSpace(v), nil
}

// primaryFingerprints reads the primary key fingerprints from gpg --with-colons.
func primaryFingerprints(out string) []string {
	var fps []string
	primary := false
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, ":")
		switch {
		case len(f) > 0 && f[0] == "pub":
			primary = true
		case len(f) > 0 && f[0] == "sub":
			primary = false
		case len(f) > 9 && f[0] == "fpr" && primary:
			fps = append(fps, f[9])
			primary = false
		}
	}
	return fps
}

var httpDL = &http.Client{Timeout: 3 * time.Minute}

// download fetches a fixed https address with a size limit.
var download = func(ctx context.Context, url string, limit int64) ([]byte, error) {
	if !strings.HasPrefix(url, "https://") {
		return nil, errors.New("только https")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", lapiUserAgent)
	res, err := httpDL.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: ответ %d", url, res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s: файл больше %d МБ", url, limit>>20)
	}
	return b, nil
}

// nodeCert takes the certificate from the panel and checks it.
func (a *Agent) nodeCert(ctx context.Context, sp *nodeproto.InstallSpec, l layout) (string, error) {
	b, err := a.client.Cert(ctx, sp.CertID)
	if err != nil {
		return "", fmt.Errorf("панель не отдала сертификат: %v", err)
	}
	pair, err := tls.X509KeyPair([]byte(b.Chain), []byte(b.Key))
	if err != nil {
		return "", fmt.Errorf("ключ не подходит к сертификату: %v", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return "", err
	}
	if err := leaf.VerifyHostname(sp.Domain); err != nil {
		return "", fmt.Errorf("сертификат не на %s", sp.Domain)
	}
	for _, d := range []string{l.NginxDir, l.SiteDir, l.AcmeDir, l.CoreDir} {
		if err := os.MkdirAll(rooted(d), 0o755); err != nil {
			return "", err
		}
	}
	if err := putFile(l.NginxDir+"/fullchain.pem", []byte(b.Chain), 0o644); err != nil {
		return "", err
	}
	if err := putFile(l.NginxDir+"/privkey.key", []byte(b.Key), 0o600); err != nil {
		return "", err
	}
	return "до " + leaf.NotAfter.Format("02.01.2006"), nil
}

func coreAsset() string {
	if runtime.GOARCH == "arm64" {
		return "Xray-linux-arm64-v8a.zip"
	}
	return "Xray-linux-64.zip"
}

// latestCoreTag asks GitHub for the newest release of the core fork.
func latestCoreTag(ctx context.Context) (string, error) {
	raw, err := download(ctx, "https://api.github.com/repos/"+nodeproto.CoreRepo+"/releases/latest", 4<<20)
	if err != nil {
		return "", err
	}
	var r struct {
		Tag string `json:"tag_name"`
	}
	if json.Unmarshal(raw, &r) != nil || !nodeproto.CoreTagRe.MatchString(r.Tag) {
		return "", errors.New("GitHub не назвал последнюю версию ядра")
	}
	return r.Tag, nil
}

// installCore puts the core fork where the node container mounts it.
func installCore(ctx context.Context, tag, dst string) (string, error) {
	var err error
	if tag == "" {
		if tag, err = latestCoreTag(ctx); err != nil {
			return "", err
		}
	}
	ver, note, err := fetchCore(ctx, tag, dst)
	if err != nil {
		return "", err
	}
	return ver + note, putCore(dst)
}

// fetchCore downloads a release of the core fork, checks its SHA-256 against
// the release, tries it on this server and leaves it beside dst as .new.
func fetchCore(ctx context.Context, tag, dst string) (version, note string, err error) {
	base := "https://github.com/" + nodeproto.CoreRepo + "/releases/download/" + tag + "/" + coreAsset()
	zipData, err := download(ctx, base, maxDownload)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(zipData)
	if dgst, err := download(ctx, base+".dgst", 1<<20); err == nil {
		want := ""
		for _, line := range strings.Split(string(dgst), "\n") {
			if k, v, ok := strings.Cut(line, "="); ok && strings.EqualFold(strings.TrimSpace(k), "SHA2-256") {
				want = strings.ToLower(strings.TrimSpace(v))
				break
			}
		}
		if want == "" {
			note = ", без контрольной суммы в релизе"
		} else if want != hex.EncodeToString(sum[:]) {
			return "", "", errors.New("контрольная сумма ядра не совпала с релизом")
		}
	} else {
		note = ", без контрольной суммы в релизе"
	}
	zr, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil {
		return "", "", err
	}
	var bin []byte
	for _, f := range zr.File {
		if f.Name != "xray" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", "", err
		}
		bin, err = io.ReadAll(io.LimitReader(rc, maxDownload))
		rc.Close()
		if err != nil {
			return "", "", err
		}
	}
	if len(bin) == 0 {
		return "", "", errors.New("в архиве нет xray")
	}
	tmp := dst + ".new"
	if err := putFile(tmp, bin, 0o755); err != nil {
		return "", "", err
	}
	out, err := runCmd(ctx, 30*time.Second, rooted(tmp), "version")
	if err != nil {
		os.Remove(rooted(tmp))
		return "", "", errors.New("скачанное ядро не запускается на этом сервере")
	}
	version = tag
	if f := strings.Fields(out); len(f) > 1 {
		version = f[1]
	}
	return version, note, nil
}

func setupLogs(l layout, days int) (string, error) {
	if err := os.MkdirAll(rooted(l.LogDir), 0o755); err != nil {
		return "", err
	}
	if err := putFile("/etc/logrotate.d/"+l.Base, []byte(logrotateConf(l.LogDir, days)), 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s, хранить %d дн.", l.LogDir, days), nil
}

func deployStub(ctx context.Context, sp *nodeproto.InstallSpec, l layout) (string, error) {
	if sp.Stub == nodeproto.StubApp {
		svc, _ := nodeproto.FindService(sp.Service)
		compose := fmt.Sprintf(`services:
  %s:
    container_name: %s
    image: %s
    restart: unless-stopped
    ports:
      - "127.0.0.1:%d:%d"
`, svc.Name, svc.Name, svc.Image, sp.AppPort, svc.Port)
		file := "/opt/" + svc.Name + "/docker-compose.yml"
		if err := putFile(file, []byte(compose), 0o644); err != nil {
			return "", err
		}
		if _, err := runCmd(ctx, 10*time.Minute, "docker", "compose", "-f", rooted(file), "up", "-d"); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s на 127.0.0.1:%d", svc.Image, sp.AppPort), nil
	}
	url := "https://codeload.github.com/" + nodeproto.TemplateRepo + "/tar.gz/refs/heads/main"
	data, err := download(ctx, url, maxDownload)
	if err != nil {
		return "", fmt.Errorf("шаблоны недоступны: %v", err)
	}
	tmp, err := os.MkdirTemp(rooted(l.NodeDir), ".site-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	n, err := extractTemplate(data, sp.Template, tmp)
	if err != nil {
		return "", err
	}
	note := fmt.Sprintf("%d файлов", n)
	if sp.Uniquify {
		changed, err := uniquifySite(tmp)
		if err != nil {
			return "", fmt.Errorf("уникализация: %v", err)
		}
		note += fmt.Sprintf(", уникализирован (новых имён: %d)", changed)
	}
	if _, err := os.Stat(filepath.Join(tmp, "robots.txt")); err != nil {
		_ = os.WriteFile(filepath.Join(tmp, "robots.txt"), []byte("User-agent: *\nDisallow: /\n"), 0o644)
	}
	site := rooted(l.SiteDir)
	_ = os.RemoveAll(site)
	if err := os.Rename(tmp, site); err != nil {
		return "", err
	}
	_ = os.Chmod(site, 0o755)
	return note, nil
}

// extractTemplate unpacks one template folder of the repository tarball
// (<repo>-main/<name>/...) into dir; links and odd paths are skipped.
func extractTemplate(data []byte, name, dir string) (int, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return 0, err
	}
	tr := tar.NewReader(gz)
	n := 0
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return n, err
		}
		clean := path.Clean(h.Name)
		parts := strings.SplitN(clean, "/", 3)
		if len(parts) < 3 || parts[1] != name || strings.HasPrefix(clean, "/") || strings.Contains(clean, "..") {
			continue
		}
		rel := filepath.FromSlash(parts[2])
		dst := filepath.Join(dir, rel)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return n, err
			}
		case tar.TypeReg:
			if total += h.Size; total > maxDownload {
				return n, errors.New("шаблон слишком большой")
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return n, err
			}
			f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			if err != nil {
				return n, err
			}
			_, err = io.Copy(f, io.LimitReader(tr, h.Size))
			f.Close()
			if err != nil {
				return n, err
			}
			n++
		}
	}
	if n == 0 {
		return 0, fmt.Errorf("шаблона %s нет в репозитории", name)
	}
	return n, nil
}

// nginxConf is the nginx config of remnanode-tools.
func nginxConf(sp *nodeproto.InstallSpec) string {
	var root string
	switch sp.Stub {
	case nodeproto.StubApp:
		root = fmt.Sprintf(`    location / {
        limit_req zone=mrsmith_req burst=40 nodelay;
        proxy_pass http://127.0.0.1:%d;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $connection_upgrade;
    }`, sp.AppPort)
	case nodeproto.StubStatic:
		root = `    root /var/www/site;
    index index.html;

    location / {
        limit_req zone=mrsmith_req burst=40 nodelay;
        try_files $uri $uri/ $uri.html /index.html;
    }

    location = /robots.txt {
        try_files $uri =404;
        access_log off;
    }

    location ~* \.(?:css|js|mjs|png|jpe?g|gif|svg|webp|avif|ico|woff2?|ttf|eot|mp4|webm)$ {
        limit_req zone=mrsmith_req burst=40 nodelay;
        expires 7d;
        add_header Cache-Control "public, max-age=604800";
        try_files $uri =404;
    }`
	default:
		// "return" runs before limit_req: the answer goes through a named location.
		root = `    location / {
        limit_req zone=mrsmith_req burst=40 nodelay;
        try_files /.mrsmith-none @deny;
    }
    location @deny {
        return 401;
    }`
	}
	r := strings.NewReplacer("{DOMAIN}", sp.Domain, "{XHTTP}", sp.XHTTPPath, "{GRPC}", sp.GRPCPath, "{ROOT}", root)
	return r.Replace(`map $proxy_protocol_addr $client_addr {
    ""      $remote_addr;
    default $proxy_protocol_addr;
}
log_format main_real '$client_addr - $remote_user [$time_local] "$request" '
                     '$status $body_bytes_sent "$http_referer" '
                     '"$http_user_agent" "$http_x_forwarded_for"';

# MRSmith: a flood from one address gets 429 cheaply, and only one refused
# request in 256 reaches the log: CrowdSec still sees and bans the address,
# but does not drown in millions of lines.
limit_req_zone $binary_remote_addr zone=mrsmith_req:10m rate=20r/s;
limit_req_status 429;
limit_req_log_level info;
map "$status:$request_id" $mrsmith_log {
    "~^429:.*00$" 1;
    "~^429:"      0;
    default       1;
}

map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 80;
    server_name {DOMAIN};
    access_log /var/log/nginx/access.log main_real if=$mrsmith_log;

    location ^~ /.well-known/acme-challenge/ {
        root /var/www/acme;
        default_type text/plain;
    }
    location / {
        limit_req zone=mrsmith_req burst=40 nodelay;
        try_files /.mrsmith-none @https;
    }
    location @https {
        return 301 https://$host$request_uri;
    }
}

# MRSmith: request counters for the agent (the HTTP chart of the node).
server {
    listen unix:/dev/shm/mrsmith-nginx-status.sock;
    access_log off;
    location = /status {
        stub_status;
    }
}

server {
    listen unix:/dev/shm/nginx.sock ssl proxy_protocol;
    set_real_ip_from unix:;
    real_ip_header proxy_protocol;
    access_log /var/log/nginx/access.log main_real if=$mrsmith_log;
    server_name {DOMAIN};
    http2 on;

    ssl_certificate /etc/nginx/certs/fullchain.pem;
    ssl_certificate_key /etc/nginx/certs/privkey.key;

    location ^~ {XHTTP} {
        # VPN traffic: CrowdSec would only parse and drop these lines
        access_log off;
        client_max_body_size 0;

        proxy_buffering off;
        proxy_request_buffering off;

        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;

        proxy_set_header Host $host;
        proxy_http_version 1.1;
        proxy_set_header Connection "keep-alive";

        client_body_timeout 5m;
        proxy_read_timeout 315s;
        proxy_send_timeout 5m;
        proxy_pass http://unix:/dev/shm/xrxh.socket;
    }

    location ^~ {GRPC} {
        access_log off;
        client_max_body_size 0;

        client_body_timeout 5m;
        grpc_set_header X-Real-IP $proxy_protocol_addr;
        grpc_set_header X-Forwarded-For $proxy_protocol_addr;
        grpc_set_header Host $host;
        grpc_socket_keepalive on;
        grpc_read_timeout 315s;
        grpc_send_timeout 5m;

        grpc_pass grpc://unix:/dev/shm/grpc.socket;
    }

{ROOT}
}
`)
}

func nginxCompose(l layout) string {
	return fmt.Sprintf(`services:
  nginx:
    image: nginx:latest
    container_name: %s
    restart: always
    network_mode: host
    logging:
      driver: json-file
      options:
        max-size: "100m"
        max-file: "5"
    volumes:
      - ./nginx.conf:/etc/nginx/conf.d/default.conf:ro
      - ./fullchain.pem:/etc/nginx/certs/fullchain.pem:ro
      - ./privkey.key:/etc/nginx/certs/privkey.key:ro
      - %s:/var/www/site:ro
      - %s:/var/www/acme:ro
      - /dev/shm:/dev/shm:rw
    command: sh -c 'rm -f /dev/shm/nginx.sock && exec nginx -g "daemon off;"'
`, l.NginxName, l.SiteDir, l.AcmeDir)
}

func deployNginx(ctx context.Context, sp *nodeproto.InstallSpec, l layout) (string, error) {
	if err := putFile(l.NginxDir+"/nginx.conf", []byte(nginxConf(sp)), 0o644); err != nil {
		return "", err
	}
	if err := putFile(l.NginxDir+"/docker-compose.yml", []byte(nginxCompose(l)), 0o644); err != nil {
		return "", err
	}
	if _, err := runCmd(ctx, 10*time.Minute, "docker", "compose", "-f", rooted(l.NginxDir+"/docker-compose.yml"), "up", "-d", "--force-recreate"); err != nil {
		return "", err
	}
	time.Sleep(settle)
	if _, err := runCmd(ctx, 30*time.Second, "docker", "exec", l.NginxName, "nginx", "-t"); err != nil {
		return "", fmt.Errorf("nginx не принял конфиг: %v", err)
	}
	return "", nil
}

// nodeCompose is the compose file of the node, as remnanode-tools writes it.
func nodeCompose(sp *nodeproto.InstallSpec, l layout) string {
	vols := []string{
		l.NginxDir + "/fullchain.pem:/etc/nginx/certs/fullchain.pem:ro",
		l.NginxDir + "/privkey.key:/etc/nginx/certs/privkey.key:ro",
		"/dev/shm:/dev/shm:rw",
	}
	if sp.Logs {
		vols = append(vols, l.LogDir+":"+containerLogs)
	}
	if sp.Core {
		vols = append(vols, l.CoreBin+":/usr/local/bin/xray")
	}
	var b strings.Builder
	for _, v := range vols {
		b.WriteString("      - " + v + "\n")
	}
	return fmt.Sprintf(`services:
  %s:
    container_name: %s
    hostname: %s
    image: %s
    network_mode: host
    restart: always
    logging:
      driver: json-file
      options:
        max-size: "100m"
        max-file: "5"
    cap_add:
      - NET_ADMIN
    volumes:
%s    ulimits:
      nofile:
        soft: 1048576
        hard: 1048576
    environment:
      - NODE_PORT=%d
      - SECRET_KEY=%s
`, l.NodeName, l.NodeName, l.NodeName, l.Image, b.String(), sp.NodePort, sp.SecretKey)
}

func deployNode(ctx context.Context, sp *nodeproto.InstallSpec, l layout) (string, error) {
	file := l.NodeDir + "/docker-compose.yml"
	if err := putFile(file, []byte(nodeCompose(sp, l)), 0o600); err != nil {
		return "", err
	}
	if sp.Stealth {
		if err := pullHidden(ctx, nodeproto.NodeImageOf(sp.Image)+":"+sp.Version, l.Image); err != nil {
			return "", err
		}
	}
	if _, err := runCmd(ctx, 15*time.Minute, "docker", "compose", "-f", rooted(file), "up", "-d", "--force-recreate"); err != nil {
		return "", err
	}
	return l.NodeName, nil
}

// waitRunning waits until the container runs without restarting.
func waitRunning(ctx context.Context, name string, within time.Duration) (string, error) {
	deadline := time.Now().Add(within)
	stable := 0
	last := ""
	for time.Now().Before(deadline) {
		out, err := runCmd(ctx, 15*time.Second, "docker", "inspect", "-f", "{{.State.Status}} {{.RestartCount}}", name)
		cur := strings.TrimSpace(out)
		if err == nil && strings.HasPrefix(cur, "running ") && cur == last {
			if stable++; stable >= 2 {
				return "контейнер работает", nil
			}
		} else {
			stable = 0
		}
		last = cur
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(settle + time.Second):
		}
	}
	logs, _ := runCmd(ctx, 15*time.Second, "docker", "logs", "--tail", "15", name)
	return "", fmt.Errorf("%s не работает (%s): %s", name, last, tail(logs, 5))
}

// socketListen is a line of systemctl show: "[::]:22 (Stream)".
var socketListen = regexp.MustCompile(`(\d+) \(Stream\)`)

// sshPorts finds the ports sshd listens on (22 when nothing is found).
func sshPorts(ctx context.Context) []int {
	seen := map[int]bool{}
	if out, err := runCmd(ctx, 15*time.Second, "sshd", "-T"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if f := strings.Fields(line); len(f) == 2 && f[0] == "port" {
				if p, err := strconv.Atoi(f[1]); err == nil {
					seen[p] = true
				}
			}
		}
	}
	if out, err := runCmd(ctx, 15*time.Second, "ss", "-Hltnp"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			f := strings.Fields(line)
			if len(f) < 4 || !strings.Contains(line, `"sshd"`) {
				continue
			}
			if i := strings.LastIndex(f[3], ":"); i >= 0 {
				if p, err := strconv.Atoi(f[3][i+1:]); err == nil {
					seen[p] = true
				}
			}
		}
	}
	// With socket activation systemd listens, on ports of its own setting.
	if _, err := runCmd(ctx, 10*time.Second, "systemctl", "is-active", "--quiet", "ssh.socket"); err == nil {
		out, _ := runCmd(ctx, 10*time.Second, "systemctl", "show", "ssh.socket", "-p", "Listen", "--value")
		for _, m := range socketListen.FindAllStringSubmatch(out, -1) {
			if p, err := strconv.Atoi(m[1]); err == nil {
				seen[p] = true
			}
		}
	}
	if len(seen) == 0 {
		seen[22] = true
	}
	var out []int
	for p := range seen {
		out = append(out, p)
	}
	sortInts(out)
	return out
}

func sortInts(a []int) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j] < a[j-1]; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}

// setupFirewall opens SSH, 80 and 443, and the node port only to the panel.
func setupFirewall(ctx context.Context, sp *nodeproto.InstallSpec) (string, error) {
	ssh := sshPorts(ctx)
	rules := [][]string{}
	for _, p := range ssh {
		rules = append(rules, []string{"allow", fmt.Sprintf("%d/tcp", p)})
	}
	rules = append(rules, []string{"allow", "80/tcp"}, []string{"allow", "443/tcp"})
	if len(sp.PanelIPs) == 0 {
		rules = append(rules, []string{"allow", fmt.Sprintf("%d/tcp", sp.NodePort)})
	}
	for _, ip := range sp.PanelIPs {
		rules = append(rules, []string{"allow", "from", ip, "to", "any", "port", strconv.Itoa(sp.NodePort), "proto", "tcp"})
	}
	for _, r := range rules {
		if _, err := runCmd(ctx, 30*time.Second, "ufw", r...); err != nil {
			return "", err
		}
	}
	if _, err := runCmd(ctx, time.Minute, "ufw", "--force", "enable"); err != nil {
		return "", err
	}
	who := "всем"
	if len(sp.PanelIPs) > 0 {
		who = strings.Join(sp.PanelIPs, ", ")
	}
	return fmt.Sprintf("SSH %v, 80, 443; порт %d — %s", ssh, sp.NodePort, who), nil
}

// crowdsecNginx lets CrowdSec read the nginx container logs, with the
// transport paths whitelisted.
func crowdsecNginx(ctx context.Context, sp *nodeproto.InstallSpec, l layout) (string, error) {
	if _, err := runCmd(ctx, 3*time.Minute, "cscli", "collections", "install", "crowdsecurity/nginx"); err != nil {
		return "", err
	}
	acq := "/etc/crowdsec/acquis.d/nginx-docker.yaml"
	wl := "/etc/crowdsec/parsers/s02-enrich/local-app-paths-whitelist.yaml"
	if err := putFile(acq, fmt.Appendf(nil, "source: docker\ncontainer_name:\n  - %s\nlabels:\n  type: nginx\n", l.NginxName), 0o644); err != nil {
		return "", err
	}
	whitelist := fmt.Sprintf(`name: local/app-paths-whitelist
description: "Не считать запросы транспортных путей приложения"
whitelist:
  reason: "app transport path"
  expression:
    - evt.Meta.http_path startsWith '%s'
    - evt.Meta.http_path startsWith '%s'
`, sp.XHTTPPath, sp.GRPCPath)
	if err := putFile(wl, []byte(whitelist), 0o644); err != nil {
		return "", err
	}
	if _, err := runCmd(ctx, time.Minute, "crowdsec", "-t"); err != nil {
		os.Remove(rooted(acq))
		os.Remove(rooted(wl))
		return "", fmt.Errorf("конфиг CrowdSec не прошёл проверку, файлы убраны: %v", err)
	}
	_, _ = crowdsecFloodScenario(ctx)
	if _, err := runCmd(ctx, time.Minute, "systemctl", "reload", "crowdsec"); err != nil {
		_, _ = runCmd(ctx, time.Minute, "systemctl", "restart", "crowdsec")
	}
	return "CrowdSec читает логи " + l.NginxName, nil
}
