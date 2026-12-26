package mirror

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"mrsmith/internal/fetch"
)

// ghRepoPathRe matches a repository page or its releases:
// /owner/repo, /owner/repo/releases, /owner/repo/releases/latest and
// /owner/repo/releases/tag/<tag>.
var ghRepoPathRe = regexp.MustCompile(`^/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(?:\.git)?(?:/releases(?:/latest|/tag/([^/]+))?)?/?$`)

// ReleaseLink tells whether a link is the releases page of a GitHub
// repository. A link to one release (…/releases/tag/v1.2) pins it: tag is
// then set and the mirror never moves to a newer one.
func ReleaseLink(raw string) (owner, repo, tag string, ok bool) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return "", "", "", false
	}
	host := strings.ToLower(u.Hostname())
	if host != "github.com" && host != "www.github.com" {
		return "", "", "", false
	}
	m := ghRepoPathRe.FindStringSubmatch(u.EscapedPath())
	if m == nil || m[1] == "." || m[1] == ".." || m[2] == "." || m[2] == ".." {
		return "", "", "", false
	}
	if m[3] != "" {
		if tag, err = url.PathUnescape(m[3]); err != nil || tag == "" {
			return "", "", "", false
		}
	}
	return m[1], m[2], tag, true
}

type ghAsset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"` // "sha256:<hex>"
}

type ghRelease struct {
	Tag        string    `json:"tag_name"`
	Draft      bool      `json:"draft"`
	Prerelease bool      `json:"prerelease"`
	Assets     []ghAsset `json:"assets"`
}

// release finds the release a mirror follows: the pinned tag, else the one
// GitHub calls the latest, or with pre the newest of all. A fix of an old
// version that comes out later is newer, but not the latest.
// look also tells whether the repository has pre-releases among the recent
// ones, for one more request.
func (s *Service) release(ctx context.Context, link string, pre, look bool) (rel *ghRelease, hasPre bool, err error) {
	owner, repo, tag, ok := ReleaseLink(link)
	if !ok {
		return nil, false, errors.New("это не страница релизов на GitHub")
	}
	base := "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo) + "/releases"
	if tag != "" {
		var r ghRelease
		if err := s.apiGet(ctx, base+"/tags/"+url.PathEscape(tag), &r); err != nil {
			return nil, false, githubError(err, "релиз "+tag)
		}
		return &r, r.Prerelease, nil
	}
	if !pre {
		var r ghRelease
		err := s.apiGet(ctx, base+"/latest", &r)
		var se *fetch.StatusError
		switch {
		case err == nil:
			rel = &r
		case !errors.As(err, &se) || se.Code != http.StatusNotFound: // 404: none but pre-releases, or no such repository
			return nil, false, githubError(err, "репозиторий")
		}
		if rel != nil && !look {
			return rel, false, nil
		}
	}
	var list []ghRelease
	if err := s.apiGet(ctx, base+"?per_page=30", &list); err != nil {
		if rel != nil {
			return rel, false, nil
		}
		return nil, false, githubError(err, "репозиторий")
	}
	for i := range list {
		r := &list[i]
		if r.Draft {
			continue
		}
		hasPre = hasPre || r.Prerelease
		if rel == nil && pre {
			rel = r
		}
	}
	switch {
	case rel != nil:
		return rel, hasPre, nil
	case hasPre:
		return nil, true, errors.New("у проекта пока только предварительные версии: включите «Предварительные версии»")
	default:
		return nil, false, errors.New("у проекта нет релизов на GitHub")
	}
}

// githubError explains the API's answers: a missing repository, a token it
// refused, the hourly limit.
func githubError(err error, what string) error {
	var se *fetch.StatusError
	if !errors.As(err, &se) {
		return fmt.Errorf("GitHub не ответил: %w", err)
	}
	switch {
	case se.Code == http.StatusNotFound:
		return fmt.Errorf("на GitHub не найден %s: проверьте ссылку (закрытые репозитории не поддерживаются)", what)
	case se.Code == http.StatusUnauthorized:
		return errors.New("GitHub не принял токен MRSMITH_GITHUB_TOKEN: проверьте его или уберите из .env")
	case (se.Code == http.StatusForbidden || se.Code == http.StatusTooManyRequests) && se.Header.Get("X-RateLimit-Remaining") == "0":
		wait := ""
		if sec, err := strconv.ParseInt(se.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			if d := time.Until(time.Unix(sec, 0)); d > 0 {
				wait = fmt.Sprintf(" Лимит обновится через %d мин.", int(d.Minutes())+1)
			}
		}
		return errors.New("GitHub ограничил число запросов с этого сервера (без токена 60 в час)." + wait +
			" Чтобы лимит был 5000 в час, задайте MRSMITH_GITHUB_TOKEN.")
	}
	return fmt.Errorf("GitHub ответил %d %s", se.Code, http.StatusText(se.Code))
}

// releaseFiles lists a release's files with the names their latest/ links
// get. Two files that would share such a name keep their own names.
func releaseFiles(r *ghRelease) []File {
	var out []File
	count := map[string]int{}
	for _, a := range r.Assets {
		if !validName(a.Name) || fetch.ValidateURL(a.URL) != nil {
			continue
		}
		f := File{Name: a.Name, Size: a.Size, Source: a.URL, Stable: stableName(a.Name, r.Tag)}
		if d, ok := strings.CutPrefix(strings.ToLower(a.Digest), "sha256:"); ok && shaRe.MatchString(d) {
			f.SHA256 = d
		}
		count[f.Stable]++
		out = append(out, f)
	}
	for i := range out {
		if count[out[i].Stable] > 1 {
			out[i].Stable = out[i].Name
		}
	}
	return out
}

// stableName drops the version from a file name, with one separator next
// to it: app-v1.2.3-linux.gz of v1.2.3 becomes app-linux.gz. A name without
// the version stays as it is.
func stableName(name, tag string) string {
	for _, v := range []string{tag, strings.TrimLeft(tag, "vV")} {
		if len(v) < 2 {
			continue
		}
		for from := 0; from < len(name); {
			k := strings.Index(name[from:], v)
			if k < 0 {
				break
			}
			i, j := from+k, from+k+len(v)
			from = i + 1
			// Only a whole version: not 1.2 inside 1.2.10, not 2.3 inside v12.3.
			if i > 0 && isAlnum(name[i-1]) || j < len(name) && (isDigit(name[j]) || name[j] == '.' && j+1 < len(name) && isDigit(name[j+1])) {
				continue
			}
			if i > 0 && strings.IndexByte("-_. ", name[i-1]) >= 0 {
				i--
			} else if j < len(name) && strings.IndexByte("-_ ", name[j]) >= 0 {
				j++
			}
			out := name[:i] + name[j:]
			if validName(out) && strings.Trim(out, "-_. ") != "" && !strings.HasPrefix(out, ".") {
				return out
			}
		}
	}
	return name
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }
func isAlnum(b byte) bool { return isDigit(b) || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' }

// inspectRelease shows what a releases link offers.
func (s *Service) inspectRelease(ctx context.Context, link string, pre bool) (*Preview, error) {
	_, repo, _, _ := ReleaseLink(link)
	rel, hasPre, err := s.release(ctx, link, pre, true)
	if err != nil {
		var p *Preview
		if hasPre && !pre {
			// Only pre-releases: tell the form to offer the switch.
			p = &Preview{Kind: KindRelease, Name: repo, ID: Slug(repo), HasPrerelease: true}
		}
		return p, err
	}
	files := releaseFiles(rel)
	if len(files) == 0 {
		return nil, fmt.Errorf("в релизе %s нет файлов", rel.Tag)
	}
	return &Preview{
		Kind: KindRelease, Name: repo, ID: Slug(repo), Version: rel.Tag, Files: files,
		Prerelease: rel.Prerelease, HasPrerelease: hasPre,
	}, nil
}

// syncRelease downloads the picked files of the release the mirror follows,
// then removes the files of the one before.
func (s *Service) syncRelease(ctx context.Context, m *Mirror) error {
	rel, _, err := s.release(ctx, m.URL, m.Prerelease, false)
	if err != nil {
		return err
	}
	files := releaseFiles(rel)
	keep, todo, picked := s.plan(m, files, m.ID+"/"+versionDir(rel.Tag)+"/", func(f *File) bool { return m.picked(f.Stable) })
	if picked == 0 {
		return fmt.Errorf("в релизе %s нет выбранных файлов: откройте настройки и выберите файлы заново", rel.Tag)
	}
	if err := s.downloadAll(ctx, m.ID, files, todo); err != nil {
		return err
	}
	s.finish(m, rel.Tag, files, len(todo))
	s.setState(m.ID, func(st *State) { st.Prerelease = rel.Prerelease })
	if err := s.dropStale(m.ID, keep); err != nil {
		s.log.Warn("mirror: old files stay until the next check", "mirror", m.ID, "err", err)
	}
	return nil
}
