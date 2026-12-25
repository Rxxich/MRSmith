// Package mirror keeps copies of files from GitHub and other sites in the
// panel's storage, so clients can download them from your domain where the
// original is slow or blocked.
//
// A mirror follows one link:
//
//   - a manifest.json that lists files with their links (and, optionally,
//     checksums). The panel downloads the picked files and publishes a copy
//     of the manifest in which only the links of mirrored files point at
//     the panel; every other field stays as it was unless the user sets
//     fields of their own (Mirror.Fields).
//   - a single file, e.g. .../releases/latest/download/App-setup.exe. The
//     panel keeps a copy under a stable link and downloads it again when
//     the original changes.
//   - the releases of a GitHub repository, e.g. github.com/owner/app/releases.
//     The panel asks the GitHub API for the newest release and keeps the
//     picked files of it; a file is recognised in the next release by its
//     name without the version.
//
// Both are checked again on a schedule.
package mirror

import (
	"encoding/json"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/fetch"
)

const (
	KindManifest = "manifest"
	KindFile     = "file"
	KindRelease  = "release"

	StatusPending = "pending"
	StatusSyncing = "syncing"
	StatusOK      = "ok"
	StatusError   = "error"

	manifestName = "manifest.json"
	maxMirrors   = 50
)

// MaxIntervalHours caps the pause between checks: four weeks. 0 checks
// only on request.
const MaxIntervalHours = 4 * 7 * 24

type Mirror struct {
	// ID names the mirror's folder in the bucket and never changes.
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"` // manifest | file
	URL  string `json:"url"`
	// All mirrors every file the manifest lists, including ones added
	// later; otherwise only the files named in Assets (for releases: their
	// names without the version, File.Stable).
	All           bool     `json:"all,omitempty"`
	Assets        []string `json:"assets,omitempty"`
	IntervalHours int      `json:"intervalHours"`
	// Fields are set on the manifest copy over the original's top-level
	// fields on every sync (e.g. a minimal version); null removes a field.
	Fields map[string]json.RawMessage `json:"fields,omitempty"`
	// Prerelease lets a release mirror take pre-releases too.
	Prerelease bool `json:"prerelease,omitempty"`
	// BaseURL is the panel's public address the manifest links are built
	// from, as the browser saw it; MRSMITH_PUBLIC_URL wins when set.
	BaseURL   string    `json:"baseUrl"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	State     State     `json:"state"`
}

type State struct {
	Status string `json:"status"`
	// Version is the manifest's version, or the release tag a file link
	// led to.
	Version string `json:"version,omitempty"`
	// Prerelease: the release mirrored is a pre-release.
	Prerelease  bool      `json:"prerelease,omitempty"`
	CheckedAt   time.Time `json:"checkedAt,omitzero"`
	SyncedAt    time.Time `json:"syncedAt,omitzero"`
	NextCheckAt time.Time `json:"nextCheckAt,omitzero"`
	Error       string    `json:"error,omitempty"`
	Files       []File    `json:"files,omitempty"`
	// Bytes is the size of the mirrored files.
	Bytes    int64     `json:"bytes"`
	Progress *Progress `json:"progress,omitempty"`
}

// File is one file of the manifest, or the mirrored file itself.
type File struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256,omitempty"`
	// Stable is the name in <id>/latest/ links: for a release file, the
	// name without the version, so the link outlives the version.
	Stable string `json:"stable,omitempty"`
	// Source is the original link.
	Source   string `json:"source"`
	Picked   bool   `json:"picked"`
	Mirrored bool   `json:"mirrored"`
	// Key is the file's path in the bucket once mirrored.
	Key string `json:"key,omitempty"`
	// ETag and LastModified of the original, to notice a new version of
	// a single file without downloading it.
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"lastModified,omitempty"`
}

// Progress shows a download in progress.
type Progress struct {
	File  string `json:"file"`
	Index int    `json:"index"` // 1-based among the files to download
	Count int    `json:"count"`
	Done  int64  `json:"done"`
	Total int64  `json:"total"`
}

// Input is what a user sets on a mirror.
type Input struct {
	ID            string                     `json:"id"`
	Name          string                     `json:"name"`
	Kind          string                     `json:"kind"`
	URL           string                     `json:"url"`
	All           bool                       `json:"all"`
	Assets        []string                   `json:"assets"`
	IntervalHours int                        `json:"intervalHours"`
	Fields        map[string]json.RawMessage `json:"fields"`
	Prerelease    bool                       `json:"prerelease"`
	BaseURL       string                     `json:"baseUrl"`
}

const maxFields = 16 << 10

// checkFields validates the fields set on a manifest copy.
func checkFields(fields map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	if len(fields) == 0 {
		return nil, nil
	}
	size := 0
	out := make(map[string]json.RawMessage, len(fields))
	for k, v := range fields {
		k = strings.TrimSpace(k)
		switch {
		case k == "" || len(k) > 100:
			return nil, invalid("поля манифеста: имя поля от 1 до 100 символов")
		case k == "assets":
			return nil, invalid("поля манифеста: список файлов assets ведёт панель, его менять нельзя")
		case !json.Valid(v):
			return nil, invalid("поля манифеста: у поля %s значение не JSON", k)
		}
		size += len(k) + len(v)
		out[k] = v
	}
	if size > maxFields {
		return nil, invalid("поля манифеста: не больше %d КБ", maxFields>>10)
	}
	return out, nil
}

var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,59}$`)

// ValidID tells whether a mirror may live in a folder of that name.
func ValidID(id string) bool { return idRe.MatchString(id) && !strings.Contains(id, "..") }

func invalid(format string, a ...any) error { return apperr.Bad(format, a...) }

func (in *Input) normalize() error {
	in.ID = strings.ToLower(strings.TrimSpace(in.ID))
	in.Name = strings.TrimSpace(in.Name)
	in.URL = strings.TrimSpace(in.URL)
	in.BaseURL = strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
	if err := fetch.ValidateURL(in.URL); err != nil {
		return invalid("ссылка: %v", err)
	}
	if in.Kind != KindManifest && in.Kind != KindFile && in.Kind != KindRelease {
		return invalid("сначала проверьте ссылку: панель определит, манифест это или файл")
	}
	if in.Name == "" {
		in.Name = NameFromURL(in.URL)
	}
	if n := len([]rune(in.Name)); n == 0 || n > 80 {
		return invalid("название: от 1 до 80 символов")
	}
	if in.ID == "" {
		in.ID = Slug(in.Name)
	}
	if !ValidID(in.ID) {
		return invalid("папка: латинские буквы в нижнем регистре, цифры, точка, дефис и подчёркивание, до 60 символов")
	}
	if in.IntervalHours < 0 || in.IntervalHours > MaxIntervalHours {
		return invalid("проверка обновлений: от часа до 4 недель, либо только вручную")
	}
	if in.Kind != KindRelease {
		in.Prerelease = false
	}
	if in.Kind == KindRelease {
		if _, _, _, ok := ReleaseLink(in.URL); !ok {
			return invalid("ссылка: нужна страница релизов на GitHub, например https://github.com/владелец/проект/releases")
		}
		in.Fields = nil
	}
	if in.Kind == KindFile {
		in.All, in.Assets, in.Fields = false, nil, nil
		if FileName(in.URL) == "" {
			return invalid("по ссылке не понять имя файла: она должна заканчиваться именем, например …/download/App-setup.exe")
		}
	} else {
		names := in.Assets[:0]
		for _, a := range in.Assets {
			a = strings.TrimSpace(a)
			if validName(a) && !slices.Contains(names, a) {
				names = append(names, a)
			}
		}
		in.Assets = names
		if !in.All && len(in.Assets) == 0 {
			return invalid("выберите хотя бы один файл или «все файлы»")
		}
		if in.Kind == KindManifest {
			var err error
			if in.Fields, err = checkFields(in.Fields); err != nil {
				return err
			}
		}
	}
	if in.BaseURL != "" {
		if err := fetch.ValidateURL(in.BaseURL); err != nil {
			return invalid("адрес панели: %v", err)
		}
	}
	return nil
}

func validName(n string) bool {
	return n != "" && n != "." && n != ".." && len(n) <= 200 && !strings.ContainsAny(n, "/\\\x00")
}

// picked reports whether a manifest file is mirrored.
func (m *Mirror) picked(name string) bool {
	return m.All || slices.Contains(m.Assets, name)
}

// FileName is the last part of a link's path: the file name to keep.
func FileName(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	name := path.Base(u.Path)
	if !validName(name) || name == "/" {
		return ""
	}
	return name
}

var ghRepoRe = regexp.MustCompile(`^/([^/]+)/([^/]+)/`)

// NameFromURL suggests a name for a mirror: the repository for a GitHub
// link, else the file name or the host.
func NameFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if fetch.IsGitHubHost(u.Hostname()) {
		if m := ghRepoRe.FindStringSubmatch(u.Path); m != nil {
			if n := FileName(raw); n != "" && n != manifestName {
				return n
			}
			return m[2]
		}
	}
	if n := FileName(raw); n != "" && n != manifestName {
		return n
	}
	return u.Hostname()
}

var slugBad = regexp.MustCompile(`[^a-z0-9._-]+`)

// Slug turns a name into a folder name.
func Slug(name string) string {
	s := slugBad.ReplaceAllString(strings.ToLower(name), "-")
	s = strings.Trim(s, "-._")
	for strings.Contains(s, "..") {
		s = strings.ReplaceAll(s, "..", ".")
	}
	if len(s) > 60 {
		s = strings.Trim(s[:60], "-._")
	}
	if s == "" {
		s = "mirror"
	}
	return s
}
