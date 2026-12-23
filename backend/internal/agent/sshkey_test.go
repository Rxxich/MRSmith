package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"mrsmith/internal/nodeproto"
)

func newSSHKey(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	k, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
}

func setupKeys(t *testing.T) (*Agent, *sysHost) {
	t.Helper()
	a, h := setupSys(t)
	old := chown
	chown = func(string, int, int) error { return nil }
	t.Cleanup(func() { chown = old })
	os.WriteFile(filepath.Join(rootDir, "etc/passwd"), []byte("root:x:0:0:root:/root:/bin/bash\nweb:x:33:33::/var/www:/usr/sbin/nologin\nann:x:1000:1000::/home/ann:/bin/bash\nodd:x:1001:1001::/srv/odd:/bin/bash\n"), 0o644)
	os.MkdirAll(filepath.Join(rootDir, "root"), 0o700)
	os.MkdirAll(filepath.Join(rootDir, "home/ann/.ssh"), 0o700)
	return a, h
}

func TestSSHAddKey(t *testing.T) {
	a, _ := setupKeys(t)
	key := newSSHKey(t)
	run := func(sp nodeproto.SSHSpec) (*nodeproto.JobState, error) {
		return runSysJob(a, nodeproto.Job{Kind: nodeproto.JobSSH, SSH: &sp})
	}
	st, err := run(nodeproto.SSHSpec{KeyOnly: true, AddKey: key + " me@pc $(id) `x`"})
	if err != nil {
		t.Fatalf("add: %v %+v", err, st.Steps)
	}
	if got := readRoot("root/.ssh/authorized_keys"); got != key+" me@pc id x\n" {
		t.Errorf("authorized_keys: %q", got)
	}
	if !strings.Contains(readRoot("etc/ssh/sshd_config.d/00-mrsmith.conf"), "PasswordAuthentication no") {
		t.Error("key-only not set")
	}
	if n := stepOf(st, "key").Note; !strings.Contains(n, "добавлен для root") || !strings.Contains(n, "SHA256:") {
		t.Errorf("note: %q", n)
	}
	// the same key again, and next to one without a line end
	if st, err := run(nodeproto.SSHSpec{AddKey: key}); err != nil || !strings.Contains(stepOf(st, "key").Note, "уже есть") {
		t.Errorf("again: %v %+v", err, st.Steps)
	}
	other := newSSHKey(t)
	os.WriteFile(filepath.Join(rootDir, "home/ann/.ssh/authorized_keys"), []byte(other), 0o600)
	if _, err := run(nodeproto.SSHSpec{AddKey: key, KeyUser: "ann"}); err != nil {
		t.Fatal(err)
	}
	if got := readRoot("home/ann/.ssh/authorized_keys"); got != other+"\n"+key+"\n" {
		t.Errorf("ann: %q", got)
	}

	// nothing changes when the key or the user is wrong
	before := readRoot("etc/ssh/sshd_config.d/00-mrsmith.conf")
	for user, want := range map[string]string{"nobody": "нет пользователя", "web": "не может входить", "odd": "только в /root и /home"} {
		if _, err := run(nodeproto.SSHSpec{AddKey: key, KeyUser: user, KeyOnly: true, Ports: []int{2233, 22}}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", user, err)
		}
	}
	if readRoot("etc/ssh/sshd_config.d/00-mrsmith.conf") != before {
		t.Error("sshd changed after a refusal")
	}
	// the same key with a restriction would not let the owner in
	os.WriteFile(filepath.Join(rootDir, "home/ann/.ssh/authorized_keys"), []byte("command=\"echo no\" "+key+"\n"), 0o600)
	if _, err := AuthorizeKey("ann", key); err == nil || !strings.Contains(err.Error(), "с ограничениями") {
		t.Errorf("restricted: %v", err)
	}
}

func TestSSHAddKeyReadOnlyHome(t *testing.T) {
	setupKeys(t)
	key := newSSHKey(t)
	// ProtectHome=read-only of the agent's unit
	chown = func(string, int, int) error { return &os.PathError{Op: "chown", Err: syscall.EROFS} }
	var cmd []string
	runCmd = func(_ context.Context, _ time.Duration, name string, args ...string) (string, error) {
		cmd = append([]string{name}, args...)
		return "", nil
	}
	note, err := authorizeKey(context.Background(), "root", key+" me")
	if err != nil || !strings.Contains(note, "добавлен") {
		t.Fatalf("%q %v", note, err)
	}
	if n := len(cmd); n < 4 || cmd[0] != "systemd-run" || cmd[n-3] != "authorize-key" || cmd[n-2] != "root" || cmd[n-1] != key+" me" {
		t.Errorf("command: %q", cmd)
	}
}

func TestParseSSHKey(t *testing.T) {
	small, _ := rsa.GenerateKey(rand.Reader, 1024)
	weak, _ := ssh.NewPublicKey(&small.PublicKey)
	key := newSSHKey(t)
	for text, want := range map[string]string{
		"":    "вставьте",
		"abc": "не похоже",
		"-----BEGIN OPENSSH PRIVATE KEY-----\nxxxx": "приватный",
		key + "\n" + key:                        "один ключ",
		"command=\"id\" " + key:                 "не похоже",
		strings.Replace(key, "AAAA", "AAAB", 1): "не похоже",
		string(ssh.MarshalAuthorizedKey(weak)):  "короче 2048",
	} {
		if _, _, err := nodeproto.ParseSSHKey(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.40q: %v, want %q", text, err, want)
		}
	}
	if line, fp, err := nodeproto.ParseSSHKey("  " + key + " Ann's PC\r\n"); err != nil || line != key+" Anns PC" || !strings.HasPrefix(fp, "SHA256:") {
		t.Errorf("good key: %q %q %v", line, fp, err)
	}
}
