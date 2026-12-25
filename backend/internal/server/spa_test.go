package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSPAPacksText(t *testing.T) {
	script := strings.Repeat("const anvil = 'hammer';\n", 400)
	files := fstest.MapFS{
		"index.html":        {Data: []byte(`<html><head><base href="/"></head></html>`)},
		"assets/app-1.js":   {Data: []byte(script)},
		"assets/font.woff2": {Data: []byte("not text")},
		"earth/1/d_0.avif":  {Data: []byte("a picture")},
		"favicon.svg":       {Data: []byte("<svg/>")},
	}
	s, err := newSPA(files, "/")
	if err != nil {
		t.Fatal(err)
	}
	get := func(name, enc string, more ...string) *http.Response {
		r := httptest.NewRequest("GET", name, nil)
		if enc != "" {
			r.Header.Set("Accept-Encoding", enc)
		}
		if len(more) > 0 {
			r.Header.Set("Range", more[0])
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w.Result()
	}
	// The map's pictures are megabytes: a browser must not ask for them twice.
	if h := get("/earth/1/d_0.avif", "gzip").Header; !strings.Contains(h.Get("Cache-Control"), "immutable") || h.Get("Content-Type") != "image/avif" || h.Get("Content-Encoding") != "" {
		t.Fatalf("a picture of the Earth: %v", h)
	}
	if h := get("/favicon.svg", "").Header; h.Get("Cache-Control") != "no-cache" {
		t.Fatalf("a file without a version is kept: %v", h)
	}
	for _, enc := range []string{"gzip", "br, gzip;q=0.8", "*"} {
		// twice: packed now, and from what was packed
		for range 2 {
			res := get("/assets/app-1.js", enc)
			if res.Header.Get("Content-Encoding") != "gzip" || !strings.Contains(res.Header.Get("Content-Type"), "javascript") || res.Header.Get("Vary") != "Accept-Encoding" {
				t.Fatalf("%q: headers %v", enc, res.Header)
			}
			if !strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
				t.Fatalf("no lasting cache: %v", res.Header)
			}
			b, _ := io.ReadAll(res.Body)
			if len(b) > len(script)/4 {
				t.Fatalf("%d bytes of %d", len(b), len(script))
			}
			zr, err := gzip.NewReader(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			if got, _ := io.ReadAll(zr); string(got) != script {
				t.Fatal("another script came out")
			}
		}
	}
	for _, enc := range []string{"", "br", "gzip;q=0", "identity"} {
		res := get("/assets/app-1.js", enc)
		b, _ := io.ReadAll(res.Body)
		if res.Header.Get("Content-Encoding") != "" || string(b) != script || res.Header.Get("Vary") == "" {
			t.Fatalf("%q: headers %v, %d bytes", enc, res.Header, len(b))
		}
	}
	if res := get("/assets/app-1.js", "gzip", "bytes=0-4"); res.StatusCode != http.StatusPartialContent || res.Header.Get("Content-Encoding") != "" {
		t.Fatalf("a part: %d %v", res.StatusCode, res.Header)
	}
	if res := get("/assets/font.woff2", "gzip"); res.Header.Get("Content-Encoding") != "" {
		t.Fatal("a font is packed already")
	}
	if res := get("/assets/gone-2.js", "gzip"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("a missing script: %d", res.StatusCode)
	}
	if res := get("/infra/nodes", "gzip"); !strings.Contains(res.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("a page: %v", res.Header)
	}
}
