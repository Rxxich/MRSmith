package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEditTextFiles(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	if r, b := e.do("POST", "/api/buckets", map[string]any{"name": "conf", "public": true}, nil); r.StatusCode != 201 {
		t.Fatalf("bucket: %d %s", r.StatusCode, b)
	}
	upload := func(name, content string) string {
		body, ct := multipartBody(nil, "file", name, []byte(content))
		r, b := e.do("POST", "/api/buckets/conf/upload", body, map[string]string{"Content-Type": ct})
		if r.StatusCode != 201 {
			t.Fatalf("upload %s: %d %s", name, r.StatusCode, b)
		}
		var objs []struct{ SHA256 string }
		var one struct{ SHA256 string }
		if json.Unmarshal(b, &objs) == nil && len(objs) > 0 {
			return objs[0].SHA256
		}
		json.Unmarshal(b, &one)
		return one.SHA256
	}
	save := func(key, content, sha string) (int, string) {
		r, b := e.do("PUT", "/api/buckets/conf/text?key="+key, map[string]string{"content": content, "sha256": sha}, nil)
		return r.StatusCode, string(b)
	}

	sha := upload("app.json", `{"a": 1}`)
	if code, b := save("app.json", "{\n  \"a\": 2,\n}", sha); code != 400 || !strings.Contains(b, "строка 3") {
		t.Fatalf("broken JSON: %d %s", code, b)
	}
	if code, b := save("app.json", `{"a": 2}`, sha); code != 200 {
		t.Fatalf("save JSON: %d %s", code, b)
	}
	if r, got := e.do("GET", "/f/conf/app.json", nil, nil); r.StatusCode != 200 || string(got) != `{"a": 2}` {
		t.Fatalf("public file after edit: %d %s", r.StatusCode, got)
	}
	// The editor opened the old version: refuse to overwrite.
	if code, _ := save("app.json", `{"a": 3}`, sha); code != 409 {
		t.Fatalf("stale save = %d", code)
	}

	sha = upload("rules.yaml", "payload:\n  - a.example\n")
	if code, b := save("rules.yaml", "payload:\n  - a\n - b\n", sha); code != 400 || !strings.Contains(b, "YAML") {
		t.Fatalf("broken YAML: %d %s", code, b)
	}
	sha = upload("logo.svg", `<svg xmlns="http://www.w3.org/2000/svg"></svg>`)
	if code, b := save("logo.svg", `<svg><g></svg>`, sha); code != 400 || !strings.Contains(b, "закрыт тегом") {
		t.Fatalf("broken SVG: %d %s", code, b)
	}
	if code, b := save("logo.svg", `<svg xmlns="http://www.w3.org/2000/svg"><circle r="4"/></svg>`, sha); code != 200 {
		t.Fatalf("save SVG: %d %s", code, b)
	}
	sha = upload("list.txt", "a.example\n")
	if code, b := save("list.txt", "anything goes {[", sha); code != 200 {
		t.Fatalf("save TXT: %d %s", code, b)
	}
	upload("app.bin", "\x00\x01")
	if code, _ := save("app.bin", "x", ""); code != 400 {
		t.Fatalf("binary file = %d", code)
	}
	if code, _ := save("missing.txt", "x", ""); code != 404 {
		t.Fatalf("missing file = %d", code)
	}
	// Buckets the panel fills itself stay read-only.
	if r, _ := e.do("PUT", "/api/buckets/downloads/text?key=x.txt", map[string]string{"content": "x"}, nil); r.StatusCode != 403 {
		t.Fatalf("managed bucket = %d", r.StatusCode)
	}
}
