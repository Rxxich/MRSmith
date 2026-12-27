package agent

import (
	"bytes"
	"context"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"mrsmith/internal/nodeproto"
)

const (
	xrayWindow  = 5 * time.Minute
	xrayPoll    = 2 * time.Second
	maxConnKeys = 20000
	maxDestKeys = 50000
	maxWindows  = 72 // six hours while the panel is away
	// Rows of the finished windows kept for the panel: about 20 MB of memory
	// and a report of 7 MB (the panel takes none over 32 MB).
	maxReadyRows = 100_000
	maxErrLines  = 200
	maxLineBytes = 16 << 10
)

// xrayLine is one parsed line of the access log.
type xrayLine struct {
	IP       string
	Accepted bool
	Host     string
	Port     int
	Out      string // the tag of the outbound
	User     string
	UDP      bool
}

// destKey is what connections of one window are counted by.
type destKey struct {
	User, IP, Host, Out string
	Port                int
}

func cutPort(s string) string {
	if strings.HasPrefix(s, "[") {
		if i := strings.IndexByte(s, ']'); i > 0 {
			return s[1:i]
		}
		return strings.Trim(s, "[]")
	}
	if i := strings.LastIndexByte(s, ':'); i > 0 && strings.Count(s, ":") == 1 {
		return s[:i]
	}
	return s
}

// portOf is the port of "host:443" or "[::1]:443", or 0.
func portOf(s string) int {
	i := strings.LastIndexByte(s, ':')
	if i < 0 || strings.Count(s, ":") > 1 && !strings.HasPrefix(s, "[") {
		return 0
	}
	n, err := strconv.ParseUint(s[i+1:], 10, 16)
	if err != nil {
		return 0
	}
	return int(n)
}

// outTag reads the outbound from "[IN >> OUT]", "[IN -> OUT]" or "[OUT]".
func outTag(line string) string {
	i := strings.Index(line, " [")
	if i < 0 {
		return ""
	}
	in, _, ok := strings.Cut(line[i+2:], "]")
	f := strings.Fields(in)
	if !ok || len(f) == 0 {
		return ""
	}
	if t := f[len(f)-1]; len(t) <= 40 {
		return t
	}
	return ""
}

func stripNet(s string) string {
	s = strings.TrimPrefix(s, "tcp:")
	return strings.TrimPrefix(s, "udp:")
}

// parseXray reads "2026/12/16 10:00:01.1 from 1.2.3.4:5555 accepted tcp:x.com:443 [IN >> OUT] email: 101",
// the same way the remnanode-tools log viewer does.
func parseXray(line string) (xrayLine, bool) {
	f := strings.Fields(line)
	if len(f) < 5 || f[2] != "from" {
		return xrayLine{}, false
	}
	var l xrayLine
	ip := cutPort(stripNet(f[3]))
	if a, err := netip.ParseAddr(ip); err == nil {
		ip = a.Unmap().String()
	} else {
		return xrayLine{}, false
	}
	l.IP = ip
	switch f[4] {
	case "accepted":
		l.Accepted = true
	case "rejected":
		return l, true
	default:
		return xrayLine{}, false
	}
	if len(f) > 5 {
		l.UDP = strings.HasPrefix(f[5], "udp:")
		to := stripNet(f[5])
		host := cutPort(to)
		l.Port = portOf(to)
		if a, err := netip.ParseAddr(host); err == nil {
			host = a.Unmap().String()
		}
		l.Host = strings.ToLower(host)
	}
	// The tags stand after the destination; an IPv6 one has brackets too.
	if len(f) > 6 && strings.HasPrefix(f[6], "[") {
		l.Out = outTag(" " + strings.Join(f[6:], " "))
	}
	if i := strings.Index(line, " email: "); i >= 0 {
		l.User = strings.TrimSpace(line[i+8:])
		if len(l.User) > 100 {
			l.User = l.User[:100]
		}
	}
	return l, l.Host != ""
}

// connSum: how many connections, and when the last one came.
type connSum struct {
	n  int
	at time.Time
}

func (c connSum) more(at time.Time) connSum { return connSum{c.n + 1, at} }

// destSum is the same in half the room: there are many more of them. s is
// the second of the window.
type destSum struct{ n, s int32 }

// xrayWindowAcc gathers one window.
type xrayWindowAcc struct {
	from    time.Time
	text    map[string]string     // each name once, apart from its log line
	conns   map[[2]string]connSum // user, ip
	dests   map[destKey]destSum
	rejects map[string]connSum
	dropped int
}

func newWindow(from time.Time) *xrayWindowAcc {
	return &xrayWindowAcc{from: from, text: map[string]string{}, conns: map[[2]string]connSum{}, dests: map[destKey]destSum{}, rejects: map[string]connSum{}}
}

// own returns the text without the log line it was cut from: a map key would
// keep the whole line in memory.
func (w *xrayWindowAcc) own(s string) string {
	if v, ok := w.text[s]; ok {
		return v
	}
	v := strings.Clone(s)
	w.text[v] = v
	return v
}

func (w *xrayWindowAcc) add(l xrayLine, at time.Time) {
	if !l.Accepted {
		if c, ok := w.rejects[l.IP]; ok || len(w.rejects) < maxConnKeys {
			w.rejects[w.own(l.IP)] = c.more(at)
		} else {
			w.dropped++
		}
		return
	}
	ck, dk := [2]string{l.User, l.IP}, destKey{User: l.User, IP: l.IP, Host: l.Host, Out: l.Out, Port: l.Port}
	if c, ok := w.conns[ck]; ok {
		w.conns[ck] = c.more(at)
	} else if len(w.conns) < maxConnKeys {
		w.conns[[2]string{w.own(l.User), w.own(l.IP)}] = c.more(at)
	} else {
		w.dropped++
	}
	sec := int32(nodeproto.SecOf(w.from, at))
	if d, ok := w.dests[dk]; ok {
		w.dests[dk] = destSum{d.n + 1, sec}
	} else if len(w.dests) < maxDestKeys {
		w.dests[destKey{User: w.own(l.User), IP: w.own(l.IP), Host: w.own(l.Host), Out: w.own(l.Out), Port: l.Port}] = destSum{1, sec}
	} else {
		w.dropped++
	}
}

func (w *xrayWindowAcc) empty() bool {
	return len(w.conns) == 0 && len(w.rejects) == 0 && w.dropped == 0
}

func (w *xrayWindowAcc) done() nodeproto.XrayWindow {
	out := nodeproto.XrayWindow{From: w.from.UTC(), Dropped: w.dropped}
	for k, c := range w.conns {
		out.Conns = append(out.Conns, nodeproto.XrayConn{User: k[0], IP: k[1], N: c.n, S: nodeproto.SecOf(w.from, c.at)})
	}
	for k, d := range w.dests {
		out.Dests = append(out.Dests, nodeproto.XrayDest{User: k.User, IP: k.IP, Host: k.Host, Port: k.Port, Out: k.Out, N: int(d.n), S: int(d.s)})
	}
	for ip, c := range w.rejects {
		out.Rejects = append(out.Rejects, nodeproto.XrayConn{IP: ip, N: c.n, S: nodeproto.SecOf(w.from, c.at)})
	}
	sort.Slice(out.Conns, func(i, j int) bool { return out.Conns[i].N > out.Conns[j].N })
	sort.Slice(out.Dests, func(i, j int) bool { return out.Dests[i].N > out.Dests[j].N })
	return out
}

// tailer follows a log file that logrotate may truncate (copytruncate) or
// replace. It starts at the end: old lines are not counted.
type tailer struct {
	path string
	f    *os.File
	fi   os.FileInfo
	off  int64
	buf  []byte
	have int  // bytes of a line not finished yet, at the start of buf
	skip bool // inside a line too long to keep
}

func (t *tailer) open(fromStart bool) error {
	f, err := os.Open(t.path)
	if err != nil {
		return err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	if t.f != nil {
		t.f.Close()
	}
	t.f, t.fi, t.have, t.skip = f, fi, 0, false
	t.off = 0
	if !fromStart {
		t.off = fi.Size()
	}
	return nil
}

func (t *tailer) close() {
	if t.f != nil {
		t.f.Close()
		t.f = nil
	}
}

// poll calls fn for each new complete line.
func (t *tailer) poll(fn func(string)) {
	if t.f == nil {
		if err := t.open(false); err != nil {
			return
		}
	}
	if fi, err := os.Stat(t.path); err == nil && !os.SameFile(fi, t.fi) {
		// Replaced by logrotate: finish the old file, then take the new one from its start.
		t.read(fn)
		if t.open(true) != nil {
			return
		}
	}
	if fi, err := t.f.Stat(); err == nil && fi.Size() < t.off {
		// Truncated (copytruncate): start over.
		t.off, t.have, t.skip = 0, 0, false
	}
	t.read(fn)
}

func (t *tailer) read(fn func(string)) {
	if t.buf == nil {
		t.buf = make([]byte, 4*maxLineBytes)
	}
	for {
		room := t.buf[t.have:]
		n, err := t.f.ReadAt(room, t.off)
		if n > 0 {
			t.off += int64(n)
			data := t.buf[:t.have+n]
			for {
				i := bytes.IndexByte(data, '\n')
				if i < 0 {
					break
				}
				if !t.skip {
					fn(string(bytes.TrimRight(data[:i], "\r")))
				}
				t.skip = false
				data = data[i+1:]
			}
			if len(data) > maxLineBytes {
				data, t.skip = nil, true // an endless line: drop it to its end
			}
			t.have = copy(t.buf, data)
		}
		if err != nil || n < len(room) {
			if err != nil && err != io.EOF {
				t.f.Close()
				t.f = nil
			}
			return
		}
	}
}

// xrayLogs follows the access and error logs of Xray.
type xrayLogs struct {
	access, errs *tailer
	now          func() time.Time
	// visit hears of every line understood (nil: nobody listens).
	visit func(l xrayLine, at time.Time)
	// pace says how long to wait before the next look (nil: xrayPoll).
	pace func() time.Duration

	mu      sync.Mutex
	cur     *xrayWindowAcc
	ready   []nodeproto.XrayWindow
	errLine []nodeproto.LogLine
}

// xrayLogDir finds the Xray logs: agent.yaml, or the remnanode layout.
func (a *Agent) xrayLogDir() string {
	if a.cfg.XrayLogDir != "" {
		return a.cfg.XrayLogDir
	}
	return "/var/log/" + remnanodeBase()
}

func (a *Agent) xrayStatus() *nodeproto.XrayStatus {
	dir := a.xrayLogDir()
	st := &nodeproto.XrayStatus{}
	if exists(filepath.Join(rootDir, dir, "access.log")) {
		st.AccessLog = filepath.ToSlash(filepath.Join(dir, "access.log"))
	} else {
		st.Note = "нет " + dir + "/access.log: включите в Xray access-лог в этот файл"
	}
	if exists(filepath.Join(rootDir, dir, "error.log")) {
		st.ErrorLog = filepath.ToSlash(filepath.Join(dir, "error.log"))
	}
	if st.AccessLog != "" || st.ErrorLog != "" {
		a.logsDisk(dir, st)
	}
	return st
}

// lineTime is when Xray wrote a line that was read now. Its clock may run in
// another time zone (that of the container), so the hour is not looked at,
// and the quarter of it neither: there are zones of 45 minutes.
func lineTime(s string, now time.Time) time.Time {
	const quarter = 15 * time.Minute
	_, rest, _ := strings.Cut(s, " ")
	clock, _, _ := strings.Cut(rest, " ")
	at, err := time.Parse("15:04:05.999999999", clock)
	if err != nil {
		return now
	}
	ago := (now.Sub(now.Truncate(quarter)) - at.Sub(at.Truncate(quarter)) + quarter) % quarter
	if ago > time.Minute { // not just written, or the clocks differ
		return now
	}
	return now.Add(-ago)
}

func (x *xrayLogs) line(s string) {
	l, ok := parseXray(s)
	if !ok {
		return
	}
	now := x.now()
	if x.visit != nil {
		x.visit(l, lineTime(s, now))
	}
	from := now.Truncate(xrayWindow)
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cur == nil || !x.cur.from.Equal(from) {
		x.closeLocked()
		x.cur = newWindow(from)
	}
	x.cur.add(l, now)
}

func (x *xrayLogs) closeLocked() {
	if x.cur != nil && !x.cur.empty() {
		x.ready = trimWindows(append(x.ready, x.cur.done()))
	}
	x.cur = nil
}

// trimWindows bounds what waits for the panel. Where the clients went is the
// long part: the oldest windows lose that first, then they go altogether.
func trimWindows(list []nodeproto.XrayWindow) []nodeproto.XrayWindow {
	rows := 0
	for _, w := range list {
		rows += len(w.Conns) + len(w.Dests) + len(w.Rejects)
	}
	for i := range list {
		if w := &list[i]; rows > maxReadyRows && len(w.Dests) > 0 {
			rows -= len(w.Dests)
			for _, d := range w.Dests {
				w.Dropped += d.N
			}
			w.Dests = nil
		}
	}
	over := max(0, len(list)-maxWindows)
	for _, w := range list[:over] {
		rows -= len(w.Conns) + len(w.Rejects)
	}
	for ; rows > maxReadyRows && over < len(list); over++ {
		rows -= len(list[over].Conns) + len(list[over].Rejects)
	}
	if over == 0 {
		return list
	}
	return slices.Clone(list[over:]) // a mere reslice would keep the rest in memory
}

func (x *xrayLogs) errorLine(s string) {
	level := ""
	switch {
	case strings.Contains(s, "[Error]"):
		level = "error"
	case strings.Contains(s, "[Warning]"):
		level = "warning"
	default:
		return
	}
	if len(s) > 1000 {
		s = s[:1000]
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if len(x.errLine) < maxErrLines {
		x.errLine = append(x.errLine, nodeproto.LogLine{At: x.now().UTC(), Level: level, Text: s})
	}
}

// take hands out finished windows and error lines for a sync; the caller
// gives them back with putBack when the sync fails.
func (x *xrayLogs) take() ([]nodeproto.XrayWindow, []nodeproto.LogLine) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cur != nil && x.now().Sub(x.cur.from) >= xrayWindow {
		x.closeLocked()
	}
	w, e := x.ready, x.errLine
	x.ready, x.errLine = nil, nil
	return w, e
}

func (x *xrayLogs) putBack(w []nodeproto.XrayWindow, e []nodeproto.LogLine) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.ready = trimWindows(append(w, x.ready...))
	if len(x.errLine) < maxErrLines {
		x.errLine = append(e, x.errLine...)
		if len(x.errLine) > maxErrLines {
			x.errLine = x.errLine[:maxErrLines]
		}
	}
}

// run follows the logs until ctx ends. The files may appear later.
func (x *xrayLogs) run(ctx context.Context) {
	for {
		wait := xrayPoll
		if x.pace != nil {
			wait = x.pace()
		}
		x.access.poll(x.line)
		if x.errs != nil {
			x.errs.poll(x.errorLine)
		}
		select {
		case <-ctx.Done():
			x.access.close()
			if x.errs != nil {
				x.errs.close()
			}
			return
		case <-time.After(wait):
		}
	}
}
