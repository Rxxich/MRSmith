package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"mrsmith/internal/nodeproto"
	"mrsmith/internal/nodes"
)

// An agent on the panel's own server reports past the reverse proxy: the
// panel proves itself to it and keeps the address the world sees.
func TestAgentOnThePanelsServer(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	// by is what the reverse proxy says about the client, "" without it.
	post := func(path, token, by string, body any) (int, []byte) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequest("POST", e.srv.URL+path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if by != "" {
			req.Header.Set("X-Forwarded-For", by)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, b
	}
	view := func(id string) nodes.View {
		t.Helper()
		v, err := e.app.nodes.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		return *v
	}
	enr := e.enrollNode("panel")
	const nonce = "00112233445566778899aabbccddeeff"
	ask := nodeproto.NearRequest{Node: enr.NodeID, Nonce: nonce}

	code, b := post(nodeproto.PathNear, "", "", ask)
	var near nodeproto.NearResponse
	_ = json.Unmarshal(b, &near)
	if code != 200 || near.Proof != nodeproto.NearProof(nodeproto.SecretHash(enr.Token), enr.NodeID, nonce) {
		t.Fatalf("proof: %d %s", code, b)
	}
	if code, b := post(nodeproto.PathNear, "", "198.51.100.9", ask); code != 404 {
		t.Fatalf("answered from outside: %d %s", code, b)
	}
	if code, _ := post(nodeproto.PathNear, "", "", nodeproto.NearRequest{Node: strings.Repeat("a", 32), Nonce: nonce}); code != 404 {
		t.Fatalf("unknown node = %d", code)
	}
	if code, _ := post(nodeproto.PathNear, "", "", nodeproto.NearRequest{Node: enr.NodeID, Nonce: "1"}); code != 404 {
		t.Fatalf("short nonce = %d", code)
	}

	report := func(by, local string, addrs ...string) nodes.View {
		t.Helper()
		if code, b := post(nodeproto.PathSync, enr.Token, by, nodeproto.SyncRequest{Info: nodeproto.Info{Hostname: "panel", Local: local, Addrs: addrs}}); code != 200 {
			t.Fatalf("sync: %d %s", code, b)
		}
		return view(enr.NodeID)
	}
	const here = "127.0.0.1:8090"
	// From outside nobody can call itself the panel's server.
	if v := report("198.51.100.9", here); v.IP != "198.51.100.9" || v.Info.Local != "" || v.Direct {
		t.Fatalf("a stranger: %+v", v)
	}
	if v := report("", here); v.IP != "198.51.100.9" || v.Info.Local != here || !v.Direct {
		t.Fatalf("direct: ip %q local %q %v", v.IP, v.Info.Local, v.Direct)
	}
	// The server got another address: at once by its interfaces, else by the
	// call through the public address.
	if v := report("", here, "2001:db8::1"); v.IP != "198.51.100.9" {
		t.Fatalf("behind NAT with IPv6 of its own: %q", v.IP)
	}
	if v := report("", here, "203.0.113.20"); v.IP != "203.0.113.20" {
		t.Fatalf("new address on the interface: %q", v.IP)
	}
	if code, _ := post(nodeproto.PathAddress, enr.Token, "198.51.100.77", struct{}{}); code != 200 {
		t.Fatalf("address = %d", code)
	}
	if v := report("", here); v.IP != "198.51.100.77" {
		t.Fatalf("new address behind NAT: %q", v.IP)
	}
	// A call that came from inside after all says nothing.
	if code, _ := post(nodeproto.PathAddress, enr.Token, "172.18.0.1", struct{}{}); code != 200 || view(enr.NodeID).IP != "198.51.100.77" {
		t.Fatalf("an address of Docker: %d %q", code, view(enr.NodeID).IP)
	}
	if code, _ := post(nodeproto.PathAddress, "mrn_wrong", "198.51.100.78", struct{}{}); code != 401 {
		t.Fatalf("address without a token = %d", code)
	}
	// The direct way breaks for a while: still the panel's server. The agent
	// no longer finds the panel there: a node like any other.
	if v := report("198.51.100.77", here); v.Info.Local != here || v.Direct {
		t.Fatalf("on the way back: %q %v", v.Info.Local, v.Direct)
	}
	if v := report("198.51.100.77", ""); v.Info.Local != "" || v.Direct {
		t.Fatalf("moved away: %q %v", v.Info.Local, v.Direct)
	}
	// A node in the same local network as the panel is not touched by this.
	if v := report("10.0.0.7", "", "203.0.113.20"); v.IP != "10.0.0.7" || v.Direct {
		t.Fatalf("local network: %q %v", v.IP, v.Direct)
	}
}
