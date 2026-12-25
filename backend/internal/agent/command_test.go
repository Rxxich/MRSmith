package agent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func TestCommandLimits(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh here")
	}
	ctx := context.Background()
	// Output without end: kept up to the limit, the command stopped in time.
	start := time.Now()
	out, err := runCmd(ctx, 2*time.Second, "sh", "-c", "yes 0123456789012345678901234567890123456789")
	if err == nil || len(out) != maxOutput {
		t.Fatalf("endless output: %d bytes, %v", len(out), err)
	}
	// A program left behind holds the output open: not waited for.
	out, err = runCmd(ctx, time.Minute, "sh", "-c", "sleep 40 & echo done")
	if err != nil || strings.TrimSpace(out) != "done" {
		t.Fatalf("left behind: %q %v", out, err)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Fatalf("took %s", took)
	}
	if raw, err := stdoutOf(ctx, "sh", "-c", "echo note >&2; echo key"); err != nil || strings.TrimSpace(string(raw)) != "key" {
		t.Fatalf("stdout: %q %v", raw, err)
	}
	if _, err := stdoutOf(ctx, "sh", "-c", "echo why >&2; exit 3"); err == nil || err.Error() != "why" {
		t.Fatalf("failure: %v", err)
	}
}

// The token must not follow a redirect to another address.
func TestClientStaysWithThePanel(t *testing.T) {
	other := 0
	thief := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { other++ }))
	defer thief.Close()
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, thief.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer panel.Close()
	_, err := NewClient(panel.URL, "tok").Sync(context.Background(), nodeproto.SyncRequest{})
	var se *StatusError
	if !errors.As(err, &se) || se.Status != http.StatusTemporaryRedirect || other != 0 {
		t.Fatalf("redirect: %v, %d requests to the other server", err, other)
	}
}

// A block list of half a million networks gets through; an endless answer
// does not fill the memory.
func TestClientAnswerLimits(t *testing.T) {
	size := 0
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"version":"v","v4":["`))
		chunk := []byte(strings.Repeat("0", 1<<20))
		for range size {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
		w.Write([]byte(`"]}`))
	}))
	defer panel.Close()
	c := NewClient(panel.URL, "tok")
	size = 10
	if b, err := c.List(context.Background(), "gov"); err != nil || len(b.V4) != 1 || len(b.V4[0]) != 10<<20 {
		t.Fatalf("a big list: %v", err)
	}
	if _, err := c.Sync(context.Background(), nodeproto.SyncRequest{}); err == nil || !strings.Contains(err.Error(), "больше") {
		t.Fatalf("a big answer to a report: %v", err)
	}
	size = 40
	if _, err := c.List(context.Background(), "gov"); err == nil || !strings.Contains(err.Error(), "больше") {
		t.Fatalf("an endless list: %v", err)
	}
}
