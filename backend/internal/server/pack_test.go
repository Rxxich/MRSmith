package server

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func unpack(t *testing.T, b []byte) string {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Errorf("%v: %.60q", err, b)
		return ""
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Error(err)
	}
	return string(out)
}

func TestAPIPacksAnswers(t *testing.T) {
	for _, panel := range []string{"/", "/k7x2-panel/"} {
		e := newEnv(t, panel)
		e.login(panel)
		api := panel + "api/"
		if r, b := e.do("POST", api+"buckets", map[string]any{"name": "assets"}, nil); r.StatusCode != 201 {
			t.Fatalf("bucket: %d %s", r.StatusCode, b)
		}
		file := strings.Repeat("{\"line\": 1}\n", 500)
		for i := range 12 {
			body, ct := multipartBody(nil, "file", fmt.Sprintf("a-file-with-a-long-name-%d.json", i), []byte(file))
			if r, b := e.do("POST", api+"buckets/assets/upload", body, map[string]string{"Content-Type": ct}); r.StatusCode != 201 {
				t.Fatalf("upload: %d %s", r.StatusCode, b)
			}
		}
		get := func(path, enc string) (*http.Response, []byte) {
			return e.do("GET", api+path, nil, map[string]string{"Accept-Encoding": enc})
		}

		list := "buckets/assets/list?prefix="
		r, plain := get(list, "identity")
		if r.Header.Get("Content-Encoding") != "" || r.Header.Get("Vary") != "Accept-Encoding" || !json.Valid(plain) || len(plain) < packFrom {
			t.Fatalf("plain: %v, %d bytes", r.Header, len(plain))
		}
		for _, enc := range []string{"gzip", "gzip, deflate, br, zstd"} {
			r, b := get(list, enc)
			if r.StatusCode != 200 || r.Header.Get("Content-Encoding") != "gzip" || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				t.Fatalf("%q: %d %v", enc, r.StatusCode, r.Header)
			}
			if len(b) > len(plain)/2 {
				t.Fatalf("%q: %d bytes of %d", enc, len(b), len(plain))
			}
			if got := unpack(t, b); got != string(plain) {
				t.Fatalf("%q: another answer came out: %.200s", enc, got)
			}
		}

		// Small answers, refusals and files go as they are.
		for path, status := range map[string]int{"security/map/settings": 200, "nothing/here": 404, "buckets/assets/object?key=a-file-with-a-long-name-1.json": 200} {
			r, b := get(path, "gzip")
			if r.StatusCode != status || r.Header.Get("Content-Encoding") != "" {
				t.Fatalf("%s: %d %v", path, r.StatusCode, r.Header)
			}
			if strings.HasPrefix(path, "buckets/") && string(b) != file {
				t.Fatalf("another file came: %.80q", b)
			}
		}

		// What is said about the session never tells its size, however long it is.
		for range 5 {
			e.do("POST", api+"auth/login", e.creds(), map[string]string{"User-Agent": strings.Repeat("Browser ", 40)})
		}
		for _, path := range []string{"auth/sessions", "auth/me"} {
			r, b := get(path, "gzip")
			if r.StatusCode != 200 || r.Header.Get("Content-Encoding") != "" || !json.Valid(b) {
				t.Fatalf("%s: %d %v", path, r.StatusCode, r.Header)
			}
			if path == "auth/sessions" && len(b) < packFrom {
				t.Fatalf("too short to prove a thing: %d", len(b))
			}
		}
	}
}

// Writers are used again for the next answers: many at once must not mix.
func TestPackedAnswersDoNotMix(t *testing.T) {
	r := httptest.NewRequest("GET", "/api/nodes", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			want := strings.Repeat(fmt.Sprint("server ", i, "; "), 200+i*50)
			for range 20 {
				rec := httptest.NewRecorder()
				writeJSON(mayPack(rec, r), http.StatusCreated, want)
				var got string
				if rec.Code != http.StatusCreated || rec.Header().Get("Content-Encoding") != "gzip" {
					t.Errorf("%d %v", rec.Code, rec.Header())
					return
				}
				if err := json.Unmarshal([]byte(unpack(t, rec.Body.Bytes())), &got); err != nil || got != want {
					t.Errorf("answer %d: %v", i, err)
					return
				}
			}
		})
	}
	wg.Wait()

	// What cannot be encoded still has its status and no trace of packing.
	rec := httptest.NewRecorder()
	writeJSON(mayPack(rec, r), http.StatusAccepted, make(chan int))
	if rec.Code != http.StatusAccepted || rec.Header().Get("Content-Encoding") != "" || rec.Body.Len() != 0 {
		t.Fatalf("%d %v %q", rec.Code, rec.Header(), rec.Body)
	}
}
