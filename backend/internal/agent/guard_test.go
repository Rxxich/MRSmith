package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"mrsmith/internal/nodeproto"
)

// fakeNft answers like nft -j for the guard table.
type fakeNft struct {
	counters map[string]uint64
	sets     map[string]string // set name → elem JSON
	missing  bool
	calls    []string
}

func (f *fakeNft) run(_ context.Context, args ...string) ([]byte, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	if f.missing {
		return nil, errors.New("Error: No such file or directory")
	}
	if args[2] == "counters" && args[5] != "remnanode_tools" {
		return nil, errors.New("Error: No such file or directory")
	}
	if args[2] == "counters" {
		var parts []string
		for n, p := range f.counters {
			parts = append(parts, fmt.Sprintf(`{"counter":{"family":"inet","name":%q,"table":"remnanode_tools","handle":1,"packets":%d,"bytes":%d}}`, n, p, p*60))
		}
		return []byte(`{"nftables":[{"metainfo":{"version":"1.1.1"}},` + strings.Join(parts, ",") + `]}`), nil
	}
	set := args[len(args)-1]
	elems, ok := f.sets[set]
	if !ok {
		return nil, errors.New("Error: No such file or directory")
	}
	return []byte(`{"nftables":[{"metainfo":{}},{"set":{"family":"inet","name":"` + set + `","table":"remnanode_tools","type":"ipv4_addr","flags":["timeout","dynamic"],"timeout":86400,"elem":[` + elems + `]}}]}`), nil
}

func TestGuard(t *testing.T) {
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	f := &fakeNft{
		counters: map[string]uint64{"c_scan": 100, "c_synflood": 0, "c_bl_gov": 50, "c_bl_skipa": 0},
		sets: map[string]string{
			"ban4":        `{"elem":{"val":"6.6.6.6","timeout":86400,"expires":82800}}`,
			"ban6":        ``,
			"hit_gov_4":   `{"elem":{"val":"95.173.1.1","timeout":86400,"expires":86000}}, "95.173.2.2"`,
			"hit_gov_6":   ``,
			"hit_skipa_4": ``,
			"hit_skipa_6": `{"elem":{"val":"2a00::1","expires":600}}`,
		},
	}
	g := newGuard(&Config{}, func() time.Time { return now })
	g.nft = f.run
	if r := g.rates(context.Background()); r != nil {
		t.Fatalf("first read gave rates: %v", r)
	}
	if g.status.Table != "inet remnanode_tools" || strings.Join(g.status.Lists, ",") != "gov,skipa" {
		t.Fatalf("status: %+v", g.status)
	}
	now = now.Add(10 * time.Second)
	f.counters["c_scan"] = 150
	f.counters["c_bl_gov"] = 1050
	r := g.rates(context.Background())
	if r["c_scan"] != 5 || r["c_bl_gov"] != 100 || r["c_synflood"] != 0 {
		t.Fatalf("rates: %v", r)
	}

	g.poll(context.Background())
	rep := g.report()
	if rep == nil || !rep.Full || len(rep.Entries) != 4 {
		t.Fatalf("first report: %+v", rep)
	}
	byIP := map[string]nodeproto.GuardEntry{}
	for _, e := range rep.Entries {
		byIP[e.IP] = e
	}
	ban := byIP["6.6.6.6"]
	if ban.Kind != nodeproto.GuardBan || !ban.First.Equal(now.Add(-time.Hour)) || !ban.Until.Equal(now.Add(23*time.Hour)) {
		t.Fatalf("ban: %+v", ban)
	}
	if byIP["95.173.1.1"].Kind != "gov" || byIP["2a00::1"].Kind != "skipa" || !byIP["2a00::1"].First.Equal(now.Add(-(86400-600)*time.Second)) {
		t.Fatalf("hits: %+v", byIP)
	}
	if !byIP["95.173.2.2"].Until.IsZero() {
		t.Fatalf("an element without a timeout got an end: %+v", byIP["95.173.2.2"])
	}
	g.sent(rep)

	// within a minute the sets are not read again; nothing new is sent
	calls := len(f.calls)
	now = now.Add(30 * time.Second)
	g.poll(context.Background())
	if len(f.calls) != calls || g.report() != nil {
		t.Fatal("polled again too soon or resent")
	}
	// a new hit goes out alone
	now = now.Add(31 * time.Second)
	f.sets["hit_skipa_4"] = `{"elem":{"val":"1.1.1.1","timeout":86400,"expires":86399}}`
	g.poll(context.Background())
	rep = g.report()
	if rep == nil || rep.Full || len(rep.Entries) != 1 || rep.Entries[0].IP != "1.1.1.1" {
		t.Fatalf("delta: %+v", rep)
	}
	g.sent(rep)
	// half an hour later everything goes again
	now = now.Add(31 * time.Minute)
	g.poll(context.Background())
	if rep = g.report(); rep == nil || !rep.Full {
		t.Fatalf("no full report: %+v", rep)
	}

	g.sent(rep)
	// nft fails for one set: its bans are not lifted
	now = now.Add(31 * time.Minute)
	bans := f.sets["ban4"]
	delete(f.sets, "ban4")
	f.sets["hit_skipa_4"] = ""
	g.poll(context.Background())
	if rep = g.report(); rep == nil || !rep.Full || len(rep.Entries) != 4 || g.current["ban|6.6.6.6"].IP == "" || g.current["skipa|1.1.1.1"].IP != "" {
		t.Fatalf("a failed read lost bans: %+v", g.current)
	}
	f.sets["ban4"] = bans

	// no table: a note, no data
	f.missing = true
	if g.rates(context.Background()) != nil || g.status.Table != "" || g.status.Note == "" {
		t.Fatalf("missing table: %+v", g.status)
	}
	g.poll(context.Background())
	if g.report() != nil {
		t.Fatal("report without a table")
	}

	off := newGuard(&Config{GuardTable: "off"}, time.Now)
	if !off.off || off.rates(context.Background()) != nil {
		t.Fatal("guard_table: off is not off")
	}
	if checkGuardTable("inet x; drop") == nil || checkGuardTable("ip filter") != nil {
		t.Fatal("guard_table check")
	}
}
