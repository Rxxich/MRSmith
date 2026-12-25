package telemetry

import (
	"errors"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// What a node sends is cut to what an agent can really send.
func TestReportLimits(t *testing.T) {
	s, now := open(t)
	long := strings.Repeat("й", 5000)
	many := make([]nodeproto.XrayDest, maxXrayDests+10)
	for i := range many {
		many[i] = nodeproto.XrayDest{User: "1", Host: "a.com", Port: 443, N: 1}
	}
	ws := make([]nodeproto.XrayWindow, 0, 200)
	for i := range 200 {
		ws = append(ws, nodeproto.XrayWindow{From: now.Add(-time.Hour + time.Duration(i)*time.Second), Dropped: -5})
	}
	ws[0].Conns = []nodeproto.XrayConn{{User: long, IP: "::ffff:1.1.1.1", N: 5, S: 9999}, {User: "1", IP: "<script>", N: 1}, {User: "1", IP: "2.2.2.2", N: -4}, {User: "1", IP: "2.2.2.2", N: 1 << 40}}
	ws[0].Dests = []nodeproto.XrayDest{{User: long, IP: "1.1.1.1", Host: long, Out: long, Port: 99999, N: 2}, {Host: "", N: 1}, {IP: "x", Host: "b.com", N: 1}}
	ws[1].Dests = many
	got := CleanXray(ws)
	if len(got) != maxXrayWindows {
		t.Fatalf("windows: %d", len(got))
	}
	starts := map[int64]bool{}
	for _, w := range got {
		starts[w.From.Unix()] = true
		if w.Dropped != 0 {
			t.Fatalf("dropped: %d", w.Dropped)
		}
	}
	// 80 windows a second apart are one or two of five minutes.
	if len(starts) > 2 {
		t.Fatalf("a day could hold a window a second: %d", len(starts))
	}
	c, d := got[0].Conns, got[0].Dests
	if len(c) != 1 || c[0].IP != "1.1.1.1" || len([]rune(c[0].User)) != 100 || c[0].S != 300 {
		t.Fatalf("connections: %d %+v", len(c), c[0].IP)
	}
	if len(d) != 1 || len([]rune(d[0].Host)) != 255 || len([]rune(d[0].Out)) != 100 || d[0].Port != 0 {
		t.Fatalf("destinations: %d", len(d))
	}
	if len(got[1].Dests) != maxXrayDests {
		t.Fatalf("rows of a window: %d", len(got[1].Dests))
	}

	bans := []nodeproto.Decision{{ID: 1, Value: "1.2.3.4", Scenario: long, Origin: long, Until: now.Add(time.Hour)}, {ID: 2, Value: " "}, {ID: 3, Value: "RU", Scope: "Country", Until: now.Add(time.Hour)}}
	if err := s.SetDecisions("n", bans); err != nil {
		t.Fatal(err)
	}
	rep, err := s.Decisions(DecisionQuery{Limit: 10})
	if err != nil || rep.Total != 2 {
		t.Fatalf("decisions: %+v %v", rep, err)
	}
	if err := s.AddXrayErrors("n", []nodeproto.LogLine{{At: now.Add(100 * time.Hour), Level: long, Text: long}}); err != nil {
		t.Fatal(err)
	}
	p, err := s.XrayErrors("n", "", "", 0, 10)
	if err != nil || len(p.Rows) != 1 || len([]rune(p.Rows[0].Text)) != maxErrText || p.Rows[0].At.After(*now) {
		t.Fatalf("errors: %v %v", len(p.Rows), err)
	}
}

// Reports stop before the disk is full, and come back by themselves.
func TestLowDisk(t *testing.T) {
	s, now := open(t)
	room := uint64(MinFree - 1)
	s.free = func() (uint64, bool) { return room, true }
	win := []nodeproto.XrayWindow{{From: now.Add(-10 * time.Minute), Conns: []nodeproto.XrayConn{{User: "1", IP: "1.1.1.1", N: 1}}}}
	for what, err := range map[string]error{
		"xray": s.AddXray("n", win), "errors": s.AddXrayErrors("n", []nodeproto.LogLine{{Text: "x"}}),
		"decisions": s.SetDecisions("n", nil), "guard": s.SetGuard("n", &nodeproto.GuardReport{}),
		"alerts": s.AddAlerts("n", []nodeproto.Alert{{ID: 1}}), "out": s.AddOut("n", []nodeproto.OutWindow{{From: *now}}),
	} {
		if !errors.Is(err, ErrNoRoom) {
			t.Errorf("%s was saved on a full disk: %v", what, err)
		}
	}
	if free, low := s.LowDisk(); !low || free != room {
		t.Errorf("low disk: %d %v", free, low)
	}
	room = MinFree
	if err := s.AddXray("n", win); !errors.Is(err, ErrNoRoom) {
		t.Errorf("the disk is looked at with every report: %v", err)
	}
	*now = now.Add(time.Minute)
	if err := s.AddXray("n", win); err != nil {
		t.Errorf("room again: %v", err)
	}
	// A system that does not say how much is free stops nothing.
	s.free = func() (uint64, bool) { return 0, false }
	*now = now.Add(time.Minute)
	if err := s.AddXray("n", win); err != nil {
		t.Errorf("free space unknown: %v", err)
	}
}
