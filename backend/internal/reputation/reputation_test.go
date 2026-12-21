package reputation

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// world answers like the real lists: test points, one listed address and
// domain, Spamhaus refusing a public resolver.
func world(public bool) func(ctx context.Context, name string) ([]string, error) {
	return func(_ context.Context, name string) ([]string, error) {
		host, zone, _ := strings.Cut(name, ".")
		for _, l := range Lists {
			if strings.HasSuffix(name, "."+l.zone) {
				host, zone = strings.TrimSuffix(name, "."+l.zone), l.zone
			}
		}
		if public && strings.Contains(zone, "spamhaus") {
			if zone == "dbl.spamhaus.org" {
				return []string{"127.0.1.255"}, nil
			}
			return []string{"127.255.255.254"}, nil
		}
		switch {
		case host == "2.0.0.127", host == "dbltest.com", host == "test.surbl.org", host == "test.uribl.com":
			if zone == "dbl.spamhaus.org" {
				return []string{"127.0.1.2"}, nil
			}
			return []string{"127.0.0.2"}, nil
		case host == "7.113.0.203" && (zone == "zen.spamhaus.org" || zone == "b.barracudacentral.org"):
			if zone == "zen.spamhaus.org" {
				return []string{"127.0.0.4"}, nil
			}
			return []string{"127.0.0.2"}, nil
		case host == "bad.com" && zone == "dbl.spamhaus.org":
			return []string{"127.0.1.4"}, nil
		}
		return nil, nil
	}
}

func byID(r Report) map[string]Result {
	m := map[string]Result{}
	for _, x := range r.Results {
		m[x.ID] = x
	}
	return m
}

func TestCheck(t *testing.T) {
	fakeIP := Resolver{Name: "fake-ip", Lookup: func(context.Context, string) ([]string, error) { return []string{"198.18.0.5"}, nil }}
	down := Resolver{Name: "down", Lookup: func(context.Context, string) ([]string, error) { return nil, errors.New("timeout") }}
	public := Resolver{Name: "public", Lookup: world(true)}
	own := Resolver{Name: "own", Lookup: world(false)}

	// A rewriting DNS and a public resolver: the lists that answer it count,
	// Spamhaus stays unchecked rather than wrong.
	r := byID(Check(context.Background(), "203.0.113.7", "node.bad.com", []Resolver{fakeIP, down, public}))
	if b := r["barracuda"]; b.Status != Listed || b.Via != "public" {
		t.Fatalf("barracuda: %+v", b)
	}
	if z := r["spamhaus-zen"]; z.Status != Unknown || !strings.Contains(z.Note, "подменяет") || !strings.Contains(z.Note, "публичным") {
		t.Fatalf("zen through a public resolver: %+v", z)
	}
	if s := r["spamcop"]; s.Status != Clean {
		t.Fatalf("spamcop: %+v", s)
	}
	// The server's own resolver reaches Spamhaus: the codes are named.
	rep := Check(context.Background(), "203.0.113.7", "node.bad.com", []Resolver{own})
	if rep.Domain != "bad.com" {
		t.Fatalf("registered domain: %q", rep.Domain)
	}
	r = byID(rep)
	if z := r["spamhaus-zen"]; z.Status != Listed || !strings.Contains(z.What, "XBL") {
		t.Fatalf("zen: %+v", z)
	}
	if d := r["spamhaus-dbl"]; d.Status != Listed || d.What != "фишинг" {
		t.Fatalf("dbl: %+v", d)
	}
	if rep.Results[0].ID != "spamhaus-zen" {
		t.Fatal("results keep the order of the lists")
	}
	// A list that says "listed" to everything is not trusted.
	all := Resolver{Name: "all", Lookup: func(context.Context, string) ([]string, error) { return []string{"127.0.0.2"}, nil }}
	if s := byID(Check(context.Background(), "203.0.113.8", "", []Resolver{all}))["spamcop"]; s.Status != Unknown {
		t.Fatalf("a list listing everything: %+v", s)
	}
	if RegisteredDomain("test.example.co.uk") != "example.co.uk" {
		t.Fatal("public suffixes")
	}
}
