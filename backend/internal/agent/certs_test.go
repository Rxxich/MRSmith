package agent

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func testCert(t *testing.T, cn string) (chain, key, fp string) {
	t.Helper()
	pk, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn}, DNSNames: []string{cn},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(90 * 24 * time.Hour)}
	der, _ := x509.CreateCertificate(rand.Reader, tpl, tpl, &pk.PublicKey, pk)
	kd, _ := x509.MarshalECPrivateKey(pk)
	h := sha256.Sum256(der)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd})), hex.EncodeToString(h[:])
}

// fakePanel hands out certificates by ID.
func fakePanel(t *testing.T, bundles map[string]nodeproto.CertBundle) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in nodeproto.CertRequest
		json.NewDecoder(r.Body).Decode(&in)
		b, ok := bundles[in.ID]
		if !ok || r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(404)
			json.NewEncoder(w).Encode(nodeproto.Error{Error: "нет"})
			return
		}
		json.NewEncoder(w).Encode(b)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestInstallCert(t *testing.T) {
	chain1, key1, fp1 := testCert(t, "a.example.com")
	chain2, key2, fp2 := testCert(t, "a.example.com")
	bundles := map[string]nodeproto.CertBundle{"c1": {ID: "c1", Fingerprint: fp1, Chain: chain1, Key: key1}}
	srv := fakePanel(t, bundles)
	old := rootDir
	rootDir = t.TempDir()
	defer func() { rootDir = old }()

	a := New(&Config{Panel: srv.URL, Token: "tok", Mode: "manage"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	var files certTarget
	for _, tg := range a.targets() {
		if tg.Name == "files" {
			files = tg
		}
	}
	spec := nodeproto.CertSpec{ID: "c1", Name: "example.com", Target: "files", Fingerprint: fp1}
	got, err := a.installCert(context.Background(), files, spec)
	if err != nil || got != fp1 {
		t.Fatalf("install: %q %v", got, err)
	}
	dir := filepath.Join(rootDir, "etc/mrsmith-agent/certs/example.com")
	if b, _ := os.ReadFile(filepath.Join(dir, "privkey.pem")); string(b) != key1 {
		t.Fatal("key not written")
	}
	// the same certificate again: nothing to do, not even a download
	bundles["c1"] = nodeproto.CertBundle{}
	if got, err := a.installCert(context.Background(), files, spec); err != nil || got != fp1 {
		t.Fatalf("repeat: %q %v", got, err)
	}

	// a container mounts single files: they are rewritten in place, and a
	// failed reload puts the old ones back
	mounted := certTarget{Target: nodeproto.Target{Name: "rn", Ready: true}, dir: func(string) string { return dir }, certFile: "fullchain.pem", keyFile: "privkey.pem", inPlace: true}
	before, _ := os.Stat(filepath.Join(dir, "fullchain.pem"))
	bundles["c1"] = nodeproto.CertBundle{ID: "c1", Fingerprint: fp2, Chain: chain2, Key: key2}
	reloads := 0
	mounted.reload = func(context.Context) error {
		reloads++
		if reloads == 1 {
			return errors.New("nginx: [emerg] boom")
		}
		return nil
	}
	spec2 := nodeproto.CertSpec{ID: "c1", Name: "example.com", Target: "rn", Fingerprint: fp2}
	got, err = a.installCert(context.Background(), mounted, spec2)
	if err == nil || got != fp1 || !strings.Contains(err.Error(), "вернул прежний") {
		t.Fatalf("failed reload: %q %v", got, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "privkey.pem")); string(b) != key1 || reloads != 2 {
		t.Fatalf("old key not restored or not reloaded back (reloads=%d)", reloads)
	}
	got, err = a.installCert(context.Background(), mounted, spec2)
	if err != nil || got != fp2 {
		t.Fatalf("second try: %q %v", got, err)
	}
	after, _ := os.Stat(filepath.Join(dir, "fullchain.pem"))
	if !os.SameFile(before, after) {
		t.Fatal("in-place target got a new file instead of the same one")
	}

	// a key that does not match is refused before anything is touched
	bundles["c1"] = nodeproto.CertBundle{ID: "c1", Fingerprint: fp1, Chain: chain1, Key: key2}
	if _, err := a.installCert(context.Background(), files, nodeproto.CertSpec{ID: "c1", Name: "example.com", Target: "files", Fingerprint: fp1}); err == nil {
		t.Fatal("a mismatched key was installed")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "privkey.pem")); string(b) != key2 {
		t.Fatal("files changed by a refused certificate")
	}
}

func TestSyncCertsReports(t *testing.T) {
	chain, key, fp := testCert(t, "b.example.com")
	srv := fakePanel(t, map[string]nodeproto.CertBundle{"c2": {ID: "c2", Fingerprint: fp, Chain: chain, Key: key}})
	old := rootDir
	rootDir = t.TempDir()
	defer func() { rootDir = old }()
	a := New(&Config{Panel: srv.URL, Token: "tok"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	a.syncCerts(context.Background(), []nodeproto.CertSpec{
		{ID: "c2", Name: "b.example.com", Target: "files", Fingerprint: fp},
		{ID: "c2", Name: "b.example.com", Target: "nowhere", Fingerprint: fp},
	})
	rep := a.certReport()
	if len(rep) != 2 {
		t.Fatalf("report: %+v", rep)
	}
	for _, st := range rep {
		if st.Target == "files" && (st.Fingerprint != fp || st.Error != "") {
			t.Fatalf("files: %+v", st)
		}
		if st.Target == "nowhere" && !strings.Contains(st.Error, "нет такого места") {
			t.Fatalf("unknown target: %+v", st)
		}
	}
}

func TestCheckTargets(t *testing.T) {
	ok := []CertTarget{{Name: "app", Dir: "/srv/app/tls", CertFile: "c.pem", KeyFile: "k.pem"}}
	if err := checkTargets(ok); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]CertTarget{
		{{Name: "nginx", Dir: "/x", CertFile: "c", KeyFile: "k"}},
		{{Name: "app", Dir: "relative", CertFile: "c", KeyFile: "k"}},
		{{Name: "app", Dir: "/x", CertFile: "../c", KeyFile: "k"}},
	} {
		if err := checkTargets(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}
