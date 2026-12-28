package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// dockerWorld is a server with Docker and the registries it asks.
type dockerWorld struct {
	mu       sync.Mutex
	registry map[string]string // tag -> digest; "!text" is an error
	tags     map[string]string // local tag -> image id
	images   map[string][]string
	run      map[string]*fakeCont
	broken   map[string]bool // image ids that do not start
	asked    []string
	cmds     []string
	now      time.Time
	unset    bool // compose misses a variable
}

type fakeCont struct {
	ref, image string
	labels     map[string]string
	net        string
	made       time.Time
	yaml       string // the service as compose reads it
}

func (w *dockerWorld) RoundTrip(r *http.Request) (*http.Response, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	answer := func(code int, v any) (*http.Response, error) {
		raw, _ := json.Marshal(v)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(string(raw))), Header: http.Header{}}, nil
	}
	none := func(text string) (*http.Response, error) {
		return answer(http.StatusNotFound, map[string]string{"message": text})
	}
	p := strings.TrimSuffix(r.URL.Path, "/json")
	switch {
	case p == "/containers":
		var out []map[string]any
		for name, c := range w.run {
			out = append(out, map[string]any{"Id": "id-" + name, "Names": []string{"/" + name}, "State": "running", "Created": c.made.Unix(), "HostConfig": map[string]string{"NetworkMode": c.net}})
		}
		return answer(200, out)
	case strings.HasPrefix(p, "/containers/"):
		c := w.run[strings.TrimPrefix(strings.TrimPrefix(p, "/containers/"), "id-")]
		if c == nil {
			return none("no such container")
		}
		return answer(200, map[string]any{"Image": c.image, "Config": map[string]any{"Image": c.ref, "Labels": c.labels}, "State": map[string]string{"Status": "running"}})
	case strings.HasPrefix(p, "/images/"):
		return answer(200, map[string]any{"RepoDigests": w.images[strings.TrimPrefix(p, "/images/")], "Created": "2026-11-14T00:43:31.2Z", "Config": map[string]any{"Labels": map[string]string{"org.opencontainers.image.version": "1.2.3"}}})
	case strings.HasPrefix(p, "/distribution/"):
		ref := strings.TrimPrefix(p, "/distribution/")
		w.asked = append(w.asked, ref)
		d, ok := w.registry[ref]
		if text, bad := strings.CutPrefix(d, "!"); bad {
			return answer(500, map[string]string{"message": text})
		}
		if !ok {
			return answer(403, map[string]string{"message": "errors:\ndenied: requested access to the resource is denied"})
		}
		return answer(200, map[string]any{"Descriptor": map[string]string{"digest": d}})
	}
	return none(r.URL.Path)
}

func (w *dockerWorld) command(_ context.Context, _ time.Duration, name string, args ...string) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	line := name + " " + strings.Join(args, " ")
	w.cmds = append(w.cmds, line)
	last := args[len(args)-1]
	switch {
	case args[0] == "pull":
		d := w.registry[last]
		if d == "" {
			return "", errors.New("docker pull: denied")
		}
		w.tags[last], w.images["i"+d] = "i"+d, []string{last[:strings.LastIndex(last, ":")] + "@" + d}
	case args[0] == "tag":
		id := args[1]
		if v, ok := w.tags[id]; ok {
			id = v
		}
		w.tags[last] = id
	case args[0] == "rmi":
		if id, ok := w.tags[last]; ok {
			delete(w.tags, last)
			w.images[id] = nil // the digest goes with the last name
		}
	case args[0] == "image" && strings.Contains(line, ".RepoDigests"):
		return strings.Join(w.images[w.tags[last]], "\n") + "\n", nil
	case args[0] == "image":
		return w.tags[last] + "\n", nil
	case args[0] == "inspect" && strings.Contains(line, ".RestartCount"):
		if c := w.run[last]; c == nil || w.broken[c.image] {
			return "restarting 3\n", nil
		}
		return "running 0\n", nil
	case args[0] == "inspect":
		return "\n", nil
	case args[0] == "compose":
		var c *fakeCont
		for _, x := range w.run {
			if x.labels["com.docker.compose.service"] == last {
				c = x
			}
		}
		switch {
		case slices.Contains(args, "json"):
			warn := ""
			if w.unset {
				warn = "time=\"2026-12-28\" level=warning msg=\"The \\\"PASS\\\" variable is not set. Defaulting to a blank string.\"\n"
			}
			return warn + `{"name":"x","services":{"` + last + `":` + c.yaml + `}}` + "\n", nil
		case slices.Contains(args, "--hash"):
			return last + " hash-now\n", nil
		case slices.Contains(args, "up"):
			c.image, c.made = w.tags[c.ref], w.now
		}
	}
	return "", nil
}

func (w *dockerWorld) add(name, ref, digest string) *fakeCont {
	id := "i" + digest
	w.tags[ref] = id
	w.images[id] = []string{ref[:strings.LastIndex(ref, ":")] + "@" + digest}
	c := &fakeCont{ref: ref, image: id, made: w.now.Add(-time.Hour), yaml: `{"image":"` + ref + `"}`, labels: map[string]string{
		"com.docker.compose.project": name, "com.docker.compose.service": name, "com.docker.compose.config-hash": "hash-then",
		"com.docker.compose.project.working_dir": "/opt/" + name, "com.docker.compose.project.config_files": "/opt/" + name + "/docker-compose.yml",
	}}
	w.run[name] = c
	return c
}

func setupImages(t *testing.T) (*Agent, *dockerWorld) {
	t.Helper()
	a, _ := setupCore(t)
	oldHTTP, oldSettle, oldLook, oldWait := dockerHTTP, imageSettle, lookPath, runWait
	t.Cleanup(func() { dockerHTTP, imageSettle, lookPath, runWait = oldHTTP, oldSettle, oldLook, oldWait })
	runWait = 200 * time.Millisecond
	w := &dockerWorld{registry: map[string]string{}, tags: map[string]string{}, images: map[string][]string{}, run: map[string]*fakeCont{}, broken: map[string]bool{}, now: time.Now()}
	dockerHTTP, runCmd, imageSettle = &http.Client{Transport: w}, w.command, time.Millisecond
	lookPath = func(name string) (string, bool) { return "/usr/bin/" + name, name == "docker" }
	a.now = func() time.Time { return w.now }
	return a, w
}

func imageOf(st *nodeproto.ImagesStatus, name string) nodeproto.ContainerImage {
	for _, it := range st.Items {
		if it.Name == name {
			return it
		}
	}
	return nodeproto.ContainerImage{}
}

func TestLookImages(t *testing.T) {
	a, w := setupImages(t)
	w.add("fresh", "nginx:latest", "sha256:aa")
	w.add("old", "redis:7", "sha256:bb")
	w.add("own", "bot:latest", "sha256:cc")
	w.images["isha256:cc"] = nil
	w.add("exact", "nginx:pin", "sha256:dd").ref = "nginx@sha256:dd"
	w.add("silent", "ghcr.io/x/y:1", "sha256:ee")
	w.add("private", "ghcr.io/x/z:1", "sha256:ef")
	w.add("byhand", "caddy:2", "sha256:f0").labels = nil
	w.add("built", "app:1", "sha256:f1").yaml = `{"image":"app:1","build":{"context":"."}}`
	w.add("moved", "db:16", "sha256:f2").yaml = `{"image":"db:17"}`
	w.add("vpn", "vpn:1", "sha256:f3")
	w.add("behind", "nginx:latest", "sha256:aa").net = "container:id-vpn"
	w.registry = map[string]string{
		"nginx:latest": "sha256:aa", "redis:7": "sha256:b2", "ghcr.io/x/y:1": "!dial tcp: i/o timeout", "caddy:2": "sha256:02",
		"app:1": "sha256:02", "db:16": "sha256:02", "vpn:1": "sha256:02",
	}
	st := a.lookImages(context.Background(), false)
	for name, want := range map[string]struct {
		fresh, fixed bool
		note         string
	}{
		"fresh": {}, "behind": {}, "old": {fresh: true},
		"own": {note: "собран на этом сервере"}, "exact": {note: "закреплён"},
		"silent": {note: "реестр не ответил: dial tcp"}, "private": {note: "закрыт паролем"},
		"byhand": {true, true, "не через docker compose"}, "built": {true, true, "собирается на этом сервере"},
		"moved": {true, true, "теперь другой образ: db:17"}, "vpn": {true, true, "в его сети живёт контейнер behind"},
	} {
		it := imageOf(st, name)
		if it.Name == "" || it.New != want.fresh || it.Fixed != want.fixed || !strings.Contains(it.Note, want.note) || want.note == "" && it.Note != "" {
			t.Errorf("%s: %+v", name, it)
		}
	}
	if it := imageOf(st, "old"); it.Version != "1.2.3" || it.Built.Year() != 2026 || st.At.IsZero() || a.imgs.report() != st {
		t.Errorf("facts: %+v at %s", it, st.At)
	}
	if slices.Contains(w.asked, "bot:latest") {
		t.Error("a registry was asked for an image built here")
	}

	// The answers are kept: only the registry that was silent is asked again.
	w.asked = nil
	w.now = w.now.Add(2 * time.Hour)
	a.lookImages(context.Background(), false)
	if len(w.asked) != 1 || w.asked[0] != "ghcr.io/x/y:1" {
		t.Errorf("asked after two hours: %v", w.asked)
	}
	// Made anew by hand meanwhile: the old answer says nothing of it.
	w.registry["redis:7"] = "sha256:b3"
	c := w.add("old", "redis:7", "sha256:b3")
	c.made = w.now
	w.now = w.now.Add(time.Minute)
	if it := imageOf(a.lookImages(context.Background(), false), "old"); it.New {
		t.Errorf("an updated container has a new image: %+v", it)
	}
}

func TestUpdateImages(t *testing.T) {
	a, w := setupImages(t)
	w.add("mrsmith", "ghcr.io/rxxich/mrsmith:latest", "sha256:a1")
	w.add("remnanode-proxy", "nginx:latest", "sha256:a2")
	w.add("web", "caddy:2", "sha256:a3")
	w.add("db", "postgres:17", "sha256:a4")
	w.registry = map[string]string{"ghcr.io/rxxich/mrsmith:latest": "sha256:b1", "nginx:latest": "sha256:b2", "caddy:2": "sha256:b3", "postgres:17": "sha256:b4"}
	w.broken["isha256:b4"] = true
	ask := func(names ...string) (*nodeproto.JobState, error) {
		return runSysJob(a, nodeproto.Job{Kind: nodeproto.JobImages, Images: &nodeproto.ImagesSpec{Names: names}})
	}
	st, err := ask()
	if err != nil || stepOf(st, "check").Note != "новых образов: 4" {
		t.Fatalf("check: %v %+v", err, st.Steps)
	}
	st, err = ask("mrsmith", "remnanode-proxy", "web", "db")
	if err == nil || err.Error() != "не обновлено: db" {
		t.Fatalf("update: %v %+v", err, st.Steps)
	}
	order := ""
	for _, s := range st.Steps {
		order += strings.TrimPrefix(s.Name, "image-") + ":" + s.Status + " "
	}
	if order != "db:fail web:ok remnanode-proxy:ok mrsmith:ok " {
		t.Errorf("order: %s", order)
	}
	if n := stepOf(st, "image-db").Note; !strings.Contains(n, "прежний возвращён") || w.run["db"].image != "isha256:a4" || w.tags["postgres:17"] != "isha256:a4" {
		t.Errorf("a broken image stayed: %s, runs %s", n, w.run["db"].image)
	}
	if w.run["web"].image != "isha256:b3" || !slices.Contains(w.cmds, "docker rmi isha256:a3") || slices.Contains(w.cmds, "docker rmi isha256:a4") {
		t.Errorf("web runs %s:\n%s", w.run["web"].image, strings.Join(w.cmds, "\n"))
	}
	want := fmt.Sprintf("docker compose -p web --project-directory %s -f %s up -d --no-deps --no-build web", rooted("/opt/web"), rooted("/opt/web/docker-compose.yml"))
	if !slices.Contains(w.cmds, want) {
		t.Errorf("no %q in\n%s", want, strings.Join(w.cmds, "\n"))
	}
	now := a.imgs.report()
	if imageOf(now, "web").New || !imageOf(now, "db").New {
		t.Errorf("after the update: %+v", now.Items)
	}

	if _, err := ask("nothere"); err == nil || !strings.Contains(err.Error(), "не запущен") {
		t.Errorf("unknown container: %v", err)
	}
	// Started with a password from the shell: compose would make it without.
	w.unset, w.cmds = true, nil
	if st, err := ask("db"); err == nil || !strings.Contains(stepOf(st, "image-db").Note, "с переменными") || slices.ContainsFunc(w.cmds, func(c string) bool { return strings.Contains(c, " up ") || strings.Contains(c, "docker pull") }) {
		t.Errorf("a missing variable: %v %+v", err, st.Steps)
	}
}

func TestHiddenNodeImage(t *testing.T) {
	a, w := setupImages(t)
	w.add("webcache", "webcache:stable", "sha256:a1")
	w.images["isha256:a1"] = nil
	w.registry["remnawave/node:latest"] = "sha256:b1"
	state := nodeState{layout: newLayout("webcache", true, ""), Version: "latest", Stealth: true}
	raw, _ := json.Marshal(state)
	os.MkdirAll(filepath.Dir(rooted(nodeStateFile)), 0o755)
	os.WriteFile(rooted(nodeStateFile), raw, 0o600)
	if it := a.lookImages(context.Background(), true).Items[0]; it.New || !strings.Contains(it.Note, "после первого обновления") {
		t.Errorf("an unknown image: %+v", it)
	}
	noteDigest("sha256:a1")
	if it := a.lookImages(context.Background(), true).Items[0]; !it.New || it.Fixed || it.Role != "node" {
		t.Errorf("its real name has a new image: %+v", it)
	}
	if slices.Contains(w.asked, "webcache:stable") {
		t.Error("a registry was asked for the made-up name")
	}
	st, err := runSysJob(a, nodeproto.Job{Kind: nodeproto.JobImages, Images: &nodeproto.ImagesSpec{Names: []string{"webcache"}}})
	if err != nil || w.run["webcache"].image != "isha256:b1" || readNodeState().Digest != "sha256:b1" || w.tags["remnawave/node:latest"] != "" {
		t.Fatalf("update: %v %+v, digest %s", err, st.Steps, readNodeState().Digest)
	}
	if it := a.imgs.report().Items[0]; it.New || it.Note != "" {
		t.Errorf("after the update: %+v", it)
	}
}
