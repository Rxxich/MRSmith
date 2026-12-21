package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// The agent takes the panel's build only when it matches its checksum, and
// keeps itself when the build is the one it runs.
func TestSelfUpdate(t *testing.T) {
	oldRoot := rootDir
	rootDir = t.TempDir()
	t.Cleanup(func() { rootDir = oldRoot })
	exe, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	self, err := os.ReadFile(exe)
	if err != nil {
		t.Skip(err)
	}
	sum := sha256.Sum256(self)
	good := hex.EncodeToString(sum[:])
	served := good
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case nodeproto.PathBinary + "linux-" + runtime.GOARCH + ".sha256":
			io.WriteString(w, served+"  mrsmith-agent\n")
		case nodeproto.PathBinary + "linux-" + runtime.GOARCH:
			w.Write(self)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	a := New(&Config{Panel: srv.URL, Token: "t", Mode: "manage"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	run := func() (*nodeproto.JobState, error) {
		j := newJobs(true, time.Now, a.log)
		f := &jobFile{State: nodeproto.JobState{ID: strings.Repeat("e", 32), Kind: nodeproto.JobAgent, Status: nodeproto.JobRunning}}
		err := a.selfUpdate(context.Background(), &stepper{j: j, f: f})
		return &f.State, err
	}

	served = strings.Repeat("0", 64)
	if _, err := run(); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("a wrong checksum must stop the update: %v", err)
	}
	served = good
	st, err := run()
	if err != nil {
		t.Fatal(err)
	}
	if st.Steps[1].Note != "уже стоит эта сборка" || st.Steps[2].Status != nodeproto.StepSkip || a.replaced.Load() {
		t.Fatalf("the same build must not be replaced: %+v", st.Steps)
	}
}
