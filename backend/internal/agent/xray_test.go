package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

func TestParseXray(t *testing.T) {
	cases := []struct {
		line string
		want xrayLine
		ok   bool
	}{
		{"2026/12/16 10:00:01.123456 from 1.2.3.4:5555 accepted tcp:www.x.com:443 [VLESS_TCP >> DIRECT] email: 101", xrayLine{IP: "1.2.3.4", Accepted: true, Host: "www.x.com", Port: 443, Out: "DIRECT", User: "101"}, true},
		{"2026/12/16 10:00:02.000001 from tcp:5.6.7.8:6000 accepted udp:8.8.8.8:53 [IN -> BLOCK] email: 102", xrayLine{IP: "5.6.7.8", Accepted: true, Host: "8.8.8.8", Port: 53, Out: "BLOCK", User: "102", UDP: true}, true},
		{"2026/12/16 10:00:03.000001 from [2a00:1640::5]:7000 accepted tcp:[2001:db8::1]:443 [IN ==> OUT] email: 103", xrayLine{IP: "2a00:1640::5", Accepted: true, Host: "2001:db8::1", Port: 443, Out: "OUT", User: "103"}, true},
		{"2026/12/16 10:00:04.000001 from [::ffff:9.9.9.9]:7000 accepted tcp:API.Telegram.org:443 [IN >> DIRECT] email: 104", xrayLine{IP: "9.9.9.9", Accepted: true, Host: "api.telegram.org", Port: 443, Out: "DIRECT", User: "104"}, true},
		{"2026/12/16 10:00:05.000001 from 4.4.4.4:1111 rejected  proxy/vless/encoding: invalid request user id", xrayLine{IP: "4.4.4.4"}, true},
		{"2026/12/16 10:00:06.000001 from 1.2.3.4:5555 accepted tcp:example.org:80 [DIRECT]", xrayLine{IP: "1.2.3.4", Accepted: true, Host: "example.org", Port: 80, Out: "DIRECT"}, true},
		{"2026/12/16 10:00:07.000001 from 1.2.3.4:5555 accepted tcp:example.org [IN >> DIRECT] email: user@mail", xrayLine{IP: "1.2.3.4", Accepted: true, Host: "example.org", Out: "DIRECT", User: "user@mail"}, true},
		{"2026/01/28 12:00:00 [Info] app/proxyman/inbound: [user1@example.com] 192.168.1.100:54321 accepted tcp:example.com:443", xrayLine{}, false},
		{"garbage", xrayLine{}, false},
	}
	for _, c := range cases {
		got, ok := parseXray(c.line)
		if ok != c.ok || got != c.want {
			t.Errorf("%s\n got %+v %v\nwant %+v %v", c.line, got, ok, c.want, c.ok)
		}
	}
}

func TestXrayTailAndWindows(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "access.log")
	os.WriteFile(path, []byte("2026/12/16 10:00:00.1 from 9.9.9.9:1 accepted tcp:old.com:443 email: 1\n"), 0o644)
	now := time.Date(2026, 12, 16, 10, 1, 0, 0, time.UTC)
	x := &xrayLogs{access: &tailer{path: path}, now: func() time.Time { return now }}
	defer x.access.close()
	x.access.poll(x.line) // starts at the end: the old line is not counted

	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	f.WriteString("2026/12/16 10:01:00.1 from 1.2.3.4:5 accepted tcp:x.com:443 [A >> B] email: 101\n")
	f.WriteString("2026/12/16 10:01:00.2 from 1.2.3.4:6 accepted tcp:x.com:443 [A >> B] email: 101\n")
	f.WriteString("2026/12/16 10:01:00.3 from 4.4.4.4:6 rejected  invalid user\n")
	f.WriteString("2026/12/16 10:01:00.4 from 5.5.5.5:7 accepted tcp:y.com:443 [A >> B] email: 10")
	f.Close()
	x.access.poll(x.line)
	if w, _ := x.take(); len(w) != 0 {
		t.Fatal("an unfinished window was handed out")
	}

	// copytruncate: the file starts over
	os.WriteFile(path, []byte("2026/12/16 10:02:00.1 from 5.5.5.5:7 accepted tcp:y.com:443 [A >> B] email: 102\n"), 0o644)
	x.access.poll(x.line)

	now = now.Add(5 * time.Minute)
	w, _ := x.take()
	if len(w) != 1 {
		t.Fatalf("windows: %+v", w)
	}
	got := map[string]int{}
	for _, c := range w[0].Conns {
		got[c.User+"@"+c.IP] = c.N
	}
	for _, d := range w[0].Dests {
		got[d.User+">"+d.Host] = d.N
		got[d.IP+">"+d.Host] = d.N
	}
	if got["101@1.2.3.4"] != 2 || got["101>x.com"] != 2 || got["1.2.3.4>x.com"] != 2 || got["102@5.5.5.5"] != 1 || got["@9.9.9.9"] != 0 || len(w[0].Rejects) != 1 {
		t.Fatalf("window: %+v", got)
	}
	// a failed sync gives them back
	x.putBack(w, nil)
	if w2, _ := x.take(); len(w2) != 1 {
		t.Fatal("put back lost the window")
	}
}

// Hours without the panel: what waits for it stays within bounds, and the
// clients of the older windows outlive the places they went to.
func TestXrayAwayIsBounded(t *testing.T) {
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	x := &xrayLogs{now: func() time.Time { return now }}
	for range 100 {
		for i := range 4000 {
			x.line(fmt.Sprintf("2026/12/16 10:00:01.1 from 9.9.%d.%d:1 accepted tcp:h%d.example:443 [A >> B] email: %d", i%20, i%250, i, i%100))
		}
		now = now.Add(5 * time.Minute)
	}
	w, _ := x.take()
	rows, dests, dropped := 0, 0, 0
	for _, v := range w {
		rows += len(v.Conns) + len(v.Dests)
		dests += len(v.Dests)
		dropped += v.Dropped
		if len(v.Conns) == 0 {
			t.Fatal("a window lost its clients")
		}
	}
	if len(w) != maxWindows || rows > maxReadyRows || dests == 0 || dropped == 0 {
		t.Fatalf("%d windows, %d rows, %d places, %d dropped", len(w), rows, dests, dropped)
	}
	if last := w[len(w)-1]; len(last.Dests) != 4000 {
		t.Fatalf("the newest window lost its places: %d", len(last.Dests))
	}
	x.putBack(w, nil)
	if w2, _ := x.take(); len(w2) != maxWindows {
		t.Fatalf("put back: %d", len(w2))
	}
	// Rows of clients alone over the limit: the oldest windows go.
	list := []nodeproto.XrayWindow{{Conns: make([]nodeproto.XrayConn, maxReadyRows)}, {Conns: make([]nodeproto.XrayConn, 5)}}
	if got := trimWindows(list); len(got) != 1 || len(got[0].Conns) != 5 {
		t.Fatalf("oldest first: %d", len(got))
	}
}

func TestTailerLongLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.log")
	os.WriteFile(path, nil, 0o644)
	tl := &tailer{path: path}
	defer tl.close()
	var got []string
	keep := func(s string) { got = append(got, s) }
	tl.poll(keep)
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	defer f.Close()
	f.WriteString("one\r\ntw")
	tl.poll(keep)
	f.WriteString("o\n" + strings.Repeat("x", 10*maxLineBytes))
	tl.poll(keep)
	f.WriteString("still the long one\nthree\n" + strings.Repeat("y\n", 5*maxLineBytes))
	tl.poll(keep)
	if len(got) != 3+5*maxLineBytes || strings.Join(got[:4], ",") != "one,two,three,y" {
		t.Fatalf("%d lines, first %.80q", len(got), got[:min(4, len(got))])
	}
}
