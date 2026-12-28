package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"mrsmith/internal/nodeproto"
)

// Newer images for the running containers. Docker itself asks the registry
// which image is under a tag now, without fetching it. An update takes the
// same tag again and makes the container anew from its own compose file: the
// panel names a container, never an image or a file. If the new one does not
// run, the old image goes back.

const (
	imgEvery = 5 * time.Minute // a look at the containers: costs next to nothing
	imgAsk   = 12 * time.Hour  // a question to the registries: they count them
	imgRetry = time.Hour
)

type images struct {
	look   sync.Mutex // one look at a time; guards the two below
	remote map[string]remoteImage
	fixed  map[string]fixedImage // by container id

	mu sync.Mutex
	st *nodeproto.ImagesStatus
}

// remoteImage is what a registry said of a tag.
type remoteImage struct {
	digest, why string
	at          time.Time
	retry       time.Duration
}

type fixedImage struct {
	why string
	at  time.Time
}

func (p *images) report() *nodeproto.ImagesStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.st
}

// container is a running container with what is needed to make it again.
type container struct {
	id, name, role string
	ref            string // the image as the compose file names it
	ask            string // the image as the registry knows it
	image          string // the id of the image it runs
	made           time.Time
	healthy        bool
	labels         map[string]string
	user           string // the container that lives in its network
	hidden         *nodeState
}

func (c *container) compose(args ...string) []string {
	const l = "com.docker.compose."
	out := []string{"compose", "-p", c.labels[l+"project"]}
	dir := c.labels[l+"project.working_dir"]
	if dir != "" {
		out = append(out, "--project-directory", rooted(dir))
	}
	for _, x := range [][2]string{{"--env-file", "project.environment_file"}, {"-f", "project.config_files"}} {
		for _, f := range strings.Split(c.labels[l+x[1]], ",") {
			if f != "" && !strings.HasPrefix(f, "/") {
				f = dir + "/" + f
			}
			if f != "" {
				out = append(out, x[0], rooted(f))
			}
		}
	}
	return append(out, args...)
}

func (c *container) service() string { return c.labels["com.docker.compose.service"] }

// imagesLoop looks again now and then, while no job is at work.
func (a *Agent) imagesLoop(ctx context.Context) {
	if _, ok := lookPath("docker"); ok {
		a.imgs.mu.Lock()
		a.imgs.st = &nodeproto.ImagesStatus{Every: int(imgAsk / time.Hour), Items: []nodeproto.ContainerImage{}}
		a.imgs.mu.Unlock()
	}
	wait := time.Minute + rand.N(4*time.Minute) // the network may be coming up
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = imgEvery
		if !a.jobs.busy() {
			a.lookImages(ctx, false)
		}
	}
}

// runningContainers lists them, those of the node and the panel last: that is
// the order they are updated in.
func runningContainers(ctx context.Context) ([]*container, error) {
	items, err := dockerList(ctx)
	if err != nil {
		return nil, err
	}
	l, state := currentLayout()
	users := map[string]string{}
	for _, it := range items {
		if id, ok := strings.CutPrefix(it.HostConfig.NetworkMode, "container:"); ok {
			users[id] = it.name()
		}
	}
	var out []*container
	for _, it := range items {
		if it.State != "running" {
			continue
		}
		var d struct {
			Image  string
			Config struct {
				Image  string
				Labels map[string]string
			}
			State struct{ Health *struct{ Status string } }
		}
		if dockerJSON(ctx, "/containers/"+it.ID+"/json", nil, &d) != nil {
			continue // gone meanwhile
		}
		c := &container{id: it.ID, name: it.name(), ref: d.Config.Image, image: d.Image, made: time.Unix(it.Created, 0), labels: d.Config.Labels, user: users[it.ID]}
		c.ask = askedFor(c.ref)
		c.healthy = d.State.Health != nil && d.State.Health.Status == "healthy"
		switch {
		case c.name == l.NodeName:
			c.role = "node"
			if state != nil && state.Stealth {
				c.hidden, c.ask = state, state.source()
			}
		case c.name == l.NginxName:
			c.role = "nginx"
		case strings.Contains(path.Base(c.ref), "mrsmith"):
			c.role = "panel"
		}
		out = append(out, c)
	}
	rank := map[string]int{"nginx": 1, "node": 2, "panel": 3}
	slices.SortStableFunc(out, func(x, y *container) int {
		if d := rank[x.role] - rank[y.role]; d != 0 {
			return d
		}
		return strings.Compare(x.name, y.name)
	})
	return out, nil
}

var imageRefRe = regexp.MustCompile(`^[a-z0-9][A-Za-z0-9._:/-]{0,250}$`)

// askedFor is the image to ask a registry for; empty: there is nothing to
// ask, it is held by its digest.
func askedFor(ref string) string {
	if !imageRefRe.MatchString(ref) || strings.HasPrefix(ref, "sha256:") {
		return ""
	}
	if !strings.Contains(path.Base(ref), ":") {
		ref += ":latest"
	}
	return ref
}

// remoteDigest asks the registry through Docker what is under a tag now.
func remoteDigest(ctx context.Context, ref string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var d struct{ Descriptor struct{ Digest string } }
	if err := dockerJSON(ctx, "/distribution/"+(&url.URL{Path: ref}).EscapedPath()+"/json", nil, &d); err != nil {
		return "", err
	}
	if !strings.HasPrefix(d.Descriptor.Digest, "sha256:") {
		return "", errors.New("реестр ответил без образа")
	}
	return d.Descriptor.Digest, nil
}

// ask asks for the images, a few at once. An answer is good for a while, but
// not past a container made after it: that one may run a newer image.
func (p *images) ask(ctx context.Context, refs map[string]time.Time, now time.Time) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	got := map[string]remoteImage{}
	for ref, made := range refs {
		if r, ok := p.remote[ref]; ok && now.Sub(r.at) < r.retry && !made.After(r.at) {
			got[ref] = r
		}
	}
	old := maps.Clone(got)
	for ref := range refs {
		if _, ok := old[ref]; ok {
			continue
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			d, err := remoteDigest(ctx, ref)
			r := remoteImage{digest: d, at: now, retry: imgAsk}
			if err != nil {
				text := err.Error()
				if errors.Is(err, errNoContainer) || strings.Contains(text, "denied") || strings.Contains(text, "unauthorized") || strings.Contains(text, "not found") {
					r.why = "в реестре такого образа нет или он закрыт паролем"
				} else {
					r.why, r.retry = "реестр не ответил: "+clean(strings.TrimPrefix(text, "Docker: "), 160), imgRetry
				}
			}
			mu.Lock()
			defer mu.Unlock()
			got[ref] = r
		})
	}
	wg.Wait()
	if ctx.Err() == nil {
		p.remote = got
	}
}

// lookImages compares the running containers with the registries. fresh asks
// them again.
func (a *Agent) lookImages(ctx context.Context, fresh bool) *nodeproto.ImagesStatus {
	p := &a.imgs
	p.look.Lock()
	defer p.look.Unlock()
	if p.remote == nil || fresh {
		p.remote = map[string]remoteImage{}
	}
	if p.fixed == nil || fresh {
		p.fixed = map[string]fixedImage{}
	}
	st := &nodeproto.ImagesStatus{Every: int(imgAsk / time.Hour), Items: []nodeproto.ContainerImage{}}
	save := func() *nodeproto.ImagesStatus {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.st = st
		return st
	}
	list, err := runningContainers(ctx)
	if err != nil {
		if _, ok := lookPath("docker"); !ok {
			st = nil
			return save()
		}
		st.Error = clean(err.Error(), 300)
		return save()
	}
	now := a.now()
	known := make([][]string, len(list))
	refs := map[string]time.Time{}
	for i, c := range list {
		var img struct {
			RepoDigests []string
			Created     string
			Config      struct{ Labels map[string]string }
		}
		if dockerJSON(ctx, "/images/"+c.image+"/json", nil, &img) != nil {
			// Its last name went to a newer one: the id is all that is left, and
			// with the containerd store it is the digest itself.
			known[i] = []string{c.image}
		}
		it := nodeproto.ContainerImage{Name: c.name, Image: clean(c.ref, 200), Role: c.role, Version: clean(img.Config.Labels["org.opencontainers.image.version"], 60)}
		if t, err := time.Parse(time.RFC3339Nano, img.Created); err == nil && t.Year() > 2000 {
			it.Built = t.UTC().Truncate(time.Second)
		}
		for _, d := range img.RepoDigests {
			if _, sum, ok := strings.Cut(d, "@"); ok {
				known[i] = append(known[i], sum)
			}
		}
		if c.hidden != nil && c.hidden.Digest != "" {
			known[i] = append(known[i], c.hidden.Digest)
		}
		switch {
		case c.ask == "":
			it.Note = "закреплён за точным образом: новых для него не бывает"
		case len(known[i]) == 0 && c.hidden != nil:
			it.Note = "станет известно после первого обновления ноды кнопкой «Обновить» на вкладке «Docker»"
		case len(known[i]) == 0, img.Config.Labels["com.docker.compose.project"] != "": // compose marks what it builds
			it.Note = "собран на этом сервере: сравнить не с чем"
		case refs[c.ask].Before(c.made):
			refs[c.ask] = c.made
		}
		st.Items = append(st.Items, it)
	}
	p.ask(ctx, refs, now)
	if ctx.Err() != nil {
		return p.report()
	}
	for i, c := range list {
		it := &st.Items[i]
		r, ok := p.remote[c.ask]
		if it.Note != "" || !ok {
			continue
		}
		if r.at.After(st.At) {
			st.At = r.at.UTC().Truncate(time.Second)
		}
		if it.Note = r.why; r.why != "" || r.digest == c.image || slices.Contains(known[i], r.digest) {
			continue
		}
		it.New = true
		f, ok := p.fixed[c.id]
		if !ok || now.Sub(f.at) > imgRetry {
			f = fixedImage{why: c.whyFixed(ctx), at: now}
			p.fixed[c.id] = f
		}
		it.Note, it.Fixed = f.why, f.why != ""
	}
	for id := range p.fixed {
		if !slices.ContainsFunc(list, func(c *container) bool { return c.id == id }) {
			delete(p.fixed, id)
		}
	}
	return save()
}

const unreadable = "его compose-файл не читается: проверьте на сервере командой docker compose config"

// whyFixed is why the container cannot be made again from here; empty: it can.
func (c *container) whyFixed(ctx context.Context) string {
	const l = "com.docker.compose."
	if c.labels[l+"project"] == "" || c.service() == "" || c.labels[l+"project.config_files"] == "" || strings.EqualFold(c.labels[l+"oneoff"], "true") {
		return "запущен не через docker compose: обновите его на сервере"
	}
	if c.user != "" {
		return "в его сети живёт контейнер " + c.user + ": обновите их вместе на сервере"
	}
	out, err := runCmd(ctx, 30*time.Second, "docker", c.compose("config", "--format", "json", c.service())...)
	if err != nil {
		// Not in its words: they may quote a line with a password.
		return unreadable
	}
	// Messages of compose may stand before the answer.
	var cfg struct {
		Services map[string]struct {
			Image string
			Build any
		}
	}
	i := strings.Index("\n"+out, "\n{")
	if i < 0 || json.NewDecoder(strings.NewReader(out[i:])).Decode(&cfg) != nil {
		return unreadable
	}
	switch s, ok := cfg.Services[c.service()]; {
	case !ok:
		return "в compose-файле его больше нет"
	case s.Build != nil:
		return "собирается на этом сервере: обновите его там"
	case s.Image != c.ref:
		return "в compose-файле теперь другой образ: " + clean(s.Image, 120) + ". Примените его на сервере: docker compose up -d"
	}
	if !strings.Contains(out, "variable is not set") {
		return ""
	}
	// A variable that was there when the container was made is not now?
	hash, err := runCmd(ctx, 30*time.Second, "docker", c.compose("config", "--hash", c.service())...)
	if err != nil || !strings.Contains(hash, c.service()+" "+c.labels[l+"config-hash"]) {
		return "его запускали с переменными, которых в compose-файле нет: обновите его на сервере"
	}
	return ""
}

// updateImages puts new images into the chosen containers, or only asks the
// registries again.
func (a *Agent) updateImages(ctx context.Context, sp *nodeproto.ImagesSpec, st *stepper) error {
	if sp == nil || len(sp.Names) == 0 {
		st.plan([2]string{"check", "Проверка образов в реестрах"})
		return st.do("check", func() (string, error) {
			s := a.lookImages(ctx, true)
			if s == nil {
				return "", errors.New("Docker на этой ноде не установлен")
			}
			if s.Error != "" {
				return "", errors.New(s.Error)
			}
			fresh, silent := 0, 0
			for _, it := range s.Items {
				if it.New {
					fresh++
				} else if strings.HasPrefix(it.Note, "реестр не ответил") {
					silent++
				}
			}
			note := "новых образов нет"
			if fresh > 0 {
				note = fmt.Sprintf("новых образов: %d", fresh)
			}
			if silent > 0 {
				note += fmt.Sprintf(", без ответа реестра: %d", silent)
			}
			return note, nil
		})
	}
	if len(sp.Names) > nodeproto.MaxImages {
		return errors.New("слишком много контейнеров")
	}
	list, err := runningContainers(ctx)
	if err != nil {
		return err
	}
	var chosen []*container
	for _, c := range list {
		if slices.Contains(sp.Names, c.name) {
			chosen = append(chosen, c)
		}
	}
	for _, n := range sp.Names {
		if !slices.ContainsFunc(chosen, func(c *container) bool { return c.name == n }) {
			return fmt.Errorf("контейнер %s на этой ноде не запущен", clean(n, 128))
		}
	}
	for _, c := range chosen {
		st.plan([2]string{"image-" + c.name, c.name + " (" + clean(c.ref, 200) + ")"})
	}
	defer func() { a.lookImages(context.WithoutCancel(ctx), false) }()
	var failed []string
	for _, c := range chosen {
		if err := st.do("image-"+c.name, func() (string, error) { return c.renew(ctx) }); err != nil {
			failed = append(failed, c.name)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("не обновлено: %s", strings.Join(failed, ", "))
	}
	return nil
}

// renew takes the image of the container's tag again and makes the container
// anew. The old image stays until the new one has shown that it runs.
func (c *container) renew(ctx context.Context) (string, error) {
	if c.ask == "" {
		return "", errors.New("закреплён за точным образом")
	}
	if why := c.whyFixed(ctx); why != "" {
		return "", errors.New(why)
	}
	xray := false
	if c.role == "node" {
		pid, _ := runningCore(ctx, c.name)
		xray = pid != ""
	}
	if c.hidden != nil {
		if err := pullHidden(ctx, c.ask, c.ref); err != nil {
			return "", err
		}
	} else if _, err := runCmd(ctx, 15*time.Minute, "docker", "pull", c.ref); err != nil {
		return "", err
	}
	out, err := runCmd(ctx, 15*time.Second, "docker", "image", "inspect", "-f", "{{.Id}}", c.ref)
	if err != nil {
		return "", err
	}
	cur := strings.TrimSpace(out)
	if cur == c.image {
		return "уже последняя версия", errSkip
	}
	note, err := c.up(ctx, xray)
	if err == nil {
		dropImage(ctx, c.image, cur)
		return "обновлён, " + note, nil
	}
	ctx = context.WithoutCancel(ctx)
	if c.hidden != nil {
		noteDigest(c.hidden.Digest)
	}
	_, berr := runCmd(ctx, time.Minute, "docker", "tag", c.image, c.ref)
	if berr == nil {
		_, berr = c.up(ctx, xray)
	}
	if berr != nil {
		return "", fmt.Errorf("%w. Вернуть прежний образ не вышло: %v", err, berr)
	}
	return "", fmt.Errorf("новый образ не заработал, прежний возвращён: %w", err)
}

// Tests shorten both.
var imageSettle, imageHealth = 8 * time.Second, 3 * time.Minute

// up makes the container from the image its tag names now, and sees that it
// stays up.
func (c *container) up(ctx context.Context, xray bool) (string, error) {
	if _, err := runCmd(ctx, 5*time.Minute, "docker", c.compose("up", "-d", "--no-deps", "--no-build", c.service())...); err != nil {
		return "", err
	}
	if _, err := waitRunning(ctx, c.name, runWait); err != nil {
		return "", err
	}
	// Some fall only after a while: a database that does not know its files.
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(imageSettle):
	}
	note, err := nodeUp(ctx, c.name, xray)
	if err != nil || !c.healthy {
		return note, err
	}
	for deadline := time.Now().Add(imageHealth); time.Now().Before(deadline); {
		out, _ := runCmd(ctx, 15*time.Second, "docker", "inspect", "-f", "{{if .State.Health}}{{.State.Health.Status}}{{end}}", c.name)
		switch strings.TrimSpace(out) {
		case "healthy", "":
			return note, nil
		case "unhealthy":
			return "", errors.New("контейнер не проходит собственную проверку (healthcheck)")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(corePoll):
		}
	}
	return note + ", его проверка (healthcheck) ещё идёт", nil
}

// pullHidden fetches the image of a node in stealth mode and names it as the
// node does. Its digest is written down: with the real name it goes too.
func pullHidden(ctx context.Context, src, tag string) error {
	if _, err := runCmd(ctx, 15*time.Minute, "docker", "pull", src); err != nil {
		return err
	}
	out, _ := runCmd(ctx, 15*time.Second, "docker", "image", "inspect", "-f", "{{range .RepoDigests}}{{println .}}{{end}}", src)
	if _, err := runCmd(ctx, time.Minute, "docker", "tag", src, tag); err != nil {
		return err
	}
	_, _ = runCmd(ctx, time.Minute, "docker", "rmi", src)
	repo := src[:strings.LastIndex(src, ":")]
	for _, line := range strings.Fields(out) {
		if name, sum, ok := strings.Cut(line, "@"); ok && name == repo {
			noteDigest(sum)
		}
	}
	return nil
}

func noteDigest(sum string) {
	s := readNodeState()
	if s == nil || s.Digest == sum {
		return
	}
	s.Digest = sum
	if raw, err := json.MarshalIndent(s, "", "  "); err == nil {
		_ = putFile(nodeStateFile, raw, 0o600)
	}
}
