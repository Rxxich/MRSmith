package nodeproto

import (
	"strings"
	"time"
)

// SitesCheck is how well-known sites open from the server.
type SitesCheck struct {
	At     time.Time     `json:"at"`
	Sites  []SiteResult  `json:"sites"`
	Speeds []SpeedResult `json:"speeds,omitempty"`
}

// States of a site.
const (
	SiteOK      = "ok"
	SiteRefused = "refused" // it answers, but turns this address away
	SiteDown    = "down"
)

type SiteResult struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Group string `json:"group"`
	State string `json:"state"`
	// Milliseconds: the name, one TCP connection (median and worst of
	// Tries), the TLS handshake, the first byte of the answer.
	DNSMs   float64 `json:"dnsMs,omitempty"`
	ConnMs  float64 `json:"connMs,omitempty"`
	WorstMs float64 `json:"worstMs,omitempty"`
	TLSMs   float64 `json:"tlsMs,omitempty"`
	FirstMs float64 `json:"firstMs,omitempty"`
	Tries   int     `json:"tries,omitempty"`
	// Lost connections failed or needed a second packet.
	Lost   int    `json:"lost,omitempty"`
	Status int    `json:"status,omitempty"`
	Note   string `json:"note,omitempty"`
}

// SpeedResult is one connection downloading from a well-known place.
type SpeedResult struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	Bps   float64 `json:"bps,omitempty"`
	RTTMs float64 `json:"rttMs,omitempty"`
	Error string  `json:"error,omitempty"`
}

// SitesTraffic bounds the traffic of one check of the sites.
const SitesTraffic = 200 << 20

// RegionCheck is the country the server's address belongs to, as asked of
// address bases and of the sites themselves.
type RegionCheck struct {
	At   time.Time    `json:"at"`
	IPv4 string       `json:"ipv4,omitempty"`
	IPv6 string       `json:"ipv6,omitempty"`
	List []RegionItem `json:"list"`
}

type RegionItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Base: a base of addresses, not a site people open.
	Base bool `json:"base,omitempty"`
	// Two letters; empty when it did not answer over that protocol.
	V4   string `json:"v4,omitempty"`
	V6   string `json:"v6,omitempty"`
	Note string `json:"note,omitempty"`
	// Bad: the note is trouble (a captcha, a refusal).
	Bad bool `json:"bad,omitempty"`
}

// CountryCode is a two-letter code in capitals, or nothing.
func CountryCode(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if len(s) != 2 || s[0] < 'A' || s[0] > 'Z' || s[1] < 'A' || s[1] > 'Z' || s == "XX" || s == "ZZ" || s == "WW" {
		return ""
	}
	if s == "UK" {
		return "GB"
	}
	return s
}
