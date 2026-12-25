package server

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// spa serves the embedded single-page app. Unknown paths get index.html so
// client-side routes work after a reload.
type spa struct {
	files fs.FS
	index []byte
	panel string
	built time.Time
	// packed holds the text files gzipped, by name: each is packed once, when
	// it is first asked for. A proxy in front may not do it: nginx packs only
	// the types it was told, and scripts are often left out.
	packed sync.Map
}

var baseTagRe = regexp.MustCompile(`<base href="[^"]*"\s*/?>`)

func newSPA(files fs.FS, panel string) (*spa, error) {
	index, err := fs.ReadFile(files, "index.html")
	if err != nil {
		return nil, errors.New("в сборке нет index.html — сначала соберите фронтенд")
	}
	if !baseTagRe.Match(index) {
		return nil, errors.New(`index.html должен содержать <base href="/">`)
	}
	index = baseTagRe.ReplaceAll(index, []byte(`<base href="`+panel+`">`))
	return &spa{files: files, index: index, panel: panel, built: time.Now()}, nil
}

func (s *spa) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !safeMethod(r.Method) {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, s.panel)
	rel = strings.TrimPrefix(path.Clean("/"+rel), "/")
	if rel != "" && rel != "index.html" {
		if f, err := s.files.Open(rel); err == nil {
			st, err := f.Stat()
			f.Close()
			if err == nil && !st.IsDir() {
				if strings.HasPrefix(rel, "assets/") || strings.HasPrefix(rel, "earth/") {
					// Vite puts a content hash in every asset name; the pictures
					// of the Earth lie in a folder with a number of their own.
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					w.Header().Set("Cache-Control", "no-cache")
				}
				if !s.servePacked(w, r, rel) {
					http.ServeFileFS(w, r, s.files, rel)
				}
				return
			}
		}
		if strings.HasPrefix(rel, "assets/") || path.Ext(rel) != "" {
			http.NotFound(w, r)
			return
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "index.html", s.built, bytes.NewReader(s.index))
}

// servePacked answers with the gzipped file when it is a text one and the
// browser takes gzip.
func (s *spa) servePacked(w http.ResponseWriter, r *http.Request, name string) bool {
	switch path.Ext(name) {
	case ".js", ".css", ".json", ".svg":
	default:
		return false
	}
	w.Header().Add("Vary", "Accept-Encoding")
	if r.Header.Get("Range") != "" || !acceptsGzip(r) {
		return false
	}
	v, ok := s.packed.Load(name)
	if !ok {
		raw, err := fs.ReadFile(s.files, name)
		if err != nil {
			return false
		}
		var buf bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		_, _ = zw.Write(raw)
		_ = zw.Close()
		v, _ = s.packed.LoadOrStore(name, buf.Bytes())
	}
	body := v.([]byte)
	h := w.Header()
	h.Set("Content-Type", mime.TypeByExtension(path.Ext(name)))
	h.Set("Content-Encoding", "gzip")
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, bytes.NewReader(body))
	}
	return true
}

// acceptsGzip reads Accept-Encoding: gzip or *, unless refused by q=0.
func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, q, _ := strings.Cut(strings.TrimSpace(part), ";")
		name = strings.ToLower(strings.TrimSpace(name))
		if name != "gzip" && name != "*" {
			continue
		}
		v, ok := strings.CutPrefix(strings.ReplaceAll(q, " ", ""), "q=")
		if !ok {
			return true
		}
		f, err := strconv.ParseFloat(v, 64)
		return err == nil && f > 0
	}
	return false
}
