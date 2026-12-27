package nodes

import (
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
	"mrsmith/internal/store"
)

var breakInfo = nodeproto.Info{Hostname: "de-1", Arch: "amd64", CPUs: 2, MemTotal: 2e9, Agent: "1.2.6", Mode: "manage", Breaks: true}

func report(t *testing.T, s *Service, id string, info nodeproto.Info, at time.Time, breaks ...nodeproto.Break) {
	t.Helper()
	req := nodeproto.SyncRequest{Info: info, Breaks: breaks}
	if !at.IsZero() {
		req.Samples = []nodeproto.Metrics{{At: at, CPU: 1, MemTotal: 2e9}}
	}
	if _, err := s.Sync(id, req, "203.0.113.5"); err != nil {
		t.Fatal(err)
	}
}

func breaksOf(t *testing.T, s *Service, id string) Breaks {
	t.Helper()
	b, err := s.Breaks(id)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBreaksAreKept(t *testing.T) {
	s, now := newService(t)
	id := join(t, s, "", false, breakInfo, "203.0.113.5").NodeID
	old := breakInfo
	old.Breaks = false
	report(t, s, id, old, *now, nodeproto.Break{Kind: nodeproto.BreakNet, From: now.Add(-time.Minute), To: *now})
	if b := breaksOf(t, s, id); !b.Since.IsZero() || len(b.List) != 0 {
		t.Fatalf("an agent that does not look: %+v", b)
	}
	*now = now.Add(time.Hour)
	since := *now
	report(t, s, id, breakInfo, *now)
	*now = now.Add(time.Hour)
	at := func(from, to int, kind string) nodeproto.Break {
		return nodeproto.Break{Kind: kind, From: since.Add(time.Duration(from) * time.Second), To: since.Add(time.Duration(to) * time.Second)}
	}
	report(t, s, id, breakInfo, *now, at(100, 127, nodeproto.BreakNet), at(300, 310, nodeproto.BreakStall))
	report(t, s, id, breakInfo, *now, // the first came already, the second goes on
		at(100, 127, nodeproto.BreakNet), at(310, 325, nodeproto.BreakStall), at(324, 340, nodeproto.BreakNet),
		at(50, 50, nodeproto.BreakNet), at(60, 50, nodeproto.BreakNet), at(400, 420, "else"),
		nodeproto.Break{Kind: nodeproto.BreakNet, From: *now, To: now.Add(time.Hour)},
		nodeproto.Break{Kind: nodeproto.BreakNet, From: now.Add(-31 * 24 * time.Hour), To: now.Add(-time.Hour)})
	b := breaksOf(t, s, id)
	want := []nodeproto.Break{at(324, 340, nodeproto.BreakNet), at(300, 325, nodeproto.BreakStall), at(100, 127, nodeproto.BreakNet)}
	if !b.Since.Equal(since) || len(b.List) != len(want) {
		t.Fatalf("got %+v", b)
	}
	for i, x := range want {
		if y := b.List[i]; y.Kind != x.Kind || !y.From.Equal(x.From) || !y.To.Equal(x.To) {
			t.Errorf("%d: %+v, want %+v", i, y, x)
		}
	}

	// One that joins several others takes them all in.
	report(t, s, id, breakInfo, *now, at(120, 330, nodeproto.BreakNet))
	if b := breaksOf(t, s, id); len(b.List) != 2 || !b.List[1].From.Equal(since.Add(100*time.Second)) || !b.List[1].To.Equal(since.Add(340*time.Second)) {
		t.Errorf("joined: %+v", b.List)
	}

	var many []nodeproto.Break
	for i := range breakMost + 50 {
		many = append(many, at(1000+10*i, 1006+10*i, nodeproto.BreakNet))
	}
	report(t, s, id, breakInfo, *now, many...)
	if b := breaksOf(t, s, id); len(b.List) != breakMost || !b.List[0].To.Equal(many[len(many)-1].To) {
		t.Errorf("%d kept, the newest %+v", len(b.List), b.List[0])
	}
	*now = now.Add(31 * 24 * time.Hour)
	if b := breaksOf(t, s, id); len(b.List) != 0 || !b.Since.Equal(since) {
		t.Errorf("a month later: %+v", b)
	}

	if err := s.Delete(id); err != nil {
		t.Fatal(err)
	}
	var left Breaks
	if err := s.db.Get(store.Meta, breaksKey(id), &left); err == nil {
		t.Error("the breaks of a deleted node stay")
	}
}

func TestRestartIsABreak(t *testing.T) {
	s, now := newService(t)
	info := breakInfo
	info.BootTime = now.Add(-24 * time.Hour)
	id := join(t, s, "", false, info, "203.0.113.5").NodeID
	*now = now.Add(time.Minute)
	report(t, s, id, info, *now)
	last := *now

	// The panel hears of the restart before there is a sample.
	info.BootTime = now.Add(12 * time.Second)
	*now = now.Add(30 * time.Second)
	report(t, s, id, info, time.Time{})
	if b := breaksOf(t, s, id); len(b.List) != 0 {
		t.Fatalf("too early: %+v", b.List)
	}
	first := now.Add(5 * time.Second)
	*now = now.Add(10 * time.Second)
	report(t, s, id, info, first)
	*now = now.Add(30 * time.Second)
	report(t, s, id, info, *now)
	b := breaksOf(t, s, id)
	if len(b.List) != 1 || b.List[0].Kind != nodeproto.BreakReboot || !b.List[0].From.Equal(last) || !b.List[0].To.Equal(first) {
		t.Fatalf("got %+v, want one restart from %s to %s", b.List, last, first)
	}

	// A new server in the place of this one, started a minute ago.
	*now = now.Add(3 * time.Hour)
	other := breakInfo
	other.CPUs, other.BootTime = 8, now.Add(-time.Minute)
	if got := join(t, s, id, false, other, "203.0.113.77").NodeID; got != id {
		t.Fatalf("joined as %s", got)
	}
	*now = now.Add(20 * time.Second)
	report(t, s, id, other, *now)
	if b := breaksOf(t, s, id); len(b.List) != 1 {
		t.Errorf("another server is told as a restart: %+v", b.List)
	}
}
