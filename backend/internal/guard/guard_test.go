package guard

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mrsmith/internal/fetch"
	"mrsmith/internal/nodeproto"
	"mrsmith/internal/store"
)

func TestParse(t *testing.T) {
	in := `# comment
1.2.3.0/24 ; SBL123
1.2.3.4
5.6.7.8,AS123,Some Org
10.0.0.0/8
192.168.1.1
100.64.1.1
3.0.0.0/4
{"cidr":"9.9.9.0/24","sblid":"SBL1"}
2001:db8::/32
fe80::1
2a00:1450::/19
2a00:1450::/16
not an ip
8.8.8.8/32
`
	v4, v6 := Parse(strings.NewReader(in))
	want4 := []string{"1.2.3.0/24", "5.6.7.8", "8.8.8.8", "9.9.9.0/24"}
	if !slices.Equal(v4, want4) {
		t.Fatalf("v4: %v", v4)
	}
	if !slices.Equal(v6, []string{"2001:db8::/32", "2a00::/19"}) && !slices.Equal(v6, []string{"2001:db8::/32", "2a00:1450::/19"}) {
		// 2a00:1450::/19 is masked to 2a00::/19
		t.Fatalf("v6: %v", v6)
	}
}

func newService(t *testing.T) *Service {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f := fetch.New(10*time.Second, 1<<20, true, nil, "test")
	s, err := New(db, f, t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSettingsAndSpec(t *testing.T) {
	s := newService(t)
	st := s.Settings()
	if st.BanTime != "1d" || st.SSHRate != 10 || !slices.Contains(st.Features, nodeproto.FeatBL) || slices.Contains(st.Features, nodeproto.FeatConn) {
		t.Fatalf("defaults: %+v", st)
	}
	bad := st
	bad.BanTime = "forever"
	if _, err := s.Save(bad, nil); err == nil {
		t.Fatal("bad ban time accepted")
	}
	bad = st
	bad.Whitelist = []string{"1.2.3.4, nonsense"}
	if _, err := s.Save(bad, nil); err == nil {
		t.Fatal("bad whitelist accepted")
	}
	st.Whitelist = []string{"203.0.113.10\n198.51.100.0/24", "203.0.113.10"}
	st.Local = []string{"45.0.0.0/24", "10.1.1.1"}
	st.Features = append(st.Features, nodeproto.FeatConn, "bogus")
	got, err := s.Save(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.Whitelist, ",") != "203.0.113.10,198.51.100.0/24" || slices.Contains(got.Features, "bogus") {
		t.Fatalf("saved: %+v", got)
	}
	// the local list keeps public networks only
	b, err := s.Body(LocalID)
	if err != nil || strings.Join(b.V4, ",") != "45.0.0.0/24" {
		t.Fatalf("local: %+v %v", b, err)
	}
	sp, err := s.Spec()
	if err != nil || !sp.Enabled || sp.ConnLimit != 1000 || len(sp.Lists) != 1 || sp.Lists[0].ID != LocalID || sp.Version == "" {
		t.Fatalf("spec: %+v %v", sp, err)
	}
	v1 := sp.Version
	st.BanTime = "7d"
	s.Save(st, nil)
	if sp, _ := s.Spec(); sp.Version == v1 {
		t.Fatal("version did not change with the settings")
	}
}

func TestListsAndDownloads(t *testing.T) {
	var body atomic.Value
	body.Store("1.1.1.0/24\n2.2.2.2\n")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, body.Load().(string))
	}))
	defer srv.Close()
	s := newService(t)

	lists, _ := s.Lists()
	if len(lists) != len(presets) || !lists[0].Builtin || lists[0].ID != "gov" {
		t.Fatalf("presets: %+v", lists)
	}
	st := s.Settings()
	st.BanTime = "7d"
	if _, err := s.Save(st, []ListInput{{ID: "gov"}, {ID: "mine", Name: "Мой", URLs: []string{"http://example.com/x"}, Enabled: true}}); err == nil {
		t.Fatal("http list accepted")
	}
	if l, _ := s.Lists(); !l[0].Enabled || s.Settings().BanTime != "1d" {
		t.Fatal("half of a wrong form was saved")
	}
	for _, id := range []string{"local", "cyberok", "два"} {
		if _, err := s.Save(st, []ListInput{{ID: id, Name: "x", URLs: []string{"https://example.com/x"}}}); err == nil {
			t.Fatalf("a list %q was accepted", id)
		}
	}
	mineIn := ListInput{ID: "Mine", Name: "Мой", URLs: []string{"https://example.com/x"}, Enabled: true}
	if _, err := s.Save(st, []ListInput{{ID: "gov"}, mineIn}); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.Lists(); len(l) != len(presets)+1 || l[0].Enabled || !l[1].Enabled || l[len(l)-1].ID != "mine" || l[len(l)-1].Group != GroupOwn {
		t.Fatalf("saved lists: %+v", l)
	}
	if _, err := s.Save(st, []ListInput{mineIn, mineIn}); err == nil {
		t.Fatal("two lists under one name")
	}
	if _, err := s.Save(st, []ListInput{}); err != nil {
		t.Fatal(err)
	}
	if l, _ := s.Lists(); len(l) != len(presets) || l[0].Enabled {
		t.Fatalf("own list stays, or a preset was touched: %+v", l)
	}

	// Presets off, one list of ours on the test server (saved directly: tests have no https).
	all, _ := s.Lists()
	for i := range all {
		all[i].Enabled = false
	}
	all = append(all, List{ID: "mine", Name: "Мой", Group: GroupOwn, URLs: []string{srv.URL}, Enabled: true})
	s.saveLists(all)
	s.UpdateDue(context.Background(), true)
	all, _ = s.Lists()
	mine := all[len(all)-1]
	if mine.Status != "ok" || mine.V4 != 2 || mine.Version == "" {
		t.Fatalf("downloaded: %+v", mine)
	}
	if b, err := s.Body("mine"); err != nil || len(b.V4) != 2 {
		t.Fatalf("body: %+v %v", b, err)
	}
	sp, _ := s.Spec()
	if len(sp.Lists) != 1 || sp.Lists[0].ID != "mine" {
		t.Fatalf("spec lists: %+v", sp.Lists)
	}

	// a list that shrinks to a tenth keeps the old addresses
	var many strings.Builder
	for i := 1; i <= 100; i++ {
		many.WriteString("5.5.5." + itoa(i) + "\n")
	}
	body.Store(many.String())
	s.UpdateDue(context.Background(), true)
	body.Store("7.7.7.7\n")
	s.UpdateDue(context.Background(), true)
	all, _ = s.Lists()
	mine = all[len(all)-1]
	if mine.Status != "fail" || mine.V4 != 100 || !strings.Contains(mine.Error, "сократился") {
		t.Fatalf("shrunk: %+v", mine)
	}
	if _, err := s.Save(st, []ListInput{}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Body("mine"); err == nil {
		t.Fatal("deleted list still served")
	}
}

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return itoa(i/10) + string(rune('0'+i%10))
}

// An agent that does not know a feature gets the profile without it, under
// a version of its own; the saved settings stay.
func TestSpecForOldAgent(t *testing.T) {
	s := newService(t)
	full, err := s.Spec()
	if err != nil {
		t.Fatal(err)
	}
	old, err := s.Spec(nodeproto.FeatFlood)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(full.Features, nodeproto.FeatFlood) || slices.Contains(old.Features, nodeproto.FeatFlood) || len(old.Features) != len(full.Features)-1 {
		t.Fatalf("full %v, old %v", full.Features, old.Features)
	}
	if full.Version == old.Version || !slices.Contains(s.Settings().Features, nodeproto.FeatFlood) {
		t.Fatalf("versions %s and %s, settings %v", full.Version, old.Version, s.Settings().Features)
	}
}

func TestPasses(t *testing.T) {
	st := Settings{Exclude: []string{"1.2.3.4", "2001:db8::/32"}, Whitelist: []string{"10.0.0.0/8"}}
	for ip, want := range map[string]bool{"1.2.3.4": true, "::ffff:1.2.3.4": true, "1.2.3.5": false, "2001:db8::7": true, "10.9.9.9": true, "nope": false, "": false} {
		if st.Passes(ip) != want {
			t.Errorf("%q: want %v", ip, want)
		}
	}
}

// Other links make another list: how long the former one was does not matter.
func TestOtherLinks(t *testing.T) {
	hold, held := make(chan struct{}), make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow":
			held <- struct{}{}
			<-hold
			io.WriteString(w, "9.9.9.9\n")
		case "/small":
			io.WriteString(w, "7.7.7.7\n")
		default:
			for i := 1; i <= 100; i++ {
				io.WriteString(w, "5.5.5."+itoa(i)+"\n")
			}
		}
	}))
	defer srv.Close()
	s := newService(t)
	// Tests have no https, the form wants it: the links are set on both sides.
	point := func(path string) {
		t.Helper()
		all, err := s.Lists()
		if err != nil {
			t.Fatal(err)
		}
		in := []ListInput{{ID: "mine", Name: "Мой", URLs: []string{"https://example.com" + path}, Enabled: true}}
		for _, p := range presets {
			in = append(in, ListInput{ID: p.ID})
		}
		next, err := applyLists(all, in)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Save(s.Settings(), in); err != nil {
			t.Fatal(err)
		}
		next[len(next)-1].URLs = []string{srv.URL + path}
		if err := s.saveLists(next); err != nil {
			t.Fatal(err)
		}
	}
	mine := func() List {
		all, _ := s.Lists()
		return all[len(all)-1]
	}
	point("/big")
	s.UpdateDue(context.Background(), false)
	if m := mine(); m.Status != "ok" || m.V4 != 100 {
		t.Fatalf("first links: %+v", m)
	}
	point("/small")
	if m := mine(); m.Status != "" || m.V4 != 0 || m.Version != "" {
		t.Fatalf("the former addresses are still there: %+v", m)
	}
	if _, err := s.Body("mine"); err == nil {
		t.Fatal("the former addresses are still served")
	}
	s.UpdateDue(context.Background(), false)
	if b, err := s.Body("mine"); mine().Status != "ok" || err != nil || !slices.Equal(b.V4, []string{"7.7.7.7"}) {
		t.Fatalf("other links: %+v %+v %v", mine(), b, err)
	}

	// Links that change during a download: what it brings is of the old ones.
	point("/slow")
	done := make(chan struct{})
	go func() { s.UpdateDue(context.Background(), false); close(done) }()
	<-held
	point("/big")
	close(hold)
	<-done
	if m := mine(); m.Status != "" || m.V4 != 0 {
		t.Fatalf("a download of other links was taken: %+v", m)
	}
	select {
	case <-s.wake:
	default:
		t.Fatal("nobody asked for the new links")
	}
}

func find(t *testing.T, s *Service, id string) List {
	t.Helper()
	all, err := s.Lists()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(all, func(l List) bool { return l.ID == id })
	if i < 0 {
		t.Fatalf("no list %q in %+v", id, all)
	}
	return all[i]
}

func TestLevels(t *testing.T) {
	big := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !big {
			io.WriteString(w, "7.7.7.7\n")
			return
		}
		for i := 1; i <= 100; i++ {
			io.WriteString(w, r.URL.Path[1:]+".5.5."+itoa(i)+"\n")
		}
	}))
	defer srv.Close()
	was := levelURLs["firehol"]
	real := was(2)
	levelURLs["firehol"] = func(level int) []string {
		return []string{srv.URL + "/5", srv.URL + "/6", srv.URL + "/7"}[:level]
	}
	defer func() { levelURLs["firehol"] = was }()
	if len(real) != 2 || !strings.HasSuffix(real[0], "level1.netset") || !strings.HasSuffix(real[1], "level2.netset") {
		t.Fatalf("a level does not take the ones before along: %v", real)
	}
	s := newService(t)
	// Saved by a panel that knew no levels.
	if _, err := s.saveBody("firehol", []string{"5.5.5.1"}, nil); err != nil {
		t.Fatal(err)
	}
	s.saveLists([]List{{ID: "firehol", Name: "FireHOL Level 1", Group: "reputation", Builtin: true, Enabled: true, Status: "ok", Version: "x", V4: 100, Updated: time.Now()}})
	if l := find(t, s, "firehol"); l.Level != 1 || l.Got != 1 || !l.Enabled || len(l.URLs) != 1 {
		t.Fatalf("from before the levels: %+v", l)
	}
	in := func(level int) []ListInput {
		out := []ListInput{{ID: "firehol", Enabled: true, Level: level}}
		for _, p := range presets {
			if p.ID != "firehol" {
				out = append(out, ListInput{ID: p.ID})
			}
		}
		return out
	}
	for _, n := range []int{4, -1} {
		if _, err := s.Save(s.Settings(), in(n)); err == nil {
			t.Fatalf("level %d accepted", n)
		}
	}
	if _, err := s.Save(s.Settings(), []ListInput{{ID: "gov", Level: 2}}); err == nil {
		t.Fatal("a list without levels took one")
	}
	if _, err := s.Save(s.Settings(), in(3)); err != nil {
		t.Fatal(err)
	}
	// The former addresses serve until the new ones are here.
	if l := find(t, s, "firehol"); l.Level != 3 || l.Got != 1 || l.V4 != 100 {
		t.Fatalf("chosen, not downloaded: %+v", l)
	}
	if _, err := s.Body("firehol"); err != nil {
		t.Fatal("the former addresses are gone before the new ones came")
	}
	s.UpdateDue(context.Background(), false)
	if l := find(t, s, "firehol"); l.Status != "ok" || l.Got != 3 || l.V4 != 300 {
		t.Fatalf("level 3: %+v", l)
	}
	// No level said: it stays.
	if _, err := s.Save(s.Settings(), in(0)); err != nil || find(t, s, "firehol").Level != 3 {
		t.Fatalf("the level went: %v", err)
	}
	// Another level may be many times shorter; the same one may not.
	big = false
	s.UpdateDue(context.Background(), true)
	if l := find(t, s, "firehol"); l.Status != "fail" || l.V4 != 300 {
		t.Fatalf("shrunk at the same level: %+v", l)
	}
	s.Save(s.Settings(), in(1))
	s.UpdateDue(context.Background(), false)
	if l := find(t, s, "firehol"); l.Status != "ok" || l.Got != 1 || l.V4 != 1 {
		t.Fatalf("back to level 1: %+v", l)
	}
}

// Own lists of the same links as later presets become them, once.
func TestAdopt(t *testing.T) {
	const raw = "https://raw.githubusercontent.com/"
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	dir := t.TempDir()
	open := func() *Service {
		t.Helper()
		s, err := New(db, fetch.New(time.Second, 1<<20, true, nil, "test"), dir, slog.New(slog.NewTextHandler(io.Discard, nil)))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	own := func(id, ip string, enabled bool, urls ...string) List {
		ver, err := s.saveBody(id, []string{ip}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return List{ID: id, Name: id, Group: GroupOwn, URLs: urls, Enabled: enabled, Status: "ok", Version: ver, V4: 1, Updated: time.Now()}
	}
	s.saveLists([]List{
		own("mine", "1.1.1.1", true, "https://example.com/x"),
		own("scan", "2.2.2.2", true, raw+"OpenFilters/internet-scanners/refs/heads/main/scanners.nft"),
		own("openfilter", "3.3.3.3", true, "https://example.com/y"),
		own("ipsum", "4.4.4.4", false, raw+"stamparm/ipsum/master/levels/3.txt"),
		own("other", "5.5.5.5", true, raw+"OpenFilters/internet-scanners/main/other.nft"),
	})
	for range 2 { // the second start changes nothing
		s = open()
		all, _ := s.Lists()
		if len(all) != len(presets)+3 {
			t.Fatalf("lists: %+v", all)
		}
		for id, want := range map[string]struct {
			ip      string
			enabled bool
			level   int
			group   string
		}{
			"mine":       {"1.1.1.1", true, 0, GroupOwn},
			"openfilter": {"2.2.2.2", true, 0, GroupReputation},
			"openfilte2": {"3.3.3.3", true, 0, GroupOwn},
			"ipsum":      {"4.4.4.4", false, 3, GroupReputation},
			"other":      {"5.5.5.5", true, 0, GroupOwn},
		} {
			l := find(t, s, id)
			b, err := s.Body(id)
			if err != nil || !slices.Equal(b.V4, []string{want.ip}) || l.Enabled != want.enabled || l.Level != want.level || l.Group != want.group || l.Version == "" {
				t.Fatalf("%s: %+v %+v %v", id, l, b, err)
			}
		}
	}
}
