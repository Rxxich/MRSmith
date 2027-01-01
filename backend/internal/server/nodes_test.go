package server

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/certs"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/telemetry"
)

// agentDo calls the agent API the way the agent does: no cookie, no CSRF.
func (e *env) agentDo(path, token string, body any) (*http.Response, []byte) {
	e.t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", e.srv.URL+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, b
}

func TestNodeAgentFlow(t *testing.T) {
	e := newEnv(t, "/panel/")
	e.login("/panel/")

	r, b := e.do("POST", "/panel/api/nodes/codes", nil, nil)
	if r.StatusCode != 200 {
		t.Fatalf("code: %d %s", r.StatusCode, b)
	}
	var code struct{ Code, Command string }
	json.Unmarshal(b, &code)
	if !strings.Contains(code.Command, e.srv.URL+"/agent/install.sh | sh -s -- "+code.Code) {
		t.Fatalf("command: %s", code.Command)
	}

	// the install script points back at the panel, outside the panel path
	res, err := http.Get(e.srv.URL + "/agent/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	script, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(script), "PANEL='"+e.srv.URL+"'") {
		t.Fatalf("install.sh: %d %.200s", res.StatusCode, script)
	}
	// a proxy may lose the port of the public address, another name stays
	e.cfg.PublicURL = "https://panel.example.com:8443"
	for host, want := range map[string]string{"panel.example.com": "https://panel.example.com:8443", "other.example.com": "https://other.example.com"} {
		req, _ := http.NewRequest("GET", e.srv.URL+"/agent/install.sh", nil)
		req.Host = host
		req.Header.Set("X-Forwarded-Proto", "https")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		script, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if !strings.Contains(string(script), "PANEL='"+want+"'") {
			t.Fatalf("install.sh for %s: %.200s", host, script)
		}
	}
	e.cfg.PublicURL = ""

	// builds: missing, then served with their checksum
	if res, _ := http.Get(e.srv.URL + "/agent/bin/linux-amd64"); res.StatusCode != 404 {
		t.Fatalf("missing build = %d", res.StatusCode)
	}
	os.MkdirAll(e.cfg.AgentDir, 0o755)
	bin := []byte("\x7fELF fake agent")
	os.WriteFile(e.cfg.AgentDir+"/mrsmith-agent-linux-amd64", bin, 0o755)
	sum := sha256.Sum256(bin)
	res, _ = http.Get(e.srv.URL + "/agent/bin/linux-amd64.sha256")
	got, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.HasPrefix(string(got), hex.EncodeToString(sum[:])) {
		t.Fatalf("sha256: %s", got)
	}
	if res, _ := http.Get(e.srv.URL + "/agent/bin/linux-mips"); res.StatusCode != 404 {
		t.Fatalf("unknown arch = %d", res.StatusCode)
	}

	// a wrong code, then the right one; the code works once
	if r, _ := e.agentDo(nodeproto.PathEnroll, "", nodeproto.EnrollRequest{Code: strings.Repeat("0", 32)}); r.StatusCode != 403 {
		t.Fatalf("wrong code = %d", r.StatusCode)
	}
	info := nodeproto.Info{Hostname: "de-1", OS: "Debian GNU/Linux 13 (trixie)", Arch: "amd64", Agent: "test", Mode: "manage", CPUs: 1}
	r, b = e.agentDo(nodeproto.PathEnroll, "", nodeproto.EnrollRequest{Code: code.Code, Info: info})
	if r.StatusCode != 200 {
		t.Fatalf("enroll: %d %s", r.StatusCode, b)
	}
	var enr nodeproto.EnrollResponse
	json.Unmarshal(b, &enr)
	if r, _ := e.agentDo(nodeproto.PathEnroll, "", nodeproto.EnrollRequest{Code: code.Code, Info: info}); r.StatusCode != 403 {
		t.Fatalf("second use of a code = %d", r.StatusCode)
	}

	sample := nodeproto.Metrics{At: time.Now().Add(-5 * time.Second), CPU: 12.5, MemUsed: 300 << 20, MemTotal: 1 << 30, RxPps: 1500}
	r, b = e.agentDo(nodeproto.PathSync, enr.Token, nodeproto.SyncRequest{Info: info, Samples: []nodeproto.Metrics{sample}})
	if r.StatusCode != 200 || !strings.Contains(string(b), `"interval":30`) {
		t.Fatalf("sync: %d %s", r.StatusCode, b)
	}
	if r, _ := e.agentDo(nodeproto.PathSync, "mrn_wrong", nodeproto.SyncRequest{Info: info}); r.StatusCode != 401 {
		t.Fatalf("sync with a wrong token = %d", r.StatusCode)
	}

	_, b = e.do("GET", "/panel/api/nodes", nil, nil)
	var list struct {
		Nodes []struct {
			ID     string
			Name   string
			Online bool
			Latest *nodeproto.Metrics
		}
		Agent struct{ Builds []string }
	}
	json.Unmarshal(b, &list)
	if len(list.Nodes) != 1 || !list.Nodes[0].Online || list.Nodes[0].Name != "de-1" || list.Nodes[0].Latest == nil || list.Nodes[0].Latest.CPU != 12.5 {
		t.Fatalf("nodes: %s", b)
	}
	if len(list.Agent.Builds) != 1 || list.Agent.Builds[0] != "amd64" {
		t.Fatalf("builds: %s", b)
	}
	id := list.Nodes[0].ID
	if _, b := e.do("GET", "/panel/api/nodes/"+id+"/metrics", nil, nil); !strings.Contains(string(b), `"cpu":12.5`) {
		t.Fatalf("metrics: %s", b)
	}
	if r, b := e.do("PATCH", "/panel/api/nodes/"+id, map[string]string{"name": "Германия"}, nil); r.StatusCode != 200 || !strings.Contains(string(b), "Германия") {
		t.Fatalf("rename: %d %s", r.StatusCode, b)
	}

	// the settings never show the key itself
	r, b = e.do("PUT", "/panel/api/nodes/settings", map[string]any{"secretKey": "eyJub2RlQ2VydFBlbSI6IkxTMHRMUzFDUlVkSlRpQkRSVkpVU1VaSlEwRlVSUzB0In0=", "panelIps": "198.51.100.7", "nodePort": 2222}, nil)
	if r.StatusCode != 200 || strings.Contains(string(b), "RlQ2VydF") || !strings.Contains(string(b), `"secretKeySet":true`) {
		t.Fatalf("settings: %d %s", r.StatusCode, b)
	}

	if r, _ := e.do("DELETE", "/panel/api/nodes/"+id, nil, nil); r.StatusCode != 204 {
		t.Fatalf("delete = %d", r.StatusCode)
	}
	if r, _ := e.agentDo(nodeproto.PathSync, enr.Token, nodeproto.SyncRequest{Info: info}); r.StatusCode != 401 {
		t.Fatalf("sync after delete = %d", r.StatusCode)
	}
	// the admin API is not reachable without a session
	res, _ = http.Get(e.srv.URL + "/panel/api/nodes")
	if res.StatusCode != 401 {
		t.Fatalf("nodes without session = %d", res.StatusCode)
	}
}

// fakeObtain stands in for Let's Encrypt: a self-signed certificate.
func fakeObtain(c *certs.Cert, _ *certs.Account, _ map[string]string) ([]byte, []byte, bool, error) {
	pk, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: c.Domains[0]}, DNSNames: c.Domains,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(90 * 24 * time.Hour)}
	der, _ := x509.CreateCertificate(rand.Reader, tpl, tpl, &pk.PublicKey, pk)
	kd, _ := x509.MarshalECPrivateKey(pk)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd}), true, nil
}

func (e *env) enrollNode(host string) nodeproto.EnrollResponse {
	e.t.Helper()
	_, b := e.do("POST", "/api/nodes/codes", nil, nil)
	var code struct{ Code string }
	json.Unmarshal(b, &code)
	r, b := e.agentDo(nodeproto.PathEnroll, "", nodeproto.EnrollRequest{Code: code.Code, Info: nodeproto.Info{Hostname: host}})
	if r.StatusCode != 200 {
		e.t.Fatalf("enroll: %s", b)
	}
	var enr nodeproto.EnrollResponse
	json.Unmarshal(b, &enr)
	return enr
}

func TestCertificateToNode(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	de, nl := e.enrollNode("de-1"), e.enrollNode("nl-1")

	r, b := e.do("POST", "/api/certs/accounts", map[string]any{"provider": "cloudflare", "creds": map[string]string{"token": "cf-token-abcdef"}}, nil)
	if r.StatusCode != 201 || strings.Contains(string(b), "cf-token-abcdef") {
		t.Fatalf("account: %d %s", r.StatusCode, b)
	}
	var acc struct{ ID string }
	json.Unmarshal(b, &acc)
	r, b = e.do("POST", "/api/certs", map[string]any{"domains": []string{"*.example.com", "example.com"}, "account": acc.ID,
		"deploy": []map[string]string{{"node": de.NodeID, "target": "remnanode"}}}, nil)
	if r.StatusCode != 201 {
		t.Fatalf("create: %d %s", r.StatusCode, b)
	}
	var cert struct{ ID string }
	json.Unmarshal(b, &cert)
	if r, _ := e.do("POST", "/api/certs", map[string]any{"domains": []string{"x.org"}, "account": acc.ID,
		"deploy": []map[string]string{{"node": strings.Repeat("a", 32), "target": "files"}}}, nil); r.StatusCode != 400 {
		t.Fatalf("unknown node accepted: %d", r.StatusCode)
	}
	e.app.certs.CheckNow(context.Background())

	// the node gets the spec in its sync, then the files
	r, b = e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{})
	var res nodeproto.SyncResponse
	json.Unmarshal(b, &res)
	if len(res.Certs) != 1 || res.Certs[0].Target != "remnanode" || res.Certs[0].Name != "example.com" {
		t.Fatalf("sync certs: %s", b)
	}
	r, b = e.agentDo(nodeproto.PathCert, de.Token, nodeproto.CertRequest{ID: cert.ID})
	if r.StatusCode != 200 || !strings.Contains(string(b), "PRIVATE KEY") {
		t.Fatalf("bundle: %d %.100s", r.StatusCode, b)
	}
	// another node gets nothing
	if r, _ := e.agentDo(nodeproto.PathCert, nl.Token, nodeproto.CertRequest{ID: cert.ID}); r.StatusCode != 404 {
		t.Fatalf("foreign node got the key: %d", r.StatusCode)
	}
	_, b = e.agentDo(nodeproto.PathSync, nl.Token, nodeproto.SyncRequest{})
	if !strings.Contains(string(b), `"certs":[]`) {
		t.Fatalf("foreign node sync: %s", b)
	}

	// the report shows on the certificate
	e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Certs: []nodeproto.CertStatus{{ID: cert.ID, Target: "remnanode", Fingerprint: res.Certs[0].Fingerprint, At: time.Now()}}})
	_, b = e.do("GET", "/api/certs/"+cert.ID, nil, nil)
	if !strings.Contains(string(b), `"state":"ok"`) || !strings.Contains(string(b), `"staging":true`) {
		t.Fatalf("cert view: %s", b)
	}
	if r, b := e.do("GET", "/api/certs/"+cert.ID+"/files/privkey.pem", nil, nil); r.StatusCode != 200 || !strings.Contains(string(b), "PRIVATE KEY") {
		t.Fatalf("download: %d", r.StatusCode)
	}

	// deleting the node drops it from the certificate
	e.do("DELETE", "/api/nodes/"+de.NodeID, nil, nil)
	_, b = e.do("GET", "/api/certs/"+cert.ID, nil, nil)
	if !strings.Contains(string(b), `"deploy":[]`) {
		t.Fatalf("deploy after node delete: %s", b)
	}
}

func TestXrayAndCrowdSecFromNode(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	de := e.enrollNode("de-1")
	now := time.Now().UTC()
	r, b := e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{
		Xray: []nodeproto.XrayWindow{{From: now.Add(-5 * time.Minute).Truncate(5 * time.Minute),
			Conns: []nodeproto.XrayConn{{User: "101", IP: "1.2.3.4", N: 3}},
			Dests: []nodeproto.XrayDest{{User: "101", Host: "www.x.com", N: 3}}}},
		XrayErrors: []nodeproto.LogLine{{At: now, Level: "error", Text: "[Error] app/dispatcher: boom"}},
		CrowdSec:   []nodeproto.Decision{{ID: 7, Value: "6.6.6.6", Scope: "Ip", Type: "ban", Origin: "crowdsec", Scenario: "crowdsecurity/ssh-bf", Until: now.Add(time.Hour)}},
	})
	if r.StatusCode != 200 {
		t.Fatalf("sync: %s", b)
	}
	if _, b := e.do("GET", "/api/xray?range=hour&host=x.com", nil, nil); !strings.Contains(string(b), `"users":1`) || !strings.Contains(string(b), `"conns":3`) {
		t.Fatalf("xray: %s", b)
	}
	for q, want := range map[string]string{"": `"total":1`, "&q=10": `"ip":"1.2.3.4"`, "&q=1.2.": `"user":"101"`, "&q=9": `"rows":[],"total":0`, "&page=1&size=10": `"rows":[],"total":1`} {
		if _, b := e.do("GET", "/api/xray/clients?range=hour&host=x.com"+q, nil, nil); !strings.Contains(string(b), want) {
			t.Fatalf("clients %q: %s", q, b)
		}
	}
	if _, b := e.do("GET", "/api/xray/rejects?range=hour", nil, nil); !strings.Contains(string(b), `"total":0`) {
		t.Fatalf("rejects: %s", b)
	}
	for q, want := range map[string]string{"": "boom", "?q=BOOM&level=error": `"total":1`, "?level=warning": `"rows":[],"total":0`} {
		if _, b := e.do("GET", "/api/xray/errors"+q, nil, nil); !strings.Contains(string(b), want) {
			t.Fatalf("errors %q: %s", q, b)
		}
	}
	if _, b := e.do("GET", "/api/security/decisions", nil, nil); !strings.Contains(string(b), `"active":1`) || !strings.Contains(string(b), "ssh-bf") {
		t.Fatalf("decisions: %s", b)
	}
	if _, b := e.do("GET", "/api/attention", nil, nil); strings.Contains(string(b), "clientban") {
		t.Fatalf("a stranger's ban is no news: %s", b)
	}
	// the address of a client banned by both CrowdSec and nftables
	e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{
		CrowdSec: []nodeproto.Decision{{ID: 7, Value: "6.6.6.6", Scope: "Ip", Type: "ban", Until: now.Add(time.Hour)}, {ID: 8, Value: "1.2.3.4", Scope: "Ip", Type: "ban", Scenario: "crowdsecurity/ssh-bf", Until: now.Add(time.Hour)}},
		Guard:    &nodeproto.GuardReport{Full: true, Entries: []nodeproto.GuardEntry{{Kind: nodeproto.GuardBan, IP: "1.2.3.4", First: now, Until: now.Add(time.Hour)}}},
	})
	if _, b := e.do("GET", "/api/security/decisions?clients=1", nil, nil); !strings.Contains(string(b), `"clients":2`) || !strings.Contains(string(b), `"client":{"user":"101"`) || strings.Contains(string(b), "6.6.6.6") {
		t.Fatalf("banned clients: %s", b)
	}
	if _, b := e.do("GET", "/api/attention", nil, nil); strings.Count(string(b), `"kind":"clientban"`) != 1 || strings.Count(string(b), `"ip":"1.2.3.4"`) != 1 {
		t.Fatalf("attention: %s", b)
	}
	e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Guard: &nodeproto.GuardReport{Full: true}})
	// the ban is lifted: an empty list
	e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{CrowdSecEmpty: true})
	if _, b := e.do("GET", "/api/security/decisions?range=day", nil, nil); !strings.Contains(string(b), `"active":0`) || !strings.Contains(string(b), `"total":3`) {
		t.Fatalf("after unban: %s", b)
	}
	if r, _ := e.do("GET", "/api/xray?node=bad", nil, nil); r.StatusCode != 400 {
		t.Fatalf("bad node = %d", r.StatusCode)
	}
}

// The journal of visits and one of its lines in full.
func TestXrayVisits(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	de := e.enrollNode("de-1")
	from := time.Now().UTC().Add(-10 * time.Minute).Truncate(5 * time.Minute)
	e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Xray: []nodeproto.XrayWindow{{From: from,
		Conns: []nodeproto.XrayConn{{User: "101", IP: "1.2.3.4", N: 3, S: 70}, {User: "102", IP: "4.3.2.1", N: 1, S: 9}},
		Dests: []nodeproto.XrayDest{{User: "101", IP: "1.2.3.4", Host: "www.x.com", Port: 443, Out: "DIRECT", N: 3, S: 70}, {User: "102", IP: "4.3.2.1", Host: "149.154.167.41", N: 1, S: 9}}}}})
	var rep struct {
		Total int
		Rows  []telemetry.Visit
	}
	get := func(query string) {
		t.Helper()
		r, b := e.do("GET", "/api/xray/visits?range=hour"+query, nil, nil)
		rep.Rows = nil
		if err := json.Unmarshal(b, &rep); err != nil || r.StatusCode != 200 {
			t.Fatalf("%s: %d %s", query, r.StatusCode, b)
		}
	}
	at := from.Add(70 * time.Second)
	if get(""); rep.Total != 2 || rep.Rows[0].User != "101" || rep.Rows[0].Key != "x.com" || !rep.Rows[0].Last.Equal(at) || rep.Rows[0].Nodes[0] != de.NodeID {
		t.Fatalf("%+v", rep)
	}
	if get("&user=102"); rep.Total != 1 || rep.Rows[0].Site || rep.Rows[0].IP != "4.3.2.1" {
		t.Fatalf("of a client: %+v", rep)
	}
	if get("&q=WWW.x&size=1"); rep.Total != 1 || rep.Rows[0].User != "101" {
		t.Fatalf("search: %+v", rep)
	}
	stamp := at.Format(time.RFC3339)
	if r, b := e.do("GET", "/api/xray/visit?who=101&key=x.com&from="+stamp+"&to="+stamp, nil, nil); r.StatusCode != 200 || !strings.Contains(string(b), `"host":"www.x.com","port":443,"out":"DIRECT","ip":"1.2.3.4"`) {
		t.Fatalf("in full: %d %s", r.StatusCode, b)
	}
	for _, q := range []string{"", "&from=x&to=y", "&from=" + stamp + "&to=2001-01-01T00:00:00Z"} {
		if r, _ := e.do("GET", "/api/xray/visit?who=101&key=x.com"+q, nil, nil); r.StatusCode != 400 {
			t.Fatalf("%q = %d", q, r.StatusCode)
		}
	}
}

func TestRussianDestinations(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	de := e.enrollNode("de-1")
	now := time.Now().UTC()
	e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{
		Xray: []nodeproto.XrayWindow{{From: now.Add(-5 * time.Minute).Truncate(5 * time.Minute),
			Conns: []nodeproto.XrayConn{{User: "101", IP: "1.2.3.4", N: 9}},
			Dests: []nodeproto.XrayDest{{User: "101", Host: "www.x.com", N: 3}, {User: "101", Host: "ozon.ru", N: 4}, {User: "101", Host: "one.example", N: 2}, {User: "101", Host: "ads.test", Out: "BLOCK", N: 5}}}},
	})
	has := func(what string, b []byte, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(string(b), w) {
				t.Fatalf("%s: no %s in %s", what, w, b)
			}
		}
	}
	_, b := e.do("GET", "/api/xray/russian", nil, nil)
	has("news", b, `"on":true`, `"conns":4`, `"name":"ozon.ru"`, `"why":"zone"`, `"owners":false`, `"own":false`)
	_, b = e.do("GET", "/api/xray/dests?range=hour&kind=site&ru=1", nil, nil)
	has("filter", b, `"total":1`, `"ruConns":4`)
	_, b = e.do("GET", "/api/xray?range=hour&ru=1", nil, nil)
	has("report", b, `"conns":4`)
	_, b = e.do("GET", "/api/xray/clients?range=hour&ru=1", nil, nil)
	has("clients", b, `"conns":4`, `"ru":4`)
	_, b = e.do("GET", "/api/xray/dests?range=hour&kind=site&block=1", nil, nil)
	has("blocked", b, `"total":1`, `"key":"ads.test"`, `"outs":["BLOCK"]`)
	_, b = e.do("GET", "/api/xray?range=hour&block=1", nil, nil)
	has("blocked report", b, `"conns":5`)
	_, b = e.do("GET", "/api/xray/dest?range=hour&kind=site&key=x.com&block=1", nil, nil)
	has("not blocked", b, `"conns":0`)

	_, b = e.do("PUT", "/api/xray/russian", map[string]any{"seen": true}, nil)
	has("seen", b, `"conns":0`)
	// The admin's own list, with entries that are no domains.
	_, b = e.do("PUT", "/api/xray/russian", map[string]any{"list": "\"domain:example\",\n\"geosite:some\""}, nil)
	has("own list", b, `"domains":1`, `"own":true`, `"skipped":["geosite:some"]`)
	_, b = e.do("GET", "/api/xray/dests?range=hour&kind=site&ru=1", nil, nil)
	has("filter by the own list", b, `"key":"one.example"`, `"total":1`)
	_, b = e.do("GET", "/api/xray/russian/list", nil, nil)
	has("the list", b, `"text":"example"`)
	if r, _ := e.do("PUT", "/api/xray/russian", map[string]any{"list": "geosite:some"}, nil); r.StatusCode != 400 {
		t.Fatalf("a list without domains = %d", r.StatusCode)
	}
	_, b = e.do("PUT", "/api/xray/russian", map[string]any{"list": "", "on": false}, nil)
	has("back and off", b, `"on":false`, `"own":false`)
	if strings.Contains(string(b), `"report"`) {
		t.Fatalf("a report while off: %s", b)
	}
}

func TestAlertsGuardAndMap(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	de := e.enrollNode("de-1")
	now := time.Now().UTC()
	sample := func(at time.Time, scan float64) nodeproto.Metrics {
		return nodeproto.Metrics{At: at, Guard: map[string]float64{"c_scan": scan, "c_bl_gov": 2, "bad name": 5}}
	}
	r, b := e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{
		Info: nodeproto.Info{Hostname: "de-1", Addrs: []string{"203.0.113.9", "garbage"},
			Guard: &nodeproto.GuardStatus{Table: "inet remnanode_tools", Lists: []string{"gov", "BAD!"}}},
		Samples: []nodeproto.Metrics{sample(now.Add(-20*time.Second), 10), sample(now.Add(-10*time.Second), 30)},
		CrowdSecAlerts: []nodeproto.Alert{{ID: 3, Scenario: "crowdsecurity/ssh-bf", Value: "6.6.6.6", Country: "DE", Lat: 52.5, Lon: 13.4, Events: 6,
			Start: now.Add(-2 * time.Minute), Stop: now.Add(-time.Minute), Decision: "ban", DecisionFor: 14400,
			Details: []nodeproto.AlertDetail{{Key: "target_user", Value: "root", N: 5}}}},
		Guard: &nodeproto.GuardReport{Full: true, Entries: []nodeproto.GuardEntry{
			{Kind: "ban", IP: "7.7.7.7", First: now.Add(-time.Hour), Until: now.Add(23 * time.Hour)},
			{Kind: "gov", IP: "95.173.1.1", First: now.Add(-5 * time.Minute), Until: now.Add(24 * time.Hour)},
			// knocking for hours, the last time two minutes ago: on the map
			{Kind: "gov", IP: "95.173.1.2", First: now.Add(-3 * time.Hour), Last: now.Add(-2 * time.Minute), Until: now.Add(24 * time.Hour)},
			// quiet for three hours: off the map
			{Kind: "gov", IP: "95.173.1.3", First: now.Add(-3 * time.Hour), Until: now.Add(21 * time.Hour)},
		}},
	})
	if r.StatusCode != 200 {
		t.Fatalf("sync: %s", b)
	}
	if _, b := e.do("GET", "/api/security/alerts?range=hour", nil, nil); !strings.Contains(string(b), `"total":1`) || !strings.Contains(string(b), `"root"`) {
		t.Fatalf("alerts: %s", b)
	}
	// the guard ban is listed with the CrowdSec bans
	if _, b := e.do("GET", "/api/security/decisions", nil, nil); !strings.Contains(string(b), `"origin":"nftables"`) || !strings.Contains(string(b), "7.7.7.7") {
		t.Fatalf("decisions: %s", b)
	}
	_, b = e.do("GET", "/api/security/lists", nil, nil)
	var lists struct {
		Report struct {
			Lists []struct {
				ID  string `json:"id"`
				IPs int    `json:"ips"`
			} `json:"lists"`
		} `json:"report"`
		Counters []struct {
			Name string  `json:"name"`
			Now  float64 `json:"now"`
		} `json:"counters"`
		Nodes []struct {
			Guard *nodeproto.GuardStatus `json:"guard"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(b, &lists); err != nil {
		t.Fatal(err)
	}
	if len(lists.Report.Lists) != 1 || lists.Report.Lists[0].ID != "gov" || lists.Report.Lists[0].IPs != 3 || len(lists.Nodes) != 1 || strings.Join(lists.Nodes[0].Guard.Lists, ",") != "gov" {
		t.Fatalf("lists: %s", b)
	}
	// a block list address that keeps knocking counts by its last hit
	if _, b := e.do("GET", "/api/security/lists?range=hour", nil, nil); !strings.Contains(string(b), `"ips":2`) {
		t.Fatalf("lists of the hour: %s", b)
	}
	byName := map[string]float64{}
	for _, c := range lists.Counters {
		byName[c.Name] = c.Now
	}
	if byName["c_scan"] != 30 || byName["c_bl_gov"] != 2 || len(byName) != 2 {
		t.Fatalf("counters: %+v", lists.Counters)
	}
	if r, _ := e.do("GET", "/api/security/lists?list=BAD", nil, nil); r.StatusCode != 400 {
		t.Fatalf("bad list = %d", r.StatusCode)
	}

	// No IP base here: the alert is placed by CrowdSec's own GeoIP, the rest
	// waits for the base.
	_, b = e.do("GET", "/api/security/map?range=hour", nil, nil)
	var m struct {
		Nodes []struct {
			Name   string `json:"name"`
			Placed bool   `json:"placed"`
		} `json:"nodes"`
		Points []struct {
			Kind   string `json:"kind"`
			Lat    float64
			N      int `json:"n"`
			Top    string
			Labels []struct{ Name string } `json:"labels"`
		} `json:"points"`
		Recent      []struct{ Kind, IP string } `json:"recent"`
		RecentKinds map[string]int              `json:"recentKinds"`
		Unplaced    int                         `json:"unplaced"`
		Geo         string                      `json:"geo"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	// on the map only what was active in the last 15 minutes: the alert and
	// two block list addresses; the ban of an hour ago and the quiet hit are not
	if len(m.Nodes) != 1 || m.Nodes[0].Placed || m.Geo != "off" || m.Unplaced != 2 {
		t.Fatalf("map: %s", b)
	}
	if len(m.Points) != 1 || m.Points[0].Kind != "crowdsec" || m.Points[0].Lat != 52.5 || m.Points[0].Top != "6.6.6.6" || m.Points[0].Labels[0].Name != "crowdsecurity/ssh-bf" {
		t.Fatalf("points: %s", b)
	}
	if len(m.Recent) != 1 || m.Recent[0].IP != "6.6.6.6" || m.RecentKinds["crowdsec"] != 1 || len(m.RecentKinds) != 1 {
		t.Fatalf("recent: %s", b)
	}

	// a node left out takes all that is its own with it
	for _, q := range []string{"range=hour", "range=month&heat=30"} {
		_, b = e.do("GET", "/api/security/map?"+q+"&without="+de.NodeID, nil, nil)
		for _, want := range []string{`"nodes":[]`, `"points":[]`, `"recent":[]`, `"totals":{}`, `"unplaced":0`, `"heat":[]`} {
			if !strings.Contains(string(b), want) {
				t.Fatalf("map without the node (%s): no %s in %s", q, want, b)
			}
		}
	}
	other := strings.Repeat("0", len(de.NodeID))
	if _, b := e.do("GET", "/api/security/map?range=hour&without="+other, nil, nil); !strings.Contains(string(b), `"unplaced":2`) || !strings.Contains(string(b), "6.6.6.6") {
		t.Fatalf("map without another node: %s", b)
	}
	for _, p := range []string{"map?without=nonsense", "map/heat?days=7&without=" + other + ",x"} {
		if r, _ := e.do("GET", "/api/security/"+p, nil, nil); r.StatusCode != 400 {
			t.Fatalf("%s = %d", p, r.StatusCode)
		}
	}

	// map settings: by default only sources active in the last 15 minutes
	if _, b := e.do("GET", "/api/security/map/settings", nil, nil); !strings.Contains(string(b), `"liveOnly":true`) || !strings.Contains(string(b), `"liveMinutes":15`) {
		t.Fatalf("default settings: %s", b)
	}
	if _, b := e.do("GET", "/api/security/map", nil, nil); !strings.Contains(string(b), `"live":15`) || !strings.Contains(string(b), `"unplaced":2`) {
		t.Fatalf("live map: %s", b)
	}
	if r, _ := e.do("PUT", "/api/security/map/settings", map[string]any{"liveOnly": true, "liveMinutes": 0}, nil); r.StatusCode != 400 {
		t.Fatalf("zero minutes accepted: %d", r.StatusCode)
	}
	if _, b := e.do("PUT", "/api/security/map/settings", map[string]any{"liveOnly": false, "liveMinutes": 30}, nil); !strings.Contains(string(b), `"liveOnly":false`) {
		t.Fatalf("save settings: %s", b)
	}
	// the whole day: the old ban and the quiet address are back
	if _, b := e.do("GET", "/api/security/map?range=day", nil, nil); !strings.Contains(string(b), `"live":0`) || !strings.Contains(string(b), `"unplaced":4`) {
		t.Fatalf("day map: %s", b)
	}
	if _, b := e.do("GET", "/api/security/map", nil, nil); !strings.Contains(string(b), `"live":0`) {
		t.Fatalf("saved setting not used: %s", b)
	}
	if _, b := e.do("GET", "/api/security/map/heat?days=7", nil, nil); !strings.Contains(string(b), `"heat":[]`) || !strings.Contains(string(b), `"days":7`) {
		t.Fatalf("heat: %s", b)
	}
	if r, _ := e.do("GET", "/api/security/map/heat?days=3", nil, nil); r.StatusCode != 400 {
		t.Fatalf("heat days=3: %d", r.StatusCode)
	}
	if r, _ := e.do("GET", "/api/security/map?live=5000", nil, nil); r.StatusCode != 400 {
		t.Fatalf("live=5000: %d", r.StatusCode)
	}
	// a month comes from the daily history: the alert, the ban and the three addresses
	if _, b := e.do("GET", "/api/security/map?range=month&heat=30", nil, nil); !strings.Contains(string(b), `"unplaced":4`) || !strings.Contains(string(b), `"heat":[]`) || !strings.Contains(string(b), `"kind":"crowdsec"`) {
		t.Fatalf("month map: %s", b)
	}
	// the look of the map is saved with the rest
	v := map[string]any{"nightLights": false, "atmosphere": true, "spin": true, "spinSpeed": 3, "arcs": true, "heat": true, "heatDays": 30,
		"iss": false, "glow": 80, "maxBursts": 20, "economy": true, "events": true, "landColor": true, "borders": true, "countries": true, "cities": true}
	if _, b := e.do("PUT", "/api/security/map/settings", map[string]any{"liveOnly": true, "liveMinutes": 15, "visual": v}, nil); !strings.Contains(string(b), `"economy":true`) || !strings.Contains(string(b), `"heatDays":30`) || !strings.Contains(string(b), `"events":true`) || !strings.Contains(string(b), `"landColor":true,"borders":true,"countries":true,"cities":true`) {
		t.Fatalf("visual: %s", b)
	}
	v["heatDays"] = 12
	if r, _ := e.do("PUT", "/api/security/map/settings", map[string]any{"liveOnly": true, "liveMinutes": 15, "visual": v}, nil); r.StatusCode != 400 {
		t.Fatalf("heatDays 12 accepted: %d", r.StatusCode)
	}
	// colours of the layers and the lights of each kind
	v["heatDays"] = 7
	put := func(k string, val any) (int, string) {
		old, had := v[k]
		v[k] = val
		r, b := e.do("PUT", "/api/security/map/settings", map[string]any{"liveOnly": true, "liveMinutes": 15, "visual": v}, nil)
		if had {
			v[k] = old
		} else {
			delete(v, k)
		}
		return r.StatusCode, string(b)
	}
	if code, b := put("colors", map[string]string{"list": "#00b894", "out": "#ff9df0"}); code != 200 || !strings.Contains(b, `"list":"#00b894"`) || !strings.Contains(b, `"out":"#ff9df0"`) {
		t.Fatalf("colors: %d %s", code, b)
	}
	if code, _ := put("colors", map[string]string{"list": "red;}"}); code != 400 {
		t.Fatalf("bad colour accepted: %d", code)
	}
	if code, b := put("clientTracer", "wave"); code != 200 || !strings.Contains(b, `"clientTracer":"wave"`) {
		t.Fatalf("client tracer: %d %s", code, b)
	}
	if code, _ := put("outTracer", "laser"); code != 400 {
		t.Fatalf("bad tracer accepted: %d", code)
	}
	// where the node itself connects to: two addresses for the IP base; the
	// one of ten minutes ago is not shown, whatever the map shows
	old := now.Add(-15 * time.Minute).Truncate(nodeproto.OutWindowLen)
	e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Out: []nodeproto.OutWindow{{
		From: old, At: old.Add(nodeproto.OutWindowLen),
		Peers: []nodeproto.OutPeer{{IP: "8.8.4.4", Port: 443, N: 3}},
	}, {
		From: now.Truncate(nodeproto.OutWindowLen), At: now,
		Peers: []nodeproto.OutPeer{{IP: "9.9.9.9", Port: 443, N: 7}, {IP: "1.0.0.1", Port: 53, N: 2}, {IP: "nonsense", Port: 1, N: 1}},
	}}})
	if _, b := e.do("GET", "/api/security/map?live=15", nil, nil); !strings.Contains(string(b), `"unplaced":4`) || !strings.Contains(string(b), `"outFor":300`) {
		t.Fatalf("outgoing: %s", b)
	}
	if _, b := e.do("GET", "/api/security/map?live=2", nil, nil); !strings.Contains(string(b), `"outFor":120`) {
		t.Fatalf("outgoing of a short window: %s", b)
	}
	// four sources over the period and the two fresh addresses
	for _, r := range []string{"day", "month"} {
		if _, b := e.do("GET", "/api/security/map?range="+r, nil, nil); !strings.Contains(string(b), `"unplaced":6`) {
			t.Fatalf("outgoing of the %s: %s", r, b)
		}
	}
}

func TestValidTLE(t *testing.T) {
	l1 := "1 25544U 98067A   26354.50000000  .00016717  00000-0  10270-3 0  9002"
	l2 := "2 25544  51.6416 247.4627 0006703 130.5360 325.0288 15.72125391563537"
	// the checksum is the last digit; fix it for these sample lines
	fix := func(l string) string {
		sum := 0
		for _, c := range l[:68] {
			if c >= '0' && c <= '9' {
				sum += int(c - '0')
			} else if c == '-' {
				sum++
			}
		}
		return l[:68] + strconv.Itoa(sum%10)
	}
	l1, l2 = fix(l1), fix(l2)
	if !validTLE(l1, '1') || !validTLE(l2, '2') {
		t.Fatal("good lines refused")
	}
	if validTLE(l1[:68]+"x", '1') || validTLE(l2, '1') || validTLE("1 short", '1') {
		t.Fatal("bad lines accepted")
	}
}

func TestInstallJob(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	de, obs := e.enrollNode("de-1"), e.enrollNode("obs-1")
	manage := nodeproto.Info{Hostname: "de-1", Mode: nodeproto.ModeManage}
	e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: manage})
	e.agentDo(nodeproto.PathSync, obs.Token, nodeproto.SyncRequest{Info: nodeproto.Info{Hostname: "obs-1"}})

	secretKey := "eyJub2RlQ2VydFBlbSI6Ik1JSUJ0ZXN0a2V5In0="
	if r, b := e.do("PUT", "/api/nodes/settings", map[string]any{"secretKey": secretKey, "panelIps": "203.0.113.10", "nodePort": 2222}, nil); r.StatusCode != 200 {
		t.Fatalf("settings: %s", b)
	}
	_, b := e.do("POST", "/api/certs/accounts", map[string]any{"provider": "cloudflare", "creds": map[string]string{"token": "cf-token-abcdef"}}, nil)
	var acc struct{ ID string }
	json.Unmarshal(b, &acc)
	_, b = e.do("POST", "/api/certs", map[string]any{"domains": []string{"*.example.com"}, "account": acc.ID}, nil)
	var cert struct{ ID string }
	json.Unmarshal(b, &cert)
	e.app.certs.CheckNow(context.Background())

	templateList.Lock()
	templateList.names, templateList.at, templateList.err = []string{"neon-site", "other"}, time.Now(), ""
	templateList.Unlock()
	releaseLists.Lock()
	releaseLists.of = map[string]releaseList{
		nodeproto.CoreRepo:  {tags: []string{"v26.12.23-1733", "v26.11.10-1249"}, at: time.Now()},
		nodeproto.LegizRepo: {tags: []string{"v3.4.6-26.12.23-1733"}, at: time.Now()},
	}
	releaseLists.Unlock()
	_, b = e.do("GET", "/api/nodes/"+de.NodeID+"/install", nil, nil)
	if !strings.Contains(string(b), `"neon-site"`) || !strings.Contains(string(b), cert.ID) || !strings.Contains(string(b), `"secretKeySet":true`) || strings.Contains(string(b), secretKey) {
		t.Fatalf("options: %s", b)
	}
	if !strings.Contains(string(b), `"coreTags":["v26.12.23-1733","v26.11.10-1249"]`) || !strings.Contains(string(b), `"versions":["latest","v3.4.6-26.12.23-1733"]`) {
		t.Fatalf("releases: %s", b)
	}

	install := map[string]any{"domain": "DE.example.com", "certId": cert.ID, "version": "latest", "stub": "static", "template": "random",
		"xhttpPath": "xh", "grpcPath": "/gr", "core": true, "logs": true, "firewall": true, "panelIpsText": "203.0.113.10, 198.51.100.0/24"}
	// a certificate for other names is refused
	bad := map[string]any{"kind": "install", "install": map[string]any{"domain": "de.other.org", "certId": cert.ID, "stub": "none"}}
	if r, b := e.do("POST", "/api/nodes/"+de.NodeID+"/jobs", bad, nil); r.StatusCode != 400 || !strings.Contains(string(b), "не подходит") {
		t.Fatalf("foreign domain: %d %s", r.StatusCode, b)
	}
	if r, _ := e.do("POST", "/api/nodes/"+obs.NodeID+"/jobs", map[string]any{"kind": "restart"}, nil); r.StatusCode != 400 {
		t.Fatalf("observe-mode node took a job: %d", r.StatusCode)
	}
	// an image the agent does not know, and one nobody knows
	install["image"] = "legiz"
	if r, b := e.do("POST", "/api/nodes/"+de.NodeID+"/jobs", map[string]any{"kind": "install", "install": install}, nil); r.StatusCode != 400 || !strings.Contains(string(b), "обновите") {
		t.Fatalf("old agent took another image: %d %s", r.StatusCode, b)
	}
	install["image"] = "example.com/node"
	if r, b := e.do("POST", "/api/nodes/"+de.NodeID+"/jobs", map[string]any{"kind": "install", "install": install}, nil); r.StatusCode != 400 || !strings.Contains(string(b), "образ") {
		t.Fatalf("a foreign image: %d %s", r.StatusCode, b)
	}
	delete(install, "image")
	// replacing a node the agent did not make: only an agent that can
	install["replace"] = true
	manage.Remnanode = &nodeproto.RemnanodeStatus{Installed: true, Base: "remnanode"}
	e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: manage})
	if r, b := e.do("POST", "/api/nodes/"+de.NodeID+"/jobs", map[string]any{"kind": "install", "install": install}, nil); r.StatusCode != 400 || !strings.Contains(string(b), "обновите") {
		t.Fatalf("old agent took a replacement: %d %s", r.StatusCode, b)
	}
	manage.Remnanode.CanReplace = true
	e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: manage})
	r, b := e.do("POST", "/api/nodes/"+de.NodeID+"/jobs", map[string]any{"kind": "install", "install": install}, nil)
	if r.StatusCode != 200 || strings.Contains(string(b), secretKey) {
		t.Fatalf("create: %d %s", r.StatusCode, b)
	}
	var job struct{ ID, Status string }
	json.Unmarshal(b, &job)
	if job.Status != "queued" {
		t.Fatalf("job: %s", b)
	}
	if r, _ := e.do("POST", "/api/nodes/"+de.NodeID+"/jobs", map[string]any{"kind": "restart"}, nil); r.StatusCode != 409 {
		t.Fatalf("second job while one waits: %d", r.StatusCode)
	}

	// the agent gets the job with the secret, and the certificate
	_, b = e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: manage})
	var res nodeproto.SyncResponse
	json.Unmarshal(b, &res)
	if res.Job == nil || res.Job.ID != job.ID || res.Job.Install == nil {
		t.Fatalf("sync: %s", b)
	}
	sp := res.Job.Install
	if !sp.Replace || sp.SecretKey != secretKey || sp.Domain != "de.example.com" || sp.XHTTPPath != "/xh/" || sp.Template != "neon-site" && sp.Template != "other" ||
		sp.NodePort != 2222 || sp.LogDays != 30 || strings.Join(sp.PanelIPs, ",") != "203.0.113.10,198.51.100.0/24" {
		t.Fatalf("spec: %+v", sp)
	}
	if len(res.Certs) != 1 || res.Certs[0].Target != "remnanode" {
		t.Fatalf("certificate not assigned: %+v", res.Certs)
	}
	if r, b := e.agentDo(nodeproto.PathCert, de.Token, nodeproto.CertRequest{ID: cert.ID}); r.StatusCode != 200 {
		t.Fatalf("bundle: %s", b)
	}
	// it runs: the panel stops sending it and shows the steps
	running := nodeproto.JobState{ID: job.ID, Kind: "install", Status: "running", Started: time.Now(),
		Steps: []nodeproto.JobStep{{Name: "check", Title: "Проверка сервера", Status: "ok"}, {Name: "docker", Title: "Docker", Status: "run"}}}
	_, b = e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: manage, Job: &running})
	if strings.Contains(string(b), `"job"`) {
		t.Fatalf("running job sent again: %s", b)
	}
	_, b = e.do("GET", "/api/nodes/"+de.NodeID+"/jobs/"+job.ID, nil, nil)
	if !strings.Contains(string(b), `"status":"running"`) || !strings.Contains(string(b), "Docker") || strings.Contains(string(b), secretKey) {
		t.Fatalf("job view: %s", b)
	}
	done := running
	done.Status, done.Steps[1].Status, done.Finished = "done", "ok", time.Now()
	e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: manage, Job: &done})
	_, b = e.do("GET", "/api/nodes/"+de.NodeID+"/jobs", nil, nil)
	if !strings.Contains(string(b), `"status":"done"`) || strings.Contains(string(b), secretKey) || strings.Contains(string(b), `"secret"`) {
		t.Fatalf("jobs: %s", b)
	}
	// another node cannot report on it
	fake := done
	fake.Status = "failed"
	e.agentDo(nodeproto.PathSync, obs.Token, nodeproto.SyncRequest{Job: &fake})
	if _, b := e.do("GET", "/api/nodes/"+de.NodeID+"/jobs/"+job.ID, nil, nil); !strings.Contains(string(b), `"status":"done"`) {
		t.Fatalf("a foreign report changed the job: %s", b)
	}
	// now a restart can go
	if r, b := e.do("POST", "/api/nodes/"+de.NodeID+"/jobs", map[string]any{"kind": "restart"}, nil); r.StatusCode != 200 {
		t.Fatalf("restart: %s", b)
	}
	e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: manage})
	var restart struct {
		Jobs []struct{ ID, Status, Kind string } `json:"jobs"`
	}
	_, b = e.do("GET", "/api/nodes/"+de.NodeID+"/jobs", nil, nil)
	json.Unmarshal(b, &restart)
	e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: manage, Job: &nodeproto.JobState{ID: restart.Jobs[0].ID, Kind: "restart", Status: "done"}})

	// the key of the CrowdSec console goes to the agent and nowhere else
	const enroll = "clabcdef0123456789"
	csJob := func(key string) (int, string) {
		r, b := e.do("POST", "/api/nodes/"+de.NodeID+"/jobs", map[string]any{"kind": "crowdsec", "crowdsec": map[string]any{"scope": "ssh", "enroll": key}}, nil)
		return r.StatusCode, string(b)
	}
	if code, _ := csJob("--overwrite"); code != 400 {
		t.Fatalf("a flag for a key: %d", code)
	}
	code, view := csJob(" " + enroll + " ")
	if code != 200 || strings.Contains(view, enroll) || !strings.Contains(view, `"name":"de-1"`) {
		t.Fatalf("crowdsec job: %d %s", code, view)
	}
	_, b = e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: manage})
	var cs nodeproto.SyncResponse
	json.Unmarshal(b, &cs)
	if cs.Job == nil || cs.Job.CrowdSec == nil || cs.Job.CrowdSec.Enroll != enroll || cs.Job.CrowdSec.Scope != "ssh" {
		t.Fatalf("job for the agent: %s", b)
	}
	manage.CrowdSec = &nodeproto.CrowdSecStatus{Ready: true, Installed: true, Scope: "ssh", Bouncer: true, Community: 3000}
	e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: manage, Job: &nodeproto.JobState{ID: cs.Job.ID, Kind: "crowdsec", Status: "done"}})
	if _, b = e.do("GET", "/api/nodes/"+de.NodeID+"/jobs", nil, nil); strings.Contains(string(b), enroll) {
		t.Fatalf("jobs: %s", b)
	}
	// the protection page remembers where CrowdSec blocks
	if _, b = e.do("GET", "/api/guard", nil, nil); !strings.Contains(string(b), `"scope":"ssh"`) || !strings.Contains(string(b), `"community":3000`) {
		t.Fatalf("guard page: %s", b)
	}
}

func TestProtectionToNode(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	de, obs := e.enrollNode("de-1"), e.enrollNode("obs-1")
	manage := nodeproto.Info{Hostname: "de-1", Mode: nodeproto.ModeManage}
	e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: manage})
	e.agentDo(nodeproto.PathSync, obs.Token, nodeproto.SyncRequest{Info: nodeproto.Info{Hostname: "obs-1"}})

	if r, _ := e.do("PUT", "/api/nodes/"+obs.NodeID+"/protect", map[string]bool{"on": true}, nil); r.StatusCode != 400 {
		t.Fatalf("observe node protected: %d", r.StatusCode)
	}
	// nothing is said to a node without protection
	_, b := e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: manage})
	if strings.Contains(string(b), `"guard"`) {
		t.Fatalf("unprotected node got a spec: %s", b)
	}
	e.do("PUT", "/api/nodes/settings", map[string]any{"panelIps": "198.51.100.7", "nodePort": 2222}, nil)
	_, b = e.do("GET", "/api/guard", nil, nil)
	var page struct {
		Settings map[string]any
		Lists    []struct{ ID string }
	}
	json.Unmarshal(b, &page)
	settings := page.Settings
	settings["local"] = []string{"45.1.2.0/24"}
	// the whole page at once; a node that cannot have it stops everything
	settings["nodes"] = map[string]bool{obs.NodeID: true}
	settings["lists"] = []map[string]any{{"id": "gov", "enabled": false}}
	if r, _ := e.do("PUT", "/api/guard/settings", settings, nil); r.StatusCode != 400 {
		t.Fatalf("observe node protected from the page: %d", r.StatusCode)
	}
	if _, b := e.do("GET", "/api/guard", nil, nil); strings.Contains(string(b), "45.1.2.0/24") || strings.Count(string(b), `"enabled":true`) != 5 {
		t.Fatalf("half of a wrong form was saved: %.600s", b)
	}
	settings["nodes"] = map[string]bool{de.NodeID: true}
	if r, b := e.do("PUT", "/api/guard/settings", settings, nil); r.StatusCode != 200 {
		t.Fatalf("settings: %s", b)
	}
	if _, b := e.do("GET", "/api/guard", nil, nil); strings.Count(string(b), `"enabled":true`) != 4 || !strings.Contains(string(b), `"protect":true`) {
		t.Fatalf("saved: %.600s", b)
	}
	if r, b := e.do("PUT", "/api/nodes/"+de.NodeID+"/protect", map[string]bool{"on": true}, nil); r.StatusCode != 200 || !strings.Contains(string(b), `"protect":true`) {
		t.Fatalf("protect: %s", b)
	}
	_, b = e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: manage})
	var res nodeproto.SyncResponse
	json.Unmarshal(b, &res)
	sp := res.Guard
	if sp == nil || !sp.Enabled || sp.BanTime != "1d" || !slices.Contains(sp.Whitelist, "198.51.100.7") || len(sp.Lists) != 1 || sp.Lists[0].ID != "local" {
		t.Fatalf("spec: %s", b)
	}
	r, b := e.agentDo(nodeproto.PathList, de.Token, nodeproto.ListRequest{ID: "local"})
	if r.StatusCode != 200 || !strings.Contains(string(b), "45.1.2.0/24") {
		t.Fatalf("list: %d %s", r.StatusCode, b)
	}
	if r, _ := e.agentDo(nodeproto.PathList, "mrn_wrong", nodeproto.ListRequest{ID: "local"}); r.StatusCode != 401 {
		t.Fatalf("list without a token: %d", r.StatusCode)
	}
	// off: a node that runs the protection is told to take it off
	e.do("PUT", "/api/nodes/"+de.NodeID+"/protect", map[string]bool{"on": false}, nil)
	managed := manage
	managed.Guard = &nodeproto.GuardStatus{Table: nodeproto.ManagedTable, Managed: true, Applied: sp.Version}
	_, b = e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: managed})
	if !strings.Contains(string(b), `"guard":{"enabled":false`) {
		t.Fatalf("not told to take it off: %s", b)
	}
	if _, b := e.do("GET", "/api/guard", nil, nil); !strings.Contains(string(b), `"managed":true`) {
		t.Fatalf("guard page: %.300s", b)
	}
}

func TestSystemJobs(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	n := e.enrollNode("de-1")
	old := nodeproto.Info{Hostname: "de-1", Mode: nodeproto.ModeManage}
	e.agentDo(nodeproto.PathSync, n.Token, nodeproto.SyncRequest{Info: old})
	jobs := "/api/nodes/" + n.NodeID + "/jobs"
	// an agent that does not report the system cannot tune it
	if r, b := e.do("POST", jobs, map[string]any{"kind": "optimize"}, nil); r.StatusCode != 400 || !strings.Contains(string(b), "обновите") {
		t.Fatalf("old agent: %d %s", r.StatusCode, b)
	}
	info := old
	info.System = &nodeproto.SystemStatus{Virt: "kvm", Updates: "weird", SSH: &nodeproto.SSHStatus{Ports: []int{22, 0, 70000}, KeyUsers: []string{"root"}}}
	e.agentDo(nodeproto.PathSync, n.Token, nodeproto.SyncRequest{Info: info})
	_, b := e.do("GET", "/api/nodes/"+n.NodeID, nil, nil)
	if !strings.Contains(string(b), `"ports":[22]`) || strings.Contains(string(b), "weird") {
		t.Fatalf("system info not cleaned: %s", b)
	}
	for _, bad := range []map[string]any{
		{"kind": "ssh"},
		{"kind": "ssh", "ssh": map[string]any{"ports": []int{22, 443}}},
		{"kind": "ssh", "ssh": map[string]any{"ports": []int{1, 2, 3, 4, 5}}},
	} {
		if r, b := e.do("POST", jobs, bad, nil); r.StatusCode != 400 {
			t.Fatalf("bad ssh %v: %d %s", bad, r.StatusCode, b)
		}
	}
	// a key of the owner: checked here, sent only to an agent that can add it
	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f"
	withKey := func(k, user string) (int, string) {
		r, b := e.do("POST", jobs, map[string]any{"kind": "ssh", "ssh": map[string]any{"keyOnly": true, "addKey": k, "keyUser": user, "ports": []int{2233, 22, 22}}}, nil)
		return r.StatusCode, string(b)
	}
	if c, b := withKey(key, ""); c != 400 || !strings.Contains(b, "обновите") {
		t.Fatalf("old agent got a key: %d %s", c, b)
	}
	info.System.SSH.CanAddKey = true
	e.agentDo(nodeproto.PathSync, n.Token, nodeproto.SyncRequest{Info: info})
	for _, bad := range [][2]string{{"-----BEGIN OPENSSH PRIVATE KEY-----", "root"}, {key + "\n" + key, "root"}, {"command=\"id\" " + key, "root"}, {key, "Root;id"}} {
		if c, b := withKey(bad[0], bad[1]); c != 400 {
			t.Fatalf("bad key %q: %d %s", bad, c, b)
		}
	}
	r, b := e.do("POST", jobs, map[string]any{"kind": "ssh", "ssh": map[string]any{"keyOnly": true, "addKey": " " + key + " me@pc'\n", "ports": []int{2233, 22, 22}}}, nil)
	if r.StatusCode != 200 {
		t.Fatalf("ssh: %s", b)
	}
	var job struct{ ID string }
	json.Unmarshal(b, &job)
	_, b = e.agentDo(nodeproto.PathSync, n.Token, nodeproto.SyncRequest{Info: info})
	var res nodeproto.SyncResponse
	json.Unmarshal(b, &res)
	if res.Job == nil || res.Job.Kind != "ssh" || res.Job.SSH == nil || !res.Job.SSH.KeyOnly || fmt.Sprint(res.Job.SSH.Ports) != "[22 2233]" ||
		res.Job.SSH.AddKey != key+" me@pc" || res.Job.SSH.KeyUser != "root" {
		t.Fatalf("agent got: %s", b)
	}
	done := nodeproto.JobState{ID: job.ID, Kind: "ssh", Status: "done", Started: time.Now(), Finished: time.Now(), Steps: []nodeproto.JobStep{}}
	e.agentDo(nodeproto.PathSync, n.Token, nodeproto.SyncRequest{Info: info, Job: &done})
	// a rollback carries nothing else; an optimize rollback makes no swap
	e.do("POST", jobs, map[string]any{"kind": "optimize", "optimize": map[string]any{"rollback": true, "swap": true}}, nil)
	_, b = e.agentDo(nodeproto.PathSync, n.Token, nodeproto.SyncRequest{Info: info})
	res = nodeproto.SyncResponse{}
	json.Unmarshal(b, &res)
	if res.Job == nil || res.Job.Optimize == nil || !res.Job.Optimize.Rollback || res.Job.Optimize.Swap {
		t.Fatalf("optimize rollback: %s", b)
	}
	done = nodeproto.JobState{ID: res.Job.ID, Kind: "optimize", Status: "done", Started: time.Now(), Finished: time.Now(), Steps: []nodeproto.JobStep{}}
	// IPv6: only an agent that reports it can switch it
	off := map[string]any{"kind": "ipv6", "ipv6": map[string]any{"off": true}}
	e.agentDo(nodeproto.PathSync, n.Token, nodeproto.SyncRequest{Info: info, Job: &done})
	if r, b := e.do("POST", jobs, off, nil); r.StatusCode != 400 || !strings.Contains(string(b), "обновите") {
		t.Fatalf("ipv6 on an old agent: %d %s", r.StatusCode, b)
	}
	info.System.IPv6 = &nodeproto.IPv6Status{State: "weird", Live: []string{strings.Repeat("x", 100)}}
	e.agentDo(nodeproto.PathSync, n.Token, nodeproto.SyncRequest{Info: info})
	if r, b := e.do("POST", jobs, map[string]any{"kind": "ipv6"}, nil); r.StatusCode != 400 {
		t.Fatalf("ipv6 without a side: %d %s", r.StatusCode, b)
	}
	if _, b := e.do("GET", "/api/nodes/"+n.NodeID, nil, nil); strings.Contains(string(b), "weird") || strings.Contains(string(b), strings.Repeat("x", 41)) {
		t.Fatalf("ipv6 status not cleaned: %s", b)
	}
	if r, b := e.do("POST", jobs, off, nil); r.StatusCode != 200 {
		t.Fatalf("ipv6 off: %d %s", r.StatusCode, b)
	}
	_, b = e.agentDo(nodeproto.PathSync, n.Token, nodeproto.SyncRequest{Info: info})
	res = nodeproto.SyncResponse{}
	json.Unmarshal(b, &res)
	if res.Job == nil || res.Job.Kind != "ipv6" || res.Job.IPv6 == nil || !res.Job.IPv6.Off {
		t.Fatalf("agent got: %s", b)
	}
	done = nodeproto.JobState{ID: res.Job.ID, Kind: "ipv6", Status: "done", Started: time.Now(), Finished: time.Now(), Steps: []nodeproto.JobStep{}}
	e.agentDo(nodeproto.PathSync, n.Token, nodeproto.SyncRequest{Info: info, Job: &done})
	// packages: the list is kept apart from the node and cleaned
	upd := func(names ...string) map[string]any {
		return map[string]any{"kind": "packages", "packages": map[string]any{"names": names}}
	}
	if r, b := e.do("POST", jobs, upd("bash"), nil); r.StatusCode != 400 || !strings.Contains(string(b), "обновите") {
		t.Fatalf("packages on an old agent: %d %s", r.StatusCode, b)
	}
	info.Packages = &nodeproto.PackagesStatus{At: time.Now(), Total: 2, Security: 1}
	e.agentDo(nodeproto.PathSync, n.Token, nodeproto.SyncRequest{Info: info, Packages: &nodeproto.PackageList{Items: []nodeproto.PackageUpdate{
		{Name: "bash", From: "1", To: "2", Security: true, Effect: "weird"}, {Name: "--force", From: "1", To: "2"}, {Name: "libstdc++6", From: "1", To: strings.Repeat("9", 200)},
	}}})
	e.agentDo(nodeproto.PathSync, n.Token, nodeproto.SyncRequest{Info: info}) // no list: unchanged
	var got struct{ Packages []nodeproto.PackageUpdate }
	_, b = e.do("GET", "/api/nodes/"+n.NodeID+"/packages", nil, nil)
	json.Unmarshal(b, &got)
	if len(got.Packages) != 2 || !got.Packages[0].Security || got.Packages[0].Effect != "" || len(got.Packages[1].To) != 100 {
		t.Fatalf("packages: %s", b)
	}
	for _, bad := range []string{"-y", "a=1", "bash-", "a b", "~nbash", "?essential", "../x.deb"} {
		if r, _ := e.do("POST", jobs, upd(bad), nil); r.StatusCode != 400 {
			t.Fatalf("package name %q taken", bad)
		}
	}
	if r, b := e.do("POST", jobs, upd("libstdc++6", "bash", "bash"), nil); r.StatusCode != 200 {
		t.Fatalf("packages: %d %s", r.StatusCode, b)
	}
	_, b = e.agentDo(nodeproto.PathSync, n.Token, nodeproto.SyncRequest{Info: info})
	res = nodeproto.SyncResponse{}
	json.Unmarshal(b, &res)
	if res.Job == nil || res.Job.Packages == nil || strings.Join(res.Job.Packages.Names, " ") != "bash libstdc++6" {
		t.Fatalf("agent got: %s", b)
	}
}

// A client that knocks from an address of a block list: seen in
// «Внимание», let through with one request.
func TestClientInBlockList(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	a, b := e.enrollNode("de-1"), e.enrollNode("nl-1")
	now := time.Now().UTC()
	e.agentDo(nodeproto.PathSync, a.Token, nodeproto.SyncRequest{Xray: []nodeproto.XrayWindow{{From: now.Add(-time.Hour).Truncate(5 * time.Minute),
		Conns: []nodeproto.XrayConn{{User: "101", IP: "1.2.3.4", N: 3}}}}})
	report := func(st *nodeproto.GuardStatus) {
		t.Helper()
		in := nodeproto.Info{Hostname: "nl-1", Mode: nodeproto.ModeManage, Guard: st}
		if r, raw := e.agentDo(nodeproto.PathSync, b.Token, nodeproto.SyncRequest{Info: in, Guard: &nodeproto.GuardReport{Full: true, Entries: []nodeproto.GuardEntry{
			{Kind: "gov", IP: "1.2.3.4", First: now.Add(-time.Minute), Until: now.Add(24 * time.Hour)},
			{Kind: "gov", IP: "6.6.6.6", First: now.Add(-time.Minute), Until: now.Add(24 * time.Hour)}}}}); r.StatusCode != 200 {
			t.Fatalf("sync: %s", raw)
		}
	}
	look := func() string {
		_, raw := e.do("GET", "/api/attention", nil, nil)
		return string(raw)
	}
	report(&nodeproto.GuardStatus{Table: "t", Lists: []string{"skipa"}, Managed: true})
	if s := look(); strings.Contains(s, "clientlist") {
		t.Fatalf("the list is off by now: %s", s)
	}
	report(&nodeproto.GuardStatus{Table: "t", Lists: []string{"gov", "skipa"}, Managed: true})
	if s := look(); strings.Count(s, `"kind":"clientlist"`) != 1 || !strings.Contains(s, `"ip":"1.2.3.4","user":"101"`) || !strings.Contains(s, `"nodes":["nl-1"],"key":true}`) || strings.Contains(s, "6.6.6.6") {
		t.Fatalf("attention: %s", s)
	}
	if _, raw := e.do("GET", "/api/security/lists?clients=1", nil, nil); !strings.Contains(string(raw), `"total":1,"clients":1`) || strings.Contains(string(raw), "6.6.6.6") {
		t.Fatalf("lists: %s", raw)
	}
	for _, bad := range []any{map[string]any{}, map[string]any{"ips": []string{"nope"}}} {
		if r, _ := e.do("POST", "/api/guard/pass", bad, nil); r.StatusCode != 400 {
			t.Fatalf("%v = %d", bad, r.StatusCode)
		}
	}
	for range 2 {
		if r, raw := e.do("POST", "/api/guard/pass", map[string]any{"ips": []string{"1.2.3.4"}}, nil); r.StatusCode != 204 {
			t.Fatalf("pass: %s", raw)
		}
	}
	if _, raw := e.do("GET", "/api/guard", nil, nil); !strings.Contains(string(raw), `"exclude":["1.2.3.4"]`) {
		t.Fatalf("settings: %s", raw)
	}
	if s := look(); strings.Contains(s, "clientlist") {
		t.Fatalf("let through: %s", s)
	}
	if _, raw := e.do("GET", "/api/security/lists?clients=1", nil, nil); !strings.Contains(string(raw), `"passed":true`) {
		t.Fatalf("lists after: %s", raw)
	}
	// lists the panel did not make know nothing of its exceptions
	report(&nodeproto.GuardStatus{Table: "t", Lists: []string{"gov"}})
	if s := look(); !strings.Contains(s, `"foreign":true`) {
		t.Fatalf("foreign: %s", s)
	}
}

func TestCoreJob(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	de := e.enrollNode("de-1")
	info := nodeproto.Info{Hostname: "de-1", Mode: nodeproto.ModeManage, Remnanode: &nodeproto.RemnanodeStatus{Installed: true, Core: "26.11.10-1249"}}
	sync := func() []byte {
		_, b := e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: info})
		return b
	}
	ask := func(tag string) (int, string) {
		r, b := e.do("POST", "/api/nodes/"+de.NodeID+"/jobs", map[string]any{"kind": "core", "core": map[string]string{"tag": tag}}, nil)
		return r.StatusCode, string(b)
	}
	sync()
	if code, b := ask(""); code != 400 || !strings.Contains(b, "обновите") {
		t.Fatalf("old agent: %d %s", code, b)
	}
	info.NodeImages = nodeproto.ExtraImages
	sync()
	if code, b := ask(""); code != 400 || !strings.Contains(b, "нет кастомного ядра") {
		t.Fatalf("the core of the image: %d %s", code, b)
	}
	info.Remnanode.CustomCore = true
	info.Remnanode.Setup = &nodeproto.RemnanodeSetup{Version: "latest", NodePort: 2222, Stub: nodeproto.StubStatic, Template: "neon-site", Core: true}
	sync()
	if _, b := e.do("GET", "/api/nodes/"+de.NodeID, nil, nil); !strings.Contains(string(b), `"customCore":true`) || !strings.Contains(string(b), `"template":"neon-site"`) {
		t.Fatalf("node: %s", b)
	}
	if code, b := ask("../../x"); code != 400 || !strings.Contains(b, "тег ядра") {
		t.Fatalf("bad tag: %d %s", code, b)
	}
	if code, b := ask("v26.12.23-1733"); code != 200 {
		t.Fatalf("core: %d %s", code, b)
	}
	var res nodeproto.SyncResponse
	json.Unmarshal(sync(), &res)
	if res.Job == nil || res.Job.Kind != nodeproto.JobCore || res.Job.Core == nil || res.Job.Core.Tag != "v26.12.23-1733" {
		t.Fatalf("job: %+v", res.Job)
	}
}

func TestImagesJob(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	de := e.enrollNode("de-1")
	info := nodeproto.Info{Hostname: "de-1", Mode: nodeproto.ModeManage}
	sync := func() []byte {
		_, b := e.agentDo(nodeproto.PathSync, de.Token, nodeproto.SyncRequest{Info: info})
		return b
	}
	ask := func(names ...string) (int, string) {
		r, b := e.do("POST", "/api/nodes/"+de.NodeID+"/jobs", map[string]any{"kind": "images", "images": map[string]any{"names": names}}, nil)
		return r.StatusCode, string(b)
	}
	sync()
	if code, b := ask(); code != 400 || !strings.Contains(b, "обновите") {
		t.Fatalf("old agent: %d %s", code, b)
	}
	info.NodeImages = nodeproto.ExtraImages
	info.Docker = &nodeproto.ImagesStatus{At: time.Now(), Every: 12, Items: []nodeproto.ContainerImage{{Name: "web", Image: "caddy:2", New: true, Note: strings.Repeat("ш", 5000)}}}
	for range 2 * nodeproto.MaxImages {
		info.Docker.Items = append(info.Docker.Items, nodeproto.ContainerImage{Name: "x"})
	}
	sync()
	var got struct{ Info nodeproto.Info }
	_, b := e.do("GET", "/api/nodes/"+de.NodeID, nil, nil)
	json.Unmarshal(b, &got)
	if d := got.Info.Docker; d == nil || len(d.Items) != nodeproto.MaxImages || !d.Items[0].New || len(d.Items[0].Note) > 2000 {
		t.Fatalf("node: %.300s", b)
	}
	if code, b := ask("web", "a b; reboot"); code != 400 || !strings.Contains(b, "имя контейнера") {
		t.Fatalf("a bad name: %d %s", code, b)
	}
	if code, b := ask("web", "db", "web"); code != 200 {
		t.Fatalf("update: %d %s", code, b)
	}
	var res nodeproto.SyncResponse
	json.Unmarshal(sync(), &res)
	if res.Job == nil || res.Job.Kind != nodeproto.JobImages || res.Job.Images == nil || strings.Join(res.Job.Images.Names, " ") != "db web" {
		t.Fatalf("job: %+v", res.Job)
	}
}
