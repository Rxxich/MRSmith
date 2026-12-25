package agent

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// A certificate target is fixed here or in the local config: the panel
// only names one, it can never choose a path or a command.
type certTarget struct {
	nodeproto.Target
	dir      func(name string) string
	certFile string
	keyFile  string
	// inPlace rewrites the files instead of replacing them: a container
	// that mounts a single file keeps seeing the old one after a rename.
	inPlace bool
	reload  func(ctx context.Context) error
}

// CertTarget is a place for certificates set in agent.yaml.
type CertTarget struct {
	Name     string   `yaml:"name"`
	Title    string   `yaml:"title"`
	Dir      string   `yaml:"dir"`
	CertFile string   `yaml:"cert_file"`
	KeyFile  string   `yaml:"key_file"`
	Reload   []string `yaml:"reload"`
}

var (
	targetNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)
	certNameRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
	// rootDir lets tests put the files into a temp folder.
	rootDir = "/"
)

func rooted(p string) string { return filepath.Join(rootDir, p) }

func run(ctx context.Context, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var out limited
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := execute(cmd); err != nil {
		msg := strings.TrimSpace(out.String())
		if len(msg) > 300 {
			msg = msg[len(msg)-300:]
		}
		return fmt.Errorf("%s %s: %v %s", name, strings.Join(args, " "), err, msg)
	}
	return nil
}

// remnanodeBase is the folder of a node set up the remnanode-tools way:
// /opt/remnanode, or another name in "stealth" mode.
func remnanodeBase() string {
	if s := readNodeState(); s != nil {
		return s.Base // installed by the agent
	}
	base := "remnanode"
	if f, err := os.Open(rooted("/etc/remnanode-tools/config.env")); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if v, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "BASE_NAME="); ok {
				v = strings.Trim(v, `"'`)
				if targetNameRe.MatchString(v) {
					base = v
				}
			}
		}
		f.Close()
	}
	return base
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// targets lists where this node can put certificates.
func (a *Agent) targets() []certTarget {
	out := []certTarget{{
		Target:   nodeproto.Target{Name: "files", Title: "Только файлы", Path: "/etc/mrsmith-agent/certs/{name}/", Ready: true, Note: "fullchain.pem и privkey.pem, без перезагрузки служб"},
		dir:      func(name string) string { return rooted("/etc/mrsmith-agent/certs/" + name) },
		certFile: "fullchain.pem", keyFile: "privkey.pem",
	}}

	base := remnanodeBase()
	dir := "/opt/" + base + "/nginx"
	container := base + "-proxy"
	rn := certTarget{
		Target:   nodeproto.Target{Name: "remnanode", Title: "Remnanode (nginx)", Path: dir + "/"},
		dir:      func(string) string { return rooted(dir) },
		certFile: "fullchain.pem", keyFile: "privkey.key", inPlace: true,
		reload: func(ctx context.Context) error {
			if err := run(ctx, "docker", "exec", container, "nginx", "-t"); err != nil {
				return err
			}
			return run(ctx, "docker", "exec", container, "nginx", "-s", "reload")
		},
	}
	if exists(rooted(dir)) {
		rn.Ready, rn.Note = true, "fullchain.pem и privkey.key, затем nginx -s reload в контейнере "+container
	} else {
		rn.Note = "нет папки " + dir + ": нода Remnawave ещё не установлена"
	}
	out = append(out, rn)

	ng := certTarget{
		Target:   nodeproto.Target{Name: "nginx", Title: "nginx на сервере", Path: "/etc/nginx/ssl/{name}/"},
		dir:      func(name string) string { return rooted("/etc/nginx/ssl/" + name) },
		certFile: "fullchain.pem", keyFile: "privkey.pem",
		reload: func(ctx context.Context) error {
			if err := run(ctx, "nginx", "-t"); err != nil {
				return err
			}
			return run(ctx, "systemctl", "reload", "nginx")
		},
	}
	if _, err := exec.LookPath("nginx"); err == nil {
		ng.Ready, ng.Note = true, "затем nginx -t и systemctl reload nginx"
	} else {
		ng.Note = "nginx не установлен"
	}
	out = append(out, ng)

	for _, t := range a.cfg.CertTargets {
		t := t
		ct := certTarget{
			Target:   nodeproto.Target{Name: t.Name, Title: t.Title, Path: t.Dir + "/", Ready: true, Note: "из agent.yaml"},
			dir:      func(string) string { return rooted(t.Dir) },
			certFile: t.CertFile, keyFile: t.KeyFile,
		}
		if ct.Title == "" {
			ct.Title = t.Name
		}
		if len(t.Reload) > 0 {
			ct.reload = func(ctx context.Context) error { return run(ctx, t.Reload[0], t.Reload[1:]...) }
		}
		out = append(out, ct)
	}
	taken := map[string]bool{}
	for _, t := range out {
		taken[t.Name] = true
	}
	for _, t := range a.dockerTargets() {
		if !taken[t.Name] {
			out = append(out, t)
		}
	}
	return out
}

// checkTargets drops bad entries of agent.yaml with a clear reason.
func checkTargets(list []CertTarget) error {
	seen := map[string]bool{"files": true, "remnanode": true, "nginx": true}
	for _, t := range list {
		switch {
		case !targetNameRe.MatchString(t.Name):
			return fmt.Errorf("cert_targets: имя %q: латиница, цифры, - и _", t.Name)
		case seen[t.Name]:
			return fmt.Errorf("cert_targets: имя %q уже занято", t.Name)
		case !path.IsAbs(t.Dir) || path.Clean(t.Dir) == "/":
			return fmt.Errorf("cert_targets %s: dir должен быть полным путём к папке", t.Name)
		case t.CertFile == "" || t.KeyFile == "" || strings.ContainsAny(t.CertFile+t.KeyFile, "/\\"):
			return fmt.Errorf("cert_targets %s: укажите cert_file и key_file (только имена файлов)", t.Name)
		}
		seen[t.Name] = true
	}
	return nil
}

func (a *Agent) targetInfo() []nodeproto.Target {
	ts := a.targets()
	out := make([]nodeproto.Target, len(ts))
	for i, t := range ts {
		out[i] = t.Target
	}
	return out
}

// installedFingerprint reads the certificate now in place, "" if none.
func installedFingerprint(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return ""
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return ""
	}
	h := sha256.Sum256(leaf.Raw)
	return hex.EncodeToString(h[:])
}

type fileBackup struct {
	path string
	data []byte
	had  bool
}

func backup(path string) fileBackup {
	data, err := os.ReadFile(path)
	return fileBackup{path: path, data: data, had: err == nil}
}

func (b fileBackup) restore(inPlace bool, mode os.FileMode) {
	if !b.had {
		_ = os.Remove(b.path)
		return
	}
	_ = writeFile(b.path, b.data, mode, inPlace)
}

// writeFile replaces a file atomically, or rewrites it in place.
func writeFile(path string, data []byte, mode os.FileMode, inPlace bool) error {
	if inPlace && exists(path) {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		if _, err := f.Write(data); err != nil {
			f.Close()
			return err
		}
		if err := f.Sync(); err != nil {
			f.Close()
			return err
		}
		_ = f.Chmod(mode)
		return f.Close()
	}
	tmp := path + ".mrsmith-tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// installCert puts one certificate into its target. It returns what is
// installed afterwards and why not the new one, if it failed.
func (a *Agent) installCert(ctx context.Context, t certTarget, spec nodeproto.CertSpec) (string, error) {
	dir := t.dir(spec.Name)
	certPath, keyPath := filepath.Join(dir, t.certFile), filepath.Join(dir, t.keyFile)
	current := installedFingerprint(certPath)
	if current == spec.Fingerprint {
		return current, nil
	}
	if !t.Ready {
		return current, fmt.Errorf("сюда пока нельзя: %s", t.Note)
	}
	b, err := a.client.Cert(ctx, spec.ID)
	if err != nil {
		return current, fmt.Errorf("не скачался с панели: %w", err)
	}
	pair, err := tls.X509KeyPair([]byte(b.Chain), []byte(b.Key))
	if err != nil {
		return current, fmt.Errorf("сертификат не подходит к ключу: %w", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return current, err
	}
	h := sha256.Sum256(leaf.Raw)
	if hex.EncodeToString(h[:]) != spec.Fingerprint {
		return current, errors.New("панель прислала не тот сертификат")
	}
	if a.now().After(leaf.NotAfter) {
		return current, errors.New("сертификат уже истёк")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return current, err
	}
	oldCert, oldKey := backup(certPath), backup(keyPath)
	// The key first: a reader never sees a new certificate with an old key
	// for long, and nginx is reloaded only after both.
	if err := writeFile(keyPath, []byte(b.Key), 0o600, t.inPlace); err != nil {
		return current, fmt.Errorf("запись ключа: %w", err)
	}
	if err := writeFile(certPath, []byte(b.Chain), 0o644, t.inPlace); err != nil {
		oldKey.restore(t.inPlace, 0o600)
		return current, fmt.Errorf("запись сертификата: %w", err)
	}
	if t.reload != nil {
		if err := t.reload(ctx); err != nil {
			oldKey.restore(t.inPlace, 0o600)
			oldCert.restore(t.inPlace, 0o644)
			if oldCert.had {
				_ = t.reload(ctx)
			}
			return current, fmt.Errorf("перезагрузка не удалась, вернул прежний сертификат: %w", err)
		}
	}
	a.log.Info("сертификат установлен", "cert", spec.Name, "target", t.Name, "until", leaf.NotAfter.Format(time.DateOnly))
	return spec.Fingerprint, nil
}

// syncCerts brings every assigned certificate into place and remembers
// the outcome for the next report. A failed one is retried after a pause.
func (a *Agent) syncCerts(ctx context.Context, specs []nodeproto.CertSpec) {
	targets := map[string]certTarget{}
	for _, t := range a.targets() {
		targets[t.Name] = t
	}
	now := a.now()
	keep := map[string]bool{}
	for _, spec := range specs {
		key := spec.ID + "/" + spec.Target
		keep[key] = true
		if !certNameRe.MatchString(spec.Name) {
			continue
		}
		// The node being installed gets its certificate from the install.
		if spec.Target == "remnanode" && a.jobs != nil && a.jobs.installing() {
			continue
		}
		prev, seen := a.certState[key]
		if seen && prev.Error != "" && prev.Fingerprint != spec.Fingerprint && now.Sub(a.certTried[key]) < 10*time.Minute {
			continue
		}
		st := nodeproto.CertStatus{ID: spec.ID, Target: spec.Target, At: now.UTC()}
		t, ok := targets[spec.Target]
		if !ok {
			st.Error = "на ноде нет такого места для сертификатов: " + spec.Target
		} else {
			fp, err := a.installCert(ctx, t, spec)
			st.Fingerprint = fp
			if err != nil {
				st.Error = err.Error()
				a.certTried[key] = now
				a.log.Warn("сертификат не установлен", "cert", spec.Name, "target", spec.Target, "err", err)
			}
		}
		if !seen || prev.Fingerprint != st.Fingerprint || prev.Error != st.Error {
			a.certState[key] = st
			a.certDirty[key] = true
		}
	}
	for key := range a.certState {
		if !keep[key] {
			delete(a.certState, key)
			delete(a.certDirty, key)
			delete(a.certTried, key)
		}
	}
}

// certReport is what changed since the last report.
func (a *Agent) certReport() []nodeproto.CertStatus {
	var out []nodeproto.CertStatus
	for key := range a.certDirty {
		out = append(out, a.certState[key])
	}
	return out
}
