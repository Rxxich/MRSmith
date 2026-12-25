package agent

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// nginx in Docker: an owner's site next to the node. The agent finds the
// containers that run nginx, reads which certificate files their config
// names (nginx -T) and where those files come from on the host (bind
// mounts). Such a pair becomes a target: the panel picks it by name, the
// agent rewrites the files in place and reloads nginx in that container.
// The paths always come from the node's own config, never from the panel.

// dockerOK: discovery runs only where Docker containers run.
var dockerOK = runtime.GOOS == "linux"

const (
	dockerLook       = 5 * time.Minute
	maxDockerChecked = 20
)

type dockerCache struct {
	at   time.Time
	list []certTarget
	// plain are the containers without nginx, by ID: not asked again.
	plain map[string]bool
}

// dockerTargets returns the nginx containers' certificates, looked up at
// most every few minutes.
func (a *Agent) dockerTargets() []certTarget {
	if !dockerOK {
		return nil
	}
	if a.docker != nil && a.now().Sub(a.docker.at) < dockerLook {
		return a.docker.list
	}
	if _, ok := lookPath("docker"); !ok {
		a.docker = &dockerCache{at: a.now()}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var plain map[string]bool
	if a.docker != nil {
		plain = a.docker.plain
	}
	c := &dockerCache{at: a.now(), plain: map[string]bool{}}
	c.list = discoverDocker(ctx, remnanodeBase(), plain, c.plain)
	a.docker = c
	return c.list
}

type dockerMount struct {
	Type        string `json:"Type"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
}

func discoverDocker(ctx context.Context, base string, known, plain map[string]bool) []certTarget {
	out, err := runCmd(ctx, 15*time.Second, "docker", "ps", "--no-trunc", "--format", "{{.ID}}|{{.Names}}")
	if err != nil {
		return nil
	}
	var list []certTarget
	used := map[string]bool{}
	checked := 0
	for _, line := range strings.Fields(out) {
		id, c, _ := strings.Cut(line, "|")
		// The node's own nginx has its target.
		if c == base || c == base+"-proxy" || !containerNameRe.MatchString(c) {
			continue
		}
		if known[id] {
			plain[id] = true
			continue
		}
		if checked++; checked > maxDockerChecked {
			break
		}
		conf, err := runCmd(ctx, 15*time.Second, "docker", "exec", c, "nginx", "-T")
		if err != nil { // no nginx in it, or its config is broken
			if strings.Contains(conf, "executable file not found") {
				plain[id] = true
			}
			continue
		}
		raw, err := runCmd(ctx, 15*time.Second, "docker", "inspect", "-f", "{{json .Mounts}}", c)
		if err != nil {
			continue
		}
		var mounts []dockerMount
		_ = json.Unmarshal([]byte(strings.TrimSpace(raw)), &mounts)
		for i, p := range nginxCertPairs(conf) {
			list = append(list, dockerTarget(c, i, p, mounts, used))
		}
	}
	return list
}

var containerNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

type certPair struct{ cert, key string }

// nginxCertPairs reads ssl_certificate and ssl_certificate_key from the
// output of nginx -T, in order, without repeats. Paths with variables are
// left out: they change per request.
func nginxCertPairs(conf string) []certPair {
	var out []certPair
	seen := map[certPair]bool{}
	var cert string
	sc := bufio.NewScanner(strings.NewReader(conf))
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		f := strings.Fields(strings.TrimSuffix(line, ";"))
		if len(f) != 2 {
			continue
		}
		v := strings.Trim(f[1], `"'`)
		if strings.Contains(v, "$") || !path.IsAbs(v) {
			continue
		}
		switch f[0] {
		case "ssl_certificate":
			cert = v
		case "ssl_certificate_key":
			if cert == "" {
				continue
			}
			p := certPair{path.Clean(cert), path.Clean(v)}
			cert = ""
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// hostPath maps a path inside the container to the host through its bind
// mounts ("" when the file is not from the host).
func hostPath(p string, mounts []dockerMount) string {
	best := -1
	for i, m := range mounts {
		if m.Type != "bind" || !path.IsAbs(m.Source) {
			continue
		}
		d := path.Clean(m.Destination)
		if p != d && !strings.HasPrefix(p, d+"/") {
			continue
		}
		if best < 0 || len(d) > len(path.Clean(mounts[best].Destination)) {
			best = i
		}
	}
	if best < 0 {
		return ""
	}
	m := mounts[best]
	return path.Join(m.Source, strings.TrimPrefix(p, path.Clean(m.Destination)))
}

// staysInMount: a container can put a link into the folder it was given; the
// agent, which is root on the server, must not write where it points.
func staysInMount(p string, mounts []dockerMount) bool {
	host := hostPath(p, mounts)
	real, err := filepath.EvalSymlinks(rooted(host))
	if err != nil {
		return !exists(rooted(host)) // no such file: told about below
	}
	for _, m := range mounts {
		if m.Type != "bind" || !path.IsAbs(m.Source) {
			continue
		}
		dir, err := filepath.EvalSymlinks(rooted(m.Source))
		if err == nil && (real == dir || strings.HasPrefix(real, dir+string(filepath.Separator))) {
			return true
		}
	}
	return false
}

func dockerTarget(container string, i int, p certPair, mounts []dockerMount, used map[string]bool) certTarget {
	name := "docker-" + strings.Trim(nonName.ReplaceAllString(strings.ToLower(container), "-"), "-")
	if len(name) > 34 {
		h := sha256.Sum256([]byte(container))
		name = name[:27] + "-" + hex.EncodeToString(h[:])[:6]
	}
	if i > 0 {
		name += fmt.Sprintf("-%d", i+1)
	}
	for used[name] {
		name += "x"
	}
	used[name] = true
	t := certTarget{
		Target:  nodeproto.Target{Name: name, Title: "nginx в Docker: " + container, Path: p.cert},
		inPlace: true,
		dir:     func(string) string { return rooted("/") },
	}
	if i > 0 {
		t.Title += fmt.Sprintf(" (%s)", path.Base(path.Dir(p.cert)))
	}
	hc, hk := hostPath(p.cert, mounts), hostPath(p.key, mounts)
	switch {
	case hc == "" || hk == "":
		t.Note = fmt.Sprintf("%s лежит внутри контейнера: смонтируйте папку с сертификатом с сервера (-v), тогда агент сможет его менять", p.cert)
	case !staysInMount(p.cert, mounts) || !staysInMount(p.key, mounts):
		t.Note = p.cert + " — ссылка на файл вне папки, которую видит контейнер: агент не пойдёт по ней"
	case !isCertFile(rooted(hc)):
		t.Note = "в " + hc + " не сертификат PEM: агент не перезапишет такой файл"
	case !isKeyFile(rooted(hk)):
		t.Note = "в " + hk + " не закрытый ключ PEM: агент не перезапишет такой файл"
	default:
		t.Ready = true
		t.Path = hc
		t.certFile, t.keyFile = strings.TrimPrefix(hc, "/"), strings.TrimPrefix(hk, "/")
		t.Note = fmt.Sprintf("ключ %s; затем nginx -t и nginx -s reload в контейнере %s", hk, container)
		t.reload = func(ctx context.Context) error {
			if _, err := runCmd(ctx, time.Minute, "docker", "exec", container, "nginx", "-t"); err != nil {
				return err
			}
			_, err := runCmd(ctx, time.Minute, "docker", "exec", container, "nginx", "-s", "reload")
			return err
		}
	}
	return t
}

var nonName = regexp.MustCompile(`[^a-z0-9_-]+`)

func isCertFile(p string) bool {
	raw, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	b, _ := pem.Decode(raw)
	return b != nil && b.Type == "CERTIFICATE"
}

func isKeyFile(p string) bool {
	raw, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	b, _ := pem.Decode(raw)
	return b != nil && strings.HasSuffix(b.Type, "PRIVATE KEY")
}
