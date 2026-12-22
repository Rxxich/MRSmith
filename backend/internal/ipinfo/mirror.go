package ipinfo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/netip"
	"os"
	"strings"
	"time"
)

// The second set of databases, for a surer city and fresher owners:
// GeoLite2 by MaxMind and origins of BGP routes. Both come without an
// account from the ip-location-db project, which publishes them on GitHub
// with checksums.
//
// Neither city database beats the other everywhere. Against 14 600 RIPE
// Atlas devices with known places (December 2026) the right city within
// 25 km was named, by DB-IP alone and by both together: homes 58% → 67%,
// RU/UA/BY/KZ homes 74% → 78%, data centres 68% → 72%. Together means:
// GeoLite2 where it names a city, DB-IP otherwise.
const (
	GeoCity4 Kind = "geolite4"
	GeoCity6 Kind = "geolite6"
	GeoASN   Kind = "geoasn"
	BGPASN   Kind = "bgpasn"
)

// mirrorName is the file of a database in the ip-location-db release.
var mirrorName = map[Kind]string{
	GeoCity4: "geolite2-city-ipv4.mmdb", GeoCity6: "geolite2-city-ipv6.mmdb",
	GeoASN: "geolite2-asn.mmdb", BGPASN: "origin-asn.mmdb",
}

const (
	// mirrorAge: GeoLite2 comes out twice a week, the origins daily; its
	// licence asks to drop a copy 30 days after a new one.
	mirrorAge = 3 * 24 * time.Hour
	// agreeKm: two databases mean the same place.
	agreeKm = 50
)

// refreshMirror downloads a database when the published one differs from
// the one we have.
func (s *Service) refreshMirror(ctx context.Context, k Kind, have *db) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	sum, err := s.mirrorSum(ctx, k)
	if err != nil {
		return fmt.Errorf("%s: %w", label(k), err)
	}
	if have != nil && strings.HasSuffix(have.month, "."+sum[:12]) {
		return nil
	}
	if err := s.fetchMirror(ctx, k, sum); err != nil {
		return fmt.Errorf("%s: %w", label(k), err)
	}
	return nil
}

func (s *Service) mirrorSum(ctx context.Context, k Kind) (string, error) {
	st, err := s.fetch.Open(ctx, s.Mirror+"checksum/"+mirrorName[k]+".sha256", "")
	if err != nil {
		return "", err
	}
	defer st.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(st.Body, 1<<10))
	if err != nil {
		return "", err
	}
	f := strings.Fields(string(raw))
	if len(f) == 0 || len(f[0]) != 64 {
		return "", errors.New("нет контрольной суммы")
	}
	if _, err := hex.DecodeString(f[0]); err != nil {
		return "", errors.New("нет контрольной суммы")
	}
	return strings.ToLower(f[0]), nil
}

func (s *Service) fetchMirror(ctx context.Context, k Kind, sum string) error {
	st, err := s.fetch.Open(ctx, s.Mirror+"latest/"+mirrorName[k], "")
	if err != nil {
		return err
	}
	defer st.Body.Close()
	if st.Size > maxPacked {
		return errors.New("файл больше ожидаемого")
	}
	tmp, err := os.CreateTemp(s.dir, ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(tmp, h), io.LimitReader(st.Body, maxPacked+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("файл не скачался целиком: %w", err)
	}
	if hex.EncodeToString(h.Sum(nil)) != sum {
		return errors.New("контрольная сумма не сошлась")
	}
	d, err := openDB(k, tmp.Name(), "")
	if err != nil {
		return err
	}
	built := d.r.Metadata.BuildTime().UTC().Format("2006-01-02")
	d.r.Close()
	return s.install(k, tmp.Name(), built+"."+sum[:12])
}

// ---- lookups over both sets -------------------------------------------------

// flatRecord is a place in the ip-location-db databases.
type flatRecord struct {
	Country string  `maxminddb:"country_code"`
	State   string  `maxminddb:"state1"`
	City    string  `maxminddb:"city"`
	Lat     float64 `maxminddb:"latitude"`
	Lon     float64 `maxminddb:"longitude"`
}

// spot is what the databases say about the place of an address.
type spot struct {
	iso, country, region, city string
	lat, lon                   float64
	exact                      bool // lat and lon are set
	// doubt: the two city databases do not confirm each other.
	doubt bool
}

// geoAt finds the place of an address. The caller holds mu.
func (s *Service) geoAt(a netip.Addr) (spot, bool) {
	a = a.Unmap()
	var out spot
	found := false
	base := s.dbs[City]
	if base == nil {
		base = s.dbs[Country]
	}
	if base != nil {
		var rec geoRecord
		if res := base.r.Lookup(a); res.Found() && res.Decode(&rec) == nil {
			found = true
			out = spot{iso: rec.Country.ISO, country: rec.Country.Names.pick(), city: rec.City.Names.pick(),
				lat: rec.Location.Latitude, lon: rec.Location.Longitude}
			if len(rec.Subdivisions) > 0 {
				out.region = rec.Subdivisions[0].Names.pick()
			}
			out.exact = out.lat != 0 || out.lon != 0
		}
	}
	second := s.dbs[GeoCity4]
	if !a.Is4() {
		second = s.dbs[GeoCity6]
	}
	if second == nil {
		return out, found
	}
	var rec flatRecord
	res := second.r.Lookup(a)
	if !res.Found() || res.Decode(&rec) != nil || rec.City == "" || rec.Lat == 0 && rec.Lon == 0 {
		out.doubt = out.city != ""
		return out, found
	}
	if out.exact && out.iso == rec.Country && strings.EqualFold(out.city, rec.City) && distKm(out.lat, out.lon, rec.Lat, rec.Lon) <= agreeKm {
		return out, true // one city: keep the middle DB-IP gives, the same for all its addresses
	}
	name := out.country
	if out.iso != rec.Country || name == "" {
		name = CountryName(rec.Country)
	}
	return spot{iso: rec.Country, country: name, region: rec.State, city: rec.City, lat: rec.Lat, lon: rec.Lon, exact: true,
		doubt: !out.exact || distKm(out.lat, out.lon, rec.Lat, rec.Lon) > agreeKm}, true
}

// asns are the databases of owners, the surest first: the next one is
// asked when the first does not know. The caller holds mu.
func (s *Service) asns() []*db {
	var out []*db
	if d := s.dbs[GeoASN]; d != nil {
		out = append(out, d)
	} else if d := s.dbs[ASN]; d != nil {
		out = append(out, d)
	}
	if d := s.dbs[BGPASN]; d != nil {
		out = append(out, d)
	}
	return out
}

// CountryName is the name of a country in Russian, or the code itself.
func CountryName(iso string) string {
	if n := countryNames[iso]; n != "" {
		return n
	}
	return iso
}

func distKm(lat1, lon1, lat2, lon2 float64) float64 {
	const r = math.Pi / 180
	x, y := math.Sin((lat2-lat1)*r/2), math.Sin((lon2-lon1)*r/2)
	return 12742 * math.Asin(math.Min(1, math.Sqrt(x*x+math.Cos(lat1*r)*math.Cos(lat2*r)*y*y)))
}
