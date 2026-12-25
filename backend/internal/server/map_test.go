package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maxmind/mmdbwriter"
	"github.com/maxmind/mmdbwriter/mmdbtype"

	"mrsmith/internal/ipinfo"
	"mrsmith/internal/nodeproto"
)

// cityBase puts a small city database behind the panel.
func (e *env) cityBase(places map[string][2]float64) {
	e.t.Helper()
	w, err := mmdbwriter.New(mmdbwriter.Options{DatabaseType: "DBIP-City-Lite", IncludeReservedNetworks: true, Languages: []string{"en"}})
	if err != nil {
		e.t.Fatal(err)
	}
	for cidr, at := range places {
		_, n, err := net.ParseCIDR(cidr)
		if err != nil {
			e.t.Fatal(err)
		}
		err = w.Insert(n, mmdbtype.Map{
			"country":  mmdbtype.Map{"iso_code": mmdbtype.String("DE"), "names": mmdbtype.Map{"en": mmdbtype.String("Germany")}},
			"city":     mmdbtype.Map{"names": mmdbtype.Map{"en": mmdbtype.String("City " + cidr)}},
			"location": mmdbtype.Map{"latitude": mmdbtype.Float64(at[0]), "longitude": mmdbtype.Float64(at[1])},
		})
		if err != nil {
			e.t.Fatal(err)
		}
	}
	dir := e.t.TempDir()
	f, err := os.Create(filepath.Join(dir, "city-2026-12.mmdb"))
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := w.WriteTo(f); err != nil {
		e.t.Fatal(err)
	}
	f.Close()
	ipi, err := ipinfo.New(dir, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(ipi.Close)
	e.app.ipinfo = ipi
}

// Two nodes banned an address each, and one address both: the map and the
// heat without a node keep only what the other one saw.
func TestMapWithoutNode(t *testing.T) {
	e := newEnv(t, "/")
	e.login("/")
	e.cityBase(map[string][2]float64{"5.5.5.0/24": {50, 10}, "6.6.6.0/24": {40, 20}, "7.7.7.0/24": {30, 30}})
	a, b := e.enrollNode("a"), e.enrollNode("b")
	now := time.Now().UTC()
	ban := func(ip string) nodeproto.GuardEntry {
		return nodeproto.GuardEntry{Kind: nodeproto.GuardBan, IP: ip, First: now.Add(-time.Minute), Until: now.Add(time.Hour)}
	}
	e.agentDo(nodeproto.PathSync, a.Token, nodeproto.SyncRequest{Guard: &nodeproto.GuardReport{Full: true, Entries: []nodeproto.GuardEntry{ban("5.5.5.5"), ban("7.7.7.7")}}})
	e.agentDo(nodeproto.PathSync, b.Token, nodeproto.SyncRequest{Guard: &nodeproto.GuardReport{Full: true, Entries: []nodeproto.GuardEntry{ban("6.6.6.6"), ban("7.7.7.7")}}})

	type spot struct {
		Top string `json:"top"`
		N   int    `json:"n"`
		// in the heat a number, on the map a list
		Nodes json.RawMessage `json:"nodes"`
	}
	for _, c := range []struct {
		without string
		tops    map[string]bool
		total   int
	}{
		{"", map[string]bool{"5.5.5.5": true, "6.6.6.6": true, "7.7.7.7": true}, 4},
		{a.NodeID, map[string]bool{"6.6.6.6": true, "7.7.7.7": true}, 2},
		{b.NodeID, map[string]bool{"5.5.5.5": true, "7.7.7.7": true}, 2},
		{a.NodeID + "," + b.NodeID, map[string]bool{}, 0},
	} {
		same := func(what string, list []spot) {
			t.Helper()
			if len(list) != len(c.tops) {
				t.Fatalf("%s without %q: %d places, want %d", what, c.without, len(list), len(c.tops))
			}
			for _, p := range list {
				if !c.tops[p.Top] {
					t.Fatalf("%s without %q shows %s", what, c.without, p.Top)
				}
			}
		}
		var m struct {
			Points []spot         `json:"points"`
			Recent []struct{}     `json:"recent"`
			Totals map[string]int `json:"totals"`
		}
		_, body := e.do("GET", "/api/security/map?live=15&without="+c.without, nil, nil)
		if err := json.Unmarshal(body, &m); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		same("map", m.Points)
		if m.Totals[kindGuard] != c.total || len(m.Recent) != c.total {
			t.Fatalf("without %q: totals %v, %d events, want %d", c.without, m.Totals, len(m.Recent), c.total)
		}
		var h struct {
			Heat []spot `json:"heat"`
		}
		_, body = e.do("GET", "/api/security/map/heat?days=7&without="+c.without, nil, nil)
		if err := json.Unmarshal(body, &h); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		same("heat", h.Heat)
		for _, p := range h.Heat {
			want := "1"
			if c.without == "" && p.Top == "7.7.7.7" {
				want = "2"
			}
			if string(p.Nodes) != want {
				t.Fatalf("heat without %q: %s hit %s nodes, want %s", c.without, p.Top, p.Nodes, want)
			}
		}
	}

	// The journal asks for more events than the map, the map may ask for fewer.
	var j struct {
		Recent []struct{} `json:"recent"`
		Total  int        `json:"recentTotal"`
	}
	for q, want := range map[string]int{"1": 1, "3": 3, "2000": 4} {
		_, body := e.do("GET", "/api/security/map?live=15&recent="+q, nil, nil)
		if err := json.Unmarshal(body, &j); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		if len(j.Recent) != want || j.Total != 4 {
			t.Fatalf("recent=%s: %d events of %d, want %d of 4", q, len(j.Recent), j.Total, want)
		}
	}
	for _, q := range []string{"0", "-5", "2001", "many"} {
		if r, _ := e.do("GET", "/api/security/map?live=15&recent="+q, nil, nil); r.StatusCode != 400 {
			t.Fatalf("recent=%s: %d", q, r.StatusCode)
		}
	}
}
