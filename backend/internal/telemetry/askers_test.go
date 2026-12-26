package telemetry

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// Whose request it was: by the address the client came to a node from, or by
// the node that saw it go to the panel.
func TestAskers(t *testing.T) {
	s, now := open(t)
	*now = time.Date(2026, 12, 19, 12, 2, 0, 0, time.UTC)
	noon := now.Truncate(time.Hour)
	const panel = "panel.example.org"
	win := func(node string, m int, l ...nodeproto.XrayDest) {
		w := nodeproto.XrayWindow{From: noon.Add(-time.Duration(m) * time.Minute), Dests: l}
		for _, d := range l {
			w.Conns = append(w.Conns, nodeproto.XrayConn{User: d.User, IP: d.IP, N: d.N, S: d.S})
		}
		if err := s.AddXray(node, []nodeproto.XrayWindow{w}); err != nil {
			t.Fatal(err)
		}
	}
	go1 := func(user, ip, host string, n, sec int) nodeproto.XrayDest {
		return nodeproto.XrayDest{User: user, IP: ip, Host: host, N: n, S: sec}
	}
	win("a", 5, go1("1", "1.1.1.1", panel, 1, 60), go1("2", "2.2.2.2", panel, 1, 200), go1("3", "3.3.3.3", "x.com", 1, 60))
	win("a", 10, go1("4", "4.4.4.4", panel, 2, 250), go1("5", "5.5.5.5", panel, 1, 100))
	win("b", 10, go1("6", "6.6.6.6", panel, 1, 0), go1("6", "7.7.7.7", "x.com", 1, 0))
	win("b", 300, go1("8", "1.1.1.1", "x.com", 1, 5))     // another client had the address in the morning
	win("b", 310, go1("8", "8.8.4.4", "x.com", 1, 5))     // two at one address
	win("b", 320, go1("9", "8.8.4.4", "x.com", 1, 5))     //
	win("b", 5*24*60, go1("9", "9.9.4.4", "x.com", 1, 5)) // days ago
	at := func(m, sec int) time.Time {
		return noon.Add(-time.Duration(m)*time.Minute + time.Duration(sec)*time.Second)
	}
	check := func(what string) {
		t.Helper()
		for name, c := range map[string]struct {
			Asked
			want string
		}{
			"the address of a client":            {Asked{At: at(3, 0), IP: "1.1.1.1"}, "1 "},
			"two at an address":                  {Asked{At: at(3, 0), IP: "8.8.4.4"}, "8+9 "},
			"seen there days ago":                {Asked{At: at(3, 0), IP: "9.9.4.4"}, "9 "},
			"nobody's":                           {Asked{At: at(3, 0), IP: "8.8.8.8"}, " "},
			"through a node":                     {Asked{At: at(5, 61), Node: "a", Host: panel}, "1 1.1.1.1"},
			"through a node, later":              {Asked{At: at(5, 203), Node: "a", Host: panel}, "2 2.2.2.2"},
			"one of several times":               {Asked{At: at(10, 101), Node: "a", Host: panel}, "4+5 "},
			"only the window is known":           {Asked{At: at(10, 200), Node: "b", Host: panel}, "6 6.6.6.6"},
			"another host":                       {Asked{At: at(5, 61), Node: "a", Host: "other.org"}, " "},
			"when nobody of the node went there": {Asked{At: at(60, 0), Node: "a", Host: panel}, " "},
		} {
			got, err := s.Askers([]Asked{{At: at(2, 0), IP: "3.3.3.3"}, c.Asked}, []string{"a", "b"})
			if err != nil {
				t.Fatal(err)
			}
			slices.Sort(got[1].Users)
			if text := strings.Join(got[1].Users, "+") + " " + got[1].IP; text != c.want || strings.Join(got[0].Users, "") != "3" {
				t.Errorf("%s, %s: %q, want %q (%v)", what, name, text, c.want, got[0])
			}
		}
	}
	check("today")

	// The same out of the hours the windows become.
	*now = now.Add(48 * time.Hour)
	if n, err := s.Roll(context.Background()); err != nil || n == 0 {
		t.Fatal(n, err)
	}
	got, _ := s.Askers([]Asked{{At: at(5, 61), Node: "a", Host: panel}, {At: at(5, 203), Node: "a", Host: panel}, {At: at(3, 0), IP: "1.1.1.1"}}, []string{"a", "b"})
	if fmt.Sprint(got) != "[{[1] 1.1.1.1} {[2] 2.2.2.2} {[1] }]" {
		t.Errorf("two days later: %v", got)
	}
}

func TestHostOnly(t *testing.T) {
	for in, want := range map[string]string{"Panel.Example.org:8443": "panel.example.org", "panel.example.org.": "panel.example.org", "1.2.3.4:80": "1.2.3.4", "[2001:db8::1]:443": "2001:db8::1", "": ""} {
		if got := HostOnly(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
