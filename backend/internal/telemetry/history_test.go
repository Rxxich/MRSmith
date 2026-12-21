package telemetry

import (
	"path/filepath"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"mrsmith/internal/nodeproto"
)

func TestHistory(t *testing.T) {
	s, now := open(t)
	n := *now
	alert := nodeproto.Alert{ID: 1, Scenario: "crowdsecurity/ssh-bf", Value: "6.6.6.6", Events: 5, Start: n.Add(-2 * time.Minute), Stop: n.Add(-time.Minute)}
	for i := 0; i < 2; i++ { // sent again after an agent restart: counted once
		if err := s.AddAlerts("nodeA", []nodeproto.Alert{alert}); err != nil {
			t.Fatal(err)
		}
	}
	ban := nodeproto.GuardEntry{Kind: "ban", IP: "7.7.7.7", First: n.Add(-10 * time.Minute), Until: n.Add(23 * time.Hour)}
	hit := nodeproto.GuardEntry{Kind: "spamhaus", IP: "8.8.4.4", First: n.Add(-3 * time.Hour), Last: n.Add(-time.Minute), Until: n.Add(24 * time.Hour)}
	for i := 0; i < 3; i++ { // reported every minute: one ban, one address
		if err := s.SetGuard("nodeA", &nodeproto.GuardReport{Entries: []nodeproto.GuardEntry{ban, hit}}); err != nil {
			t.Fatal(err)
		}
	}
	w := nodeproto.XrayWindow{From: n.Add(-10 * time.Minute), Conns: []nodeproto.XrayConn{{User: "u1", IP: "9.9.9.9", N: 4}}}
	s.AddXray("nodeB", []nodeproto.XrayWindow{w})
	s.AddXray("nodeB", []nodeproto.XrayWindow{w})

	got := map[string]HistRow{}
	s.EachHistory(n.Add(-24*time.Hour), n, "", func(node, kind, ip string, r HistRow) { got[node+"|"+kind+"|"+ip] = r })
	want := map[string]int{"nodeA|crowdsec|6.6.6.6": 1, "nodeA|guard|7.7.7.7": 1, "nodeA|list|8.8.4.4": 1, "nodeB|client|9.9.9.9": 4}
	if len(got) != len(want) {
		t.Fatalf("rows: %+v", got)
	}
	for k, n := range want {
		if got[k].N != n {
			t.Errorf("%s: %d, want %d", k, got[k].N, n)
		}
	}
	if got["nodeA|list|8.8.4.4"].Label != "spamhaus" || !got["nodeA|list|8.8.4.4"].Last.Equal(hit.Last) {
		t.Errorf("list row: %+v", got["nodeA|list|8.8.4.4"])
	}
	// one node
	count := 0
	s.EachHistory(n.Add(-24*time.Hour), n, "nodeB", func(node, _, _ string, _ HistRow) {
		if node != "nodeB" {
			t.Errorf("node %s leaked", node)
		}
		count++
	})
	if count != 1 {
		t.Fatalf("nodeB rows: %d", count)
	}
	// a month later the rows are gone; the raw records went after a week
	*now = n.Add(31 * 24 * time.Hour)
	if err := s.Prune(); err != nil {
		t.Fatal(err)
	}
	count = 0
	s.EachHistory(n.Add(-24*time.Hour), *now, "", func(string, string, string, HistRow) { count++ })
	if count != 0 {
		t.Fatalf("%d rows after a month", count)
	}
}

func TestHistoryBackfill(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	s, err := Open(path, 7)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	s.AddAlerts("nodeA", []nodeproto.Alert{{ID: 1, Scenario: "crowdsecurity/ssh-bf", Value: "6.6.6.6", Start: now.Add(-2 * time.Hour), Stop: now.Add(-time.Hour)}})
	s.SetGuard("nodeA", &nodeproto.GuardReport{Entries: []nodeproto.GuardEntry{{Kind: "gov", IP: "95.173.1.1", First: now.Add(-time.Hour), Until: now.Add(23 * time.Hour)}}})
	// a panel from before the history: no history rows
	s.db.Update(func(tx *bolt.Tx) error {
		if err := tx.DeleteBucket(bHistory); err != nil {
			return err
		}
		_, err := tx.CreateBucket(bHistory) // without the "backfilled" mark
		return err
	})
	s.Close()
	s, err = Open(path, 7)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	n := 0
	s.EachHistory(now.Add(-24*time.Hour), now, "", func(string, string, string, HistRow) { n++ })
	if n != 2 {
		t.Fatalf("backfilled %d rows, want 2", n)
	}
}
