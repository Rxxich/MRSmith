package telemetry

import (
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func TestUnbannedAndPages(t *testing.T) {
	s, now := open(t)
	until := now.Add(time.Hour)
	s.SetDecisions("n1", []nodeproto.Decision{{ID: 1, Value: "198.51.100.7", Scope: "Ip", Type: "ban", Origin: "crowdsec", Until: until}})
	s.SetGuard("n1", &nodeproto.GuardReport{Entries: []nodeproto.GuardEntry{
		{Kind: nodeproto.GuardBan, IP: "198.51.100.7", First: now.Add(-time.Minute), Until: until},
		{Kind: nodeproto.GuardBan, IP: "198.51.100.8", First: now.Add(-time.Minute), Until: until},
	}})
	rep, _ := s.Decisions(DecisionQuery{})
	if rep.Active != 3 {
		t.Fatalf("active = %d, want 3", rep.Active)
	}
	if err := s.Unbanned("n1", []string{"198.51.100.7"}); err != nil {
		t.Fatal(err)
	}
	rep, _ = s.Decisions(DecisionQuery{})
	if rep.Active != 1 || rep.Items[0].Value != "198.51.100.8" {
		t.Fatalf("after unban: %+v", rep.Items)
	}
	// pages
	rep, _ = s.Decisions(DecisionQuery{Since: now.Add(-time.Hour), Limit: 2})
	if rep.Total != 3 || len(rep.Items) != 2 {
		t.Fatalf("page 1: total %d, items %d", rep.Total, len(rep.Items))
	}
	rep, _ = s.Decisions(DecisionQuery{Since: now.Add(-time.Hour), Limit: 2, Offset: 2})
	if len(rep.Items) != 1 {
		t.Fatalf("page 2: items %d", len(rep.Items))
	}
	rep, _ = s.Decisions(DecisionQuery{Since: now.Add(-time.Hour), Limit: 2, Offset: 9})
	if len(rep.Items) != 0 {
		t.Fatalf("past the end: items %d", len(rep.Items))
	}
}
