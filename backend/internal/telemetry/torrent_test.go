package telemetry

import (
	"fmt"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func TestTorrentGame(t *testing.T) {
	port := func(p, n int) nodeproto.TorrentPort { return nodeproto.TorrentPort{Port: p, N: n} }
	for name, c := range map[string]struct {
		peers int
		swarm []nodeproto.TorrentPort
		want  int
	}{
		"a launcher":              {20, []nodeproto.TorrentPort{port(27032, 16), port(6881, 1)}, 27032},
		"a game and a torrent":    {40, []nodeproto.TorrentPort{port(27032, 16), port(6881, 2)}, 0},
		"half is not most":        {20, []nodeproto.TorrentPort{port(27032, 10)}, 0},
		"a torrent program":       {30, []nodeproto.TorrentPort{port(6881, 3), port(51413, 2)}, 0},
		"a torrent, usual ports":  {4, []nodeproto.TorrentPort{port(6881, 4)}, 0},
		"a torrent, usual port 2": {4, []nodeproto.TorrentPort{port(51413, 3)}, 0},
		"too few to tell":         {2, []nodeproto.TorrentPort{port(27032, 2)}, 0},
		"an agent without it":     {},
	} {
		if got := gamePort(&nodeproto.TorrentUser{Peers: c.peers, Swarm: c.swarm}); got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}

	// An update in the morning, a torrent in the evening: only the first is a game.
	s, now := open(t)
	n := now.UTC().Truncate(5 * time.Minute)
	win := func(ago time.Duration, bytes uint64, peers int, swarm ...nodeproto.TorrentPort) nodeproto.TorrentWindow {
		return nodeproto.TorrentWindow{From: n.Add(-ago), Secs: 300, TCP: bytes, Users: []nodeproto.TorrentUser{{User: "101", TCP: bytes, Peers: peers, Swarm: swarm}}}
	}
	if err := s.AddTorrents("nodeA", []nodeproto.TorrentWindow{
		win(12*time.Hour, 700, 10, port(27032, 9), port(5000, 1)),
		win(time.Hour, 300, 40, port(6881, 4), port(27032, 1), port(70000, 1), port(5001, 1)),
	}); err != nil {
		t.Fatal(err)
	}
	rep, err := s.Torrents(n.Add(-24*time.Hour), *now, "")
	if err != nil || len(rep.Clients) != 1 {
		t.Fatalf("%v %+v", err, rep)
	}
	c := rep.Clients[0]
	if rep.Game != 700 || c.Game != 700 || c.GamePort != 27032 || c.Peers != 40 || c.Met != 50 || fmt.Sprint(c.Swarm) != "[{27032 10} {6881 4} {5000 1}]" {
		t.Errorf("%d %+v", rep.Game, c)
	}
}

// All of the traffic is told apart, whatever the parts are.
func TestTorrentRest(t *testing.T) {
	s, now := open(t)
	n := now.UTC().Truncate(5 * time.Minute)
	if err := s.AddTorrents("nodeA", []nodeproto.TorrentWindow{
		{From: n.Add(-10 * time.Minute), Secs: 300, All: 1000, UDP: 10, TCP: 200, Web: 500, Rest: 100, Users: []nodeproto.TorrentUser{{User: "101", UDP: 10, TCP: 200, Guess: 999, Maybe: 2, MaybeTCP: 70}}},
		{From: n.Add(-5 * time.Minute), Secs: 300, All: 100, Web: 150}, // counters read a moment apart
		{From: n.Add(-15 * time.Minute), Secs: 300, All: 50, UDP: 5},
	}); err != nil {
		t.Fatal(err)
	}
	r, err := s.Torrents(n.Add(-time.Hour), *now, "")
	if err != nil || r.Maybe != 70 || r.Web != 650 || r.Rest != 30 || r.Other != 190 || r.Blind != 45 || r.Clients[0].MaybeTCP != 70 || r.Guess != 200 || r.Clients[0].Guess != 200 {
		t.Errorf("%v %+v", err, r)
	}
}

// The mode was switched inside five minutes: both parts are one point.
func TestTorrentSplit(t *testing.T) {
	s, now := open(t)
	n := now.UTC().Truncate(5 * time.Minute).Add(-10 * time.Minute)
	for range 2 { // the agent sends a window again when it heard no answer
		if err := s.AddTorrents("nodeA", []nodeproto.TorrentWindow{{From: n, Secs: 130, TCP: 100}, {From: n.Add(130 * time.Second), Secs: 170, TCP: 7}}); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := s.Torrents(n.Add(-time.Hour), *now, "")
	if err != nil {
		t.Fatal(err)
	}
	if rep.TCP != 107 || rep.Secs != 300 || len(rep.Timeline) != 1 || rep.Timeline[0].TCP != 107 || !rep.Timeline[0].At.Equal(n) {
		t.Errorf("%+v %+v", rep.TorrentSum, rep.Timeline)
	}
}

func TestTorrents(t *testing.T) {
	s, now := open(t)
	n := now.UTC().Truncate(5 * time.Minute)
	win := func(ago time.Duration, users []nodeproto.TorrentUser, others ...nodeproto.TorrentOther) nodeproto.TorrentWindow {
		w := nodeproto.TorrentWindow{From: n.Add(-ago), Secs: 300, All: 1000, Users: users, Others: others}
		for _, u := range users {
			w.UDP += u.UDP
			w.TCP += u.TCP
		}
		return w
	}
	a := win(10*time.Minute, []nodeproto.TorrentUser{{User: "101", IP: "::ffff:9.9.9.1", Ports: 1, UDP: 100, TCP: 50, Conns: 2, Maybe: 3}, {UDP: 30, Ports: 1}, {User: "x", IP: "bad", UDP: 9}},
		nodeproto.TorrentOther{User: "303", IP: "9.9.9.3", Host: "6.6.6.6", Port: 5222, N: 2}, nodeproto.TorrentOther{Host: "name.example", Port: 1, N: 1})
	b := win(5*time.Minute, []nodeproto.TorrentUser{{User: "101", IP: "9.9.9.2", Ports: 1, UDP: 100}, {User: "202", IP: "9.9.9.4", Maybe: 5}},
		nodeproto.TorrentOther{User: "404", Host: "6.6.6.6", Port: 5222, N: 1})
	for range 2 { // the agent sends a window again when it heard no answer
		if err := s.AddTorrents("nodeA", []nodeproto.TorrentWindow{a, b}); err != nil {
			t.Fatal(err)
		}
	}
	old := win(30*24*time.Hour, []nodeproto.TorrentUser{{User: "old", UDP: 1}})
	if err := s.AddTorrents("nodeB", []nodeproto.TorrentWindow{win(5*time.Minute, []nodeproto.TorrentUser{{User: "101", UDP: 1}}), old}); err != nil {
		t.Fatal(err)
	}

	rep, err := s.Torrents(n.Add(-time.Hour), *now, "")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Secs != 900 || rep.All != 3000 || rep.UDP != 240 || rep.TCP != 50 || rep.Unknown != 30 {
		t.Errorf("sums: %+v unknown %d", rep.TorrentSum, rep.Unknown)
	}
	if rep.Blind != 3000-290 || rep.Web+rep.Rest+rep.Other+rep.Maybe != 0 {
		t.Errorf("an agent that does not tell the rest apart: %+v", rep)
	}
	if rep.ClientsTotal != 2 {
		t.Fatalf("clients: %+v", rep.Clients)
	}
	c := rep.Clients[0]
	if c.User != "101" || c.UDP != 201 || c.TCP != 50 || c.Conns != 2 || c.Maybe != 3 || c.Times != 2 || fmt.Sprint(c.IPs) != "[9.9.9.1 9.9.9.2]" || fmt.Sprint(c.Nodes) != "[nodeA nodeB]" || !c.First.Equal(a.From) {
		t.Errorf("client: %+v", c)
	}
	if c := rep.Clients[1]; c.User != "202" || c.Times != 0 || c.Maybe != 5 {
		t.Errorf("a client with nothing new: %+v", c)
	}
	if rep.OthersTotal != 1 || rep.OtherConns != 3 || rep.OtherUsers != 2 || fmt.Sprint(rep.Others[0].Users) != "[303 404]" {
		t.Errorf("others: %+v", rep.Others)
	}
	if len(rep.Nodes) != 2 || rep.Nodes[0].Node != "nodeA" || rep.Nodes[0].Clients != 2 || rep.Nodes[1].Clients != 1 {
		t.Errorf("nodes: %+v", rep.Nodes)
	}
	if rep.Step != 300 || len(rep.Timeline) != 2 || rep.Timeline[0].UDP != 139 {
		t.Errorf("timeline, step %d: %+v", rep.Step, rep.Timeline)
	}
	for _, span := range []time.Duration{time.Hour, 24 * time.Hour, 7 * 24 * time.Hour, 90 * 24 * time.Hour} {
		if rep, err := s.Torrents(now.Add(-span), *now, "nodeB"); err != nil || rep.UDP != 1 || int(span/time.Second)/rep.Step > torrentPoints {
			t.Errorf("%s: %v %+v", span, err, rep)
		}
	}

	if err := s.ForgetNode("nodeA"); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(20 * 24 * time.Hour)
	if err := s.Prune(); err != nil {
		t.Fatal(err)
	}
	if rep, _ := s.Torrents(now.Add(-40*24*time.Hour), *now, ""); rep.All != 0 {
		t.Errorf("left after the node and the time are gone: %+v", rep)
	}
}
