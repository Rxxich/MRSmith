// Package ipinfo tells who owns an IP address or network and where it is:
// the autonomous system (ASN) with its organisation, the country and,
// optionally, the city. It reads the free DB-IP Lite databases (CC BY 4.0,
// no account or key), keeps them in the data folder and downloads the new
// ones each month; a second set (mirror.go) makes the answers surer.
// Lookups never leave the server.
package ipinfo

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/oschwald/maxminddb-golang/v2"

	"mrsmith/internal/fetch"
)

// Kind names one database.
type Kind string

const (
	ASN     Kind = "asn"
	Country Kind = "country"
	City    Kind = "city"
)

var kinds = []Kind{ASN, Country, City, GeoCity4, GeoCity6, GeoASN, BGPASN}

// dbipName is the file name DB-IP publishes a database under.
var dbipName = map[Kind]string{ASN: "dbip-asn-lite", Country: "dbip-country-lite", City: "dbip-city-lite"}

// dbType is the start of the database type each file must declare.
var dbType = map[Kind]string{ASN: "DBIP-ASN", Country: "DBIP-Country", City: "DBIP-City",
	GeoCity4: "city ipv4", GeoCity6: "city ipv6", GeoASN: "ASN", BGPASN: "ASN"}

const (
	// maxPacked and maxUnpacked bound a download: the city database is
	// about 60 MB packed and 130 MB unpacked.
	maxPacked   = 200 << 20
	maxUnpacked = 600 << 20
	// retryAfter spaces out attempts after a failed download.
	retryAfter = 6 * time.Hour
)

// Credit is what the licence of a database asks to show next to the data.
type Credit struct {
	Text string `json:"text"`
	URL  string `json:"url"`
}

var (
	creditDBIP    = Credit{"IP Geolocation by DB-IP", "https://db-ip.com"}
	creditMaxMind = Credit{"GeoLite2 Data created by MaxMind", "https://www.maxmind.com"}
)

// Settings are what the owner chooses in the panel.
type Settings struct {
	Enabled bool `json:"enabled"`
	Cities  bool `json:"cities"`
	// Precise adds the second set of databases; it goes with Cities.
	Precise bool `json:"precise"`
}

// Base is one database on the server.
type Base struct {
	Kind  Kind      `json:"kind"`
	Month string    `json:"month"` // 2026-12, or the day for those that come out more often
	Built time.Time `json:"built"`
	Size  int64     `json:"size"`
}

// Status is shown in the settings.
type Status struct {
	Settings
	Bases     []Base    `json:"bases"`
	Updating  bool      `json:"updating"`
	Error     string    `json:"error,omitempty"`
	CheckedAt time.Time `json:"checkedAt,omitzero"`
	Credits   []Credit  `json:"credits"`
}

type db struct {
	r     *maxminddb.Reader
	path  string
	month string
	size  int64
}

type Service struct {
	dir   string
	fetch *fetch.Client
	log   *slog.Logger
	// Base is where DB-IP publishes the files; tests point it elsewhere.
	Base string
	// Mirror is where the second set comes from: checksum/ and latest/.
	Mirror string
	// Settings and Save read and store the owner's choice.
	Settings func() Settings
	Save     func(Settings) error
	// Now is the clock; tests move it.
	Now func() time.Time

	mu       sync.RWMutex
	dbs      map[Kind]*db
	dir2     *directory // ASN numbers and organisations, built on demand
	homeMu   sync.Mutex // guards ru and keeps its builders one at a time
	ru       *russian
	updating bool
	lastErr  string
	checked  time.Time
	failedAt time.Time
	mirrorAt time.Time // the last look at the second set
	wake     chan struct{}
	wg       sync.WaitGroup
}

// New opens the databases already in dir.
func New(dir string, f *fetch.Client, log *slog.Logger) (*Service, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &Service{
		dir: dir, fetch: f, log: log, Base: "https://download.db-ip.com/free/",
		Mirror:   "https://github.com/sapics/ip-location-db/releases/download/",
		Settings: func() Settings { return Settings{Enabled: true} },
		Save:     func(Settings) error { return nil },
		Now:      time.Now,
		dbs:      map[Kind]*db{}, wake: make(chan struct{}, 1),
	}
	for _, k := range kinds {
		s.openNewest(k)
	}
	return s, nil
}

// file names look like asn-2026-12.mmdb.
func fileName(k Kind, month string) string { return string(k) + "-" + month + ".mmdb" }

func (s *Service) openNewest(k Kind) {
	matches, _ := filepath.Glob(filepath.Join(s.dir, string(k)+"-*.mmdb"))
	slices.Sort(matches)
	for i := len(matches) - 1; i >= 0; i-- {
		month := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(matches[i]), string(k)+"-"), ".mmdb")
		if d, err := openDB(k, matches[i], month); err == nil {
			s.dbs[k] = d
			for _, old := range matches[:i] {
				_ = os.Remove(old)
			}
			return
		}
		_ = os.Remove(matches[i])
	}
}

func openDB(k Kind, path, month string) (*db, error) {
	r, err := maxminddb.Open(path)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(r.Metadata.DatabaseType, dbType[k]) {
		r.Close()
		return nil, fmt.Errorf("в файле база %q, а нужна %s", r.Metadata.DatabaseType, dbType[k])
	}
	info, err := os.Stat(path)
	if err != nil {
		r.Close()
		return nil, err
	}
	return &db{r: r, path: path, month: month, size: info.Size()}, nil
}

// Status reports the settings and the databases on the server.
func (s *Service) Status() Status {
	st := Status{Settings: s.Settings(), Credits: []Credit{creditDBIP}}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, k := range kinds {
		if d := s.dbs[k]; d != nil {
			month, _, _ := strings.Cut(d.month, ".")
			if k == GeoCity4 {
				st.Credits = append(st.Credits, creditMaxMind)
			}
			st.Bases = append(st.Bases, Base{Kind: k, Month: month, Built: d.r.Metadata.BuildTime(), Size: d.size})
		}
	}
	if st.Bases == nil {
		st.Bases = []Base{}
	}
	st.Updating, st.Error, st.CheckedAt = s.updating, s.lastErr, s.checked
	return st
}

// Ready reports whether lookups can tell the owner of a network.
func (s *Service) Ready() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.dbs[ASN] != nil
}

// SetSettings saves the owner's choice and brings the databases in line.
func (s *Service) SetSettings(in Settings) error {
	in.Precise = in.Precise && in.Cities
	if err := s.Save(in); err != nil {
		return err
	}
	s.mu.Lock()
	s.failedAt, s.mirrorAt = time.Time{}, time.Time{} // a new choice deserves a try right away
	s.mu.Unlock()
	s.Wake()
	return nil
}

// Wake makes Run check the databases now.
func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run keeps the databases up to date until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		s.wg.Add(1)
		s.Update(ctx, false)
		s.wg.Done()
		select {
		case <-ctx.Done():
			s.Close()
			return
		case <-t.C:
		case <-s.wake:
		}
	}
}

// Wait blocks until a running update ends.
func (s *Service) Wait() { s.wg.Wait() }

// Close lets go of the database files.
func (s *Service) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, d := range s.dbs {
		d.r.Close()
		delete(s.dbs, k)
	}
	s.dir2 = nil
}

// want tells which databases the settings ask for.
func want(st Settings) map[Kind]bool {
	if !st.Enabled {
		return map[Kind]bool{}
	}
	more := st.Cities && st.Precise
	return map[Kind]bool{ASN: true, Country: !st.Cities, City: st.Cities, GeoCity4: more, GeoCity6: more, GeoASN: more, BGPASN: more}
}

// Update downloads what the settings ask for and is missing or older than
// this month, and removes what they no longer ask for. force ignores the
// pause after a failure.
func (s *Service) Update(ctx context.Context, force bool) {
	wanted := want(s.Settings())
	s.mu.Lock()
	if s.updating || (!force && !s.failedAt.IsZero() && s.Now().Sub(s.failedAt) < retryAfter) {
		s.mu.Unlock()
		return
	}
	s.updating = true
	for _, k := range kinds {
		if d := s.dbs[k]; d != nil && !wanted[k] {
			s.drop(k)
		}
	}
	mirrors := force || s.Now().Sub(s.mirrorAt) >= 24*time.Hour
	if mirrors {
		s.mirrorAt = s.Now()
	}
	s.mu.Unlock()

	month := s.Now().UTC().Format("2006-01")
	var errs []string
	for _, k := range kinds {
		if !wanted[k] {
			continue
		}
		s.mu.RLock()
		d := s.dbs[k]
		s.mu.RUnlock()
		var err error
		if mirrorName[k] != "" {
			if d != nil && (!mirrors || !force && s.Now().Sub(d.r.Metadata.BuildTime()) < mirrorAge) {
				continue
			}
			err = s.refreshMirror(ctx, k, d)
		} else {
			if d != nil && d.month >= month {
				continue
			}
			err = s.download(ctx, k, month, d)
		}
		if err != nil {
			errs = append(errs, err.Error())
			s.log.Warn("ipinfo: download failed", "base", k, "err", err)
		}
	}
	s.mu.Lock()
	s.updating, s.checked = false, s.Now()
	s.lastErr = strings.Join(errs, "; ")
	if len(errs) > 0 {
		s.failedAt = s.Now()
	} else {
		s.failedAt = time.Time{}
	}
	s.mu.Unlock()
}

// drop closes and removes a database. The caller holds mu.
func (s *Service) drop(k Kind) {
	d := s.dbs[k]
	if d == nil {
		return
	}
	d.r.Close()
	_ = os.Remove(d.path)
	delete(s.dbs, k)
	if k == ASN || k == GeoASN || k == BGPASN {
		s.dir2 = nil
	}
}

// download fetches this month's file, or last month's when the new one is
// not out yet (DB-IP publishes on the first days of a month).
func (s *Service) download(ctx context.Context, k Kind, month string, have *db) error {
	prev := s.Now().UTC().AddDate(0, -1, 0).Format("2006-01")
	err := s.fetchMonth(ctx, k, month)
	var se *fetch.StatusError
	if errors.As(err, &se) && se.Code == 404 && (have == nil || have.month < prev) {
		err = s.fetchMonth(ctx, k, prev)
	}
	if errors.As(err, &se) && se.Code == 404 && have != nil {
		return nil // the new month is not out yet; the one we have will do
	}
	if err != nil {
		return fmt.Errorf("%s: %w", label(k), err)
	}
	return nil
}

func label(k Kind) string {
	switch k {
	case ASN:
		return "база владельцев сетей"
	case Country:
		return "база стран"
	case GeoCity4, GeoCity6:
		return "вторая база городов"
	case GeoASN, BGPASN:
		return "вторая база владельцев"
	}
	return "база городов"
}

func (s *Service) fetchMonth(ctx context.Context, k Kind, month string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	st, err := s.fetch.Open(ctx, s.Base+dbipName[k]+"-"+month+".mmdb.gz", "")
	if err != nil {
		return err
	}
	defer st.Body.Close()
	if st.Size > maxPacked {
		return errors.New("файл больше ожидаемого")
	}
	zr, err := gzip.NewReader(io.LimitReader(st.Body, maxPacked+1))
	if err != nil {
		return fmt.Errorf("файл не распаковывается: %w", err)
	}
	tmp, err := os.CreateTemp(s.dir, ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	n, err := io.Copy(tmp, io.LimitReader(zr, maxUnpacked+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("файл не скачался целиком: %w", err)
	}
	if n > maxUnpacked {
		return errors.New("файл больше ожидаемого")
	}
	return s.install(k, tmp.Name(), month)
}

// install takes a downloaded file into use in place of the old one.
func (s *Service) install(k Kind, tmp, version string) error {
	final := filepath.Join(s.dir, fileName(k, version))
	// A new name, never the open file: Windows cannot replace a file that
	// is mapped into memory, and a mapped file must not change underfoot.
	if _, err := os.Stat(final); err == nil {
		final = filepath.Join(s.dir, fileName(k, version+"."+s.Now().Format("150405")))
	}
	if err := os.Rename(tmp, final); err != nil {
		return err
	}
	d, err := openDB(k, final, version)
	if err != nil {
		_ = os.Remove(final)
		return err
	}
	s.mu.Lock()
	if want(s.Settings())[k] {
		s.drop(k)
		s.dbs[k] = d
	} else {
		d.r.Close()
		_ = os.Remove(final)
	}
	s.mu.Unlock()
	s.log.Info("ipinfo: database updated", "base", k, "version", version)
	return nil
}

// ---- lookups ---------------------------------------------------------------

// Info is what is known about one address or network.
type Info struct {
	Query string `json:"query"`
	// Network is the address or network looked up, cleaned up.
	Network string `json:"network,omitempty"`
	ASN     uint   `json:"asn,omitempty"`
	Org     string `json:"org,omitempty"`
	// Country is the ISO code; CountryName its name in Russian.
	Country     string `json:"country,omitempty"`
	CountryName string `json:"countryName,omitempty"`
	Region      string `json:"region,omitempty"`
	City        string `json:"city,omitempty"`
	// Doubt: the two city databases do not confirm each other.
	Doubt bool `json:"doubt,omitempty"`
	// Owners counts the autonomous systems inside a network that is not
	// one owner's (0 or 1 otherwise); Many: more than could be counted.
	Owners int  `json:"owners,omitempty"`
	Many   bool `json:"many,omitempty"`
	// NotIP: the query holds no IP address or network.
	NotIP bool `json:"notIp,omitempty"`
}

type asnRecord struct {
	Number uint   `maxminddb:"autonomous_system_number"`
	Org    string `maxminddb:"autonomous_system_organization"`
}

type names map[string]string

func (n names) pick() string {
	if v := n["ru"]; v != "" {
		return v
	}
	return n["en"]
}

type geoRecord struct {
	Country struct {
		ISO   string `maxminddb:"iso_code"`
		Names names  `maxminddb:"names,maxsize:16"`
	} `maxminddb:"country"`
	Subdivisions []struct {
		Names names `maxminddb:"names,maxsize:16"`
	} `maxminddb:"subdivisions,maxsize:8"`
	City struct {
		Names names `maxminddb:"names,maxsize:16"`
	} `maxminddb:"city"`
	Location struct {
		Latitude  float64 `maxminddb:"latitude"`
		Longitude float64 `maxminddb:"longitude"`
	} `maxminddb:"location"`
}

// ParseNetwork finds an IP address or network in a rule: 1.2.3.0/24,
// IP-CIDR,1.2.3.0/24,no-resolve or a bare address.
func ParseNetwork(rule string) (netip.Prefix, bool) {
	for part := range strings.SplitSeq(rule, ",") {
		part = strings.TrimSpace(part)
		if p, err := netip.ParsePrefix(part); err == nil {
			return p.Masked(), true
		}
		if a, err := netip.ParseAddr(part); err == nil {
			a = a.Unmap()
			return netip.PrefixFrom(a, a.BitLen()), true
		}
	}
	return netip.Prefix{}, false
}

// maxOwners bounds the walk over a big network to count its owners.
const maxOwners = 2048

// Lookup tells what the databases know about the network in a rule.
func (s *Service) Lookup(rule string) Info {
	info := Info{Query: rule}
	p, ok := ParseNetwork(rule)
	if !ok {
		info.NotIP = true
		return info
	}
	info.Network = p.String()
	if p.IsSingleIP() {
		info.Network = p.Addr().String()
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, d := range s.asns() {
		res := d.r.Lookup(p.Addr())
		var rec asnRecord
		if res.Found() && res.Decode(&rec) == nil {
			info.ASN, info.Org = rec.Number, rec.Org
		}
		// The record covers less than the network: it may hold several owners.
		if res.Prefix().IsValid() && res.Prefix().Bits() > p.Bits() {
			seen := map[uint]bool{}
			n := 0
			for r := range d.r.NetworksWithin(p) {
				if n++; n > maxOwners {
					info.Many = true
					break
				}
				var x asnRecord
				if r.Decode(&x) == nil && x.Number != 0 {
					seen[x.Number] = true
				}
			}
			if len(seen) > 1 || info.Many {
				info.Owners = len(seen)
			}
		}
		if info.ASN != 0 || info.Owners > 0 {
			break
		}
	}
	if g, ok := s.geoAt(p.Addr()); ok {
		info.Country, info.CountryName, info.Region, info.City, info.Doubt = g.iso, g.country, g.region, g.city, g.doubt
	}
	return info
}

// LookupMany looks up a page of rules at once.
func (s *Service) LookupMany(rules []string) []Info {
	out := make([]Info, len(rules))
	for i, r := range rules {
		out[i] = s.Lookup(r)
	}
	return out
}

// Place is where an address is on a map.
type Place struct {
	Lat         float64 `json:"lat"`
	Lon         float64 `json:"lon"`
	Country     string  `json:"country,omitempty"`
	CountryName string  `json:"countryName,omitempty"`
	City        string  `json:"city,omitempty"`
	// Exact: the city database knew the spot; otherwise it is the middle
	// of the country.
	Exact bool `json:"exact,omitempty"`
}

// Locate places an address: the spot from the city database, or the
// middle of its country. ok is false when the country is unknown too.
func (s *Service) Locate(a netip.Addr) (Place, bool) {
	a = a.Unmap()
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, ok := s.geoAt(a)
	if !ok {
		return Place{}, false
	}
	p := Place{Country: g.iso, CountryName: g.country, City: g.city}
	if g.exact {
		p.Lat, p.Lon, p.Exact = g.lat, g.lon, true
		return p, true
	}
	c, ok := centroids[p.Country]
	if !ok {
		return Place{}, false
	}
	p.Lat, p.Lon = c[0], c[1]
	return p, true
}

// CountryMiddle is the middle of a country by ISO code.
func CountryMiddle(code string) (lat, lon float64, ok bool) {
	c, ok := centroids[strings.ToUpper(code)]
	return c[0], c[1], ok
}
