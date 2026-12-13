package server

import (
	"encoding/json"
	"testing"
)

// The IP endpoints answer before any database is downloaded, and only to a
// signed-in admin.
func TestIPInfoEndpoints(t *testing.T) {
	e := newEnv(t, "/")
	if r, _ := e.do("POST", "/api/ipinfo/lookup", map[string]any{"items": []string{"1.1.1.1"}}, nil); r.StatusCode != 401 && r.StatusCode != 403 {
		t.Fatalf("lookup without a session = %d", r.StatusCode)
	}
	e.login("/")
	r, body := e.do("GET", "/api/ipinfo", nil, nil)
	var st struct {
		Enabled     bool
		Bases       []any
		Attribution string
	}
	json.Unmarshal(body, &st)
	if r.StatusCode != 200 || st.Enabled || st.Bases == nil || st.Attribution == "" {
		t.Fatalf("status: %d %s", r.StatusCode, body)
	}
	r, body = e.do("POST", "/api/ipinfo/lookup", map[string]any{"items": []string{"IP-CIDR,1.2.3.0/24", "+.example.com"}}, nil)
	var lk struct {
		Ready bool
		Items []struct {
			Network string
			NotIP   bool `json:"notIp"`
		}
	}
	json.Unmarshal(body, &lk)
	if r.StatusCode != 200 || lk.Ready || len(lk.Items) != 2 || lk.Items[0].Network != "1.2.3.0/24" || !lk.Items[1].NotIP {
		t.Fatalf("lookup: %d %s", r.StatusCode, body)
	}
	many := make([]string, 501)
	if r, _ := e.do("POST", "/api/ipinfo/lookup", map[string]any{"items": many}, nil); r.StatusCode != 400 {
		t.Fatalf("too many = %d", r.StatusCode)
	}
	if r, _ := e.do("GET", "/api/ipinfo/as?q=cloud", nil, nil); r.StatusCode != 503 {
		t.Fatalf("AS search without a database = %d", r.StatusCode)
	}
	if r, _ := e.do("POST", "/api/catalog/preview", map[string]any{"kind": "site", "name": "../x"}, nil); r.StatusCode != 502 {
		t.Fatalf("bad catalog name = %d", r.StatusCode)
	}
}
