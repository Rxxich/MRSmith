package certs

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeCF keeps the records of one zone, example.com.
type fakeCF struct {
	recs  map[string]map[string]any
	seq   int
	calls []string
}

func (f *fakeCF) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	ok := func(v any) { json.NewEncoder(w).Encode(map[string]any{"success": true, "result": v}) }
	if r.Header.Get("Authorization") != "Bearer cf-secret-token-1234" {
		w.WriteHeader(403)
		json.NewEncoder(w).Encode(map[string]any{"success": false, "errors": []map[string]any{{"message": "Authentication error"}}})
		return
	}
	switch {
	case r.URL.Path == "/zones":
		if r.URL.Query().Get("name") == "example.com" {
			ok([]map[string]any{{"id": "z1"}})
		} else {
			ok([]any{})
		}
	case r.Method == http.MethodGet && r.URL.Path == "/zones/z1/dns_records":
		var out []any
		for _, rec := range f.recs {
			if rec["name"] == r.URL.Query().Get("name") && (r.URL.Query().Get("type") == "" || rec["type"] == r.URL.Query().Get("type")) {
				out = append(out, rec)
			}
		}
		ok(out)
	case r.Method == http.MethodPost:
		var rec map[string]any
		json.NewDecoder(r.Body).Decode(&rec)
		f.seq++
		rec["id"] = string(rune('a' + f.seq))
		f.recs[rec["id"].(string)] = rec
		ok(rec)
	case r.Method == http.MethodPatch:
		id := strings.TrimPrefix(r.URL.Path, "/zones/z1/dns_records/")
		f.recs[id]["content"] = "patched"
		ok(f.recs[id])
	case r.Method == http.MethodDelete:
		delete(f.recs, strings.TrimPrefix(r.URL.Path, "/zones/z1/dns_records/"))
		ok(map[string]any{})
	default:
		w.WriteHeader(404)
	}
}

func TestARecords(t *testing.T) {
	s, _, _, _ := newService(t)
	f := &fakeCF{recs: map[string]map[string]any{
		"c": {"id": "c", "type": "CNAME", "name": "www.example.com", "content": "example.com"},
	}}
	srv := httptest.NewServer(f)
	defer srv.Close()
	old := cloudflareAPI
	cloudflareAPI = srv.URL
	defer func() { cloudflareAPI = old }()
	acc, _ := s.CreateAccount(AccountInput{Name: "CF", Provider: "cloudflare", Creds: map[string]string{"token": "cf-secret-token-1234"}})

	if err := s.SetARecord(acc.ID, "node.example.com", "203.0.113.7"); err != nil {
		t.Fatal(err)
	}
	var made map[string]any
	for _, r := range f.recs {
		if r["name"] == "node.example.com" {
			made = r
		}
	}
	if made == nil || made["type"] != "A" || made["content"] != "203.0.113.7" || made["proxied"] != false {
		t.Fatalf("record: %v", made)
	}
	// The same address again: nothing to change.
	f.calls = nil
	if err := s.SetARecord(acc.ID, "node.example.com", "203.0.113.7"); err != nil || strings.Contains(strings.Join(f.calls, ","), "PATCH") {
		t.Fatalf("unchanged record touched: %v %v", err, f.calls)
	}
	if err := s.SetARecord(acc.ID, "node.example.com", "203.0.113.8"); err != nil || made["content"] != "patched" {
		t.Fatalf("a new address must change the record: %v %v", err, made)
	}
	if err := s.SetARecord(acc.ID, "www.example.com", "203.0.113.7"); err == nil || !strings.Contains(err.Error(), "CNAME") {
		t.Fatalf("a CNAME must stay: %v", err)
	}
	if err := s.SetARecord(acc.ID, "node.other.org", "203.0.113.7"); err == nil || !strings.Contains(err.Error(), "зону") {
		t.Fatalf("an unknown zone: %v", err)
	}
	if err := s.SetARecord(acc.ID, "x.example.com", "2001:db8::1"); err == nil {
		t.Fatal("only IPv4 for A records")
	}
	// Removing leaves a record that points elsewhere.
	if err := s.DeleteARecord(acc.ID, "node.example.com", "203.0.113.9"); err != nil || len(f.recs) != 2 {
		t.Fatalf("a foreign record removed: %v %d", err, len(f.recs))
	}
	if err := s.DeleteARecord(acc.ID, "node.example.com", "patched"); err != nil || len(f.recs) != 1 {
		t.Fatalf("own record not removed: %v %d", err, len(f.recs))
	}
	bad, _ := s.CreateAccount(AccountInput{Name: "CF2", Provider: "cloudflare", Creds: map[string]string{"token": "wrong-token-0000"}})
	if err := s.SetARecord(bad.ID, "node.example.com", "203.0.113.7"); err == nil || !strings.Contains(err.Error(), "прав") {
		t.Fatalf("a refused token must say so: %v", err)
	}
}
