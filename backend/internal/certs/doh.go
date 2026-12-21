package certs

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-acme/lego/v4/challenge/dns01"
)

// Before asking Let's Encrypt, lego checks that the TXT record is out: by
// default it asks the domain's own name servers over port 53. Where DNS is
// intercepted (an ISP, a proxy with fake-ip) those answers lie, and the
// check fails though the record is there. Then DNS-over-HTTPS has a say.

// dohServers answer JSON DNS queries over HTTPS.
var dohServers = []string{"https://cloudflare-dns.com/dns-query", "https://dns.google/resolve"}

// dohPreCheck passes when the usual check does, or when a DNS-over-HTTPS
// server already sees the value.
func dohPreCheck(client *http.Client) dns01.ChallengeOption {
	return dns01.WrapPreCheck(func(_, fqdn, value string, check dns01.PreCheckFunc) (bool, error) {
		ok, err := check(fqdn, value)
		if ok {
			return true, nil
		}
		for _, srv := range dohServers {
			if dohHasTXT(client, srv, fqdn, value) {
				return true, nil
			}
		}
		return false, err
	})
}

func dohHasTXT(client *http.Client, server, fqdn, value string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	q := url.Values{"name": {strings.TrimSuffix(fqdn, ".")}, "type": {"TXT"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server+"?"+q.Encode(), nil)
	if err != nil {
		return false
	}
	req.Header.Set("Accept", "application/dns-json")
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var out struct {
		Status int `json:"Status"`
		Answer []struct {
			Type int    `json:"type"`
			Data string `json:"data"`
		} `json:"Answer"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(http.MaxBytesReader(nil, res.Body, 64<<10)).Decode(&out) != nil || out.Status != 0 {
		return false
	}
	for _, a := range out.Answer {
		// Long TXT values come in quoted pieces: "abc" "def".
		if a.Type == 16 && strings.ReplaceAll(strings.ReplaceAll(a.Data, `"`, ""), " ", "") == value {
			return true
		}
	}
	return false
}
