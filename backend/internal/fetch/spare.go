package fetch

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"mrsmith/internal/netproxy"
)

// Some networks cut a download half way: a site answers, hands over the first
// 16-20 KB and falls silent. Others do not let the panel reach a site at all.
// With a proxy at hand such a file is downloaded through it, and the site is
// asked through it first for a day.

const (
	// waitElsewhere: how long a site may be silent while there is another way;
	// less when the caller has little time, see patience.
	waitElsewhere = 20 * time.Second
	// waitLast: the same on the last way, where a pause is better than a failure.
	waitLast = 5 * time.Minute
	// rememberFor: how long a site is asked through the proxy first.
	rememberFor = 24 * time.Hour
)

// Spare is the way for downloads that do not work directly.
type Spare struct {
	Proxy *netproxy.Proxy
	// On is asked before every download: it is a switch in the settings.
	On  func() bool
	Log *slog.Logger
}

// WithSpareProxy downloads through a proxy what does not come directly. Only
// https goes there: the proxy learns the name of the site, not the content.
func WithSpareProxy(s Spare) Option { return func(c *Client) { c.spare = s } }

// SpareProxy returns the proxy for downloads that do not work directly, or nil.
func (c *Client) SpareProxy() *netproxy.Proxy { return c.spare.Proxy }

// refused marks what the panel does not want to download itself: another way
// must not get around it.
type refused struct{ error }

func (r refused) Unwrap() error { return r.error }

var (
	errSilent  = errors.New("silent")   // no byte for too long
	errSlow    = errors.New("too slow") // the time for the whole file is over
	errChanged = errors.New("файл успел измениться, панель скачает его в следующий раз")
)

// route is a way to a site.
type route struct {
	spare bool
	http  *http.Client
}

// job is what to download.
type job struct {
	url    string
	header http.Header
	limit  time.Duration // for the whole file on one route, 0: none
}

func (j *job) host() string {
	u, err := url.Parse(j.url)
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
}

// routes lists the ways to a site in the order to try them.
func (c *Client) routes(j *job) []route {
	direct, spare := route{http: c.http}, route{spare: true, http: c.around}
	host := j.host()
	switch {
	case c.around == nil || !strings.HasPrefix(strings.ToLower(j.url), "https://"):
		return []route{direct}
	case c.github != nil && IsGitHubHost(host) && c.github.String() == c.spare.Proxy.String():
		return []route{direct} // it is the same proxy
	case c.spare.On != nil && !c.spare.On():
		return []route{direct}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.now().Before(c.detour[host]) {
		return []route{spare, direct}
	}
	return []route{direct, spare}
}

// learn remembers which way worked after another had failed.
func (c *Client) learn(host string, r route) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !r.spare {
		delete(c.detour, host)
		return
	}
	for h, until := range c.detour {
		if !c.now().Before(until) {
			delete(c.detour, h)
		}
	}
	c.detour[host] = c.now().Add(rememberFor)
}

// checkName keeps names of inner networks away from the proxy, which would
// look them up on its side. A name that is not found here may go: blocked
// DNS is one of the reasons to need the proxy.
func (c *Client) checkName(ctx context.Context, host string) error {
	if _, err := netip.ParseAddr(host); err == nil || c.allowPrivate {
		return nil // an address is checked where the proxy is asked for it
	}
	h := "." + strings.ToLower(strings.TrimSuffix(host, "."))
	inner := strings.Count(h, ".") == 1
	for _, s := range []string{".local", ".localhost", ".internal", ".lan", ".home.arpa"} {
		inner = inner || strings.HasSuffix(h, s)
	}
	if inner {
		return refused{fmt.Errorf("%s — имя из внутренней сети, загрузка запрещена", host)}
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil
	}
	for _, ip := range ips {
		if err := c.checkIP(ip); err != nil {
			return err
		}
	}
	return nil
}

// answer is what a site said on one route.
type answer struct {
	route  route
	resp   *http.Response
	ctx    context.Context
	cancel context.CancelCauseFunc
	limit  *time.Timer
}

func (a *answer) close() {
	if a.limit != nil {
		a.limit.Stop()
	}
	a.cancel(nil)
	if a.resp != nil {
		a.resp.Body.Close()
	}
}

// why replaces the error of a request that was cancelled for its slowness.
func (a *answer) why(err error) error {
	if cause := context.Cause(a.ctx); cause == errSilent || cause == errSlow {
		return cause
	}
	return err
}

// patience is how long to bear silence while there is another way. Half of
// the caller's time is left for that way.
func (c *Client) patience(ctx context.Context) time.Duration {
	if end, ok := ctx.Deadline(); ok {
		return min(c.wait, time.Until(end)/2)
	}
	return c.wait
}

// ask sends the request on one route and waits for the headers.
func (c *Client) ask(ctx context.Context, r route, j *job, last bool) (*answer, error) {
	a := &answer{route: r}
	a.ctx, a.cancel = context.WithCancelCause(ctx)
	if j.limit > 0 {
		a.limit = time.AfterFunc(j.limit, func() { a.cancel(errSlow) })
	}
	req, err := http.NewRequestWithContext(a.ctx, http.MethodGet, j.url, nil)
	if err != nil {
		a.close()
		return nil, err
	}
	for k, v := range j.header {
		req.Header[k] = v
	}
	req.Header.Set("User-Agent", c.userAgent)
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "*/*")
	}
	if !last {
		t := time.AfterFunc(c.patience(ctx), func() { a.cancel(errSilent) })
		defer t.Stop()
	}
	resp, err := r.http.Do(req)
	if err != nil {
		err = a.why(err)
		a.close()
		return nil, err
	}
	a.resp = resp
	if resp.StatusCode != http.StatusNotModified && (resp.StatusCode < 200 || resp.StatusCode > 299) {
		a.close()
		return nil, &StatusError{Code: resp.StatusCode, Header: resp.Header}
	}
	return a, nil
}

// body reads a file and moves to the next route when the one it is on fails,
// even half way: there it skips what was read already.
type body struct {
	c    *Client
	ctx  context.Context
	job  *job
	a    *answer
	left []route // not tried yet
	lost []failure
	got  int64     // handed to the reader
	sum  hash.Hash // of it, while there is another route
	at   int64     // read on the route in use
	size int64     // of the file as that route says, -1 when unknown
	held error     // came together with data
	err  error
}

type failure struct {
	spare     bool
	err       error
	got, size int64
}

func (c *Client) start(ctx context.Context, j *job) (*body, error) {
	if err := ValidateURL(j.url); err != nil {
		return nil, err
	}
	b := &body{c: c, ctx: ctx, job: j, left: c.routes(j)}
	if len(b.left) > 1 {
		b.sum = sha256.New()
	}
	if err := b.next(); err != nil {
		return nil, err
	}
	return b, nil
}

// next opens the file on the next route that works.
func (b *body) next() error {
	started := b.a != nil
	for {
		r := b.left[0]
		b.left = b.left[1:]
		b.at, b.size, b.held = 0, -1, nil
		a, err := b.c.ask(b.ctx, r, b.job, len(b.left) == 0)
		if err == nil {
			b.a, b.size = a, a.resp.ContentLength
			if started {
				err = b.catchUp()
			}
			if err == nil {
				if len(b.lost) > 0 {
					b.c.learn(b.job.host(), r)
				}
				return nil
			}
			a.close()
		}
		if err := b.fail(r, err); err != nil {
			return err
		}
	}
}

// catchUp skips what the route before gave, when it is the same file.
func (b *body) catchUp() error {
	if b.a.resp.StatusCode == http.StatusNotModified {
		return errChanged
	}
	h := sha256.New()
	buf := make([]byte, 32<<10)
	for left := b.got; left > 0; {
		n, err := b.pull(buf[:min(left, int64(len(buf)))])
		h.Write(buf[:n])
		left -= int64(n)
		if left > 0 && err == io.EOF {
			return errChanged
		}
		if left > 0 && err != nil {
			return err
		}
		if left == 0 {
			b.held = err
		}
	}
	if b.got > 0 && string(h.Sum(nil)) != string(b.sum.Sum(nil)) {
		return errChanged
	}
	return nil
}

// fail notes why a route did not work; nil means there is another to try.
func (b *body) fail(r route, err error) error {
	f := failure{spare: r.spare, err: err, got: b.at, size: b.size}
	b.lost = append(b.lost, f)
	r.http.CloseIdleConnections() // the next download must not get a stuck one
	if len(b.left) == 0 || b.ctx.Err() != nil || !b.elsewhere(err) {
		return b.why()
	}
	if b.c.spare.Log != nil {
		b.c.spare.Log.Info("download takes another way", "host", b.job.host(), "proxy", b.left[0].spare, "err", f.text())
	}
	return nil
}

// elsewhere tells whether a failure may be the fault of the way, not of the
// site or of the link.
func (b *body) elsewhere(err error) bool {
	var no refused
	if errors.As(err, &no) {
		return false
	}
	var se *StatusError
	if errors.As(err, &se) {
		// Closed for the country of this server. A limit on requests is not
		// to be got around, and a token refused here is refused there.
		return (se.Code == http.StatusForbidden || se.Code == http.StatusUnavailableForLegalReasons) &&
			se.Header.Get("Retry-After") == "" && se.Header.Get("X-RateLimit-Remaining") != "0" && b.job.header.Get("Authorization") == ""
	}
	return true
}

// why puts the failures of all routes into one error.
func (b *body) why() error {
	last := b.lost[len(b.lost)-1]
	var se *StatusError
	if len(b.lost) == 1 || errors.As(last.err, &se) && !b.elsewhere(last.err) {
		return last.friendly() // the site itself answered, the way is not to blame
	}
	return &allFailed{b.lost}
}

// allFailed: neither route worked.
type allFailed struct{ lost []failure }

func (e *allFailed) Error() string {
	var out []string
	for _, f := range e.lost {
		out = append(out, f.text())
	}
	return strings.Join(out, "; ")
}

func (e *allFailed) Unwrap() []error {
	var out []error
	for _, f := range e.lost {
		out = append(out, f.err)
	}
	return out
}

// text is the failure with the way it happened on.
func (f failure) text() string {
	var perr *netproxy.Error
	switch {
	case errors.As(f.err, &perr):
		return f.friendly().Error() // names the proxy itself
	case f.spare:
		return "через прокси: " + f.friendly().Error()
	}
	return "напрямую: " + f.friendly().Error()
}

func (f failure) friendly() error {
	size := "скачалось " + bytesText(f.got)
	if f.size > 0 {
		size += " из " + bytesText(f.size)
	}
	switch {
	case f.got == 0 && (f.err == errSilent || f.err == errSlow):
		return errNoAnswer
	case f.err == errSilent:
		return fmt.Errorf("загрузка оборвалась: %s, дальше сервер молчал", size)
	case f.err == errSlow || f.got > 0 && errors.Is(f.err, context.DeadlineExceeded):
		return fmt.Errorf("загрузка не закончилась вовремя: %s", size)
	}
	return friendly(f.err)
}

func bytesText(n int64) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d Б", n)
	case n < 1<<20:
		return fmt.Sprintf("%d КБ", n>>10)
	}
	return fmt.Sprintf("%d МБ", n>>20)
}

// pull reads from the route in use and gives up on it when it is silent.
func (b *body) pull(p []byte) (int, error) {
	if b.held != nil {
		return 0, b.held
	}
	a, d := b.a, b.c.waitLast
	if len(b.left) > 0 {
		d = b.c.patience(b.ctx)
	}
	t := time.AfterFunc(d, func() { a.cancel(errSilent) })
	n, err := a.resp.Body.Read(p)
	t.Stop()
	b.at += int64(n)
	if err != nil && err != io.EOF {
		err = a.why(err)
	}
	return n, err
}

func (b *body) Read(p []byte) (int, error) {
	for b.err == nil {
		n, err := b.pull(p)
		if n > 0 {
			b.got += int64(n)
			if b.sum != nil && len(b.left) > 0 {
				b.sum.Write(p[:n])
			}
			b.held = err
			return n, nil
		}
		switch err {
		case nil:
			return 0, nil
		case io.EOF:
			b.err = err
		default:
			b.a.close()
			if err = b.fail(b.a.route, err); err == nil {
				err = b.next()
			}
			b.err = err
		}
	}
	return 0, b.err
}

func (b *body) Close() error {
	b.a.close()
	if b.err == nil {
		b.err = errors.New("fetch: read after close")
	}
	return nil
}
