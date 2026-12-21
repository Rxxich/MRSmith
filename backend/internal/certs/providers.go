package certs

import (
	"fmt"
	"net/http"
	"time"

	"github.com/go-acme/lego/v4/challenge"
	"github.com/go-acme/lego/v4/providers/dns/beget"
	"github.com/go-acme/lego/v4/providers/dns/bunny"
	"github.com/go-acme/lego/v4/providers/dns/cloudflare"
	"github.com/go-acme/lego/v4/providers/dns/gcore"
	"github.com/go-acme/lego/v4/providers/dns/regru"
	"github.com/go-acme/lego/v4/providers/dns/timewebcloud"
)

// Field is one credential a DNS provider asks for.
type Field struct {
	Key       string `json:"key"`
	Label     string `json:"label"`
	Hint      string `json:"hint,omitempty"`
	Secret    bool   `json:"secret,omitempty"`
	Multiline bool   `json:"multiline,omitempty"`
}

// ProviderInfo describes a DNS provider for the UI.
type ProviderInfo struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Fields []Field `json:"fields"`
	Help   string  `json:"help,omitempty"`
}

// Providers lists the DNS services the panel can put TXT records into.
var Providers = []ProviderInfo{
	{ID: "cloudflare", Name: "Cloudflare", Fields: []Field{
		{Key: "token", Label: "API-токен", Hint: "Профиль → API Tokens → Create Token → шаблон «Edit zone DNS». Хватит прав Zone → DNS → Edit на нужные зоны.", Secret: true},
	}},
	{ID: "gcore", Name: "Gcore", Fields: []Field{
		{Key: "token", Label: "Постоянный API-токен", Hint: "Профиль → API Tokens.", Secret: true},
	}},
	{ID: "bunny", Name: "Bunny.net", Fields: []Field{
		{Key: "apiKey", Label: "API-ключ", Hint: "Account Settings → API.", Secret: true},
	}},
	{ID: "timeweb", Name: "Timeweb Cloud", Fields: []Field{
		{Key: "token", Label: "API-токен", Hint: "Панель Timeweb Cloud → API и Terraform → токен (JWT).", Secret: true},
	}},
	{ID: "regru", Name: "Reg.ru", Fields: []Field{
		{Key: "username", Label: "Логин"},
		{Key: "password", Label: "Альтернативный пароль API", Hint: "В настройках API Reg.ru задайте этот пароль и разрешите IP сервера, где работает панель.", Secret: true},
	}},
	{ID: "beget", Name: "Beget", Fields: []Field{
		{Key: "username", Label: "Логин"},
		{Key: "password", Label: "Пароль API", Hint: "Панель Beget → API → пароль для API.", Secret: true},
	}},
}

func providerInfo(id string) (ProviderInfo, bool) {
	for _, p := range Providers {
		if p.ID == id {
			return p, true
		}
	}
	return ProviderInfo{}, false
}

// propagation is how long the panel waits for TXT records to show up in DNS.
const propagation = 3 * time.Minute

// newProvider builds the lego DNS provider from saved credentials.
func newProvider(id string, c map[string]string, client *http.Client) (challenge.Provider, error) {
	switch id {
	case "cloudflare":
		cfg := cloudflare.NewDefaultConfig()
		cfg.AuthToken = c["token"]
		cfg.PropagationTimeout, cfg.HTTPClient = propagation, client
		return cloudflare.NewDNSProviderConfig(cfg)
	case "gcore":
		cfg := gcore.NewDefaultConfig()
		cfg.APIToken = c["token"]
		cfg.PropagationTimeout, cfg.HTTPClient = propagation, client
		return gcore.NewDNSProviderConfig(cfg)
	case "bunny":
		cfg := bunny.NewDefaultConfig()
		cfg.APIKey = c["apiKey"]
		cfg.PropagationTimeout, cfg.HTTPClient = propagation, client
		return bunny.NewDNSProviderConfig(cfg)
	case "timeweb":
		cfg := timewebcloud.NewDefaultConfig()
		cfg.AuthToken = c["token"]
		cfg.PropagationTimeout, cfg.HTTPClient = propagation, client
		return timewebcloud.NewDNSProviderConfig(cfg)
	case "regru":
		cfg := regru.NewDefaultConfig()
		cfg.Username, cfg.Password = c["username"], c["password"]
		cfg.PropagationTimeout, cfg.HTTPClient = propagation, client
		return regru.NewDNSProviderConfig(cfg)
	case "beget":
		cfg := beget.NewDefaultConfig()
		cfg.Username, cfg.Password = c["username"], c["password"]
		cfg.PropagationTimeout, cfg.HTTPClient = propagation, client
		return beget.NewDNSProviderConfig(cfg)
	}
	return nil, fmt.Errorf("неизвестный DNS-провайдер %q", id)
}
