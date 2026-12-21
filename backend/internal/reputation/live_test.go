package reputation

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"
)

// TestLive asks the real lists: MRSMITH_LIVE_DNSBL=ip[,domain] go test -run Live -v
func TestLive(t *testing.T) {
	arg := os.Getenv("MRSMITH_LIVE_DNSBL")
	if arg == "" {
		t.Skip("MRSMITH_LIVE_DNSBL not set")
	}
	ip, domain, _ := cut(arg)
	rep := Check(context.Background(), ip, domain, Resolvers(&http.Client{Timeout: 10 * time.Second}))
	for _, r := range rep.Results {
		t.Logf("%-16s %-8s %-14s %s %s", r.Name, r.Status, r.Via, r.What, r.Note)
	}
}

func cut(s string) (string, string, bool) {
	for i := range s {
		if s[i] == ',' {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}
