package agent

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"mrsmith/internal/nodeproto"
)

// Containers are read from the Docker socket: only GET requests, and only
// for containers the socket itself lists.

const (
	dockerSock  = "/var/run/docker.sock"
	maxContList = 60
	maxLogBytes = 1 << 20
	maxLogLine  = 4000
)

// dockerHTTP is replaced by tests.
var dockerHTTP = &http.Client{Transport: &http.Transport{
	DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", rooted(dockerSock))
	},
	MaxIdleConns: 2, IdleConnTimeout: 30 * time.Second,
}}

var errNoContainer = errors.New("Docker: такого контейнера нет")

func dockerGet(ctx context.Context, path string, q url.Values) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	res, err := dockerHTTP.Do(req)
	if err != nil {
		return nil, errors.New("Docker на этой ноде не отвечает: не установлен или не запущен")
	}
	if res.StatusCode == http.StatusNotFound {
		res.Body.Close()
		return nil, errNoContainer
	}
	if res.StatusCode != http.StatusOK {
		defer res.Body.Close()
		var e struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&e)
		return nil, fmt.Errorf("Docker: %s", clean(e.Message, 300))
	}
	return res, nil
}

func dockerJSON(ctx context.Context, path string, q url.Values, out any) error {
	res, err := dockerGet(ctx, path, q)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(out)
}

// dockerInspect is what the agent reads of one container.
type dockerInspect struct {
	RestartCount int
	Config       struct{ Image string }
	State        struct{ Status, StartedAt string }
	Mounts       []struct{ Source, Destination string }
}

// inspect reads one container: through the socket, which costs next to
// nothing, or with the docker program where the socket does not answer. An
// empty state means there is no such container.
func inspect(ctx context.Context, name string) dockerInspect {
	var d dockerInspect
	if !containerNameRe.MatchString(name) {
		return d
	}
	ictx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := dockerJSON(ictx, "/containers/"+name+"/json", nil, &d)
	if err == nil || err == errNoContainer {
		return d
	}
	out, err := runCmd(ctx, 15*time.Second, "docker", "inspect", "-f", "{{.State.Status}}|{{.RestartCount}}|{{.State.StartedAt}}|{{.Config.Image}}{{range .Mounts}}|{{.Source}}>{{.Destination}}{{end}}", name)
	if f := strings.Split(strings.TrimSpace(out), "|"); err == nil && len(f) >= 4 {
		d.State.Status, d.State.StartedAt, d.Config.Image = f[0], f[2], f[3]
		d.RestartCount, _ = strconv.Atoi(f[1])
		for _, m := range f[4:] {
			from, to, _ := strings.Cut(m, ">")
			d.Mounts = append(d.Mounts, struct{ Source, Destination string }{from, to})
		}
	}
	return d
}

type dockerItem struct {
	ID      string   `json:"Id"`
	Names   []string `json:"Names"`
	Image   string   `json:"Image"`
	State   string   `json:"State"`
	Status  string   `json:"Status"`
	Created int64    `json:"Created"`

	HostConfig struct{ NetworkMode string }
}

func (d dockerItem) name() string {
	if len(d.Names) == 0 {
		return ""
	}
	return strings.TrimPrefix(d.Names[0], "/")
}

func dockerList(ctx context.Context) ([]dockerItem, error) {
	var items []dockerItem
	if err := dockerJSON(ctx, "/containers/json", url.Values{"all": {"1"}}, &items); err != nil {
		return nil, err
	}
	out := items[:0]
	for _, it := range items {
		if containerNameRe.MatchString(it.name()) && len(out) < maxContList {
			out = append(out, it)
		}
	}
	return out, nil
}

// dockerStats is the part of /containers/{id}/stats docker stats uses.
type dockerStats struct {
	CPU    dockerCPU `json:"cpu_stats"`
	PreCPU dockerCPU `json:"precpu_stats"`
	Memory struct {
		Usage uint64            `json:"usage"`
		Stats map[string]uint64 `json:"stats"`
	} `json:"memory_stats"`
}

type dockerCPU struct {
	Usage struct {
		Total uint64 `json:"total_usage"`
	} `json:"cpu_usage"`
	System uint64 `json:"system_cpu_usage"`
	Online int    `json:"online_cpus"`
}

// load is the CPU (percent of one core) and memory without the file cache,
// as docker stats shows them.
func (s dockerStats) load() (cpu float64, mem uint64) {
	du, ds := s.CPU.Usage.Total-s.PreCPU.Usage.Total, s.CPU.System-s.PreCPU.System
	if s.CPU.Usage.Total >= s.PreCPU.Usage.Total && s.CPU.System > s.PreCPU.System && s.PreCPU.System > 0 {
		cpu = round1(float64(du) / float64(ds) * float64(max(s.CPU.Online, 1)) * 100)
	}
	cache := s.Memory.Stats["inactive_file"] // cgroup v2
	if v, ok := s.Memory.Stats["total_inactive_file"]; ok {
		cache = v // v1
	}
	mem = s.Memory.Usage
	if cache < mem {
		mem -= cache
	}
	return cpu, mem
}

func listContainers(ctx context.Context) ([]nodeproto.Container, error) {
	items, err := dockerList(ctx)
	if err != nil {
		return nil, err
	}
	l, _ := currentLayout()
	out := make([]nodeproto.Container, len(items))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for i, it := range items {
		c := &out[i]
		*c = nodeproto.Container{
			Name: it.name(), Image: clean(it.Image, 200), State: clean(it.State, 40), Status: clean(it.Status, 100),
			Created: time.Unix(it.Created, 0).UTC(),
		}
		switch c.Name {
		case l.NodeName:
			c.Role = "node"
		case l.NginxName:
			c.Role = "nginx"
		}
		if it.State != "running" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			// Docker takes two readings a second apart by itself.
			var st dockerStats
			if dockerJSON(ctx, "/containers/"+it.ID+"/stats", url.Values{"stream": {"0"}}, &st) == nil {
				c.CPU, c.Mem = st.load()
			}
		}()
	}
	wg.Wait()
	rank := map[string]int{"node": 0, "nginx": 1, "": 2}
	sort.SliceStable(out, func(i, j int) bool {
		if rank[out[i].Role] != rank[out[j].Role] {
			return rank[out[i].Role] < rank[out[j].Role]
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func containerLog(ctx context.Context, q nodeproto.Query) ([]nodeproto.ContLine, error) {
	items, err := dockerList(ctx)
	if err != nil {
		return nil, err
	}
	id := ""
	for _, it := range items {
		if it.name() == q.Container {
			id = it.ID
		}
	}
	if id == "" {
		return nil, errors.New("такого контейнера на ноде нет")
	}
	var info struct {
		Config struct {
			Tty bool `json:"Tty"`
		} `json:"Config"`
	}
	if err := dockerJSON(ctx, "/containers/"+id+"/json", nil, &info); err != nil {
		return nil, err
	}
	n := q.Lines
	if n < 1 || n > nodeproto.MaxLogLines {
		n = 300
	}
	v := url.Values{"stdout": {"1"}, "stderr": {"1"}, "timestamps": {"1"}, "tail": {strconv.Itoa(n)}}
	if !q.Since.IsZero() {
		v.Set("since", fmt.Sprintf("%d.%09d", q.Since.Unix(), q.Since.Nanosecond()))
	}
	res, err := dockerGet(ctx, "/containers/"+id+"/logs", v)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	lines := readDockerLog(res.Body, info.Config.Tty)
	out := lines[:0]
	size := 0
	for _, l := range lines {
		if q.Since.IsZero() || l.At.After(q.Since) {
			out = append(out, l)
			size += len(l.Text)
		}
	}
	for size > maxLogBytes && len(out) > 1 {
		size -= len(out[0].Text)
		out = out[1:]
	}
	return out, nil
}

// readDockerLog splits a log answer into lines. Without a TTY Docker frames
// it: a byte for the stream (2 is stderr), three empty ones, four of length.
func readDockerLog(r io.Reader, tty bool) []nodeproto.ContLine {
	var out []nodeproto.ContLine
	add := func(raw []byte, isErr bool) {
		text := string(raw)
		l := nodeproto.ContLine{Err: isErr}
		if ts, rest, ok := strings.Cut(text, " "); ok {
			if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
				l.At, text = t.UTC(), rest
			}
		}
		text = strings.TrimRight(cleanLog(strings.ReplaceAll(text, "\r", "")), "\n ")
		if len(text) > maxLogLine {
			cut := maxLogLine
			for cut > 0 && !utf8.RuneStart(text[cut]) {
				cut--
			}
			text = text[:cut] + "…"
		}
		l.Text = text
		out = append(out, l)
	}
	if tty {
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64<<10), 4<<20)
		for sc.Scan() {
			add(sc.Bytes(), false)
		}
		return out
	}
	br := bufio.NewReader(r)
	var part [3][]byte // a line longer than a frame goes on in the next one
	var head [8]byte
	for {
		if _, err := io.ReadFull(br, head[:]); err != nil {
			break
		}
		n := binary.BigEndian.Uint32(head[4:])
		if head[0] > 2 || n > 4<<20 {
			break
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(br, buf); err != nil {
			break
		}
		s := head[0]
		part[s] = append(part[s], buf...)
		for {
			line, rest, ok := strings.Cut(string(part[s]), "\n")
			if !ok {
				break
			}
			add([]byte(line), s == 2)
			part[s] = []byte(rest)
		}
	}
	for s := range part {
		if len(part[s]) > 0 {
			add(part[s], s == 2)
		}
	}
	return out
}
