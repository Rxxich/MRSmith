package ipinfo

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// ---- owners of a whole set ---------------------------------------------------

// Share is one owner or country and how many of a set's networks it has.
type Share struct {
	ASN     uint   `json:"asn,omitempty"`
	Org     string `json:"org,omitempty"`
	Country string `json:"country,omitempty"`
	Name    string `json:"name,omitempty"` // the country in Russian
	Count   int    `json:"count"`
}

// Summary tells whom the networks of a set belong to.
type Summary struct {
	Networks int     `json:"networks"`
	Owners   []Share `json:"owners"`
	// OtherOwners and OtherCountries count the networks beyond the top.
	OtherOwners    int     `json:"otherOwners"`
	Countries      []Share `json:"countries"`
	OtherCountries int     `json:"otherCountries"`
	// Unknown counts networks the databases have no owner for.
	Unknown int `json:"unknown"`
}

const top = 10

// Summarize counts the owners and countries of the networks among rules,
// by the first address of each network.
func (s *Service) Summarize(rules []string) Summary {
	owners := map[uint]*Share{}
	countries := map[string]*Share{}
	var sum Summary
	s.mu.RLock()
	asn := s.dbs[ASN]
	geo := s.dbs[City]
	if geo == nil {
		geo = s.dbs[Country]
	}
	for _, rule := range rules {
		p, ok := ParseNetwork(rule)
		if !ok {
			continue
		}
		sum.Networks++
		if asn != nil {
			var rec asnRecord
			if res := asn.r.Lookup(p.Addr()); res.Found() && res.Decode(&rec) == nil && rec.Number != 0 {
				sh := owners[rec.Number]
				if sh == nil {
					sh = &Share{ASN: rec.Number, Org: rec.Org}
					owners[rec.Number] = sh
				}
				sh.Count++
			} else {
				sum.Unknown++
			}
		}
		if geo != nil {
			var rec struct {
				Country struct {
					ISO   string `maxminddb:"iso_code"`
					Names names  `maxminddb:"names,maxsize:16"`
				} `maxminddb:"country"`
			}
			if res := geo.r.Lookup(p.Addr()); res.Found() && res.Decode(&rec) == nil && rec.Country.ISO != "" {
				sh := countries[rec.Country.ISO]
				if sh == nil {
					sh = &Share{Country: rec.Country.ISO, Name: rec.Country.Names.pick()}
					countries[rec.Country.ISO] = sh
				}
				sh.Count++
			}
		}
	}
	s.mu.RUnlock()
	sum.Owners, sum.OtherOwners = topShares(owners)
	sum.Countries, sum.OtherCountries = topShares(countries)
	return sum
}

func topShares[K comparable](m map[K]*Share) ([]Share, int) {
	list := make([]Share, 0, len(m))
	for _, sh := range m {
		list = append(list, *sh)
	}
	slices.SortFunc(list, func(a, b Share) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.ASN, b.ASN), cmp.Compare(a.Country, b.Country))
	})
	rest := 0
	if len(list) > top {
		for _, sh := range list[top:] {
			rest += sh.Count
		}
		list = list[:top]
	}
	return list, rest
}

// ---- autonomous systems by name or number ------------------------------------

// AS is one autonomous system of the ASN database.
type AS struct {
	ASN      uint   `json:"asn"`
	Org      string `json:"org"`
	Networks int    `json:"networks"`
}

type directory struct {
	list []AS
}

// directory lists every autonomous system once; the walk over the whole
// database takes a second, so it happens on the first search only.
func (s *Service) directory() *directory {
	s.mu.RLock()
	d, asn := s.dir2, s.dbs[ASN]
	s.mu.RUnlock()
	if d != nil || asn == nil {
		return d
	}
	byNum := map[uint]*AS{}
	s.mu.RLock()
	if s.dbs[ASN] == asn {
		for r := range asn.r.Networks() {
			var rec asnRecord
			if r.Decode(&rec) != nil || rec.Number == 0 {
				continue
			}
			a := byNum[rec.Number]
			if a == nil {
				a = &AS{ASN: rec.Number, Org: rec.Org}
				byNum[rec.Number] = a
			}
			a.Networks++
		}
	}
	s.mu.RUnlock()
	d = &directory{list: make([]AS, 0, len(byNum))}
	for _, a := range byNum {
		d.list = append(d.list, *a)
	}
	slices.SortFunc(d.list, func(a, b AS) int { return cmp.Compare(a.ASN, b.ASN) })
	s.mu.Lock()
	if s.dbs[ASN] == asn {
		s.dir2 = d
	}
	s.mu.Unlock()
	return d
}

// FindAS finds autonomous systems by number (13335, AS13335) or by a part
// of the organisation's name; the biggest come first.
func (s *Service) FindAS(q string, limit int) []AS {
	q = strings.TrimSpace(q)
	d := s.directory()
	if d == nil || q == "" {
		return []AS{}
	}
	num := strings.TrimPrefix(strings.ToUpper(q), "AS")
	if n, err := strconv.ParseUint(num, 10, 32); err == nil {
		out := []AS{}
		if i, ok := slices.BinarySearchFunc(d.list, uint(n), func(a AS, n uint) int { return cmp.Compare(a.ASN, n) }); ok {
			out = append(out, d.list[i])
		}
		// Numbers that start with the digits typed, for a partial number.
		for _, a := range d.list {
			if len(out) >= limit {
				break
			}
			if a.ASN != uint(n) && strings.HasPrefix(strconv.FormatUint(uint64(a.ASN), 10), num) {
				out = append(out, a)
			}
		}
		return out
	}
	low := strings.ToLower(q)
	var starts, contains []AS
	for _, a := range d.list {
		org := strings.ToLower(a.Org)
		switch {
		case strings.HasPrefix(org, low):
			starts = append(starts, a)
		case strings.Contains(org, low):
			contains = append(contains, a)
		}
	}
	bySize := func(a, b AS) int { return cmp.Or(cmp.Compare(b.Networks, a.Networks), cmp.Compare(a.ASN, b.ASN)) }
	slices.SortFunc(starts, bySize)
	slices.SortFunc(contains, bySize)
	out := append(starts, contains...)
	if len(out) > limit {
		out = out[:limit]
	}
	if out == nil {
		out = []AS{}
	}
	return out
}
