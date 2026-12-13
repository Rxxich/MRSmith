package mirror

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"mrsmith/internal/fetch"
)

// Preview is what a link turned out to be, before anything is saved.
type Preview struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	ID      string `json:"id"`
	Version string `json:"version,omitempty"`
	Files   []File `json:"files"`
	// Fields names the manifest's top-level fields besides assets.
	Fields []string `json:"fields,omitempty"`
	// Prerelease: the release shown is a pre-release; HasPrerelease: the
	// repository has some, so the form offers to take them.
	Prerelease    bool `json:"prerelease,omitempty"`
	HasPrerelease bool `json:"hasPrerelease,omitempty"`
}

// inspect opens a link and tells a manifest from a file. A file is not
// downloaded: only its headers and first bytes are read.
func (s *Service) inspect(ctx context.Context, link string) (*Preview, *Manifest, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if _, _, _, ok := ReleaseLink(link); ok {
		return nil, nil, errors.New("это страница релизов на GitHub, а не манифест")
	}
	st, err := s.fetch.Open(ctx, link, "")
	if err != nil {
		return nil, nil, linkError(err)
	}
	defer st.Body.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(st.Body, head)
	head = head[:n]
	p := &Preview{Name: NameFromURL(link)}
	if looksLikeJSON(link, head) && (st.Size < 0 || st.Size <= maxManifest) {
		rest, err := io.ReadAll(io.LimitReader(st.Body, maxManifest+1-int64(n)))
		if err != nil {
			return nil, nil, fmt.Errorf("не удалось дочитать файл: %w", err)
		}
		doc, err := parseManifest(append(head, rest...))
		if err != nil {
			return nil, nil, err
		}
		p.Kind, p.Version = KindManifest, doc.Version
		for k := range doc.raw {
			if k != "assets" {
				p.Fields = append(p.Fields, k)
			}
		}
		slices.Sort(p.Fields)
		sizes := s.githubSizes(ctx, link, doc)
		for _, f := range doc.Files {
			p.Files = append(p.Files, File{Name: f.Name, SHA256: f.SHA256, Source: f.URL, Size: sizes[f.Name]})
		}
		p.ID = Slug(p.Name)
		return p, doc, nil
	}
	name := FileName(link)
	if name == "" {
		return nil, nil, errors.New("по ссылке не понять имя файла: она должна заканчиваться именем, например …/download/App-setup.exe")
	}
	if err := notAPage(st, name); err != nil {
		return nil, nil, err
	}
	p.Kind, p.Version = KindFile, releaseTag(st.URLs)
	p.Files = []File{{Name: name, Size: st.Size, Source: link, ETag: st.ETag, LastModified: st.LastModified}}
	if p.Files[0].Size < 0 {
		p.Files[0].Size = 0
	}
	p.ID = Slug(p.Name)
	return p, nil, nil
}

// notAPage refuses a web page where a file was expected: a link to a
// project page or a sign-in form would otherwise be "mirrored" as a file.
func notAPage(st *fetch.Stream, name string) error {
	ct := strings.ToLower(st.ContentType)
	n := strings.ToLower(name)
	if strings.HasPrefix(ct, "text/html") && !strings.HasSuffix(n, ".html") && !strings.HasSuffix(n, ".htm") {
		return errors.New("по ссылке открывается страница сайта, а не файл. Дайте прямую ссылку на файл, а для GitHub можно дать ссылку на страницу релизов")
	}
	return nil
}

func looksLikeJSON(link string, head []byte) bool {
	t := bytes.TrimLeft(head, " \t\r\n\xef\xbb\xbf")
	if len(t) == 0 || (t[0] != '{') {
		return false
	}
	return strings.HasSuffix(strings.ToLower(FileName(link)), ".json") || bytes.Contains(t, []byte(`"assets"`)) || len(head) < 512
}

// linkError explains the answers servers give most often.
func linkError(err error) error {
	var se *fetch.StatusError
	if !errors.As(err, &se) {
		return fmt.Errorf("не удалось скачать: %w", err)
	}
	switch se.Code {
	case http.StatusNotFound:
		return errors.New("по ссылке ничего нет (404): проверьте адрес")
	case http.StatusForbidden, http.StatusUnauthorized:
		return fmt.Errorf("сервер не отдаёт файл (%d): возможно, нужен вход или ссылка устарела", se.Code)
	}
	return se
}

var releaseRe = regexp.MustCompile(`/releases/download/([^/]+)/`)

// releaseTag finds the release a GitHub link led to: ".../latest/download/x"
// redirects to ".../download/v1.2.3/x".
func releaseTag(urls []string) string {
	for i := len(urls) - 1; i >= 0; i-- {
		if m := releaseRe.FindStringSubmatch(urls[i]); m != nil {
			if t, err := url.PathUnescape(m[1]); err == nil {
				return t
			}
		}
	}
	return ""
}

var ghReleaseRe = regexp.MustCompile(`^https://github\.com/([^/]+)/([^/]+)/releases/(?:latest/download|download/([^/]+))/`)

// githubSizes asks GitHub for the sizes of a release's files when the
// manifest or its files live in GitHub releases. Sizes only help to show
// how much space a mirror takes, so any failure just leaves them out.
func (s *Service) githubSizes(ctx context.Context, link string, doc *Manifest) map[string]int64 {
	out := map[string]int64{}
	cands := []string{link}
	for _, f := range doc.Files {
		cands = append(cands, f.URL)
	}
	for _, c := range cands {
		m := ghReleaseRe.FindStringSubmatch(c)
		if m == nil {
			continue
		}
		api := "/repos/" + m[1] + "/" + m[2] + "/releases/latest"
		if m[3] != "" {
			api = "/repos/" + m[1] + "/" + m[2] + "/releases/tags/" + m[3]
		}
		var rel struct {
			Assets []struct {
				Name string `json:"name"`
				Size int64  `json:"size"`
			} `json:"assets"`
		}
		if err := s.apiGet(ctx, api, &rel); err != nil {
			s.log.Debug("release sizes", "err", err)
			return out
		}
		for _, a := range rel.Assets {
			out[a.Name] = a.Size
		}
		return out
	}
	return out
}

func (s *Service) apiGet(ctx context.Context, path string, v any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	h := http.Header{}
	h.Set("Accept", "application/vnd.github+json")
	h.Set("X-GitHub-Api-Version", "2022-11-28")
	if s.GitHubToken != "" {
		h.Set("Authorization", "Bearer "+s.GitHubToken)
	}
	st, err := s.fetch.OpenWith(ctx, s.API+path, h)
	if err != nil {
		return err
	}
	defer st.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(st.Body, 8<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

// Manifest is a parsed manifest.json. Fields are kept as they came, so a
// copy differs from the original only in the links of mirrored files.
type Manifest struct {
	raw     map[string]json.RawMessage
	assets  []map[string]json.RawMessage
	Version string
	Files   []ManifestFile
}

type ManifestFile struct {
	Name, URL, SHA256 string
}

var shaRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

func parseManifest(data []byte) (*Manifest, error) {
	if len(data) > maxManifest {
		return nil, errors.New("манифест больше 1 МБ")
	}
	m := &Manifest{}
	if err := json.Unmarshal(data, &m.raw); err != nil {
		return nil, errors.New("это не манифест: JSON не читается или в нём не объект")
	}
	if v, ok := m.raw["version"]; ok {
		if err := json.Unmarshal(v, &m.Version); err != nil {
			var num json.Number
			if json.Unmarshal(v, &num) == nil {
				m.Version = num.String()
			}
		}
	}
	if err := json.Unmarshal(m.raw["assets"], &m.assets); err != nil || len(m.assets) == 0 {
		return nil, errors.New("это не манифест: в JSON нет списка файлов assets с полями name и url")
	}
	seen := map[string]bool{}
	for _, a := range m.assets {
		var f ManifestFile
		_ = json.Unmarshal(a["name"], &f.Name)
		_ = json.Unmarshal(a["url"], &f.URL)
		_ = json.Unmarshal(a["sha256"], &f.SHA256)
		if f.Name == "" && f.URL != "" {
			f.Name = FileName(f.URL)
		}
		f.SHA256 = strings.ToLower(f.SHA256)
		switch {
		case !validName(f.Name) || seen[f.Name]:
			return nil, fmt.Errorf("в манифесте странное или повторяющееся имя файла %q", f.Name)
		case fetch.ValidateURL(f.URL) != nil:
			return nil, fmt.Errorf("в манифесте у файла %s нет ссылки http(s)", f.Name)
		case f.SHA256 != "" && !shaRe.MatchString(f.SHA256):
			return nil, fmt.Errorf("в манифесте у файла %s странная контрольная сумма", f.Name)
		}
		seen[f.Name] = true
		m.Files = append(m.Files, f)
	}
	return m, nil
}

// rewrite returns the manifest with the links of mirrored files replaced
// and the user's fields set over the original ones (null removes a field).
func (m *Manifest) rewrite(link func(name string) (string, bool), fields map[string]json.RawMessage) ([]byte, error) {
	out := make(map[string]json.RawMessage, len(m.raw)+len(fields))
	for k, v := range m.raw {
		out[k] = v
	}
	for k, v := range fields {
		if k == "assets" {
			continue
		}
		if string(bytes.TrimSpace(v)) == "null" {
			delete(out, k)
		} else {
			out[k] = v
		}
	}
	assets := make([]map[string]json.RawMessage, len(m.assets))
	for i, a := range m.assets {
		c := make(map[string]json.RawMessage, len(a))
		for k, v := range a {
			c[k] = v
		}
		if u, ok := link(m.Files[i].Name); ok {
			c["url"], _ = json.Marshal(u)
		}
		assets[i] = c
	}
	var err error
	if out["assets"], err = json.Marshal(assets); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
