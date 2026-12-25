package agent

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

const nginxT = `nginx: the configuration file /etc/nginx/nginx.conf syntax is ok
# configuration file /etc/nginx/conf.d/site.conf:
server {
    listen 443 ssl;
    server_name shop.example.com;
    ssl_certificate     /etc/nginx/ssl/live/fullchain.pem; # from the host
    ssl_certificate_key "/etc/nginx/ssl/live/privkey.pem";
}
server {
    ssl_certificate /etc/ssl/baked.crt;
    ssl_certificate_key /etc/ssl/baked.key;
}
server {
    ssl_certificate /certs/$ssl_server_name.crt;
    ssl_certificate_key /certs/$ssl_server_name.key;
}
`

// The agent finds a site's nginx in Docker, puts a certificate where its
// config takes it from the host, and reloads nginx in the container.
func TestDockerTargets(t *testing.T) {
	oldRoot, oldRun, oldOK, oldLook := rootDir, runCmd, dockerOK, lookPath
	rootDir, dockerOK = t.TempDir(), true
	t.Cleanup(func() { rootDir, runCmd, dockerOK, lookPath = oldRoot, oldRun, oldOK, oldLook })
	lookPath = func(n string) (string, bool) { return "/usr/bin/" + n, true }

	chain0, key0, _ := testCert(t, "shop.example.com")
	host := filepath.Join(rootDir, "srv/shop/certs")
	os.MkdirAll(host, 0o755)
	os.WriteFile(filepath.Join(host, "fullchain.pem"), []byte(chain0), 0o644)
	os.WriteFile(filepath.Join(host, "privkey.pem"), []byte(key0), 0o600)

	var calls []string
	runCmd = func(_ context.Context, _ time.Duration, name string, args ...string) (string, error) {
		cmd := name + " " + strings.Join(args, " ")
		calls = append(calls, cmd)
		switch {
		case cmd == "docker ps --no-trunc --format {{.ID}}|{{.Names}}":
			return "a1|remnanode\na2|remnanode-proxy\na3|shop-nginx\na4|postgres\n", nil
		case cmd == "docker exec shop-nginx nginx -T":
			return nginxT, nil
		case strings.HasPrefix(cmd, "docker exec postgres"):
			return `exec: "nginx": executable file not found in $PATH`, os.ErrNotExist
		case cmd == "docker inspect -f {{json .Mounts}} shop-nginx":
			return `[{"Type":"bind","Source":"/srv/shop/certs","Destination":"/etc/nginx/ssl/live"},{"Type":"volume","Source":"/var/lib/docker/volumes/x","Destination":"/etc/ssl"}]`, nil
		case strings.HasPrefix(cmd, "docker exec shop-nginx nginx -"):
			return "", nil
		}
		t.Fatalf("unexpected command: %s", cmd)
		return "", nil
	}

	chain, key, fp := testCert(t, "shop.example.com")
	srv := fakePanel(t, map[string]nodeproto.CertBundle{"c1": {ID: "c1", Fingerprint: fp, Chain: chain, Key: key}})
	a := New(&Config{Panel: srv.URL, Token: "tok", Mode: "manage"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	got := map[string]certTarget{}
	for _, tg := range a.targets() {
		got[tg.Name] = tg
	}
	for _, c := range calls {
		if strings.Contains(c, "remnanode") {
			t.Fatalf("the node's own nginx has its own target: %s", c)
		}
	}
	shop, baked := got["docker-shop-nginx"], got["docker-shop-nginx-2"]
	if !shop.Ready || shop.Path != "/srv/shop/certs/fullchain.pem" {
		t.Fatalf("site target: %+v", shop.Target)
	}
	if baked.Ready || !strings.Contains(baked.Note, "внутри контейнера") {
		t.Fatalf("a certificate inside the image must not be offered: %+v", baked.Target)
	}
	if _, ok := got["docker-shop-nginx-3"]; ok {
		t.Fatal("paths with variables are left out")
	}

	calls = nil
	spec := nodeproto.CertSpec{ID: "c1", Name: "shop", Target: shop.Name, Fingerprint: fp}
	if fpGot, err := a.installCert(context.Background(), shop, spec); err != nil || fpGot != fp {
		t.Fatalf("install: %q %v", fpGot, err)
	}
	if b, _ := os.ReadFile(filepath.Join(host, "privkey.pem")); string(b) != key {
		t.Fatal("key not rewritten in place")
	}
	if strings.Join(calls, "; ") != "docker exec shop-nginx nginx -t; docker exec shop-nginx nginx -s reload" {
		t.Fatalf("reload: %v", calls)
	}
	// Looked up again only after a while.
	calls = nil
	a.targets()
	if len(calls) != 0 {
		t.Fatalf("docker asked again at once: %v", calls)
	}
}

func TestStaysInMount(t *testing.T) {
	old := rootDir
	rootDir = t.TempDir()
	defer func() { rootDir = old }()
	put := func(p string) {
		os.MkdirAll(filepath.Dir(rooted(p)), 0o755)
		os.WriteFile(rooted(p), []byte("x"), 0o600)
	}
	put("/srv/site/archive/a.pem")
	put("/etc/ssl/panel.pem")
	os.MkdirAll(rooted("/srv/site/live"), 0o755)
	if err := os.Symlink(rooted("/srv/site/archive/a.pem"), rooted("/srv/site/live/a.pem")); err != nil {
		t.Skip("no symlinks here: ", err)
	}
	os.Symlink(rooted("/etc/ssl/panel.pem"), rooted("/srv/site/live/b.pem"))
	mounts := []dockerMount{{Type: "bind", Source: "/srv/site", Destination: "/certs"}}
	if !staysInMount("/certs/live/a.pem", mounts) {
		t.Error("a link within the folder is fine: Let's Encrypt keeps its files so")
	}
	if staysInMount("/certs/live/b.pem", mounts) {
		t.Error("a link out of the folder was followed")
	}
}
