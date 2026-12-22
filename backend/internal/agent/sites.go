package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mrsmith/internal/nodeproto"
)

// How well-known sites open from this server. The list is fixed here: the
// panel only asks for the check, it cannot send the agent anywhere.

const (
	optSites  = optStateDir + "/sites.json"
	optRegion = optStateDir + "/region.json"

	siteTries   = 5
	sitesAtOnce = 6
	// The mirrors hang up on browsers and on clients without a name.
	speedUA   = "server-check/1.0"
	browserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36"
)

type site struct {
	id, name, group string
	url             string // empty: only TCP connections to addr
	addr            string
}

const (
	grpVideo  = "Видео и музыка"
	grpSocial = "Общение"
	grpAI     = "Нейросети"
	grpOther  = "Поиск, работа, игры"

	ytMapping = "https://redirector.googlevideo.com/report_mapping?di=no"
)

var sitesList = []site{
	{id: "youtube", name: "YouTube", group: grpVideo, url: "https://www.youtube.com/generate_204"},
	{id: "ytvideo", name: "YouTube, сами видео", group: grpVideo, url: ytMapping},
	{id: "netflix", name: "Netflix", group: grpVideo, url: "https://www.netflix.com/"},
	{id: "twitch", name: "Twitch", group: grpVideo, url: "https://www.twitch.tv/"},
	{id: "tiktok", name: "TikTok", group: grpVideo, url: "https://www.tiktok.com/"},
	{id: "spotify", name: "Spotify", group: grpVideo, url: "https://open.spotify.com/"},

	{id: "telegram", name: "Telegram", group: grpSocial, addr: "149.154.167.51:443"},
	{id: "whatsapp", name: "WhatsApp", group: grpSocial, url: "https://web.whatsapp.com/"},
	{id: "instagram", name: "Instagram", group: grpSocial, url: "https://www.instagram.com/"},
	{id: "facebook", name: "Facebook", group: grpSocial, url: "https://www.facebook.com/"},
	{id: "x", name: "X (Twitter)", group: grpSocial, url: "https://x.com/"},
	{id: "discord", name: "Discord", group: grpSocial, url: "https://discord.com/"},
	{id: "reddit", name: "Reddit", group: grpSocial, url: "https://www.reddit.com/"},

	{id: "chatgpt", name: "ChatGPT", group: grpAI, url: "https://chatgpt.com/"},
	{id: "claude", name: "Claude", group: grpAI, url: "https://claude.ai/"},
	{id: "gemini", name: "Gemini", group: grpAI, url: "https://gemini.google.com/"},

	{id: "google", name: "Google", group: grpOther, url: "https://www.google.com/generate_204"},
	{id: "github", name: "GitHub", group: grpOther, url: "https://github.com/"},
	{id: "cloudflare", name: "Cloudflare", group: grpOther, url: "https://www.cloudflare.com/cdn-cgi/trace"},
	{id: "microsoft", name: "Microsoft", group: grpOther, url: "https://www.microsoft.com/"},
	{id: "apple", name: "Apple", group: grpOther, url: "https://www.apple.com/"},
	{id: "steam", name: "Steam", group: grpOther, url: "https://store.steampowered.com/"},
	{id: "playstation", name: "PlayStation", group: grpOther, url: "https://www.playstation.com/"},
}

// The places a speed is measured from: one connection, as a player or a
// download has.
var speedList = []struct{ id, name, url string }{
	{"google", "Google (сеть YouTube)", "https://dl.google.com/dl/linux/direct/google-chrome-stable_current_amd64.deb"},
	{"netflix", "Netflix", ""}, // the address comes from fast.com
	{"europe", "Германия, Hetzner", "https://fsn1-speed.hetzner.com/100MB.bin"},
	{"usa", "США, Hetzner", "https://ash-speed.hetzner.com/100MB.bin"},
}

// fastAPI is what fast.com itself asks: the nearest Netflix servers.
const fastAPI = "https://api.fast.com/netflix/speedtest/v2?https=true&token=YXNkZmFzZGxmbnNkYWZoYXNkZmhrYWxm&urlCount=1"

// siteDial and siteTLS are replaced by tests.
var (
	siteDial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 4 * time.Second}).DialContext(ctx, network, addr)
	}
	siteResolve = func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, network, host)
	}
	siteTransport = func() *http.Transport {
		return &http.Transport{TLSHandshakeTimeout: 8 * time.Second, ForceAttemptHTTP2: true, DisableKeepAlives: false}
	}
)

func readJSON[T any](path string) *T {
	raw, err := os.ReadFile(rooted(path))
	if err != nil {
		return nil
	}
	v := new(T)
	if json.Unmarshal(raw, v) != nil {
		return nil
	}
	return v
}

// checkSites opens every site and, with speeds, measures the downloads.
func checkSites(ctx context.Context, now time.Time) *nodeproto.SitesCheck {
	out := &nodeproto.SitesCheck{At: now, Sites: make([]nodeproto.SiteResult, len(sitesList))}
	gate := make(chan struct{}, sitesAtOnce)
	var wg sync.WaitGroup
	for i, s := range sitesList {
		wg.Add(1)
		go func() {
			defer wg.Done()
			gate <- struct{}{}
			defer func() { <-gate }()
			out.Sites[i] = checkSite(ctx, s)
		}()
	}
	wg.Wait()
	return out
}

func msSince(t time.Time) float64 { return round1(float64(time.Since(t).Microseconds()) / 1000) }

func checkSite(ctx context.Context, s site) nodeproto.SiteResult {
	r := nodeproto.SiteResult{ID: s.id, Name: s.name, Group: s.group, State: nodeproto.SiteDown}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	addr := s.addr
	if s.url != "" {
		u, err := url.Parse(s.url)
		if err != nil {
			r.Note = "неверный адрес"
			return r
		}
		began := time.Now()
		ip, err := oneAddr(ctx, u.Hostname())
		if err != nil {
			r.Note = "имя сайта не находится: " + clipLine(err.Error())
			return r
		}
		r.DNSMs = msSince(began)
		addr = netip.AddrPortFrom(ip, 443).String()
	}

	var took []float64
	for i := range siteTries {
		if i > 0 {
			sleep(ctx, 60*time.Millisecond)
		}
		r.Tries++
		began := time.Now()
		c, err := siteDial(ctx, "tcp", addr)
		if err != nil {
			r.Lost++
			if r.Lost >= 2 && len(took) == 0 {
				break // no use in waiting for all of them
			}
			continue
		}
		c.Close()
		ms := msSince(began)
		if ms >= 950 { // the first packet was lost and sent again
			r.Lost++
		}
		took = append(took, ms)
	}
	if len(took) == 0 {
		r.Note = "не соединяется с " + addr
		return r
	}
	slices.Sort(took)
	r.ConnMs, r.WorstMs = took[len(took)/2], took[len(took)-1]
	if s.url == "" {
		r.State = nodeproto.SiteOK
		return r
	}

	res, body, err := openSite(ctx, s.url, addr, &r)
	if err != nil { // one more time: a single failure says little
		res, body, err = openSite(ctx, s.url, addr, &r)
	}
	if err != nil {
		r.Note = "соединяется, но не открывается: " + clipLine(err.Error())
		return r
	}
	r.Status = res.StatusCode
	r.State = nodeproto.SiteOK
	switch {
	case res.Header.Get("Cf-Mitigated") == "challenge":
		r.Note = "просит пройти проверку «я не робот»"
	case r.Status == http.StatusUnavailableForLegalReasons:
		r.State, r.Note = nodeproto.SiteRefused, "закрыт для этой страны (451)"
	case r.Status == http.StatusForbidden:
		r.State, r.Note = nodeproto.SiteRefused, "отказывает этому адресу (403)"
	case r.Status == http.StatusTooManyRequests:
		r.State, r.Note = nodeproto.SiteRefused, "ограничивает этот адрес (429)"
	case r.Status >= 500:
		r.State, r.Note = nodeproto.SiteRefused, fmt.Sprintf("ошибка на стороне сайта (%d)", r.Status)
	}
	if s.url == ytMapping {
		if n := cacheNode(body); n != "" {
			r.Note = "отдаёт узел " + n
		}
	}
	return r
}

// oneAddr prefers IPv4: that is what the clients' connections mostly use.
func oneAddr(ctx context.Context, host string) (netip.Addr, error) {
	var last error
	for _, network := range []string{"ip4", "ip6"} {
		ips, err := siteResolve(ctx, network, host)
		if err == nil && len(ips) > 0 {
			return ips[0].Unmap(), nil
		}
		last = err
	}
	if last == nil {
		last = errors.New("нет адресов")
	}
	return netip.Addr{}, last
}

func openSite(ctx context.Context, link, addr string, r *nodeproto.SiteResult) (*http.Response, string, error) {
	tr := siteTransport()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) { return siteDial(ctx, network, addr) }
	defer tr.CloseIdleConnections()
	var tlsAt, began time.Time
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		TLSHandshakeStart:    func() { tlsAt = time.Now() },
		GotFirstResponseByte: func() { r.FirstMs = msSince(began) },
		WroteHeaders:         func() { began = time.Now() },
		GotConn: func(httptrace.GotConnInfo) {
			if !tlsAt.IsZero() {
				r.TLSMs = msSince(tlsAt)
			}
		},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	// The first answer is the measure, wherever it leads.
	c := &http.Client{Transport: tr, Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, "", err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	return res, string(body), nil
}

var cacheRe = regexp.MustCompile(`=> \S*?([a-z]{3}\d+[a-z0-9]*)[ (]`)

// cacheNode reads "1.2.3.4 => lillixfr-lil1 (…)": the YouTube cache that
// serves this address, named after its airport.
func cacheNode(body string) string {
	if m := cacheRe.FindStringSubmatch(body); m != nil {
		return m[1]
	}
	return ""
}

// checkSpeeds downloads from each place in turn, over one connection.
func checkSpeeds(ctx context.Context, run, warm time.Duration) []nodeproto.SpeedResult {
	out := make([]nodeproto.SpeedResult, 0, len(speedList))
	for _, p := range speedList {
		r := nodeproto.SpeedResult{ID: p.id, Name: p.name}
		link := p.url
		if p.id == "netflix" {
			link = netflixURL(ctx)
		}
		u, err := url.Parse(link)
		if err != nil || u.Host == "" {
			r.Error = "адрес для замера не получен"
			out = append(out, r)
			continue
		}
		for range 3 {
			began := time.Now()
			c, err := siteDial(ctx, "tcp", net.JoinHostPort(u.Hostname(), "443"))
			if err != nil {
				continue
			}
			c.Close()
			if ms := msSince(began); r.RTTMs == 0 || ms < r.RTTMs {
				r.RTTMs = ms
			}
		}
		if r.RTTMs == 0 {
			r.Error = "не соединяется"
			out = append(out, r)
			continue
		}
		bps, _, err := flow(ctx, run, warm, nodeproto.SitesTraffic/int64(len(speedList)), 1, func(ctx context.Context, c *http.Client, n *atomic.Int64) error {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
			if err != nil {
				return err
			}
			req.Header.Set("User-Agent", speedUA)
			res, err := c.Do(req)
			if err != nil {
				return err
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusOK {
				return fmt.Errorf("ответ %d", res.StatusCode)
			}
			_, err = io.Copy(io.Discard, &countReader{r: res.Body, n: n})
			return err
		})
		if err != nil {
			r.Error = clipLine(err.Error())
		}
		r.Bps = bps
		out = append(out, r)
	}
	return out
}

func netflixURL(ctx context.Context) string {
	c := newAsker("tcp4", "")
	defer c.close()
	a, err := c.get(ctx, fastAPI)
	if err != nil {
		return ""
	}
	var v struct {
		Targets []struct {
			URL string `json:"url"`
		} `json:"targets"`
	}
	if json.Unmarshal([]byte(a.body), &v) != nil || len(v.Targets) == 0 {
		return ""
	}
	// Only Netflix's own servers, whatever the answer says.
	u, err := url.Parse(v.Targets[0].URL)
	if err != nil || u.Scheme != "https" || !strings.HasSuffix(u.Hostname(), ".nflxvideo.net") {
		return ""
	}
	return u.String()
}
