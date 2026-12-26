package audit

import (
	"fmt"
	"net/netip"
	"testing"
	"time"

	"mrsmith/internal/rules"
)

func provider(name string, domains []string, cidrs []netip.Prefix) Provider {
	set := rules.NewSet()
	for _, d := range domains {
		set.Domains[d] = struct{}{}
	}
	for _, c := range cidrs {
		set.CIDRs[c] = struct{}{}
	}
	return Provider{Candidate: Candidate{Name: name, Rules: set.Len()}, set: set}
}

func TestLargeAuditIsFast(t *testing.T) {
	var a1, a2 []string
	var c1, c2 []netip.Prefix
	for i := 0; i < 100_000; i++ {
		a1 = append(a1, fmt.Sprintf("+.site%d.example%d.com", i, i%50))
		if i%2 == 0 {
			a2 = append(a2, fmt.Sprintf("www.site%d.example%d.com", i, i%50)) // covered by a1
		} else {
			a2 = append(a2, fmt.Sprintf("+.other%d.net", i))
		}
	}
	for i := 0; i < 20_000; i++ {
		c1 = append(c1, netip.PrefixFrom(netip.AddrFrom4([4]byte{10, byte(i >> 8), byte(i), 0}), 24))
		c2 = append(c2, netip.PrefixFrom(netip.AddrFrom4([4]byte{10, byte(i >> 8), byte(i), 7}), 32))
	}
	rep := &Report{Providers: []Provider{provider("big", a1, c1), provider("other", a2, c2)}}
	an := &analysis{provs: rep.Providers, report: rep, pairs: map[[2]int]*Pair{}, wide: map[[2]int]map[string]bool{}, removable: map[string]bool{}}
	start := time.Now()
	an.run()
	took := time.Since(start)
	t.Logf("240k rules audited in %s: %+v", took, rep.Totals)
	if rep.Totals.Covered != 50_000+20_000 {
		t.Fatalf("covered = %d", rep.Totals.Covered)
	}
	if took > 10*time.Second && !raceEnabled {
		t.Fatalf("too slow: %s", took)
	}
}

// A network here and its two halves there cover each other: only one side
// may be offered for removal, or taking every advice loses the addresses.
func TestHalvesDoNotCoverTheWhole(t *testing.T) {
	net := netip.MustParsePrefix
	rep := &Report{Providers: []Provider{
		provider("whole", nil, []netip.Prefix{net("10.0.0.0/24")}),
		provider("halves", nil, []netip.Prefix{net("10.0.0.0/25"), net("10.0.0.128/25")}),
	}}
	an := &analysis{provs: rep.Providers, report: rep, pairs: map[[2]int]*Pair{}, wide: map[[2]int]map[string]bool{}, removable: map[string]bool{}}
	an.run()
	if rep.Totals.Covered != 2 {
		t.Fatalf("%+v", rep.findings)
	}
	for _, f := range rep.findings {
		if o := f.Occ[0]; !o.Remove || o.P != 1 || f.Occ[1].Rule != "10.0.0.0/24" {
			t.Fatalf("%+v", f)
		}
	}
}

func TestManyRegexes(t *testing.T) {
	for i := range 6000 {
		if re := compiled(fmt.Sprintf(`^a%d{1,3}$`, i)); re == nil {
			t.Fatalf("expression %d is lost", i)
		}
	}
	if compiled(`(`) != nil {
		t.Fatal("a broken expression compiled")
	}
}
