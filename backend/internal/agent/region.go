package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"mrsmith/internal/nodeproto"
)

// Which country the server is taken for. Bases of addresses and the sites
// themselves often disagree: a hoster rents a network that used to be
// somewhere else, and Google keeps the old country for months. Every source
// here answers without a key.

// asker makes the requests over one version of IP.
type asker struct {
	c  *http.Client
	tr *http.Transport
	ip string
}

type answer struct {
	body   string
	status int
	url    *url.URL
	header http.Header
}

func newAsker(network, ip string) *asker {
	tr := siteTransport()
	tr.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) { return siteDial(ctx, network, addr) }
	return &asker{c: &http.Client{Transport: tr, Timeout: 12 * time.Second}, tr: tr, ip: ip}
}

func (a *asker) close() { a.tr.CloseIdleConnections() }

// get asks as a browser does; headers come in pairs.
func (a *asker) get(ctx context.Context, link string, headers ...string) (*answer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", browserUA)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := a.c.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 3<<20))
	if err != nil && len(body) == 0 {
		return nil, err
	}
	return &answer{body: string(body), status: res.StatusCode, url: res.Request.URL, header: res.Header}, nil
}

type verdict struct {
	country string
	note    string
	bad     bool
}

type regionSource struct {
	id, name string
	base     bool
	ask      func(ctx context.Context, a *asker) (verdict, error)
}

// found picks the country with a pattern.
func found(link, pattern string, headers ...string) func(context.Context, *asker) (verdict, error) {
	re := regexp.MustCompile(pattern)
	return func(ctx context.Context, a *asker) (verdict, error) {
		r, err := a.get(ctx, link, headers...)
		if err != nil {
			return verdict{}, err
		}
		return verdict{country: match(re, r.body)}, nil
	}
}

// inCookie picks it from a cookie the site sets by itself.
func inCookie(link, pattern string) func(context.Context, *asker) (verdict, error) {
	re := regexp.MustCompile(pattern)
	return func(ctx context.Context, a *asker) (verdict, error) {
		r, err := a.get(ctx, link)
		if err != nil {
			return verdict{}, err
		}
		return verdict{country: match(re, strings.Join(r.header.Values("Set-Cookie"), "\n"))}, nil
	}
}

func match(re *regexp.Regexp, s string) string {
	if m := re.FindStringSubmatch(s); m != nil {
		return nodeproto.CountryCode(m[1])
	}
	return ""
}

const traceLoc = `(?m)^loc=([A-Z]{2})$`

// noConsent skips the cookie page European addresses get first.
const noConsent = "SOCS=CAI"

var regionList = []regionSource{
	{id: "registry", name: "Реестр сетей (RDAP)", base: true, ask: func(ctx context.Context, a *asker) (verdict, error) {
		if a.ip == "" {
			return verdict{}, errors.New("адрес не известен")
		}
		r, err := a.get(ctx, "https://rdap.org/ip/"+a.ip, "Accept", "application/rdap+json")
		if err != nil {
			return verdict{}, err
		}
		var v struct {
			Country string `json:"country"`
		}
		_ = json.Unmarshal([]byte(r.body), &v)
		return verdict{country: nodeproto.CountryCode(v.Country)}, nil
	}},
	{id: "cloudflare", name: "Cloudflare", base: true, ask: found("https://www.cloudflare.com/cdn-cgi/trace", traceLoc)},
	{id: "ipinfo", name: "ipinfo.io", base: true, ask: found("https://ipinfo.io/json", `"country"\s*:\s*"([A-Z]{2})"`)},
	{id: "ipwho", name: "ipwho.is", base: true, ask: found("https://ipwho.is/", `"country_code"\s*:\s*"([A-Z]{2})"`)},
	{id: "ipapi", name: "ip-api.com", base: true, ask: func(ctx context.Context, a *asker) (verdict, error) {
		r, err := a.get(ctx, "http://ip-api.com/json/?fields=countryCode,proxy,mobile") // free only without TLS
		if err != nil {
			return verdict{}, err
		}
		var v struct {
			CountryCode string `json:"countryCode"`
			Proxy       bool   `json:"proxy"`
		}
		_ = json.Unmarshal([]byte(r.body), &v)
		out := verdict{country: nodeproto.CountryCode(v.CountryCode)}
		if v.Proxy {
			out.note, out.bad = "записан как VPN или прокси", true
		}
		return out, nil
	}},
	{id: "geojs", name: "geojs.io", base: true, ask: found("https://get.geojs.io/v1/ip/country.json", `"country"\s*:\s*"([A-Z]{2})"`)},
	{id: "ookla", name: "Speedtest (Ookla)", base: true, ask: found("https://www.speedtest.net/api/js/config-sdk", `"countryCode"\s*:\s*"([A-Z]{2})"`)},

	{id: "google", name: "Google", ask: func(ctx context.Context, a *asker) (verdict, error) {
		// Without a language in the request the page picks the one of the country.
		r, err := a.get(ctx, "https://www.google.com/", "Cookie", noConsent)
		if err != nil {
			return verdict{}, err
		}
		out := verdict{country: match(googleRe, r.body)}
		if s, err := a.get(ctx, "https://www.google.com/search?q=weather", "Cookie", noConsent, "Accept-Language", "en-US,en;q=0.9"); err == nil &&
			(s.status == http.StatusTooManyRequests || strings.HasPrefix(s.url.Path, "/sorry/")) {
			out.note, out.bad = "поиск просит капчу", true
		}
		return out, nil
	}},
	{id: "youtube", name: "YouTube", ask: func(ctx context.Context, a *asker) (verdict, error) {
		r, err := a.get(ctx, "https://www.youtube.com/premium", "Cookie", noConsent, "Accept-Language", "en-US,en;q=0.9")
		if err != nil {
			return verdict{}, err
		}
		out := verdict{country: match(youtubeRe, r.body)}
		if strings.Contains(strings.ToLower(r.body), "premium is not available in your country") {
			out.note, out.bad = "Premium в этой стране не продаётся", true
		} else if out.country != "" {
			out.note = "Premium доступен"
		}
		return out, nil
	}},
	{id: "netflix", name: "Netflix", ask: func(ctx context.Context, a *asker) (verdict, error) {
		r, err := a.get(ctx, fastAPI)
		if err != nil {
			return verdict{}, err
		}
		var v struct {
			Client struct {
				Location struct {
					Country string `json:"country"`
				} `json:"location"`
			} `json:"client"`
		}
		_ = json.Unmarshal([]byte(r.body), &v)
		out := verdict{country: nodeproto.CountryCode(v.Client.Location.Country)}
		// A film Netflix only rents: hosting addresses often get nothing but
		// the films it made itself.
		if t, err := a.get(ctx, "https://www.netflix.com/title/70143836"); err == nil {
			switch t.status {
			case http.StatusOK:
				out.note = "весь каталог"
			case http.StatusNotFound:
				out.note, out.bad = "только фильмы самого Netflix", true
			case http.StatusForbidden:
				out.note, out.bad = "отказывает этому адресу", true
			}
		}
		return out, nil
	}},
	{id: "chatgpt", name: "ChatGPT", ask: func(ctx context.Context, a *asker) (verdict, error) {
		r, err := a.get(ctx, "https://chatgpt.com/cdn-cgi/trace")
		if err != nil {
			return verdict{}, err
		}
		out := verdict{country: match(traceRe, r.body)}
		if s, err := a.get(ctx, "https://api.openai.com/compliance/cookie_requirements"); err == nil && strings.Contains(s.body, "unsupported_country") {
			out.note, out.bad = "в этой стране не работает", true
		}
		return out, nil
	}},
	{id: "claude", name: "Claude", ask: found("https://claude.ai/cdn-cgi/trace", traceLoc)},
	{id: "tiktok", name: "TikTok", ask: found("https://www.tiktok.com/api/v1/web-cookie-privacy/config?appId=1988", `"region"\s*:\s*"([A-Z]{2})"`)},
	{id: "steam", name: "Steam", ask: inCookie("https://store.steampowered.com/", `steamCountry=([A-Z]{2})`)},
	{id: "playstation", name: "PlayStation", ask: inCookie("https://www.playstation.com/", `(?i)country=([A-Z]{2})`)},
	{id: "apple", name: "Apple", ask: found("https://gspe1-ssl.ls.apple.com/pep/gcc", `^\s*([A-Z]{2})\s*$`)},
	{id: "bing", name: "Microsoft Bing", ask: found("https://www.bing.com/search?q=weather", `Region\s*:\s*"([A-Z]{2})`)},
	{id: "prime", name: "Prime Video", ask: found("https://www.primevideo.com/", `"currentTerritory"\s*:\s*"([A-Z]{2})"`)},
	{id: "deezer", name: "Deezer", ask: found("https://www.deezer.com/en/offers", `'country'\s*:\s*'([A-Z]{2})'`)},
	{id: "jetbrains", name: "JetBrains", ask: found("https://data.services.jetbrains.com/geo", `"code"\s*:\s*"([A-Z]{2})"`)},
}

var (
	googleRe  = regexp.MustCompile(`"[a-z]{2,3}[_-]([A-Z]{2})"`)
	youtubeRe = regexp.MustCompile(`"(?:INNERTUBE_CONTEXT_GL|countryCode|GL)"\s*:\s*"([A-Z]{2})"`)
	traceRe   = regexp.MustCompile(traceLoc)
	traceIP   = regexp.MustCompile(`(?m)^ip=(\S+)$`)
)

// checkRegion asks every source over IPv4 and, where the server has it, IPv6.
func checkRegion(ctx context.Context, now time.Time) *nodeproto.RegionCheck {
	out := &nodeproto.RegionCheck{At: now, List: make([]nodeproto.RegionItem, len(regionList))}
	for i, s := range regionList {
		out.List[i] = nodeproto.RegionItem{ID: s.id, Name: s.name, Base: s.base}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	gate := make(chan struct{}, sitesAtOnce)
	for _, network := range []string{"tcp4", "tcp6"} {
		ip := outerIP(ctx, network)
		if ip == "" {
			continue // the server has no address of this version
		}
		if network == "tcp4" {
			out.IPv4 = ip
		} else {
			out.IPv6 = ip
		}
		for i, s := range regionList {
			wg.Add(1)
			go func() {
				defer wg.Done()
				gate <- struct{}{}
				defer func() { <-gate }()
				a := newAsker(network, ip)
				defer a.close()
				actx, cancel := context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
				v, err := s.ask(actx, a)
				if err != nil {
					return
				}
				mu.Lock()
				defer mu.Unlock()
				it := &out.List[i]
				if network == "tcp4" {
					it.V4 = v.country
				} else {
					it.V6 = v.country
				}
				if it.Note == "" || v.bad && !it.Bad {
					it.Note, it.Bad = v.note, v.bad
				}
			}()
		}
	}
	wg.Wait()
	return out
}

// outerIP is the address others see.
func outerIP(ctx context.Context, network string) string {
	a := newAsker(network, "")
	defer a.close()
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	r, err := a.get(ctx, "https://www.cloudflare.com/cdn-cgi/trace")
	if err != nil {
		return ""
	}
	if m := traceIP.FindStringSubmatch(r.body); m != nil {
		if ip, err := netip.ParseAddr(m[1]); err == nil && ip.Is4() == (network == "tcp4") {
			return ip.String()
		}
	}
	return ""
}
