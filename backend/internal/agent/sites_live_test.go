package agent

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

// Against the real sites, from the machine it runs on:
// MRSMITH_LIVE_SITES=1 go test -run TestSitesLive -v ./internal/agent
func TestSitesLive(t *testing.T) {
	if os.Getenv("MRSMITH_LIVE_SITES") == "" {
		t.Skip("set MRSMITH_LIVE_SITES=1")
	}
	ctx := context.Background()
	began := time.Now()
	s := checkSites(ctx, began)
	for _, r := range s.Sites {
		t.Logf("%-12s %-8s dns %5.1f conn %6.1f worst %6.1f tls %6.1f first %6.1f lost %d/%d %d %s", r.ID, r.State, r.DNSMs, r.ConnMs, r.WorstMs, r.TLSMs, r.FirstMs, r.Lost, r.Tries, r.Status, r.Note)
	}
	t.Logf("sites took %s", time.Since(began))
	began = time.Now()
	for _, r := range checkSpeeds(ctx, 4*time.Second, time.Second) {
		t.Logf("%-10s %6.0f Mbit/s rtt %5.1f %s", r.ID, r.Bps/1e6, r.RTTMs, r.Error)
	}
	t.Logf("speeds took %s", time.Since(began))
	began = time.Now()
	c := checkRegion(ctx, began)
	raw, _ := json.Marshal(c.List)
	t.Logf("region took %s: %s %s", time.Since(began), c.IPv4, c.IPv6)
	for _, r := range c.List {
		t.Logf("%-12s base=%-5v v4=%-3s v6=%-3s %s", r.ID, r.Base, r.V4, r.V6, r.Note)
	}
	t.Logf("%d bytes", len(raw))
}
