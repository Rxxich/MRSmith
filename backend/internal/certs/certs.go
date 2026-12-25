// Package certs issues TLS certificates from Let's Encrypt through DNS-01,
// renews them and hands them to node agents.
package certs

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/net/idna"

	"mrsmith/internal/apperr"
	"mrsmith/internal/secret"
	"mrsmith/internal/store"
)

var (
	ErrNotFound        = apperr.NotFound("сертификат не найден")
	ErrAccountNotFound = apperr.NotFound("DNS-доступ не найден")
)

const (
	KeyEC256   = "ec256"
	KeyRSA2048 = "rsa2048"
	maxDomains = 50
	maxCerts   = 200
)

// Account is a DNS API access: where the panel creates TXT records.
type Account struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Provider  string    `json:"provider"`
	Creds     string    `json:"creds"` // sealed JSON object
	Hint      string    `json:"hint,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

type AccountView struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Provider     string    `json:"provider"`
	ProviderName string    `json:"providerName"`
	Hint         string    `json:"hint,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	// Certs counts the certificates that use it.
	Certs int `json:"certs"`
}

type AccountInput struct {
	Name     string            `json:"name"`
	Provider string            `json:"provider"`
	Creds    map[string]string `json:"creds"`
}

// Cert is a certificate the panel keeps issued.
type Cert struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Domains   []string  `json:"domains"`
	Account   string    `json:"account"`
	KeyType   string    `json:"keyType"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	Issued    *Issued   `json:"issued,omitempty"`
	// Error is the last failed attempt; a valid older certificate stays in use.
	Error       string    `json:"error,omitempty"`
	Attempts    int       `json:"attempts,omitempty"`
	NextAttempt time.Time `json:"nextAttempt,omitzero"`
	// Force asks for a new certificate now (the "renew" button).
	Force  bool     `json:"force,omitempty"`
	Deploy []Deploy `json:"deploy"`
}

// Issued is the certificate currently in use.
type Issued struct {
	Fingerprint string    `json:"fingerprint"` // SHA-256 of the leaf, hex
	Serial      string    `json:"serial"`
	Issuer      string    `json:"issuer"`
	Domains     []string  `json:"domains"`
	NotBefore   time.Time `json:"notBefore"`
	NotAfter    time.Time `json:"notAfter"`
	IssuedAt    time.Time `json:"issuedAt"`
	Staging     bool      `json:"staging,omitempty"`
	// For is the request it answers (domains and key type): a change asks
	// for a new certificate.
	For   string `json:"for"`
	Chain string `json:"chain"`
	Key   string `json:"key"` // sealed PEM
}

// Deploy puts the certificate on a node; the agent reports how it went.
type Deploy struct {
	Node        string    `json:"node"`
	Target      string    `json:"target"`
	Fingerprint string    `json:"fingerprint,omitempty"`
	Error       string    `json:"error,omitempty"`
	At          time.Time `json:"at,omitzero"`
}

type CertInput struct {
	Name    string        `json:"name"`
	Domains []string      `json:"domains"`
	Account string        `json:"account"`
	KeyType string        `json:"keyType"`
	Deploy  []DeployInput `json:"deploy"`
}

type DeployInput struct {
	Node   string `json:"node"`
	Target string `json:"target"`
}

// Settings of the ACME account.
type Settings struct {
	Email string `json:"email"`
	// Staging uses the Let's Encrypt test service: certificates browsers
	// do not trust, but no rate limits. For trying things out.
	Staging bool `json:"staging"`
}

// Options are fixed at start.
type Options struct {
	// Directory replaces Let's Encrypt (for tests with a local ACME server).
	Directory string
	// Resolvers check that TXT records are visible; empty uses 1.1.1.1 and 8.8.8.8.
	Resolvers []string
	UserAgent string
	// Obtain replaces the CA in tests.
	Obtain ObtainFunc
}

// ObtainFunc gets a certificate for c: the chain and the key in PEM.
type ObtainFunc func(c *Cert, a *Account, creds map[string]string) (chain, key []byte, staging bool, err error)

type Service struct {
	db   *store.DB
	box  *secret.Box
	log  *slog.Logger
	opts Options
	now  func() time.Time
	http *http.Client

	// NodeExists checks deploy targets; nil accepts any node.
	NodeExists func(id string) bool
	// SingleSlot tells targets with fixed files (Remnanode, nginx in
	// Docker): one certificate at a time there. nil: none is.
	SingleSlot func(node, target string) bool
	// Notify sends an HTML message to the admins (Telegram); nil drops it.
	Notify func(html string)

	issueMu sync.Mutex // one issuance at a time
	mu      sync.Mutex
	running map[string]string // cert ID → current step
	current string            // the cert being issued, for lego's log
	wake    chan struct{}

	obtain ObtainFunc
}

func New(db *store.DB, box *secret.Box, log *slog.Logger, opts Options) *Service {
	s := &Service{
		db: db, box: box, log: log, opts: opts, now: time.Now,
		http:    &http.Client{Timeout: 60 * time.Second},
		running: map[string]string{}, wake: make(chan struct{}, 1),
	}
	s.obtain = s.obtainLego
	if opts.Obtain != nil {
		s.obtain = opts.Obtain
	}
	hookLegoLog(s)
	return s
}

// ---- DNS accounts -----------------------------------------------------------

func clip(v string, n int) string {
	v = strings.TrimSpace(strings.ToValidUTF8(v, ""))
	if utf8.RuneCountInString(v) <= n {
		return v
	}
	return string([]rune(v)[:n])
}

func (s *Service) Providers() []ProviderInfo { return Providers }

func (s *Service) loadAccounts() ([]Account, error) {
	return store.List[Account](s.db, store.DNSAccounts, "")
}

func (s *Service) Accounts() ([]AccountView, error) {
	list, err := s.loadAccounts()
	if err != nil {
		return nil, err
	}
	certs, err := s.load()
	if err != nil {
		return nil, err
	}
	out := make([]AccountView, 0, len(list))
	for _, a := range list {
		p, _ := providerInfo(a.Provider)
		v := AccountView{ID: a.ID, Name: a.Name, Provider: a.Provider, ProviderName: p.Name, Hint: a.Hint, CreatedAt: a.CreatedAt}
		for _, c := range certs {
			if c.Account == a.ID {
				v.Certs++
			}
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

func (s *Service) account(id string) (*Account, map[string]string, error) {
	if !store.IsID(id) {
		return nil, nil, ErrAccountNotFound
	}
	var a Account
	if err := s.db.Get(store.DNSAccounts, id, &a); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil, ErrAccountNotFound
		}
		return nil, nil, err
	}
	raw, err := s.box.Open(a.Creds, "dns/"+a.ID)
	if err != nil {
		return nil, nil, err
	}
	creds := map[string]string{}
	if err := json.Unmarshal(raw, &creds); err != nil {
		return nil, nil, err
	}
	return &a, creds, nil
}

func (s *Service) CreateAccount(in AccountInput) (*AccountView, error) {
	p, ok := providerInfo(in.Provider)
	if !ok {
		return nil, apperr.Bad("выберите DNS-провайдера")
	}
	creds := map[string]string{}
	hint := ""
	for _, f := range p.Fields {
		v := strings.TrimSpace(in.Creds[f.Key])
		if v == "" {
			return nil, apperr.Bad("заполните поле «%s»", f.Label)
		}
		if len(v) > 16<<10 {
			return nil, apperr.Bad("поле «%s» слишком длинное", f.Label)
		}
		creds[f.Key] = v
		if f.Secret && hint == "" && len(v) >= 8 {
			hint = "…" + v[len(v)-4:]
		} else if !f.Secret && hint == "" {
			hint = clip(v, 40)
		}
	}
	// The credentials are checked by building the provider: lego refuses
	// obviously incomplete ones.
	if _, err := newProvider(in.Provider, creds, s.http); err != nil {
		return nil, apperr.Bad("%s не принимает эти данные: %v", p.Name, err)
	}
	name := clip(in.Name, 60)
	if name == "" {
		name = p.Name
	}
	raw, _ := json.Marshal(creds)
	a := Account{ID: store.NewID(), Name: name, Provider: p.ID, Hint: hint, CreatedAt: s.now().UTC()}
	a.Creds = s.box.Seal(raw, "dns/"+a.ID)
	if err := s.db.Put(store.DNSAccounts, a.ID, a); err != nil {
		return nil, err
	}
	return &AccountView{ID: a.ID, Name: a.Name, Provider: a.Provider, ProviderName: p.Name, Hint: a.Hint, CreatedAt: a.CreatedAt}, nil
}

func (s *Service) DeleteAccount(id string) error {
	if _, _, err := s.account(id); err != nil && !errors.Is(err, secret.ErrCorrupt) {
		return err
	}
	certs, err := s.load()
	if err != nil {
		return err
	}
	for _, c := range certs {
		if c.Account == id {
			return apperr.Bad("этот доступ нужен сертификату «%s»: сначала выберите для него другой или удалите его", c.Name)
		}
	}
	return s.db.Delete(store.DNSAccounts, id)
}

// ---- settings ----------------------------------------------------------------

const settingsKey = "acme-settings"

func (s *Service) Settings() Settings {
	var st Settings
	_ = s.db.Get(store.Secrets, settingsKey, &st)
	return st
}

var emailRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

func (s *Service) SetSettings(in Settings) (Settings, error) {
	in.Email = strings.TrimSpace(in.Email)
	if in.Email != "" && (len(in.Email) > 200 || !emailRe.MatchString(in.Email)) {
		return Settings{}, apperr.Bad("это не похоже на адрес почты")
	}
	return in, s.db.Put(store.Secrets, settingsKey, in)
}

// ---- certificates -------------------------------------------------------------

func (s *Service) load() ([]Cert, error) {
	return store.List[Cert](s.db, store.Certs, "")
}

func (s *Service) get(id string) (*Cert, error) {
	if !store.IsID(id) {
		return nil, ErrNotFound
	}
	var c Cert
	if err := s.db.Get(store.Certs, id, &c); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &c, nil
}

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// cleanDomains checks and normalizes the names; "*.x" asks for a wildcard.
func cleanDomains(in []string) ([]string, error) {
	var out []string
	for _, raw := range in {
		for _, d := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' || r == ';' }) {
			d = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(d)), ".")
			wild := strings.HasPrefix(d, "*.")
			host := strings.TrimPrefix(d, "*.")
			ascii, err := idna.Lookup.ToASCII(host)
			if err != nil || !strings.Contains(ascii, ".") || strings.Contains(ascii, "*") || len(ascii) > 253 {
				return nil, apperr.Bad("не доменное имя: %s", d)
			}
			if wild {
				ascii = "*." + ascii
			}
			if !slices.Contains(out, ascii) {
				out = append(out, ascii)
			}
		}
	}
	if len(out) == 0 {
		return nil, apperr.Bad("укажите хотя бы один домен")
	}
	if len(out) > maxDomains {
		return nil, apperr.Bad("не больше %d доменов в одном сертификате", maxDomains)
	}
	return out, nil
}

// requestKey is what a certificate must answer: a change means a new one.
func requestKey(domains []string, keyType string) string {
	d := append([]string(nil), domains...)
	sort.Strings(d)
	h := sha256.Sum256([]byte(keyType + "|" + strings.Join(d, ",")))
	return hex.EncodeToString(h[:8])
}

func defaultName(domains []string) string {
	n := strings.TrimPrefix(domains[0], "*.")
	if len(n) > 63 {
		n = n[:63]
	}
	return n
}

func (s *Service) cleanInput(in CertInput, selfID string) (*Cert, error) {
	domains, err := cleanDomains(in.Domains)
	if err != nil {
		return nil, err
	}
	c := &Cert{Domains: domains, Account: in.Account, KeyType: in.KeyType}
	if c.KeyType == "" {
		c.KeyType = KeyEC256
	}
	if c.KeyType != KeyEC256 && c.KeyType != KeyRSA2048 {
		return nil, apperr.Bad("тип ключа: ec256 или rsa2048")
	}
	if _, _, err := s.account(in.Account); err != nil {
		if errors.Is(err, ErrAccountNotFound) {
			return nil, apperr.Bad("выберите DNS-доступ")
		}
		return nil, err
	}
	c.Name = strings.ToLower(strings.TrimSpace(in.Name))
	if c.Name == "" {
		c.Name = defaultName(domains)
	}
	if !nameRe.MatchString(c.Name) {
		return nil, apperr.Bad("имя: латиница, цифры, точка, - и _, это имя папки на нодах")
	}
	all, err := s.load()
	if err != nil {
		return nil, err
	}
	for _, o := range all {
		if o.Name == c.Name && o.ID != selfID {
			return nil, apperr.Bad("сертификат с именем «%s» уже есть", c.Name)
		}
	}
	seen := map[string]bool{}
	for _, d := range in.Deploy {
		if !store.IsID(d.Node) || (s.NodeExists != nil && !s.NodeExists(d.Node)) {
			return nil, apperr.Bad("нода не найдена")
		}
		t := strings.TrimSpace(d.Target)
		if t == "" || len(t) > 40 {
			return nil, apperr.Bad("выберите, куда положить сертификат на ноде")
		}
		k := d.Node + "/" + t
		if seen[k] {
			continue
		}
		seen[k] = true
		if s.SingleSlot != nil && s.SingleSlot(d.Node, t) {
			for _, o := range all {
				if o.ID != selfID && slices.ContainsFunc(o.Deploy, func(x Deploy) bool { return x.Node == d.Node && x.Target == t }) {
					return nil, apperr.Bad("на ноде место «%s» уже занимает сертификат «%s»: снимите его там или выберите другое место", t, o.Name)
				}
			}
		}
		c.Deploy = append(c.Deploy, Deploy{Node: d.Node, Target: t})
	}
	if c.Deploy == nil {
		c.Deploy = []Deploy{}
	}
	return c, nil
}

func (s *Service) Create(in CertInput) (*View, error) {
	if s.db.Count(store.Certs) >= maxCerts {
		return nil, apperr.Bad("слишком много сертификатов")
	}
	c, err := s.cleanInput(in, "")
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	c.ID, c.CreatedAt, c.UpdatedAt = store.NewID(), now, now
	if err := s.db.Put(store.Certs, c.ID, c); err != nil {
		return nil, err
	}
	s.log.Info("certificate added", "cert", c.Name, "domains", strings.Join(c.Domains, ","))
	s.Wake()
	return s.Get(c.ID)
}

// Update changes the certificate. New domains or key type ask for a new
// certificate; the old one stays in use until it arrives. Agent reports
// are kept for deployments that stay.
func (s *Service) Update(id string, in CertInput) (*View, error) {
	next, err := s.cleanInput(in, id)
	if err != nil {
		return nil, err
	}
	_, err = store.Modify(s.db, store.Certs, id, func(c *Cert) error {
		if c.Account != next.Account || requestKey(c.Domains, c.KeyType) != requestKey(next.Domains, next.KeyType) {
			c.Error, c.Attempts, c.NextAttempt = "", 0, time.Time{}
		}
		old := c.Deploy
		c.Name, c.Domains, c.Account, c.KeyType = next.Name, next.Domains, next.Account, next.KeyType
		c.Deploy = next.Deploy
		for i, d := range c.Deploy {
			for _, o := range old {
				if o.Node == d.Node && o.Target == d.Target {
					c.Deploy[i] = o
				}
			}
		}
		c.UpdatedAt = s.now().UTC()
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s.Wake()
	return s.Get(id)
}

func (s *Service) Delete(id string) error {
	c, err := s.get(id)
	if err != nil {
		return err
	}
	if err := s.db.Delete(store.Certs, id); err != nil {
		return err
	}
	s.log.Info("certificate deleted", "cert", c.Name)
	return nil
}

// Files returns the chain and the key, for the admin to download.
func (s *Service) Files(id string) (chain, key []byte, name string, err error) {
	c, err := s.get(id)
	if err != nil {
		return nil, nil, "", err
	}
	if c.Issued == nil {
		return nil, nil, "", apperr.Bad("сертификат ещё не выпущен")
	}
	k, err := s.box.Open(c.Issued.Key, "cert/"+c.ID)
	if err != nil {
		return nil, nil, "", err
	}
	return []byte(c.Issued.Chain), k, c.Name, nil
}

// Place is where a certificate goes on a node.
type Place struct{ Cert, Target string }

// PlacesOn lists the certificates a node is to have.
func (s *Service) PlacesOn(node string) ([]Place, error) {
	certs, err := s.load()
	if err != nil {
		return nil, err
	}
	var out []Place
	for _, c := range certs {
		for _, d := range c.Deploy {
			if d.Node == node {
				out = append(out, Place{Cert: c.ID, Target: d.Target})
			}
		}
	}
	return out, nil
}

// NodeReturned gives a node that is back its certificates again. fresh: the
// server is new inside, so what was put there before is gone.
func (s *Service) NodeReturned(node string, places []Place, fresh bool) error {
	certs, err := s.load()
	if err != nil {
		return err
	}
	for _, c := range certs {
		var add []Deploy
		for _, p := range places {
			if p.Cert == c.ID && !slices.ContainsFunc(c.Deploy, func(d Deploy) bool { return d.Node == node && d.Target == p.Target }) {
				add = append(add, Deploy{Node: node, Target: p.Target})
			}
		}
		if len(add) == 0 && !(fresh && slices.ContainsFunc(c.Deploy, func(d Deploy) bool { return d.Node == node })) {
			continue
		}
		if _, err := store.Modify(s.db, store.Certs, c.ID, func(c *Cert) error {
			for i, d := range c.Deploy {
				if fresh && d.Node == node {
					c.Deploy[i] = Deploy{Node: node, Target: d.Target}
				}
			}
			c.Deploy = append(c.Deploy, add...)
			return nil
		}); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	return nil
}

// ForgetNode drops the deployments to a deleted node.
func (s *Service) ForgetNode(node string) error {
	certs, err := s.load()
	if err != nil {
		return err
	}
	for _, c := range certs {
		if !slices.ContainsFunc(c.Deploy, func(d Deploy) bool { return d.Node == node }) {
			continue
		}
		if _, err := store.Modify(s.db, store.Certs, c.ID, func(c *Cert) error {
			c.Deploy = slices.DeleteFunc(c.Deploy, func(d Deploy) bool { return d.Node == node })
			return nil
		}); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	return nil
}

// ---- views -------------------------------------------------------------------

type IssuedView struct {
	Fingerprint string    `json:"fingerprint"`
	Serial      string    `json:"serial"`
	Issuer      string    `json:"issuer"`
	Domains     []string  `json:"domains"`
	NotBefore   time.Time `json:"notBefore"`
	NotAfter    time.Time `json:"notAfter"`
	IssuedAt    time.Time `json:"issuedAt"`
	Staging     bool      `json:"staging,omitempty"`
	// Outdated: domains or key type changed since; a new one is on its way.
	Outdated bool `json:"outdated,omitempty"`
}

type DeployView struct {
	Deploy
	// State: ok, waiting (the agent has not taken it yet), error, none (nothing issued yet).
	State string `json:"state"`
}

type View struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Domains     []string     `json:"domains"`
	Account     string       `json:"account"`
	KeyType     string       `json:"keyType"`
	CreatedAt   time.Time    `json:"createdAt"`
	UpdatedAt   time.Time    `json:"updatedAt"`
	Status      string       `json:"status"` // issuing, pending, ok, error, expired
	Step        string       `json:"step,omitempty"`
	Error       string       `json:"error,omitempty"`
	NextAttempt time.Time    `json:"nextAttempt,omitzero"`
	RenewAt     time.Time    `json:"renewAt,omitzero"`
	Issued      *IssuedView  `json:"issued,omitempty"`
	Deploy      []DeployView `json:"deploy"`
}

// renewAt is when a certificate is renewed: after two thirds of its life
// (30 days before the end for the usual 90 days).
func renewAt(i *Issued) time.Time {
	return i.NotBefore.Add(i.NotAfter.Sub(i.NotBefore) * 2 / 3)
}

func (s *Service) view(c *Cert) *View {
	v := &View{
		ID: c.ID, Name: c.Name, Domains: c.Domains, Account: c.Account, KeyType: c.KeyType,
		CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt, Error: c.Error, NextAttempt: c.NextAttempt,
		Deploy: make([]DeployView, 0, len(c.Deploy)),
	}
	s.mu.Lock()
	step, running := s.running[c.ID]
	s.mu.Unlock()
	now := s.now()
	switch {
	case running:
		v.Status, v.Step = "issuing", step
	case c.Issued != nil && now.After(c.Issued.NotAfter):
		v.Status = "expired"
	case c.Error != "":
		v.Status = "error"
	case c.Issued == nil:
		v.Status = "pending"
	default:
		v.Status = "ok"
	}
	if i := c.Issued; i != nil {
		v.Issued = &IssuedView{
			Fingerprint: i.Fingerprint, Serial: i.Serial, Issuer: i.Issuer, Domains: i.Domains,
			NotBefore: i.NotBefore, NotAfter: i.NotAfter, IssuedAt: i.IssuedAt, Staging: i.Staging,
			Outdated: i.For != requestKey(c.Domains, c.KeyType),
		}
		v.RenewAt = renewAt(i)
	}
	for _, d := range c.Deploy {
		dv := DeployView{Deploy: d}
		switch {
		case c.Issued == nil:
			dv.State = "none"
		case d.Error != "":
			dv.State = "error"
		case d.Fingerprint == c.Issued.Fingerprint:
			dv.State = "ok"
		default:
			dv.State = "waiting"
		}
		v.Deploy = append(v.Deploy, dv)
	}
	return v
}

func (s *Service) List() ([]*View, error) {
	all, err := s.load()
	if err != nil {
		return nil, err
	}
	out := make([]*View, 0, len(all))
	for i := range all {
		out = append(out, s.view(&all[i]))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *Service) Get(id string) (*View, error) {
	c, err := s.get(id)
	if err != nil {
		return nil, err
	}
	return s.view(c), nil
}
