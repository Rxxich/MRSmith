package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Only a clear "I do not know you" makes the installer join anew: a panel
// that is down or in trouble must not cost a node its place.
func TestRefused(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte("{}"))
	}))
	ask := func() bool {
		_, err := NewClient(srv.URL, "token").Cert(context.Background(), "")
		return Refused(err)
	}
	for code, want := range map[int]bool{http.StatusUnauthorized: true, http.StatusOK: false, http.StatusNotFound: false, http.StatusForbidden: false, http.StatusBadGateway: false} {
		if status = code; ask() != want {
			t.Errorf("%d: refused = %v", code, !want)
		}
	}
	srv.Close()
	if ask() {
		t.Error("no answer is not a no")
	}
}
