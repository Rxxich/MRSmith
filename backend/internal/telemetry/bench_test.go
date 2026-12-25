package telemetry

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// benchStore fills a store the way ten busy nodes would in a day: CrowdSec
// alerts, Xray summaries and a week of block list hits.
func benchStore(b *testing.B) (*Store, time.Time) {
	b.Helper()
	s, err := Open(filepath.Join(b.TempDir(), "t.db"), 7)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { s.Close() })
	now := time.Date(2026, 12, 19, 18, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	ip := func(i int) string { return fmt.Sprintf("%d.%d.%d.%d", 1+i%200, (i/200)%250, (i/50000)%250, 1+i%7) }
	for n := range 10 {
		node := fmt.Sprintf("node%02d", n)
		var alerts []nodeproto.Alert
		for i := range 2000 {
			at := now.Add(-time.Duration(i) * 43 * time.Second)
			alerts = append(alerts, nodeproto.Alert{ID: int64(i + 1), Scenario: "crowdsecurity/ssh-bf", Value: ip(i*7 + n), Events: 6, Start: at.Add(-30 * time.Second), Stop: at, Decision: "ban", DecisionFor: 14400})
		}
		if err := s.AddAlerts(node, alerts); err != nil {
			b.Fatal(err)
		}
		var ws []nodeproto.XrayWindow
		for w := range 288 {
			win := nodeproto.XrayWindow{From: now.Add(-time.Duration(w+1) * windowLen)}
			for c := range 80 {
				win.Conns = append(win.Conns, nodeproto.XrayConn{User: fmt.Sprint(100 + c), IP: ip(c*13 + w%5), N: 3})
			}
			ws = append(ws, win)
		}
		if err := s.AddXray(node, ws); err != nil {
			b.Fatal(err)
		}
		rep := &nodeproto.GuardReport{}
		for i := range 15000 {
			first := now.Add(-time.Duration(i) * 40 * time.Second)
			rep.Entries = append(rep.Entries, nodeproto.GuardEntry{Kind: "firehol", IP: ip(i*3 + n), First: first, Until: now.Add(time.Hour), Last: first.Add(time.Minute)})
		}
		if err := s.SetGuard(node, rep); err != nil {
			b.Fatal(err)
		}
	}
	return s, now
}

// BenchmarkMapSources reads what one map request reads, for the live
// window and for a day.
func BenchmarkMapSources(b *testing.B) {
	s, now := benchStore(b)
	for _, span := range []time.Duration{15 * time.Minute, 24 * time.Hour} {
		b.Run(span.String(), func(b *testing.B) {
			from := now.Add(-span)
			for b.Loop() {
				n := 0
				_ = s.EachAlert(from, now, "", func(Alert) { n++ })
				_ = s.EachGuard("", from, func(g GuardRecord) {
					if !g.LastHit().Before(from) {
						n++
					}
				})
				_ = s.EachXrayConn(from, now, "", func(string, time.Time, nodeproto.XrayConn, bool) { n++ })
			}
		})
	}
	b.Run("heat-7d", func(b *testing.B) {
		for b.Loop() {
			_ = s.EachHistory(now.Add(-7*24*time.Hour), now, "", func(string, string, string, HistRow) {})
		}
	})
}
