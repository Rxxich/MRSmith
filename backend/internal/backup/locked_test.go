package backup

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mrsmith/internal/store"
)

const lockPassword = "correct horse battery"

func (e *env) put(table []byte, key string, v any) {
	e.t.Helper()
	if err := e.db.Put(table, key, v); err != nil {
		e.t.Fatal(err)
	}
}

// servers fills a panel with a node, a certificate, a DNS account and keys.
func (e *env) servers() {
	e.put(store.Nodes, "n1", map[string]any{"id": "n1", "name": "Алматы", "tokenHash": "token-one", "protect": true})
	e.put(store.Nodes, "n2", map[string]any{"id": "n2", "name": "Рига", "tokenHash": "token-two"})
	e.put(store.Secrets, "remnawave", map[string]any{"secretKey": e.box.Seal([]byte("REMNA-SECRET"), "secrets/remnawave"), "nodePort": 2222})
	e.put(store.Secrets, "acme-account-1", map[string]any{"email": "a@example.com", "key": e.box.Seal([]byte("ACME-SECRET"), "secrets/acme-account-1"), "reg": map[string]any{"uri": "https://ca/1"}})
	e.put(store.DNSAccounts, "d1", map[string]any{"id": "d1", "creds": e.box.Seal([]byte("DNS-SECRET"), "dns/d1")})
	e.put(store.Certs, "c1", map[string]any{"id": "c1", "name": "one", "issued": map[string]any{"chain": "PEM", "key": e.box.Seal([]byte("CERT-SECRET"), "cert/c1")}})
	e.put(store.Certs, "c2", map[string]any{"id": "c2", "name": "not issued yet", "issued": nil})
	e.put(store.Meta, "guard-settings", map[string]any{"banTime": "3d"})
	e.put(store.Meta, "prefs", map[string]any{"ipCities": true})
}

func (e *env) sealedAt(table []byte, key, label string, path ...string) string {
	e.t.Helper()
	var v map[string]any
	if err := e.db.Get(table, key, &v); err != nil {
		e.t.Fatalf("%s/%s: %v", table, key, err)
	}
	for _, p := range path[:len(path)-1] {
		v = v[p].(map[string]any)
	}
	plain, err := e.box.Open(v[path[len(path)-1]].(string), label)
	if err != nil {
		e.t.Fatalf("%s/%s: %v", table, key, err)
	}
	return string(plain)
}

func copyArchive(t *testing.T, from, to *env, name string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(from.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(to.dir, name), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestServersMove(t *testing.T) {
	a := newEnv(t)
	a.servers()
	plain := a.create("https://rules.example.com")
	if m, _ := readManifest(filepath.Join(a.dir, plain)); m.Locked != nil {
		t.Fatal("without a password nothing of the servers may get into an archive")
	}
	if err := a.svc.SetPassword("short"); err == nil {
		t.Fatal("a short password must be refused")
	}
	if err := a.svc.SetPassword(lockPassword); err != nil {
		t.Fatal(err)
	}
	name := a.create("https://rules.example.com")
	st := a.svc.Status()
	if st.Locked.IsZero() || !st.Files[0].Opens && !st.Files[1].Opens {
		t.Fatalf("status: %+v", st)
	}
	m, _ := readManifest(filepath.Join(a.dir, name))
	if m.Locked == nil || m.Locked.Nodes != 2 || m.Locked.Certs != 2 || m.Locked.DNS != 1 {
		t.Fatalf("manifest: %+v", m.Locked)
	}
	// Nothing of it can be read without the password.
	zr, err := zip.OpenReader(filepath.Join(a.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		rc, _ := f.Open()
		raw, _ := io.ReadAll(rc)
		rc.Close()
		for _, s := range []string{"token-one", "Алматы", "SECRET", "banTime"} {
			if bytes.Contains(raw, []byte(s)) {
				t.Errorf("%s shows %s", f.Name, s)
			}
		}
	}
	zr.Close()

	// A new server: another secret.key, one node of its own.
	b := newEnv(t)
	b.put(store.Nodes, "own", map[string]any{"id": "own", "name": "Свой", "tokenHash": "token-own"})
	b.put(store.Nodes, "n2", map[string]any{"id": "n2", "name": "Рига", "tokenHash": "token-two-new"})
	calls := 0
	b.svc.OnServers(func() { calls++ })
	copyArchive(t, a, b, name)
	if err := b.svc.Restore(name, "", Servers{Want: true}); err != errNeedPassword {
		t.Fatalf("without the password: %v", err)
	}
	if err := b.svc.Restore(name, "", Servers{Want: true, Password: "something else 1"}); err != errWrongPassword {
		t.Fatalf("with a wrong one: %v", err)
	}
	if b.db.Count(store.Certs) != 0 || calls != 0 {
		t.Fatal("a refused restore must change nothing")
	}
	if err := b.svc.Restore(name, "", Servers{Want: true, Password: lockPassword}); err != nil {
		t.Fatal(err)
	}
	b.svc.Wait()
	job := b.svc.Status().Last
	if job.Error != "" || !job.Restore.Servers || job.Restore.Nodes != 2 || job.Restore.Certs != 2 || calls != 1 {
		t.Fatalf("restore: %+v %+v, calls %d", job, job.Restore, calls)
	}
	for _, x := range []struct {
		table []byte
		key   string
		label string
		path  []string
		want  string
	}{
		{store.Secrets, "remnawave", "secrets/remnawave", []string{"secretKey"}, "REMNA-SECRET"},
		{store.Secrets, "acme-account-1", "secrets/acme-account-1", []string{"key"}, "ACME-SECRET"},
		{store.DNSAccounts, "d1", "dns/d1", []string{"creds"}, "DNS-SECRET"},
		{store.Certs, "c1", "cert/c1", []string{"issued", "key"}, "CERT-SECRET"},
	} {
		if got := b.sealedAt(x.table, x.key, x.label, x.path...); got != x.want {
			t.Errorf("%s: %q", x.key, got)
		}
	}
	token := func(id string) string {
		var n struct{ TokenHash string }
		_ = b.db.Get(store.Nodes, id, &n)
		return n.TokenHash
	}
	if token("n1") != "token-one" || token("n2") != "token-two-new" || token("own") != "" {
		t.Errorf("tokens: %q %q %q", token("n1"), token("n2"), token("own"))
	}
	var prefs, guard map[string]any
	_ = b.db.Get(store.Meta, "prefs", &prefs)
	_ = b.db.Get(store.Meta, "guard-settings", &guard)
	if prefs["ipCities"] != true || guard["banTime"] != "3d" {
		t.Errorf("settings: %v %v", prefs, guard)
	}

	// What was here is in the safety archive under the same password, and
	// the panel remembers it.
	if job.Restore.Safety == "" {
		t.Fatal("no safety archive")
	}
	sm, _ := readManifest(filepath.Join(b.dir, job.Restore.Safety))
	if sm.Locked == nil || sm.Locked.Nodes != 2 {
		t.Fatalf("safety archive: %+v", sm.Locked)
	}
	if err := b.svc.Restore(job.Restore.Safety, "", Servers{Want: true}); err != nil {
		t.Fatal(err)
	}
	b.svc.Wait()
	if token("own") != "token-own" || token("n1") != "" {
		t.Errorf("back again: %q %q", token("own"), token("n1"))
	}

	// Only the rule sets: the servers stay as they are.
	if err := b.svc.Restore(name, "", Servers{}); err != nil {
		t.Fatal(err)
	}
	b.svc.Wait()
	if token("own") != "token-own" || calls != 2 {
		t.Errorf("servers touched without being asked for: %q, calls %d", token("own"), calls)
	}

	// Off again; an archive without the part says so.
	if err := b.svc.SetPassword(""); err != nil {
		t.Fatal(err)
	}
	off := b.create("")
	if err := b.svc.Restore(off, "", Servers{Want: true}); err != errNoLocked {
		t.Fatalf("no servers inside: %v", err)
	}
}

// A changed byte must not pass, and the part stays small.
func TestServersDamagedAndSmall(t *testing.T) {
	e := newEnv(t)
	for i := range 200 {
		id := store.NewID()
		e.put(store.Nodes, id, map[string]any{"id": id, "name": "node", "n": i, "tokenHash": store.RandomHex(32), "info": map[string]any{"hostname": "host", "os": strings.Repeat("Debian GNU/Linux ", 40)}})
	}
	if err := e.svc.SetPassword(lockPassword); err != nil {
		t.Fatal(err)
	}
	name := e.create("")
	path := filepath.Join(e.dir, name)
	if info, _ := os.Stat(path); info.Size() > 64<<10 {
		t.Errorf("200 nodes weigh %d bytes", info.Size())
	}
	zr, _ := zip.OpenReader(path)
	files := index(&zr.Reader)
	man, _ := manifestOf(files)
	rc, _ := files[lockedName].Open()
	text, _ := io.ReadAll(rc)
	rc.Close()
	zr.Close()
	text[len(text)/2] ^= 1
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create(lockedName)
	w.Write(text)
	w, _ = zw.Create(manifestName)
	json.NewEncoder(w).Encode(man)
	zw.Close()
	if err := os.WriteFile(filepath.Join(e.dir, "bad.zip"), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Restore("bad.zip", "", Servers{Want: true, Password: lockPassword}); err == nil {
		t.Fatal("a damaged part must be refused")
	}
}

// Whatever name a mirror may have, its archive must be restorable.
func TestMirrorNames(t *testing.T) {
	e := newEnv(t)
	for _, id := range []string{"tool", "v0.5.11.tar.gz", "a-name_that.is-longer-than-forty-characters-long"} {
		e.put(store.Mirrors, id, map[string]any{"id": id, "name": id})
	}
	job := e.restore(e.create(""), "")
	if job.Error != "" || job.Restore.Mirrors != 3 {
		t.Fatalf("restore: %+v", job)
	}
	for _, id := range []string{"", "..", "../etc", "a/b", "a\\b", "x..y"} {
		raw, _ := json.Marshal(map[string]string{"id": id})
		if _, err := checkMirrors([]json.RawMessage{raw}); err == nil {
			t.Errorf("%q must be refused", id)
		}
	}
}
