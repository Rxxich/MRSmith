package ipinfo

import (
	"maps"
	"net/netip"
	"slices"
)

// The databases name the owner of an address but not the owner's country.
// An autonomous system counts as Russian when most of its addresses are in
// Russia: so its servers abroad count too.

// ruShare: from this part on "most" is met.
const ruShare = 0.5

// russian are the Russian systems according to these databases.
type russian struct {
	dbs  []*db
	geo  *db
	asns map[uint]bool
}

// homes are the databases it is worked out from. The caller holds mu.
func (s *Service) homes() ([]*db, *db) {
	if d := s.dbs[City]; d != nil {
		return s.asns(), d
	}
	return s.asns(), s.dbs[Country]
}

// weigh samples the country of a network: one look per /24 (IPv6: per
// network), at most 16 for a wide one. It returns the addresses and those
// in Russia, in /24s.
func weigh(p netip.Prefix, iso func(netip.Addr) string) (all, ru float64) {
	if !p.Addr().Is4() {
		if iso(p.Addr()) == "RU" {
			return 1, 1
		}
		return 1, 0
	}
	n := 1
	if p.Bits() < 24 {
		n = 1 << min(24-p.Bits(), 4)
	}
	size := 1.0
	for b := p.Bits(); b < 24; b++ {
		size *= 2
	}
	for b := p.Bits(); b > 24; b-- {
		size /= 2
	}
	raw := p.Addr().As4()
	base := uint32(raw[0])<<24 | uint32(raw[1])<<16 | uint32(raw[2])<<8 | uint32(raw[3])
	step := uint32((uint64(1) << (32 - p.Bits())) / uint64(n))
	for i := range uint32(n) {
		v := base + i*step
		if iso(netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})) == "RU" {
			ru += size / float64(n)
		}
	}
	return size, ru
}

// russian finds the Russian systems; the walk takes a second or two, so it
// happens on the first question after the databases changed.
func (s *Service) russian() *russian {
	s.homeMu.Lock()
	defer s.homeMu.Unlock()
	s.mu.RLock()
	defer s.mu.RUnlock()
	dbs, geo := s.homes()
	if len(dbs) == 0 || geo == nil {
		return nil
	}
	if s.ru != nil && s.ru.geo == geo && slices.Equal(s.ru.dbs, dbs) {
		return s.ru
	}
	iso := func(a netip.Addr) string {
		var rec struct {
			Country struct {
				ISO string `maxminddb:"iso_code"`
			} `maxminddb:"country"`
		}
		if res := geo.r.Lookup(a); res.Found() {
			_ = res.Decode(&rec)
		}
		return rec.Country.ISO
	}
	type sum struct{ all4, ru4, all6, ru6 float64 }
	sums := map[uint]*sum{}
	for i, asn := range dbs {
		more := map[uint]*sum{}
		n := 0
		for r := range asn.r.Networks() {
			// Let an update of the databases in; it closes the old files.
			if n++; n%4096 == 0 {
				s.mu.RUnlock()
				s.mu.RLock()
				if d, g := s.homes(); g != geo || !slices.Equal(dbs, d) {
					return nil // the next question starts over
				}
			}
			var rec asnRecord
			if r.Decode(&rec) != nil || rec.Number == 0 || i > 0 && sums[rec.Number] != nil {
				continue
			}
			a := more[rec.Number]
			if a == nil {
				a = &sum{}
				more[rec.Number] = a
			}
			p := r.Prefix()
			all, ru := weigh(p, iso)
			if p.Addr().Is4() {
				a.all4, a.ru4 = a.all4+all, a.ru4+ru
			} else {
				a.all6, a.ru6 = a.all6+all, a.ru6+ru
			}
		}
		maps.Copy(sums, more)
	}
	out := &russian{dbs: dbs, geo: geo, asns: map[uint]bool{}}
	for n, a := range sums {
		// IPv6 only says something where there is no IPv4.
		if a.all4 > 0 && a.ru4 > ruShare*a.all4 || a.all4 == 0 && a.ru6 > ruShare*a.all6 {
			out.asns[n] = true
		}
	}
	s.ru = out
	return out
}

// RussianAS tells whether most addresses of a system are in Russia.
func (s *Service) RussianAS(asn uint) bool {
	r := s.russian()
	return r != nil && r.asns[asn]
}

// Version changes when the databases do: what was worked out from them
// before is out of date.
func (s *Service) Version() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v := ""
	for _, k := range kinds {
		if d := s.dbs[k]; d != nil {
			v += string(k) + d.month + ";"
		}
	}
	return v
}
