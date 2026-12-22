package ipinfo

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/maxmind/mmdbwriter/mmdbtype"
)

func TestRussianAS(t *testing.T) {
	site := &fakeDBIP{files: map[string][]byte{
		"dbip-asn-lite-2026-12.mmdb.gz": buildDB(t, "DBIP-ASN-Lite (compat=GeoLite2-ASN)", map[string]mmdbtype.Map{
			"5.45.0.0/18":   asnRec(64501, "Mostly here"),
			"9.9.8.0/24":    asnRec(64501, "Mostly here"), // a server abroad
			"8.8.8.0/24":    asnRec(64502, "Mostly abroad"),
			"8.8.4.0/22":    asnRec(64502, "Mostly abroad"),
			"5.46.1.0/24":   asnRec(64502, "Mostly abroad"), // a server in Russia
			"2a02:6b8::/32": asnRec(64503, "IPv6 only"),
		}),
		"dbip-country-lite-2026-12.mmdb.gz": buildDB(t, "DBIP-Country-Lite", map[string]mmdbtype.Map{
			"5.45.0.0/16":   geoRec("RU", "Russia", "Россия", ""),
			"5.46.0.0/16":   geoRec("RU", "Russia", "Россия", ""),
			"8.8.0.0/16":    geoRec("US", "United States", "США", ""),
			"9.9.0.0/16":    geoRec("DE", "Germany", "Германия", ""),
			"2a02:6b8::/32": geoRec("RU", "Russia", "Россия", ""),
		}),
	}}
	srv := httptest.NewServer(site)
	t.Cleanup(srv.Close)
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	st := Settings{Enabled: true}
	s := newTestService(t, t.TempDir(), srv, &now, &st)
	if s.RussianAS(64501) || s.Version() != "" {
		t.Fatal("an answer without databases")
	}
	s.Update(context.Background(), false)
	for n, want := range map[uint]bool{64501: true, 64502: false, 64503: true, 64999: false} {
		if got := s.RussianAS(n); got != want {
			t.Errorf("AS%d: %v", n, got)
		}
	}
	if s.Version() == "" {
		t.Error("no version")
	}
	built := s.ru
	if s.RussianAS(64501); s.ru != built {
		t.Error("worked out twice")
	}
}
