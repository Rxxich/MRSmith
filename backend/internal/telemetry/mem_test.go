package telemetry

import (
	"path/filepath"
	"sort"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// The guard records in memory stay what the file holds through writes,
// unbans, pruning and a forgotten node.
func TestGuardMirror(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	s, err := Open(path, 7)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	keys := func(s *Store) []string {
		var out []string
		_ = s.EachGuard("", time.Time{}, func(r GuardRecord) {
			out = append(out, r.Node+"|"+r.Kind+"|"+r.IP+"|"+r.End().Format(time.RFC3339))
		})
		sort.Strings(out)
		return out
	}
	entry := func(kind, ip string, first time.Time) nodeproto.GuardEntry {
		return nodeproto.GuardEntry{Kind: kind, IP: ip, First: first, Until: first.Add(4 * time.Hour)}
	}
	// read once first, so the later writes go through the mirror
	if len(keys(s)) != 0 {
		t.Fatal("not empty")
	}
	s.SetGuard("a", &nodeproto.GuardReport{Entries: []nodeproto.GuardEntry{entry("ban", "6.6.6.6", now), entry("gov", "7.7.7.7", now.Add(-9*24*time.Hour))}})
	s.SetGuard("b", &nodeproto.GuardReport{Entries: []nodeproto.GuardEntry{entry("ban", "8.8.8.8", now)}})
	s.Unbanned("a", []string{"6.6.6.6"})
	s.ForgetNode("b")
	got := keys(s)
	if len(got) != 2 || got[0] != "a|ban|6.6.6.6|"+now.Format(time.RFC3339) {
		t.Fatalf("mirror: %v", got)
	}
	// ten days on, pruning takes the old list hit and keeps nothing else
	// that ended long ago
	now = now.Add(10 * 24 * time.Hour)
	s.SetGuard("a", &nodeproto.GuardReport{Entries: []nodeproto.GuardEntry{entry("gov", "9.9.9.9", now.Add(-time.Hour))}})
	s.Prune()
	got = keys(s)
	if len(got) != 1 || got[0][:12] != "a|gov|9.9.9." {
		t.Fatalf("after prune: %v", got)
	}
	s.Close()
	again, err := Open(path, 7)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	again.now = s.now
	if want := keys(again); len(want) != len(got) || want[0] != got[0] {
		t.Fatalf("file %v, mirror %v", want, got)
	}
}

// A long alert that began well before a window still shows in it, also
// after the panel restarts.
func TestAlertSpan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	s, err := Open(path, 7)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	s.AddAlerts("a", []nodeproto.Alert{
		{ID: 1, Scenario: "x/long", Value: "1.2.3.4", Start: now.Add(-5 * time.Hour), Stop: now.Add(-2 * time.Minute)},
		{ID: 2, Scenario: "x/short", Value: "1.2.3.5", Start: now.Add(-3 * time.Hour), Stop: now.Add(-3 * time.Hour)},
	})
	found := func(s *Store) []string {
		var out []string
		_ = s.EachAlert(now.Add(-15*time.Minute), now, "", func(a Alert) { out = append(out, a.Scenario) })
		return out
	}
	if got := found(s); len(got) != 1 || got[0] != "x/long" {
		t.Fatalf("alerts: %v", got)
	}
	s.Close()
	again, err := Open(path, 7)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	again.now = s.now
	if got := found(again); len(got) != 1 {
		t.Fatalf("after restart: %v", got)
	}
}
