// Package reputation checks a node's address and domain against public
// block lists (DNSBL): a listed address gets mail refused, sites flagged and,
// when the domain lands in a domain list, the domain may be suspended by its
// registrar. The lists answer DNS queries, so a check needs no keys.
package reputation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"
)

// List is one block list.
type List struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Kind: "ip" lists addresses, "domain" lists domains.
	Kind string `json:"kind"`
	// About says what the list collects.
	About string `json:"about"`
	// Weight is how much a listing here hurts, for the score of the address.
	Weight int `json:"weight"`
	// Info lists judge the neighbours (the subnet, the whole hoster): a hint,
	// not a verdict on the address.
	Info   bool   `json:"info,omitempty"`
	Delist string `json:"delist"`
	zone   string
	// Test points (RFC 5782): listed must be listed, clean must not be. A
	// list that fails them does not answer this resolver and is not trusted.
	listed, clean string
	// codes names answers; errors are answers that mean "refused".
	codes  map[string]string
	errors map[string]string
}

// Lists are the lists checked, most important first.
var Lists = []List{
	{ID: "spamhaus-zen", Name: "Spamhaus ZEN", Kind: "ip", zone: "zen.spamhaus.org",
		About: "главный список спама и взломанных хостов: по нему почтовики, хостеры и регистраторы решают, банить ли адрес и домены на нём", Weight: 30,
		Delist: "https://check.spamhaus.org/", listed: "2.0.0.127", clean: "1.0.0.127",
		codes: map[string]string{
			"127.0.0.2": "SBL: источник спама", "127.0.0.3": "CSS: рассылки с адреса", "127.0.0.4": "XBL: заражённый или взломанный хост",
			"127.0.0.5": "XBL", "127.0.0.6": "XBL", "127.0.0.7": "XBL", "127.0.0.9": "DROP: сеть целиком под запретом",
			"127.0.0.10": "PBL: адрес из пула для домашних пользователей", "127.0.0.11": "PBL: адрес из пула для домашних пользователей",
		},
		errors: map[string]string{
			"127.255.255.252": "ошибка запроса", "127.255.255.254": "Spamhaus не отвечает публичным DNS-серверам",
			"127.255.255.255": "слишком много запросов с этого DNS-сервера",
		}},
	{ID: "barracuda", Name: "Barracuda", Kind: "ip", zone: "b.barracudacentral.org",
		About: "адреса — источники спама; по нему режут почту многие корпоративные фильтры", Weight: 10, Delist: "https://www.barracudacentral.org/rbl/removal-request",
		listed: "2.0.0.127", clean: "1.0.0.127"},
	{ID: "spamcop", Name: "SpamCop", Kind: "ip", zone: "bl.spamcop.net",
		About: "адреса, на которые жаловались за спам в последние дни", Weight: 8, Delist: "https://www.spamcop.net/bl.shtml",
		listed: "2.0.0.127", clean: "1.0.0.127"},
	{ID: "uceprotect-1", Name: "UCEPROTECT L1", Kind: "ip", zone: "dnsbl-1.uceprotect.net",
		About: "адреса, которые слали спам или попадали в ловушки", Weight: 8, Delist: "https://www.uceprotect.net/en/rblcheck.php",
		listed: "2.0.0.127", clean: "1.0.0.127"},
	{ID: "blocklist-de", Name: "blocklist.de", Kind: "ip", zone: "bl.blocklist.de",
		About: "адреса, с которых подбирали пароли SSH, почты, сайтов", Weight: 6, Delist: "https://www.blocklist.de/en/search.html",
		listed: "2.0.0.127", clean: "1.0.0.127"},
	{ID: "dronebl", Name: "DroneBL", Kind: "ip", zone: "dnsbl.dronebl.org",
		About: "открытые прокси, ботнеты, заражённые хосты", Weight: 6, Delist: "https://dronebl.org/lookup",
		listed: "2.0.0.127", clean: "1.0.0.127"},
	{ID: "psbl", Name: "PSBL", Kind: "ip", zone: "psbl.surriel.com",
		About: "адреса, которые слали спам в ловушки", Weight: 4, Delist: "https://psbl.org/",
		listed: "2.0.0.127", clean: "1.0.0.127"},
	{ID: "mailspike", Name: "Mailspike", Kind: "ip", zone: "bl.mailspike.net",
		About: "адреса с плохой почтовой репутацией", Weight: 4, Delist: "https://mailspike.org/",
		listed: "2.0.0.127", clean: "1.0.0.127"},
	{ID: "uceprotect-2", Name: "UCEPROTECT L2", Kind: "ip", zone: "dnsbl-2.uceprotect.net", Info: true,
		About: "подсети, где много спамящих адресов: про соседей, не про саму ноду", Weight: 1, Delist: "https://www.uceprotect.net/en/rblcheck.php",
		listed: "2.0.0.127", clean: "1.0.0.127"},
	{ID: "uceprotect-3", Name: "UCEPROTECT L3", Kind: "ip", zone: "dnsbl-3.uceprotect.net", Info: true,
		About: "сети хостеров, где много спама: про соседей, не про саму ноду", Weight: 1, Delist: "https://www.uceprotect.net/en/rblcheck.php",
		listed: "2.0.0.127", clean: "1.0.0.127"},

	{ID: "spamhaus-dbl", Name: "Spamhaus DBL", Kind: "domain", zone: "dbl.spamhaus.org",
		About: "домены спама, фишинга и вирусов: из-за него регистраторы снимают домены", Weight: 20,
		Delist: "https://check.spamhaus.org/", listed: "dbltest.com", clean: "example.com",
		codes: map[string]string{
			"127.0.1.2": "спам", "127.0.1.4": "фишинг", "127.0.1.5": "вирусы", "127.0.1.6": "управление ботнетом",
			"127.0.1.102": "взломанный сайт: спам", "127.0.1.103": "взломанный сайт: редиректы", "127.0.1.104": "взломанный сайт: фишинг",
			"127.0.1.105": "взломанный сайт: вирусы", "127.0.1.106": "взломанный сайт: ботнет",
		},
		errors: map[string]string{
			"127.0.1.255": "Spamhaus не отвечает публичным DNS-серверам", "127.255.255.252": "ошибка запроса",
			"127.255.255.254": "Spamhaus не отвечает публичным DNS-серверам", "127.255.255.255": "слишком много запросов с этого DNS-сервера",
		}},
	{ID: "surbl", Name: "SURBL", Kind: "domain", zone: "multi.surbl.org",
		About: "домены из ссылок в спаме и фишинге", Weight: 6, Delist: "https://surbl.org/surbl-analysis",
		listed: "test.surbl.org", clean: "example.com",
		errors: map[string]string{"127.0.0.1": "SURBL не отвечает этому DNS-серверу"}},
	{ID: "uribl", Name: "URIBL", Kind: "domain", zone: "multi.uribl.com",
		About: "домены из ссылок в спаме", Weight: 6, Delist: "https://admin.uribl.com/",
		listed: "test.uribl.com", clean: "example.com",
		errors: map[string]string{"127.0.0.1": "URIBL не отвечает публичным DNS-серверам"}},
}

// Status of one list.
const (
	Clean   = "clean"
	Listed  = "listed"
	Unknown = "unknown"
)

type Result struct {
	List
	Status string `json:"status"`
	// What says why it is listed; Note why it could not be checked.
	What string `json:"what,omitempty"`
	Note string `json:"note,omitempty"`
	// Via is the resolver that answered.
	Via string `json:"via,omitempty"`
}

type Report struct {
	IP      string    `json:"ip,omitempty"`
	Domain  string    `json:"domain,omitempty"`
	At      time.Time `json:"at"`
	Results []Result  `json:"results"`
}

// Resolver answers A queries: the addresses, or none for NXDOMAIN.
type Resolver struct {
	Name   string
	Lookup func(ctx context.Context, name string) ([]string, error)
}

// Resolvers are tried in turn per list: the server's own DNS, then the
// list's own name servers asked directly (Spamhaus and URIBL refuse big
// public resolvers, and a VPS usually forwards to one), then DNS-over-HTTPS,
// which no ISP or proxy can rewrite.
func Resolvers(client *http.Client) []Resolver {
	google := doh{client, "https://dns.google/resolve"}
	return []Resolver{
		{Name: "DNS сервера", Lookup: systemLookup},
		{Name: "прямой запрос", Lookup: directLookup(google)},
		{Name: "Google DNS", Lookup: google.a},
		{Name: "Cloudflare DNS", Lookup: doh{client, "https://cloudflare-dns.com/dns-query"}.a},
	}
}

func systemLookup(ctx context.Context, name string) ([]string, error) {
	addrs, err := net.DefaultResolver.LookupHost(ctx, name)
	if dnsErr, ok := err.(*net.DNSError); ok && dnsErr.IsNotFound {
		return nil, nil
	}
	return addrs, err
}

// directLookup asks a name server of the list itself. Its address comes
// from DNS-over-HTTPS, so a rewriting local DNS cannot send the query astray.
func directLookup(d doh) func(ctx context.Context, name string) ([]string, error) {
	var mu sync.Mutex
	servers := map[string]string{} // zone → "ip:53"
	return func(ctx context.Context, name string) ([]string, error) {
		zone := ""
		for _, l := range Lists {
			if strings.HasSuffix(name, "."+l.zone) {
				zone = l.zone
			}
		}
		if zone == "" {
			return nil, errors.New("не зона списка")
		}
		mu.Lock()
		srv := servers[zone]
		mu.Unlock()
		if srv == "" {
			var err error
			if srv, err = d.nameServer(ctx, zone); err != nil {
				return nil, err
			}
			mu.Lock()
			servers[zone] = srv
			mu.Unlock()
		}
		r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var dl net.Dialer
			return dl.DialContext(ctx, network, srv)
		}}
		addrs, err := r.LookupHost(ctx, name)
		if dnsErr, ok := err.(*net.DNSError); ok && dnsErr.IsNotFound {
			return nil, nil
		}
		return addrs, err
	}
}

// doh is a JSON DNS-over-HTTPS server.
type doh struct {
	client *http.Client
	server string
}

func (d doh) a(ctx context.Context, name string) ([]string, error) { return d.query(ctx, name, 1) }

// nameServer finds a public IPv4 address of a name server of zone, or of
// the nearest parent that has its own.
func (d doh) nameServer(ctx context.Context, zone string) (string, error) {
	var hosts []string
	for z := zone; strings.Count(z, ".") >= 1 && len(hosts) == 0; {
		hosts, _ = d.query(ctx, z, 2)
		_, z, _ = strings.Cut(z, ".")
	}
	if len(hosts) == 0 {
		return "", fmt.Errorf("не найдены DNS-серверы %s", zone)
	}
	for _, h := range hosts {
		addrs, err := d.a(ctx, strings.TrimSuffix(h, "."))
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ip, err := netip.ParseAddr(a); err == nil && ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate() {
				return net.JoinHostPort(a, "53"), nil
			}
		}
	}
	return "", fmt.Errorf("нет адресов DNS-серверов %s", zone)
}

// query returns the answers of one type (1 = A, 2 = NS); none for NXDOMAIN.
func (d doh) query(ctx context.Context, name string, qtype int) ([]string, error) {
	q := url.Values{"name": {name}, "type": {fmt.Sprint(qtype)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.server+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/dns-json")
	res, err := d.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var out struct {
		Status int `json:"Status"`
		Answer []struct {
			Type int    `json:"type"`
			Data string `json:"data"`
		} `json:"Answer"`
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, res.Body, 64<<10)).Decode(&out); err != nil {
		return nil, err
	}
	switch out.Status {
	case 0:
	case 3: // NXDOMAIN
		return nil, nil
	default:
		return nil, fmt.Errorf("DNS status %d", out.Status)
	}
	var vals []string
	for _, a := range out.Answer {
		if a.Type == qtype {
			vals = append(vals, a.Data)
		}
	}
	return vals, nil
}

// RegisteredDomain is what domain lists hold: example.com for node.example.com.
func RegisteredDomain(host string) string {
	d, err := publicsuffix.EffectiveTLDPlusOne(strings.TrimSuffix(strings.ToLower(host), "."))
	if err != nil {
		return ""
	}
	return d
}

// Check asks every list about ip and domain ("" skips one).
func Check(ctx context.Context, ip, domain string, resolvers []Resolver) Report {
	rep := Report{IP: ip, Domain: RegisteredDomain(domain), At: time.Now().UTC()}
	var rev string
	if a, err := netip.ParseAddr(ip); err == nil && a.Is4() {
		b := a.As4()
		rev = fmt.Sprintf("%d.%d.%d.%d", b[3], b[2], b[1], b[0])
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, l := range Lists {
		key := rev
		if l.Kind == "domain" {
			key = rep.Domain
		}
		if key == "" {
			continue
		}
		wg.Add(1)
		go func(l List, key string) {
			defer wg.Done()
			r := checkList(ctx, l, key, resolvers)
			mu.Lock()
			rep.Results = append(rep.Results, r)
			mu.Unlock()
		}(l, key)
	}
	wg.Wait()
	// In the order of Lists.
	order := map[string]int{}
	for i, l := range Lists {
		order[l.ID] = i
	}
	for i := 1; i < len(rep.Results); i++ {
		for j := i; j > 0 && order[rep.Results[j].ID] < order[rep.Results[j-1].ID]; j-- {
			rep.Results[j], rep.Results[j-1] = rep.Results[j-1], rep.Results[j]
		}
	}
	if rep.Results == nil {
		rep.Results = []Result{}
	}
	return rep
}

// answer reads one reply of a list: listed (with what), clean, or refused.
func (l List) answer(addrs []string) (status, what, refused string) {
	if len(addrs) == 0 {
		return Clean, "", ""
	}
	var whats []string
	for _, a := range addrs {
		ip, err := netip.ParseAddr(a)
		// A DNSBL answers in 127.0.0.0/8; anything else is a rewritten reply.
		if err != nil || !ip.Is4() || ip.As4()[0] != 127 {
			return Unknown, "", "DNS подменяет ответы (" + a + ")"
		}
		if e, ok := l.errors[a]; ok {
			return Unknown, "", e
		}
		if w, ok := l.codes[a]; ok {
			whats = append(whats, w)
		}
	}
	return Listed, strings.Join(whats, ", "), ""
}

func checkList(ctx context.Context, l List, key string, resolvers []Resolver) Result {
	res := Result{List: l, Status: Unknown}
	var notes []string
	for _, rv := range resolvers {
		q := func(k string) (string, string, string, error) {
			c, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			addrs, err := rv.Lookup(c, k+"."+l.zone)
			if err != nil {
				return "", "", "", err
			}
			s, w, refused := l.answer(addrs)
			return s, w, refused, nil
		}
		// The list must work through this resolver before its word counts.
		s, _, refused, err := q(l.listed)
		if err == nil && refused == "" && s != Listed {
			refused = "не отвечает этому DNS-серверу"
		}
		if err == nil && refused == "" {
			if s, _, refused2, err2 := q(l.clean); err2 != nil {
				err = err2
			} else if refused2 != "" || s != Clean {
				refused = "отвечает «в списке» на всё подряд"
			}
		}
		if err != nil {
			notes = append(notes, rv.Name+": "+shortErr(err))
			continue
		}
		if refused != "" {
			notes = append(notes, rv.Name+": "+refused)
			continue
		}
		s, w, refused, err := q(key)
		if err != nil {
			notes = append(notes, rv.Name+": "+shortErr(err))
			continue
		}
		if refused != "" {
			notes = append(notes, rv.Name+": "+refused)
			continue
		}
		res.Status, res.What, res.Via = s, w, rv.Name
		return res
	}
	res.Note = strings.Join(notes, "; ")
	return res
}

func shortErr(err error) string {
	var t interface{ Timeout() bool }
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &t) && t.Timeout()) {
		return "нет ответа"
	}
	s := err.Error()
	if len(s) > 120 {
		s = s[:120] + "…"
	}
	return s
}
