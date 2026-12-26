package telemetry

import (
	"fmt"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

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
