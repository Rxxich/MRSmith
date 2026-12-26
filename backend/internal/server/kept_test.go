package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maxmind/mmdbwriter"
	"github.com/maxmind/mmdbwriter/mmdbtype"

	"mrsmith/internal/ipinfo"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/prefs"
	"mrsmith/internal/store"
	"mrsmith/internal/telemetry"
)

// russianBase puts a base behind the panel in which 5.45.0.0/16 is Russian
// and belongs to AS64500.
func (e *env) russianBase() {
	e.t.Helper()
	dir := e.t.TempDir()
	for typ, rec := range map[string]mmdbtype.Map{
		"asn":     {"autonomous_system_number": mmdbtype.Uint32(64500), "autonomous_system_organization": mmdbtype.String("Test")},
		"country": {"country": mmdbtype.Map{"iso_code": mmdbtype.String("RU"), "names": mmdbtype.Map{"en": mmdbtype.String("Russia")}}},
	} {
		w, err := mmdbwriter.New(mmdbwriter.Options{DatabaseType: map[string]string{"asn": "DBIP-ASN-Lite", "country": "DBIP-Country-Lite"}[typ], Languages: []string{"en"}})
		if err != nil {
			e.t.Fatal(err)
		}
		_, n, _ := net.ParseCIDR("5.45.0.0/16")
		if err := w.Insert(n, rec); err != nil {
			e.t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, typ+"-2026-12.mmdb"))
		if err != nil {
			e.t.Fatal(err)
		}
		if _, err := w.WriteTo(f); err != nil {
			e.t.Fatal(err)
		}
		f.Close()
	}
	ipi, err := ipinfo.New(dir, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(ipi.Close)
	e.app.ipinfo = ipi
}

// TestDeletedNodeComesBack: a node deleted with its data returns with its
// charts, logs and certificates, its bans do not count meanwhile, and one
// deleted for good leaves nothing.
func TestDeletedNodeComesBack(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	now := time.Now().UTC()
	info := nodeproto.Info{Hostname: "de-1", Arch: "amd64", CPUs: 2, MemTotal: 4 << 30, Mode: nodeproto.ModeManage, Addrs: []string{"203.0.113.9"}}
	enroll := func(body any, info nodeproto.Info) (int, nodeproto.EnrollResponse) {
		t.Helper()
		_, b := e.do("POST", "/api/nodes/codes", body, nil)
		var code struct{ Code, Now string }
		json.Unmarshal(b, &code)
		if code.Now == "" {
			t.Fatalf("code: %s", b)
		}
		r, b := e.agentDo(nodeproto.PathEnroll, "", nodeproto.EnrollRequest{Code: code.Code, Info: info})
		var out nodeproto.EnrollResponse
		json.Unmarshal(b, &out)
		return r.StatusCode, out
	}
	has := func(path string, want ...string) {
		t.Helper()
		_, b := e.do("GET", path, nil, nil)
		for _, w := range want {
			if no, not := strings.CutPrefix(w, "!"); strings.Contains(string(b), strings.TrimPrefix(w, "!")) == not {
				t.Fatalf("%s: want %q (%q) in %s", path, w, no, b)
			}
		}
	}

	_, de := enroll(nil, info)
	_, b := e.do("POST", "/api/certs/accounts", map[string]any{"provider": "cloudflare", "creds": map[string]string{"token": "cf-token-abcdef"}}, nil)
	var acc, cert struct{ ID string }
	json.Unmarshal(b, &acc)
	_, b = e.do("POST", "/api/certs", map[string]any{"domains": []string{"example.com"}, "account": acc.ID, "deploy": []map[string]string{{"node": de.NodeID, "target": "nginx"}}}, nil)
	json.Unmarshal(b, &cert)
	e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: info,
		Samples: []nodeproto.Metrics{{At: now.Add(-20 * time.Second), CPU: 5}, {At: now.Add(-10 * time.Second), CPU: 7}},
		Xray: []nodeproto.XrayWindow{{From: now.Add(-5 * time.Minute).Truncate(5 * time.Minute),
			Conns: []nodeproto.XrayConn{{User: "101", IP: "1.2.3.4", N: 3}}, Dests: []nodeproto.XrayDest{{User: "101", Host: "www.x.com", N: 3}}}},
		XrayErrors: []nodeproto.LogLine{{At: now, Level: "error", Text: "boom"}},
		CrowdSec:   []nodeproto.Decision{{ID: 7, Value: "6.6.6.6", Scope: "Ip", Type: "ban", Scenario: "ssh", Until: now.Add(time.Hour)}},
	})
	has("/api/security/decisions", `"active":1`)

	if r, b := e.do("DELETE", "/api/nodes/"+de.NodeID+"?keep=1", nil, nil); r.StatusCode != 204 {
		t.Fatalf("shelve: %d %s", r.StatusCode, b)
	}
	has("/api/nodes", `"nodes":[]`, `"kept":[{"id":"`+de.NodeID)
	has("/api/certs/"+cert.ID, `"deploy":[]`)
	has("/api/security/decisions", `"active":0`)
	has("/api/xray?range=hour", `"conns":3`)
	if r, _ := e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: info}); r.StatusCode != 401 {
		t.Fatalf("a deleted node is let in: %d", r.StatusCode)
	}

	if r, b := e.do("POST", "/api/nodes/kept/"+de.NodeID+"/restore", nil, nil); r.StatusCode != 204 {
		t.Fatalf("restore: %d %s", r.StatusCode, b)
	}
	has("/api/nodes", `"kept":[]`, de.NodeID)
	has("/api/certs/"+cert.ID, `"node":"`+de.NodeID+`"`, `"target":"nginx"`)
	has("/api/security/decisions", `"active":1`)
	if r, _ := e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: info}); r.StatusCode != 200 {
		t.Fatalf("its agent: %d", r.StatusCode)
	}

	// On line nobody takes its place, neither by a code nor by likeness.
	if r, _ := e.do("POST", "/api/nodes/codes", map[string]any{"node": de.NodeID}, nil); r.StatusCode != 409 {
		t.Fatalf("a code for a node on line: %d", r.StatusCode)
	}

	// Deleted with its data, then its system is installed anew.
	e.do("DELETE", "/api/nodes/"+de.NodeID+"?keep=1", nil, nil)
	again := info
	again.Hostname = "debian"
	_, res := enroll(nil, again)
	if res.NodeID != de.NodeID || res.Name != "de-1" {
		t.Fatalf("not recognised: %+v", res)
	}
	has("/api/certs/"+cert.ID, `"node":"`+de.NodeID+`"`)
	has("/api/security/decisions", `"active":0`) // the bans went with the system
	has("/api/xray?range=hour", `"conns":3`)
	has("/api/nodes/"+de.NodeID, `"name":"de-1"`, `"hostname":"debian"`)

	// For good.
	e.do("DELETE", "/api/nodes/"+de.NodeID+"?keep=1", nil, nil)
	if r, _ := e.do("DELETE", "/api/nodes/kept/"+de.NodeID, nil, nil); r.StatusCode != 204 {
		t.Fatalf("erase: %d", r.StatusCode)
	}
	has("/api/nodes", `"kept":[]`)
	has("/api/xray?range=hour", `"conns":0`)
	has("/api/xray/errors", `"total":0`)
	if r, _ := e.do("POST", "/api/nodes/kept/"+de.NodeID+"/restore", nil, nil); r.StatusCode != 404 {
		t.Fatalf("restored after it was erased: %d", r.StatusCode)
	}
	if _, res := enroll(map[string]any{"fresh": true}, again); res.NodeID == de.NodeID || res.Name != "" {
		t.Fatalf("a new server: %+v", res)
	}
	if e.app.db.Count(store.NodesKept) != 0 {
		t.Fatal("a kept record is left")
	}
}

func TestClearXrayErrors(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	a, b := e.enrollNode("a"), e.enrollNode("b")
	line := func(token, text string) {
		e.agentDo(nodeproto.PathSync, token, nodeproto.SyncRequest{XrayErrors: []nodeproto.LogLine{{At: time.Now().UTC(), Level: "error", Text: text}}})
	}
	total := func(want string) {
		t.Helper()
		if _, b := e.do("GET", "/api/xray/errors", nil, nil); !strings.Contains(string(b), `"total":`+want) {
			t.Fatalf("want %s: %s", want, b)
		}
	}
	line(a.Token, "one")
	line(b.Token, "two")
	total("2")
	if r, _ := e.do("DELETE", "/api/xray/errors?node="+a.NodeID, nil, nil); r.StatusCode != 204 && r.StatusCode != 200 {
		t.Fatalf("clear = %d", r.StatusCode)
	}
	total("1")
	e.do("DELETE", "/api/xray/errors", nil, nil)
	total("0")
	line(a.Token, "three") // and new ones are written down
	total("1")
}

// TestNetworksNotRussian: the filter leaves out the networks the admin says.
func TestNetworksNotRussian(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	put := func(body any) (int, string) {
		r, b := e.do("PUT", "/api/xray/russian", body, nil)
		return r.StatusCode, string(b)
	}
	list := func() string {
		_, b := e.do("GET", "/api/xray/russian/list", nil, nil)
		var out struct{ Skip string }
		json.Unmarshal(b, &out)
		return out.Skip
	}
	if n, b := put(map[string]any{"skip": "AS13238 # Яндекс\n47764, as13238"}); n != 200 {
		t.Fatalf("%d %s", n, b)
	}
	if got := list(); got != "AS13238 # Яндекс\nAS47764" {
		t.Fatalf("saved %q", got)
	}
	if n, b := put(map[string]any{"add": "AS8359 # MTS"}); n != 200 {
		t.Fatalf("%d %s", n, b)
	}
	if got := list(); got != "AS13238 # Яндекс\nAS47764\nAS8359 # MTS" {
		t.Fatalf("one more: %q", got)
	}
	if n, _ := put(map[string]any{"skip": "yandex.ru"}); n != 400 {
		t.Fatalf("a domain taken for a network: %d", n)
	}
	if n, _ := put(map[string]any{"on": true}); n != 200 || !strings.Contains(list(), "AS8359") {
		t.Fatalf("another setting drops the networks: %d %q", n, list())
	}

	e.russianBase()
	p := prefs.Load(e.app.db)
	why := e.app.ruWhy(p)
	if why("5.45.1.1") != telemetry.RuAS || why("ya.ru") != telemetry.RuZone {
		t.Fatalf("a Russian network: %q %q", why("5.45.1.1"), why("ya.ru"))
	}
	before := e.app.ruVersion(p)
	put(map[string]any{"add": "AS64500 # Test"})
	p = prefs.Load(e.app.db)
	if got := e.app.ruWhy(p)("5.45.1.1"); got != "" {
		t.Fatalf("left out, and still %q", got)
	}
	if e.app.ruVersion(p) == before {
		t.Fatal("remembered answers would stay")
	}
	put(map[string]any{"skip": ""})
	if got := e.app.ruWhy(prefs.Load(e.app.db))("5.45.1.1"); got == "" || list() != "" {
		t.Fatalf("an empty list: %q %q", got, list())
	}
}

// TestNodesWithoutTheFilter: «Россия» passes over the nodes the admin ticked.
func TestNodesWithoutTheFilter(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	home, away := e.enrollNode("home"), e.enrollNode("away")
	for i, token := range []string{home.Token, away.Token} {
		e.agentDo(nodeproto.PathSync, token, nodeproto.SyncRequest{Xray: []nodeproto.XrayWindow{{
			From:  time.Now().UTC().Add(-5 * time.Minute).Truncate(5 * time.Minute),
			Conns: []nodeproto.XrayConn{{User: "101", IP: "1.2.3.4", N: 9}},
			Dests: []nodeproto.XrayDest{{User: "101", Host: "ozon.ru", N: 4 + 3*i}}}}})
	}
	put := func(body any) (out ruWatch) {
		t.Helper()
		r, b := e.do("PUT", "/api/xray/russian", body, nil)
		if err := json.Unmarshal(b, &out); err != nil || r.StatusCode != 200 {
			t.Fatalf("%d %s", r.StatusCode, b)
		}
		return out
	}
	saved := func() []string {
		_, b := e.do("GET", "/api/xray/russian/list", nil, nil)
		var out struct{ Free []string }
		json.Unmarshal(b, &out)
		return out.Free
	}
	total := func(want string) {
		t.Helper()
		if _, b := e.do("GET", "/api/xray?range=hour&ru=1", nil, nil); !strings.Contains(string(b), `"conns":`+want+`,`) {
			t.Fatalf("want %s connections: %s", want, b)
		}
	}
	if w := put(map[string]any{"on": true}); w.Report.Conns != 11 {
		t.Fatalf("both nodes: %+v", w.Report)
	}
	total("11")
	if w := put(map[string]any{"free": []string{home.NodeID, "no-such-node", home.NodeID}}); w.Report.Conns != 7 || !slices.Equal(w.Free, []string{home.NodeID}) {
		t.Fatalf("without one: %+v %v", w.Report, w.Free)
	}
	total("7")
	if put(map[string]any{"skip": "AS13238"}); !slices.Equal(saved(), []string{home.NodeID}) {
		t.Fatalf("another setting drops the nodes: %v", saved())
	}
	// A deleted node with its data kept is not in the list to tick, and must
	// not come back with the filter on.
	if r, _ := e.do("DELETE", "/api/nodes/"+home.NodeID+"?keep=1", nil, nil); r.StatusCode != 204 {
		t.Fatal(r.StatusCode)
	}
	if put(map[string]any{"free": []string{}}); !slices.Equal(saved(), []string{home.NodeID}) {
		t.Fatalf("a kept node: %v", saved())
	}
	if r, _ := e.do("PUT", "/api/xray/russian", map[string]any{"free": "x"}, nil); r.StatusCode != 400 {
		t.Fatalf("not a list = %d", r.StatusCode)
	}
}
