package certs

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
	"mrsmith/internal/secret"
	"mrsmith/internal/store"
)

// selfSigned makes a certificate the way a CA would answer.
func selfSigned(domains []string, from time.Time, life time.Duration) (chain, key []byte) {
	pk, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: domains[0]},
		Issuer:       pkix.Name{CommonName: "Test CA"},
		DNSNames:     domains,
		NotBefore:    from,
		NotAfter:     from.Add(life),
	}
	der, _ := x509.CreateCertificate(rand.Reader, tpl, tpl, &pk.PublicKey, pk)
	kd, _ := x509.MarshalECPrivateKey(pk)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd})
}

type fakeCA struct {
	calls int
	fail  error
	now   func() time.Time
}

func (f *fakeCA) obtain(c *Cert, a *Account, creds map[string]string) ([]byte, []byte, bool, error) {
	f.calls++
	if f.fail != nil {
		return nil, nil, false, f.fail
	}
	if creds["token"] == "" {
		return nil, nil, false, errors.New("no token")
	}
	chain, key := selfSigned(c.Domains, f.now().Add(-time.Hour), 90*24*time.Hour)
	return chain, key, false, nil
}

func newService(t *testing.T) (*Service, *fakeCA, *time.Time, *[]string) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	box, _ := secret.Open(dir)
	s := New(db, box, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{})
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	ca := &fakeCA{now: s.now}
	s.obtain = ca.obtain
	var sent []string
	s.Notify = func(m string) { sent = append(sent, m) }
	return s, ca, &now, &sent
}

func TestIssueDeliverRenew(t *testing.T) {
	s, ca, now, sent := newService(t)
	if _, err := s.CreateAccount(AccountInput{Provider: "cloudflare", Creds: map[string]string{}}); err == nil {
		t.Fatal("an account without a token must be refused")
	}
	acc, err := s.CreateAccount(AccountInput{Name: "CF", Provider: "cloudflare", Creds: map[string]string{"token": "cf-secret-token-1234"}})
	if err != nil {
		t.Fatal(err)
	}
	if acc.Hint != "…1234" {
		t.Fatalf("hint = %q", acc.Hint)
	}
	node := store.NewID()
	v, err := s.Create(CertInput{Domains: []string{"Example.com", "*.example.com", "example.com"}, Account: acc.ID, Deploy: []DeployInput{{Node: node, Target: "remnanode"}}})
	if err != nil {
		t.Fatal(err)
	}
	if v.Name != "example.com" || len(v.Domains) != 2 || v.Status != "pending" {
		t.Fatalf("created: %+v", v)
	}
	if _, err := s.Create(CertInput{Domains: []string{"example.com"}, Account: acc.ID}); err == nil {
		t.Fatal("two certificates with one name")
	}

	// nothing goes to the node before the certificate exists
	if specs, _ := s.ForNode(node); len(specs) != 0 {
		t.Fatalf("specs before issue: %+v", specs)
	}
	s.check(context.Background())
	v, _ = s.Get(v.ID)
	if v.Status != "ok" || v.Issued == nil || ca.calls != 1 || v.Deploy[0].State != "waiting" {
		t.Fatalf("after issue: %+v", v)
	}
	if len(*sent) != 1 || !strings.Contains((*sent)[0], "выпущен") {
		t.Fatalf("notices: %v", *sent)
	}

	specs, _ := s.ForNode(node)
	if len(specs) != 1 || specs[0].Fingerprint != v.Issued.Fingerprint || specs[0].Target != "remnanode" {
		t.Fatalf("specs: %+v", specs)
	}
	b, err := s.Bundle(node, v.ID)
	if err != nil || !strings.Contains(b.Key, "PRIVATE KEY") {
		t.Fatalf("bundle: %v", err)
	}
	if _, err := s.Bundle(store.NewID(), v.ID); !errors.Is(err, ErrNotAssigned) {
		t.Fatal("another node must not get the key")
	}
	s.Report(node, "de-1", []nodeproto.CertStatus{{ID: v.ID, Target: "remnanode", Fingerprint: b.Fingerprint, At: *now}})
	v, _ = s.Get(v.ID)
	if v.Deploy[0].State != "ok" {
		t.Fatalf("after report: %+v", v.Deploy)
	}

	// not due yet; due after two thirds of its life
	s.check(context.Background())
	if ca.calls != 1 {
		t.Fatal("renewed too early")
	}
	*now = now.Add(61 * 24 * time.Hour)
	s.check(context.Background())
	v, _ = s.Get(v.ID)
	if ca.calls != 2 || v.Deploy[0].State != "waiting" || !strings.Contains((*sent)[len(*sent)-1], "продлён") {
		t.Fatalf("renewal: calls=%d %+v", ca.calls, v.Deploy)
	}

	// a failed renewal keeps the old certificate and waits before retrying
	ca.fail = errors.New("cloudflare: invalid token")
	*now = now.Add(61 * 24 * time.Hour)
	s.check(context.Background())
	v, _ = s.Get(v.ID)
	if v.Status != "error" || v.Issued == nil || !strings.Contains(v.Error, "invalid token") || !v.NextAttempt.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("failure: %+v", v)
	}
	s.check(context.Background())
	if ca.calls != 3 {
		t.Fatalf("retried before the pause: %d", ca.calls)
	}
	// the button retries at once
	ca.fail = nil
	s.Renew(v.ID)
	s.check(context.Background())
	v, _ = s.Get(v.ID)
	if v.Status != "ok" || ca.calls != 4 {
		t.Fatalf("after renew button: %+v calls=%d", v, ca.calls)
	}

	// new domains ask for a new certificate
	v, err = s.Update(v.ID, CertInput{Domains: []string{"example.com", "*.example.com", "example.org"}, Account: acc.ID, Deploy: []DeployInput{{Node: node, Target: "remnanode"}}})
	if err != nil || !v.Issued.Outdated {
		t.Fatalf("update: %+v %v", v, err)
	}
	s.check(context.Background())
	if ca.calls != 5 {
		t.Fatal("changed domains did not reissue")
	}

	if err := s.DeleteAccount(acc.ID); err == nil {
		t.Fatal("an account in use must not be deleted")
	}
	if err := s.ForgetNode(node); err != nil {
		t.Fatal(err)
	}
	if specs, _ := s.ForNode(node); len(specs) != 0 {
		t.Fatal("a forgotten node still gets certificates")
	}
	if err := s.Delete(v.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAccount(acc.ID); err != nil {
		t.Fatal(err)
	}
}

func TestCleanDomains(t *testing.T) {
	got, err := cleanDomains([]string{"Пример.рф, *.Example.COM.", "example.com"})
	if err != nil || strings.Join(got, " ") != "xn--e1afmkfd.xn--p1ai *.example.com example.com" {
		t.Fatalf("got %v %v", got, err)
	}
	for _, bad := range []string{"localhost", "a.*.example.com", "exa mple", ""} {
		if _, err := cleanDomains([]string{bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// A place with fixed files holds one certificate; places named after the
// certificate take any number.
func TestSingleSlot(t *testing.T) {
	s, _, _, _ := newService(t)
	s.SingleSlot = func(_, target string) bool { return target != "files" }
	acc, _ := s.CreateAccount(AccountInput{Name: "CF", Provider: "cloudflare", Creds: map[string]string{"token": "cf-secret-token-1234"}})
	node := store.NewID()
	both := []DeployInput{{Node: node, Target: "remnanode"}, {Node: node, Target: "files"}}
	a, err := s.Create(CertInput{Domains: []string{"a.example.com"}, Account: acc.ID, Deploy: both})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(CertInput{Domains: []string{"b.example.com"}, Account: acc.ID, Deploy: both}); err == nil || !strings.Contains(err.Error(), "a.example.com") {
		t.Fatalf("a second certificate in the node's nginx: %v", err)
	}
	b, err := s.Create(CertInput{Domains: []string{"b.example.com"}, Account: acc.ID, Deploy: both[1:]})
	if err != nil {
		t.Fatal(err)
	}
	// Saving the first again keeps its own place.
	if _, err := s.Update(a.ID, CertInput{Domains: []string{"a.example.com"}, Account: acc.ID, Deploy: both}); err != nil {
		t.Fatal(err)
	}
	// An install hands the node's nginx to its certificate: the old one leaves.
	if err := s.Assign(b.ID, node, "remnanode"); err != nil {
		t.Fatal(err)
	}
	all, _ := s.load()
	for _, c := range all {
		n := 0
		for _, d := range c.Deploy {
			if d.Target == "remnanode" {
				n++
			}
		}
		if want := map[string]int{a.ID: 0, b.ID: 1}[c.ID]; n != want {
			t.Fatalf("%s holds remnanode %d times, want %d", c.Name, n, want)
		}
	}
}
