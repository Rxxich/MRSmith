package ipinfo

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maxmind/mmdbwriter"
	"github.com/maxmind/mmdbwriter/mmdbtype"

	"mrsmith/internal/fetch"
)

// buildDB writes a small database of the given type and gzips it, the way
// DB-IP publishes them.
func buildDB(t *testing.T, typ string, recs map[string]mmdbtype.Map) []byte {
	t.Helper()
	w, err := mmdbwriter.New(mmdbwriter.Options{DatabaseType: typ, IncludeReservedNetworks: true, Languages: []string{"en", "ru"}})
	if err != nil {
		t.Fatal(err)
	}
	for cidr, v := range recs {
		_, n, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Insert(n, v); err != nil {
			t.Fatal(err)
		}
	}
	var raw bytes.Buffer
	if _, err := w.WriteTo(&raw); err != nil {
		t.Fatal(err)
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write(raw.Bytes())
	zw.Close()
	return gz.Bytes()
}

func asnRec(n uint32, org string) mmdbtype.Map {
	return mmdbtype.Map{"autonomous_system_number": mmdbtype.Uint32(n), "autonomous_system_organization": mmdbtype.String(org)}
}

func geoRec(iso, en, ru, city string) mmdbtype.Map {
	m := mmdbtype.Map{"country": mmdbtype.Map{
		"iso_code": mmdbtype.String(iso),
		"names":    mmdbtype.Map{"en": mmdbtype.String(en), "ru": mmdbtype.String(ru)},
	}}
	if city != "" {
		m["city"] = mmdbtype.Map{"names": mmdbtype.Map{"en": mmdbtype.String(city)}}
		m["subdivisions"] = mmdbtype.Slice{mmdbtype.Map{"names": mmdbtype.Map{"en": mmdbtype.String("Taipei City")}}}
		m["location"] = mmdbtype.Map{"latitude": mmdbtype.Float64(25.04), "longitude": mmdbtype.Float64(121.53)}
	}
	return m
}

// fakeDBIP serves gzipped databases by file name.
type fakeDBIP struct {
	mu    sync.Mutex
	files map[string][]byte
	hits  []string
}

func (f *fakeDBIP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	name := strings.TrimPrefix(r.URL.Path, "/")
	f.hits = append(f.hits, name)
	b, ok := f.files[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Write(b)
}

func (f *fakeDBIP) put(name string, b []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[name] = b
}

func newTestService(t *testing.T, dir string, site *httptest.Server, now *time.Time, st *Settings) *Service {
	t.Helper()
	f := fetch.New(10*time.Second, 1<<20, true, nil, "test")
	s, err := New(dir, f, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	s.Base = site.URL + "/"
	s.Now = func() time.Time { return *now }
	s.Settings = func() Settings { return *st }
	s.Save = func(in Settings) error { *st = in; return nil }
	t.Cleanup(s.Close)
	return s
}

func TestDatabases(t *testing.T) {
	asn := buildDB(t, "DBIP-ASN-Lite (compat=GeoLite2-ASN)", map[string]mmdbtype.Map{
		"1.178.31.0/24": asnRec(16509, "Amazon.com, Inc."),
		"1.1.1.0/24":    asnRec(13335, "Cloudflare, Inc."),
		"1.1.2.0/24":    asnRec(64500, "Example Hosting"),
		"2a00::/16":     asnRec(15169, "Google LLC"),
	})
	country := buildDB(t, "DBIP-Country-Lite", map[string]mmdbtype.Map{
		"1.178.0.0/16": geoRec("TW", "Taiwan", "Тайвань", ""),
		"1.1.0.0/16":   geoRec("AU", "Australia", "Австралия", ""),
	})
	city := buildDB(t, "DBIP-City-Lite", map[string]mmdbtype.Map{
		"1.178.0.0/16": geoRec("TW", "Taiwan", "Тайвань", "Taipei"),
	})
	site := &fakeDBIP{files: map[string][]byte{
		"dbip-asn-lite-2026-12.mmdb.gz":     asn,
		"dbip-country-lite-2026-12.mmdb.gz": country,
		"dbip-city-lite-2026-12.mmdb.gz":    city,
		"dbip-asn-lite-2026-11.mmdb.gz":     []byte("not a database"),
	}}
	srv := httptest.NewServer(site)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	st := Settings{Enabled: true}
	s := newTestService(t, dir, srv, &now, &st)
	ctx := context.Background()

	if s.Ready() {
		t.Fatal("ready before any download")
	}
	s.Update(ctx, false)
	status := s.Status()
	if !s.Ready() || len(status.Bases) != 2 || status.Error != "" || status.Attribution == "" {
		t.Fatalf("after the first update: %+v", status)
	}

	// A rule as the panel stores it: the owner, the country in Russian.
	info := s.Lookup("IP-CIDR,1.178.31.0/24,no-resolve")
	if info.ASN != 16509 || info.Org != "Amazon.com, Inc." || info.Country != "TW" || info.CountryName != "Тайвань" || info.Network != "1.178.31.0/24" {
		t.Fatalf("lookup: %+v", info)
	}
	if info := s.Lookup("1.1.1.1"); info.ASN != 13335 || info.Network != "1.1.1.1" || info.Owners != 0 {
		t.Fatalf("single address: %+v", info)
	}
	// A network wider than one owner's.
	if info := s.Lookup("1.1.0.0/22"); info.Owners != 2 {
		t.Fatalf("network of several owners: %+v", info)
	}
	if info := s.Lookup("+.example.com"); !info.NotIP {
		t.Fatalf("a domain: %+v", info)
	}
	if info := s.Lookup("2a00:1450::/32"); info.ASN != 15169 {
		t.Fatalf("ipv6: %+v", info)
	}

	sum := s.Summarize([]string{"1.178.31.0/24", "1.1.1.0/24", "1.1.1.128/25", "+.example.com", "9.9.9.0/24"})
	if sum.Networks != 4 || sum.Unknown != 1 || len(sum.Owners) != 2 || sum.Owners[0].ASN != 13335 || sum.Owners[0].Count != 2 ||
		len(sum.Countries) != 2 || sum.Countries[0].Name != "Австралия" {
		t.Fatalf("summary: %+v", sum)
	}

	// Countries only: an address goes to the middle of its country.
	if p, ok := s.Locate(netip.MustParseAddr("1.1.1.1")); !ok || p.Exact || p.Country != "AU" || p.Lat > -20 || p.Lon < 130 {
		t.Fatalf("place by country: %+v %v", p, ok)
	}
	if _, ok := s.Locate(netip.MustParseAddr("9.9.9.9")); ok {
		t.Fatal("an unknown address was placed")
	}

	if found := s.FindAS("cloud", 10); len(found) != 1 || found[0].ASN != 13335 {
		t.Fatalf("find by name: %+v", found)
	}
	if found := s.FindAS("AS16509", 10); len(found) != 1 || found[0].Org != "Amazon.com, Inc." {
		t.Fatalf("find by number: %+v", found)
	}

	// Cities on: the city database replaces the country one.
	if err := s.SetSettings(Settings{Enabled: true, Cities: true}); err != nil {
		t.Fatal(err)
	}
	s.Update(ctx, false)
	kinds := map[Kind]bool{}
	for _, b := range s.Status().Bases {
		kinds[b.Kind] = true
	}
	if !kinds[City] || kinds[Country] || !kinds[ASN] {
		t.Fatalf("bases with cities: %+v", s.Status().Bases)
	}
	if info := s.Lookup("1.178.31.7"); info.City != "Taipei" || info.Region != "Taipei City" || info.CountryName != "Тайвань" {
		t.Fatalf("city: %+v", info)
	}
	if p, ok := s.Locate(netip.MustParseAddr("::ffff:1.178.31.7")); !ok || !p.Exact || p.Lat != 25.04 || p.City != "Taipei" {
		t.Fatalf("place by city: %+v %v", p, ok)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "country-*")); len(left) != 0 {
		t.Fatalf("the country file stayed: %v", left)
	}

	// A new month whose files are not out yet: the old ones keep working.
	now = time.Date(2027, 1, 1, 8, 0, 0, 0, time.UTC)
	s.Update(ctx, true)
	if st := s.Status(); st.Error != "" || !s.Ready() {
		t.Fatalf("new month not out yet: %+v", st)
	}
	// The files come out: they replace the old ones.
	site.put("dbip-asn-lite-2027-01.mmdb.gz", buildDB(t, "DBIP-ASN-Lite (compat=GeoLite2-ASN)", map[string]mmdbtype.Map{
		"1.178.31.0/24": asnRec(16509, "Amazon Technologies"),
	}))
	site.put("dbip-city-lite-2027-01.mmdb.gz", city)
	s.Update(ctx, true)
	if info := s.Lookup("1.178.31.0/24"); info.Org != "Amazon Technologies" {
		t.Fatalf("after the new month: %+v", info)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "asn-*")); len(files) != 1 || !strings.Contains(files[0], "2027-01") {
		t.Fatalf("asn files: %v", files)
	}

	// A file that is not a database is refused; what works stays.
	site.put("dbip-asn-lite-2027-02.mmdb.gz", []byte("broken"))
	now = time.Date(2027, 2, 3, 8, 0, 0, 0, time.UTC)
	s.Update(ctx, true)
	if st := s.Status(); st.Error == "" || !s.Ready() {
		t.Fatalf("broken download: %+v", st)
	}

	// The databases open again after a restart.
	s.Close()
	s2 := newTestService(t, dir, srv, &now, &st)
	if !s2.Ready() || s2.Lookup("1.178.31.1").City != "Taipei" {
		t.Fatalf("after a restart: %+v", s2.Status())
	}

	// Off: the files go.
	if err := s2.SetSettings(Settings{Enabled: false}); err != nil {
		t.Fatal(err)
	}
	s2.Update(ctx, true)
	if s2.Ready() || len(s2.Status().Bases) != 0 {
		t.Fatalf("switched off: %+v", s2.Status())
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("files left after switching off: %v", left)
	}
}

func TestParseNetwork(t *testing.T) {
	for in, want := range map[string]string{
		"1.2.3.0/24":                    "1.2.3.0/24",
		"1.2.3.7/24":                    "1.2.3.0/24",
		"IP-CIDR,1.2.3.0/24,no-resolve": "1.2.3.0/24",
		"IP-CIDR6,2a00::/16":            "2a00::/16",
		"149.154.167.50":                "149.154.167.50/32",
		"::ffff:1.2.3.4":                "1.2.3.4/32",
		"+.example.com":                 "",
		"DOMAIN-SUFFIX,example.com":     "",
		"IP-ASN,13335":                  "",
	} {
		p, ok := ParseNetwork(in)
		got := ""
		if ok {
			got = p.String()
		}
		if got != want {
			t.Errorf("ParseNetwork(%q) = %q, want %q", in, got, want)
		}
	}
}
