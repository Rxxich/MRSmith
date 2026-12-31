package server

import (
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func TestShares(t *testing.T) {
	e := newEnv(t, "/")
	if r, _ := e.do("GET", "/api/shares", nil, nil); r.StatusCode != 401 {
		t.Fatalf("without a sign-in: %d", r.StatusCode)
	}
	e.login("/")
	over := func(span, want string) {
		t.Helper()
		if r, b := e.do("GET", "/api/shares"+span, nil, nil); r.StatusCode != 200 || !strings.Contains(string(b), want) {
			t.Fatalf("no %s: %d %s", want, r.StatusCode, b)
		}
	}
	has := func(want string) { t.Helper(); over("", want) }
	has(`"lists":[]`)
	now := time.Now().UTC()
	from := now.Truncate(5 * time.Minute).Add(-10 * time.Minute)
	a, b := e.enrollNode("a"), e.enrollNode("b")
	// ivan uses both, a more: he is counted there alone.
	e.agentDo(nodeproto.PathSync, a.Token, nodeproto.SyncRequest{
		Info: nodeproto.Info{Hostname: "a"},
		Xray: []nodeproto.XrayWindow{{From: from, Conns: []nodeproto.XrayConn{{User: "ivan", IP: "198.51.100.1", N: 9}, {User: "olga", IP: "198.51.100.2", N: 1}}}},
	})
	e.agentDo(nodeproto.PathSync, b.Token, nodeproto.SyncRequest{
		Info:  nodeproto.Info{Hostname: "b"},
		Xray:  []nodeproto.XrayWindow{{From: from, Conns: []nodeproto.XrayConn{{User: "ivan", IP: "198.51.100.1", N: 2}, {User: "petr", IP: "198.51.100.3", N: 5}}}},
		Guard: &nodeproto.GuardReport{Entries: []nodeproto.GuardEntry{{Kind: "antiscan", IP: "203.0.113.9", First: now.Add(-time.Minute), Until: now.Add(time.Hour)}}},
	})
	has(`"clients":[{"name":"` + a.NodeID + `","count":2},{"name":"` + b.NodeID + `","count":1}]`)
	has(`"lists":[{"name":"antiscan","count":1}]`)
	has(`"keepDays":7`)

	// Three days ago maria was here: a day does not count her, a week does.
	c := e.enrollNode("c")
	e.agentDo(nodeproto.PathSync, c.Token, nodeproto.SyncRequest{
		Info: nodeproto.Info{Hostname: "c"},
		Xray: []nodeproto.XrayWindow{{From: from.Add(-72 * time.Hour), Conns: []nodeproto.XrayConn{{User: "maria", IP: "198.51.100.4", N: 3}}}},
	})
	name := `{"name":"` + c.NodeID + `","count":1}`
	over("?range=week", name)
	if _, b := e.do("GET", "/api/shares?range=day", nil, nil); strings.Contains(string(b), name) {
		t.Fatalf("a day counts a client of three days ago: %s", b)
	}

}
