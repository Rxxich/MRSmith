package certs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"mrsmith/internal/apperr"
)

// A records for nodes: the panel points a name at a node's address through
// the same DNS access it uses for certificates, so the owner never has to
// open the DNS provider. Only Cloudflare for now.

// cloudflareAPI is the API root; tests point it at a fake.
var cloudflareAPI = "https://api.cloudflare.com/client/v4"

// RecordProviders can hold node records.
var RecordProviders = map[string]bool{"cloudflare": true}

// SetARecord makes name point at ip: it creates the record or changes the
// one there. It refuses a name that is a CNAME or has several A records.
func (s *Service) SetARecord(account, name, ip string) error {
	cf, err := s.cfClient(account)
	if err != nil {
		return err
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil || !addr.Is4() {
		return apperr.Bad("адрес ноды не IPv4: %s", ip)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	zone, err := cf.zone(ctx, name)
	if err != nil {
		return err
	}
	var recs []cfRecord
	if err := cf.do(ctx, http.MethodGet, "/zones/"+zone+"/dns_records?"+url.Values{"name": {name}}.Encode(), nil, &recs); err != nil {
		return err
	}
	var a []cfRecord
	for _, r := range recs {
		switch r.Type {
		case "A":
			a = append(a, r)
		case "CNAME":
			return apperr.Bad("%s — это CNAME на %s: уберите его в Cloudflare или выберите другое имя", name, r.Content)
		}
	}
	body := map[string]any{"type": "A", "name": name, "content": ip, "ttl": 1, "proxied": false,
		"comment": "MRSmith: адрес ноды"}
	switch len(a) {
	case 0:
		return cf.do(ctx, http.MethodPost, "/zones/"+zone+"/dns_records", body, nil)
	case 1:
		if a[0].Content == ip && !a[0].Proxied {
			return nil
		}
		return cf.do(ctx, http.MethodPatch, "/zones/"+zone+"/dns_records/"+a[0].ID, body, nil)
	}
	return apperr.Bad("у %s несколько A-записей: оставьте одну в Cloudflare", name)
}

// DeleteARecord removes the A record of name, but only when it points at
// ip: a name moved elsewhere by hand stays as it is.
func (s *Service) DeleteARecord(account, name, ip string) error {
	cf, err := s.cfClient(account)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	zone, err := cf.zone(ctx, name)
	if err != nil {
		return err
	}
	var recs []cfRecord
	if err := cf.do(ctx, http.MethodGet, "/zones/"+zone+"/dns_records?"+url.Values{"name": {name}, "type": {"A"}}.Encode(), nil, &recs); err != nil {
		return err
	}
	for _, r := range recs {
		if r.Content == ip {
			if err := cf.do(ctx, http.MethodDelete, "/zones/"+zone+"/dns_records/"+r.ID, nil, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

type cfRecord struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Content string `json:"content"`
	Proxied bool   `json:"proxied"`
}

type cfClient struct {
	token string
	http  *http.Client
}

func (s *Service) cfClient(account string) (*cfClient, error) {
	a, creds, err := s.account(account)
	if err != nil {
		if err == ErrAccountNotFound {
			return nil, apperr.Bad("выберите DNS-доступ")
		}
		return nil, err
	}
	if !RecordProviders[a.Provider] {
		return nil, apperr.Bad("записи для нод панель пока создаёт только в Cloudflare")
	}
	return &cfClient{token: creds["token"], http: s.http}, nil
}

// zone finds the zone of name: the longest of its parents the token sees.
func (c *cfClient) zone(ctx context.Context, name string) (string, error) {
	labels := strings.Split(strings.TrimSuffix(name, "."), ".")
	for i := 0; i+1 < len(labels); i++ {
		cand := strings.Join(labels[i:], ".")
		var zones []struct {
			ID string `json:"id"`
		}
		if err := c.do(ctx, http.MethodGet, "/zones?"+url.Values{"name": {cand}}.Encode(), nil, &zones); err != nil {
			return "", err
		}
		if len(zones) > 0 {
			return zones[0].ID, nil
		}
	}
	return "", apperr.Bad("Cloudflare не знает зону для %s: домен в другом аккаунте или токену не дан Zone → Read", name)
}

func (c *cfClient) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, cloudflareAPI+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("Cloudflare недоступен: %w", err)
	}
	defer res.Body.Close()
	var env struct {
		Success bool                       `json:"success"`
		Errors  []struct{ Message string } `json:"errors"`
		Result  json.RawMessage            `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&env); err != nil {
		return fmt.Errorf("Cloudflare ответил %d", res.StatusCode)
	}
	if !env.Success {
		msg := fmt.Sprintf("HTTP %d", res.StatusCode)
		if len(env.Errors) > 0 {
			msg = env.Errors[0].Message
		}
		if res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusUnauthorized {
			return apperr.Bad("Cloudflare не дал прав: %s. Токену нужны Zone → DNS → Edit и Zone → Zone → Read", msg)
		}
		return apperr.Bad("Cloudflare: %s", msg)
	}
	if out != nil {
		return json.Unmarshal(env.Result, out)
	}
	return nil
}
