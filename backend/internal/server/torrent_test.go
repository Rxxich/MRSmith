package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func TestTorrentWatch(t *testing.T) {
	e := newEnv(t, "/")
	if r, _ := e.do("GET", "/api/torrents/report", nil, nil); r.StatusCode != 401 {
		t.Fatalf("the report without a sign-in: %d", r.StatusCode)
	}
	e.login("/")
	n, obs := e.enrollNode("secret-name"), e.enrollNode("obs-1")
	info := nodeproto.Info{Hostname: "de-1", Mode: nodeproto.ModeManage, Agent: "1.2.1"}
	sync := func(ws ...nodeproto.TorrentWindow) *nodeproto.TorrentSpec {
		t.Helper()
		_, b := e.agentDo(nodeproto.PathSync, n.Token, nodeproto.SyncRequest{Info: info, Torrent: ws})
		var res nodeproto.SyncResponse
		if err := json.Unmarshal(b, &res); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		return res.Torrent
	}
	if sp := sync(); sp != nil {
		t.Fatalf("an old agent was told of the watch: %+v", sp)
	}
	e.agentDo(nodeproto.PathSync, obs.Token, nodeproto.SyncRequest{Info: nodeproto.Info{Hostname: "obs-1"}})
	path := "/api/nodes/" + n.NodeID + "/torrents"
	for _, c := range []struct {
		path, mode string
		code       int
	}{{path, "block", 400}, {"/api/nodes/" + obs.NodeID + "/torrents", "watch", 400}, {path, "watch", 200}} {
		if r, b := e.do("PUT", c.path, map[string]string{"mode": c.mode}, nil); r.StatusCode != c.code {
			t.Fatalf("%s %q: %d %s", c.path, c.mode, r.StatusCode, b)
		}
	}
	info.Torrent = &nodeproto.TorrentStatus{Mode: nodeproto.TorrentWatch}
	at := time.Now().UTC().Truncate(5 * time.Minute).Add(-10 * time.Minute)
	sp := sync(nodeproto.TorrentWindow{From: at, Secs: 300, All: 4e9, UDP: 9e8, TCP: 1e8,
		Users:  []nodeproto.TorrentUser{{User: "secret-user", IP: "198.51.100.77", Ports: 1, Conns: 2, UDP: 9e8, TCP: 1e8, Maybe: 7, Peers: 10, Swarm: []nodeproto.TorrentPort{{Port: 27032, N: 8}, {Port: 6881, N: 1}}}},
		Others: []nodeproto.TorrentOther{{User: "other-user", IP: "198.51.100.78", Host: "203.0.113.5", Port: 5222, N: 3}}})
	if sp == nil || sp.Mode != nodeproto.TorrentWatch {
		t.Fatalf("not told to watch: %+v", sp)
	}
	_, b := e.do("GET", "/api/torrents?range=hour", nil, nil)
	for _, want := range []string{`"clientsTotal":1`, `"otherUsers":1`, `"user":"secret-user"`, `"udp":900000000`, `"xrayBlocked":0`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("no %s in %s", want, b)
		}
	}
	r, b := e.do("GET", "/api/torrents/report?range=hour", nil, nil)
	text := string(b)
	if !strings.Contains(r.Header.Get("Content-Disposition"), "torrents-") {
		t.Errorf("header: %v", r.Header)
	}
	for _, want := range []string{"Торренты: 1.00 ГБ (25.0%)", "клиент 1: 900.0 МБ / 100.0 МБ / 2 / 7 / 5 / 1 / 1 / 10 / 100.0%, порт 27032 / 27032 80.0%, 6881 10.0% / ", "обновления игр: 1.00 ГБ (100.0%", "нода 1: наблюдали 5m0s", "3 соединений, клиентов 1"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	// It is made to be handed to somebody.
	for _, private := range []string{"secret-user", "other-user", "198.51.100", "203.0.113", "secret-name", n.NodeID, "de-1"} {
		if strings.Contains(text, private) {
			t.Errorf("%q is in the report", private)
		}
	}
	e.do("PUT", path, map[string]string{"mode": ""}, nil)
	if sp := sync(); sp == nil || sp.Mode != "" {
		t.Fatalf("not told to stop: %+v", sp)
	}
}
