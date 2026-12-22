package agent

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// fakeInternet answers for every name from one local server.
func fakeInternet(t *testing.T, h http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	plain := httptest.NewServer(h)
	dial, resolve, tr := siteDial, siteResolve, siteTransport
	t.Cleanup(func() { srv.Close(); plain.Close(); siteDial, siteResolve, siteTransport = dial, resolve, tr })
	siteResolve = func(_ context.Context, network, host string) ([]netip.Addr, error) {
		if network != "ip4" || host == "claude.ai" {
			return nil, errors.New("no such host")
		}
		return []netip.Addr{netip.MustParseAddr("192.0.2.1")}, nil
	}
	siteDial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network == "tcp6" || strings.HasPrefix(addr, "149.154.") {
			return nil, errors.New("unreachable")
		}
		to := srv
		if strings.HasSuffix(addr, ":80") {
			to = plain
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", to.Listener.Addr().String())
	}
	siteTransport = func() *http.Transport {
		return &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	}
}

func TestCheckSites(t *testing.T) {
	fakeInternet(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Host {
		case "www.netflix.com":
			w.WriteHeader(http.StatusForbidden)
		case "chatgpt.com":
			w.Header().Set("Cf-Mitigated", "challenge")
			w.WriteHeader(http.StatusForbidden)
		case "redirector.googlevideo.com":
			_, _ = w.Write([]byte("192.0.2.9 => lillixfr-lil1 (192.0.2.0/24) [u]"))
		case "github.com":
			http.Redirect(w, r, "https://elsewhere.example/", http.StatusFound)
		}
	})
	c := checkSites(context.Background(), time.Now())
	got := map[string]nodeproto.SiteResult{}
	for _, s := range c.Sites {
		got[s.ID] = s
	}
	if len(got) != len(sitesList) {
		t.Fatalf("%d results for %d sites", len(got), len(sitesList))
	}
	for id, want := range map[string]string{
		"youtube": nodeproto.SiteOK, "netflix": nodeproto.SiteRefused, "chatgpt": nodeproto.SiteOK,
		"telegram": nodeproto.SiteDown, "claude": nodeproto.SiteDown, "github": nodeproto.SiteOK,
	} {
		if got[id].State != want {
			t.Errorf("%s: %+v, want %s", id, got[id], want)
		}
	}
	if got["youtube"].Tries != siteTries || got["telegram"].Tries != 2 {
		t.Errorf("tries: youtube %d, telegram %d", got["youtube"].Tries, got["telegram"].Tries)
	}
	if got["github"].Status != http.StatusFound {
		t.Errorf("a redirect was followed: %+v", got["github"])
	}
	if got["ytvideo"].Note != "отдаёт узел lil1" || got["chatgpt"].Note == "" {
		t.Errorf("notes: %q %q", got["ytvideo"].Note, got["chatgpt"].Note)
	}
}

func TestCheckRegion(t *testing.T) {
	fakeInternet(t, func(w http.ResponseWriter, r *http.Request) {
		body := ""
		switch r.Host + r.URL.Path {
		case "www.cloudflare.com/cdn-cgi/trace":
			body = "fl=1\nip=192.0.2.9\nloc=FR\ncolo=CDG\n"
		case "rdap.org/ip/192.0.2.9":
			body = `{"handle":"x","country":"fr"}`
		case "ip-api.com/json/":
			body = `{"countryCode":"FR","proxy":true}`
		case "www.google.com/":
			body = `<html lang="uk"> ["uk_UA","uk-UA"]`
		case "www.google.com/search":
			http.Redirect(w, r, "https://www.google.com/sorry/index?continue=x", http.StatusFound)
			return
		case "www.youtube.com/premium":
			body = `{"INNERTUBE_CONTEXT_GL":"RU"} YouTube Premium is not available in your country`
		case "api.fast.com/netflix/speedtest/v2":
			body = `{"client":{"location":{"country":"FR"}},"targets":[]}`
		case "www.netflix.com/title/70143836":
			w.WriteHeader(http.StatusNotFound)
			return
		case "store.steampowered.com/":
			w.Header().Set("Set-Cookie", "steamCountry=FR%7Cabc; path=/")
		case "gspe1-ssl.ls.apple.com/pep/gcc":
			body = "FR"
		case "claude.ai/cdn-cgi/trace":
			body = "loc=XX\n" // Cloudflare's "do not know"
		}
		_, _ = w.Write([]byte(body))
	})
	c := checkRegion(context.Background(), time.Now())
	if c.IPv4 != "192.0.2.9" || c.IPv6 != "" {
		t.Fatalf("addresses %q %q", c.IPv4, c.IPv6)
	}
	got := map[string]nodeproto.RegionItem{}
	for _, r := range c.List {
		got[r.ID] = r
		if r.V6 != "" {
			t.Errorf("IPv6 without IPv6: %+v", r)
		}
	}
	for id, want := range map[string]string{
		"cloudflare": "FR", "registry": "FR", "ipapi": "FR", "google": "UA", "youtube": "RU",
		"netflix": "FR", "steam": "FR", "apple": "FR", "claude": "", "deezer": "",
	} {
		if got[id].V4 != want {
			t.Errorf("%s: %q, want %q", id, got[id].V4, want)
		}
	}
	for _, id := range []string{"google", "youtube", "netflix", "ipapi"} {
		if !got[id].Bad || got[id].Note == "" {
			t.Errorf("%s has no warning: %+v", id, got[id])
		}
	}
}

func TestNetflixURL(t *testing.T) {
	target := ""
	fakeInternet(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"targets":[{"url":"` + target + `"}]}`))
	})
	for link, ok := range map[string]bool{
		"https://ipv4-c1.oca.nflxvideo.net/speedtest?c=fr": true,
		"https://evil.example/x":                           false,
		"http://ipv4-c1.oca.nflxvideo.net/speedtest":       false,
		"https://nflxvideo.net.evil.example/":              false,
	} {
		target = link
		if got := netflixURL(context.Background()); (got == link) != ok {
			t.Errorf("%s: %q", link, got)
		}
	}
}
