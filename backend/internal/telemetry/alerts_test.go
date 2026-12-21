package telemetry

import (
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func TestAlerts(t *testing.T) {
	s, now := open(t)
	a1 := nodeproto.Alert{ID: 1, Scenario: "crowdsecurity/ssh-bf", Value: "6.6.6.6", Events: 6, Start: now.Add(-50 * time.Minute), Stop: now.Add(-49 * time.Minute), Decision: "ban", DecisionFor: 14400,
		Details: []nodeproto.AlertDetail{{Key: "target_user", Value: "root", N: 5}}}
	a2 := nodeproto.Alert{ID: 2, Scenario: "crowdsecurity/http-probing", Value: "7.7.7.0/24", Events: 11, Start: now.Add(-3 * time.Hour), Stop: now.Add(-3 * time.Hour)}
	bad := nodeproto.Alert{ID: 3, Scenario: "x", Value: "not an ip", Start: now.Add(-time.Minute), Stop: now.Add(-time.Minute)}
	old := nodeproto.Alert{ID: 4, Scenario: "x", Value: "8.8.8.8", Start: now.Add(-9 * 24 * time.Hour), Stop: now.Add(-9 * 24 * time.Hour)}
	if err := s.AddAlerts("nodeA", []nodeproto.Alert{a1, a2, bad, old}); err != nil {
		t.Fatal(err)
	}
	s.AddAlerts("nodeA", []nodeproto.Alert{a1}) // sent again after a restart
	s.AddAlerts("nodeB", []nodeproto.Alert{{ID: 1, Scenario: "crowdsecurity/ssh-bf", Value: "6.6.6.6", Events: 5, Start: now.Add(-10 * time.Minute), Stop: now.Add(-10 * time.Minute)}})

	day, err := s.Alerts(AlertQuery{From: now.Add(-24 * time.Hour), To: *now})
	if err != nil {
		t.Fatal(err)
	}
	if day.Total != 3 || day.Events != 22 || day.Sources != 2 || day.Banned != 1 || day.Items[0].Node != "nodeB" {
		t.Fatalf("day: %+v", day)
	}
	if day.Scenarios[0].Name != "crowdsecurity/ssh-bf" || day.Scenarios[0].Count != 2 || day.TopIPs[0].Name != "6.6.6.6" {
		t.Fatalf("counts: %+v %+v", day.Scenarios, day.TopIPs)
	}
	if day.Step != 1800 || len(day.Timeline) < 48 {
		t.Fatalf("timeline: step %d, %d bars", day.Step, len(day.Timeline))
	}
	sum := 0
	for _, b := range day.Timeline {
		sum += b.N
	}
	if sum != 3 {
		t.Fatalf("timeline sums to %d", sum)
	}
	hour, _ := s.Alerts(AlertQuery{From: now.Add(-time.Hour), To: *now, Node: "nodeA"})
	if hour.Total != 1 || hour.Items[0].Details[0].Value != "root" {
		t.Fatalf("hour of nodeA: %+v", hour)
	}
	// search finds details too
	if r, _ := s.Alerts(AlertQuery{From: now.Add(-24 * time.Hour), To: *now, Text: "ROOT"}); r.Total != 1 {
		t.Fatalf("search by detail: %d", r.Total)
	}

	if err := s.ForgetNode("nodeA"); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.Alerts(AlertQuery{From: now.Add(-24 * time.Hour), To: *now}); r.Total != 1 {
		t.Fatalf("after forget: %d", r.Total)
	}
	*now = now.Add(10 * 24 * time.Hour)
	if err := s.Prune(); err != nil {
		t.Fatal(err)
	}
	n := 0
	s.EachAlert(now.Add(-30*24*time.Hour), *now, "", func(Alert) { n++ })
	if n != 0 {
		t.Fatalf("%d alerts survived pruning", n)
	}
}

func TestGuard(t *testing.T) {
	s, now := open(t)
	full := &nodeproto.GuardReport{Full: true, Entries: []nodeproto.GuardEntry{
		{Kind: "ban", IP: "6.6.6.6", First: now.Add(-time.Hour), Until: now.Add(23 * time.Hour)},
		{Kind: "gov", IP: "95.173.1.1", First: now.Add(-2 * time.Hour), Until: now.Add(22 * time.Hour)},
		{Kind: "gov", IP: "95.173.2.2", First: now.Add(-30 * time.Minute), Until: now.Add(23 * time.Hour)},
		{Kind: "skipa", IP: "1.1.1.1", First: now.Add(-5 * time.Minute), Until: now.Add(24 * time.Hour)},
		{Kind: "BAD kind", IP: "1.1.1.2", First: *now},
		{Kind: "gov", IP: "nope", First: *now},
	}}
	if err := s.SetGuard("nodeA", full); err != nil {
		t.Fatal(err)
	}
	hits, err := s.BlockListHits(ListQuery{Since: now.Add(-24 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits.Lists) != 2 || hits.Lists[0].ID != "gov" || hits.Lists[0].IPs != 2 || hits.Total != 3 || hits.Items[0].IP != "1.1.1.1" {
		t.Fatalf("hits: %+v", hits)
	}
	if r, _ := s.BlockListHits(ListQuery{Since: now.Add(-time.Hour), Kind: "gov"}); r.Total != 1 || r.Items[0].IP != "95.173.2.2" {
		t.Fatalf("last hour of gov: %+v", r)
	}
	// guard bans show among the bans
	bans, _ := s.Decisions(DecisionQuery{})
	if bans.Active != 1 || bans.Items[0].Origin != "nftables" || bans.Items[0].Scenario != GuardScenario || !bans.Items[0].Seen.Equal(now.Add(-time.Hour)) {
		t.Fatalf("bans: %+v", bans)
	}

	// a delta keeps the first time; a full report without the ban ends it
	*now = now.Add(time.Minute)
	s.SetGuard("nodeA", &nodeproto.GuardReport{Entries: []nodeproto.GuardEntry{{Kind: "ban", IP: "6.6.6.6", First: now.Add(-50 * time.Minute), Until: now.Add(23 * time.Hour)}}})
	var ban GuardRecord
	s.EachGuard("nodeA", func(r GuardRecord) {
		if r.Kind == "ban" {
			ban = r
		}
	})
	if !ban.First.Equal(now.Add(-61*time.Minute)) || !ban.Ended.IsZero() {
		t.Fatalf("ban after delta: %+v", ban)
	}
	*now = now.Add(time.Minute)
	s.SetGuard("nodeA", &nodeproto.GuardReport{Full: true, Entries: full.Entries[1:4]})
	bans, _ = s.Decisions(DecisionQuery{Since: now.Add(-24 * time.Hour)})
	if bans.Active != 0 || bans.Total != 1 || !bans.Items[0].Ended.Equal(*now) {
		t.Fatalf("unbanned: %+v", bans)
	}
	// banned again later: a new record
	*now = now.Add(time.Hour)
	s.SetGuard("nodeA", &nodeproto.GuardReport{Entries: []nodeproto.GuardEntry{{Kind: "ban", IP: "6.6.6.6", First: *now, Until: now.Add(24 * time.Hour)}}})
	bans, _ = s.Decisions(DecisionQuery{})
	if bans.Active != 1 || !bans.Items[0].Seen.Equal(*now) {
		t.Fatalf("banned again: %+v", bans)
	}

	// another node's records stay apart, and forgetting a node drops its own
	s.SetGuard("nodeB", &nodeproto.GuardReport{Entries: []nodeproto.GuardEntry{{Kind: "gov", IP: "95.173.1.1", First: *now, Until: now.Add(24 * time.Hour)}}})
	if r, _ := s.BlockListHits(ListQuery{Node: "nodeB"}); r.Total != 1 {
		t.Fatalf("nodeB: %+v", r)
	}
	s.ForgetNode("nodeA")
	if r, _ := s.BlockListHits(ListQuery{}); r.Total != 1 || r.Items[0].Node != "nodeB" {
		t.Fatalf("after forget: %+v", r)
	}
	*now = now.Add(9 * 24 * time.Hour)
	s.Prune()
	if r, _ := s.BlockListHits(ListQuery{}); r.Total != 0 {
		t.Fatalf("after prune: %+v", r)
	}
}
