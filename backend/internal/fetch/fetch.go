// Package fetch downloads rule sources over HTTP(S) with SSRF protection.
package fetch

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"mrsmith/internal/netproxy"
)

type Client struct {
	http         *http.Client
	timeout      time.Duration // of a whole Get; large files take a while
	maxBytes     int64
	allowPrivate bool
	allow        []netip.Prefix
	userAgent    string
	github       *netproxy.Proxy

	// The way for what does not come directly, see spare.go.
	spare          Spare
	around         *http.Client // through the spare proxy, nil without one
	wait, waitLast time.Duration
	now            func() time.Time
	mu             sync.Mutex
	detour         map[string]time.Time // hosts asked through the proxy first
}

// Option tunes a Client.
type Option func(*Client)

// WithGitHubProxy sends requests to GitHub hosts through a SOCKS5 proxy.
// Other hosts are fetched directly.
func WithGitHubProxy(p *netproxy.Proxy) Option { return func(c *Client) { c.github = p } }

type Result struct {
	Body         []byte
	ETag         string
	LastModified string
	NotModified  bool
	Proxied      bool // came through the spare proxy
}

var ErrTooLarge = errors.New("файл по ссылке больше допустимого размера")

// fakeIP is the range mihomo/sing-box hand out in TUN fake-ip mode.
var fakeIP = netip.MustParsePrefix("198.18.0.0/15")

func New(timeout time.Duration, maxBytes int64, allowPrivate bool, allow []netip.Prefix, version string, opts ...Option) *Client {
	c := &Client{timeout: timeout, maxBytes: maxBytes, allowPrivate: allowPrivate, allow: allow, userAgent: "MRSmith/" + version,
		wait: waitElsewhere, waitLast: waitLast, now: time.Now, detour: map[string]time.Time{}}
	for _, o := range opts {
		o(c)
	}
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
		// Control runs with the address actually being dialled, after DNS
		// resolution, so rebinding tricks cannot reach internal hosts.
		Control: func(network, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip, err := netip.ParseAddr(host)
			if err != nil {
				return err
			}
			return c.checkIP(ip)
		},
	}
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		if c.github != nil {
			if host, _, err := net.SplitHostPort(addr); err == nil && IsGitHubHost(host) {
				// With socks5 the address is resolved here and checked like
				// a direct one; with socks5h the proxy resolves a GitHub name.
				return c.github.DialContext(ctx, network, addr, c.checkIP)
			}
		}
		return dialer.DialContext(ctx, network, addr)
	}
	c.http = &http.Client{Transport: transport(dial), CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return checkRedirect(req, via, false)
	}}
	if p := c.spare.Proxy; p != nil {
		c.around = &http.Client{
			Transport: transport(func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, _, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, err
				}
				if err := c.checkName(ctx, host); err != nil {
					return nil, err
				}
				return p.DialContext(ctx, network, addr, c.checkIP)
			}),
			CheckRedirect: func(req *http.Request, via []*http.Request) error { return checkRedirect(req, via, true) },
		}
	}
	return c
}

func checkRedirect(req *http.Request, via []*http.Request, httpsOnly bool) error {
	if len(via) >= 5 {
		return refused{errors.New("слишком много перенаправлений")}
	}
	if httpsOnly && req.URL.Scheme != "https" {
		return refused{errors.New("сайт перенаправил на ссылку без https")}
	}
	if err := ValidateURL(req.URL.String()); err != nil {
		return refused{err}
	}
	return nil
}

func transport(dial func(ctx context.Context, network, addr string) (net.Conn, error)) *http.Transport {
	return &http.Transport{
		Proxy:                  nil, // never pick up proxy variables implicitly
		DialContext:            dial,
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           20,
		IdleConnTimeout:        60 * time.Second,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  30 * time.Second,
		ExpectContinueTimeout:  time.Second,
		MaxResponseHeaderBytes: 1 << 20,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
	}
}

// Stream is a download in progress.
type Stream struct {
	Body io.ReadCloser
	// Size the server announced, -1 when unknown.
	Size         int64
	ETag         string
	LastModified string
	ContentType  string
	// URLs lists the addresses passed through, from the asked one to the
	// one that answered, so redirects (e.g. GitHub's "latest") are visible.
	URLs []string
}

// Proxied tells whether the download goes through the spare proxy; ask when
// it is over, for it may move there half way.
func (s *Stream) Proxied() bool {
	b, ok := s.Body.(*body)
	return ok && b.a.route.spare
}

// Open starts downloading a large file and returns its body to read as a
// stream. Unlike Get it sets no overall time limit, only for the
// connection and headers; the caller bounds the size and closes the body.
func (c *Client) Open(ctx context.Context, rawURL, accept string) (*Stream, error) {
	h := http.Header{}
	if accept != "" {
		h.Set("Accept", accept)
	}
	return c.OpenWith(ctx, rawURL, h)
}

// OpenWith is Open with request headers of the caller's (e.g. an API
// token). Go drops Authorization on a redirect to another host.
func (c *Client) OpenWith(ctx context.Context, rawURL string, header http.Header) (*Stream, error) {
	b, err := c.start(ctx, &job{url: rawURL, header: header})
	if err != nil {
		return nil, err
	}
	resp := b.a.resp
	if resp.StatusCode == http.StatusNotModified {
		b.Close()
		return nil, &StatusError{Code: resp.StatusCode, Header: resp.Header}
	}
	var urls []string
	for r := resp.Request; r != nil; {
		urls = append([]string{r.URL.String()}, urls...)
		if r.Response == nil {
			break
		}
		r = r.Response.Request
	}
	return &Stream{
		Body: b, Size: resp.ContentLength, ContentType: resp.Header.Get("Content-Type"),
		ETag: resp.Header.Get("ETag"), LastModified: resp.Header.Get("Last-Modified"), URLs: urls,
	}, nil
}

// StatusError is an HTTP answer other than 2xx.
type StatusError struct {
	Code   int
	Header http.Header
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("сервер ответил %d %s", e.Code, http.StatusText(e.Code))
}

// checkIP refuses internal addresses unless they are explicitly allowed.
func (c *Client) checkIP(ip netip.Addr) error {
	if c.allowPrivate || IsPublicIP(ip) || c.allowed(ip) {
		return nil
	}
	if fakeIP.Contains(ip.Unmap()) {
		return refused{fmt.Errorf("домен указывает на %s — это fake-ip от mihomo/sing-box в режиме TUN на этом сервере; "+
			"разрешите диапазон переменной MRSMITH_FETCH_ALLOW_CIDRS=198.18.0.0/15", ip)}
	}
	return refused{fmt.Errorf("адрес %s находится во внутренней сети — загрузка запрещена", ip)}
}

// GitHubProxy returns the proxy used for GitHub, or nil.
func (c *Client) GitHubProxy() *netproxy.Proxy { return c.github }

// githubDomains are the hosts GitHub serves repositories, raw files,
// releases and Pages from. Subdomains match too.
var githubDomains = []string{"github.com", "githubusercontent.com", "github.io", "githubassets.com"}

// IsGitHubHost reports whether host belongs to GitHub.
func IsGitHubHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.Trim(host, "[]"), "."))
	for _, d := range githubDomains {
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

func (c *Client) allowed(ip netip.Addr) bool {
	ip = ip.Unmap()
	for _, p := range c.allow {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// ValidateURL accepts only absolute http(s) URLs.
func ValidateURL(raw string) error {
	if len(raw) > 2048 {
		return errors.New("ссылка слишком длинная")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("некорректная ссылка")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("поддерживаются только ссылки http:// и https://")
	}
	if u.Hostname() == "" {
		return errors.New("в ссылке нет адреса сервера")
	}
	return nil
}

// RedactURL hides credentials and query strings, which often carry tokens.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "(invalid url)"
	}
	u.User = nil
	if u.RawQuery != "" {
		u.RawQuery = "…"
	}
	return u.String()
}

// Get downloads url. With etag/lastModified it performs a conditional request.
func (c *Client) Get(ctx context.Context, rawURL, etag, lastModified string) (*Result, error) {
	h := http.Header{}
	if etag != "" {
		h.Set("If-None-Match", etag)
	}
	if lastModified != "" {
		h.Set("If-Modified-Since", lastModified)
	}
	b, err := c.start(ctx, &job{url: rawURL, header: h, limit: c.timeout})
	if err != nil {
		return nil, err
	}
	defer b.Close()
	if b.a.resp.StatusCode == http.StatusNotModified {
		return &Result{NotModified: true, ETag: etag, LastModified: lastModified, Proxied: b.a.route.spare}, nil
	}
	if b.a.resp.ContentLength > c.maxBytes {
		return nil, ErrTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(b, c.maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > c.maxBytes {
		return nil, ErrTooLarge
	}
	head := b.a.resp.Header
	return &Result{Body: data, ETag: head.Get("ETag"), LastModified: head.Get("Last-Modified"), Proxied: b.a.route.spare}, nil
}

var errNoAnswer = errors.New("сервер не ответил вовремя")

func friendly(err error) error {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		err = uerr.Err
	}
	var perr *netproxy.Error
	if errors.As(err, &perr) {
		return fmt.Errorf("не удалось подключиться через прокси %s: %v", perr.Proxy, perr.Err)
	}
	msg := err.Error()
	var nerr net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return err
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(msg, "Client.Timeout") ||
		strings.Contains(msg, "timeout awaiting response headers") || errors.As(err, &nerr) && nerr.Timeout():
		return errNoAnswer
	case strings.Contains(msg, "no such host"):
		return errors.New("домен не найден (DNS)")
	case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(msg, "connection reset"):
		return errors.New("сервер закрыл соединение, не отдав ответ целиком")
	case strings.Contains(msg, "connection refused") || strings.Contains(msg, "actively refused"):
		return errors.New("сервер отказал в соединении")
	case strings.Contains(msg, "certificate"):
		return errors.New("ошибка TLS-сертификата сервера")
	}
	return err
}

var blocked = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
		"172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16",
		"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/3",
		// Teredo and 6to4 carry an IPv4 address inside, as ::/96 once did.
		"::/96", "64:ff9b:1::/48", "100::/64", "2001::/32", "2001:db8::/32", "2002::/16", "fc00::/7", "fe80::/10", "fec0::/10", "ff00::/8",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

var nat64 = netip.MustParsePrefix("64:ff9b::/96")

// IsPublicIP reports whether ip is routable on the public internet.
func IsPublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	// NAT64 (64:ff9b::/96) carries an IPv4 address in its last four bytes:
	// on an IPv6-only server it leads wherever that address does.
	if nat64.Contains(ip) {
		b := ip.As16()
		return IsPublicIP(netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
	}
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	for _, p := range blocked {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}
