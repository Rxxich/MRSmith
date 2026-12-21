package certs

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"html"
	"strings"
	"sync"
	"time"

	"github.com/go-acme/lego/v4/certcrypto"
	"github.com/go-acme/lego/v4/certificate"
	"github.com/go-acme/lego/v4/challenge/dns01"
	"github.com/go-acme/lego/v4/lego"
	legolog "github.com/go-acme/lego/v4/log"
	"github.com/go-acme/lego/v4/registration"

	"mrsmith/internal/apperr"
	"mrsmith/internal/store"
)

// Pauses after failed attempts, then once a day.
var retryDelays = []time.Duration{15 * time.Minute, time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour, 24 * time.Hour}

func retryDelay(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	if attempts > len(retryDelays) {
		return retryDelays[len(retryDelays)-1]
	}
	return retryDelays[attempts-1]
}

// ---- ACME account ----------------------------------------------------------------

type acmeUser struct {
	Email string                 `json:"email"`
	Key   string                 `json:"key"` // sealed PEM
	Reg   *registration.Resource `json:"reg,omitempty"`
	key   crypto.PrivateKey
}

func (u *acmeUser) GetEmail() string                        { return u.Email }
func (u *acmeUser) GetRegistration() *registration.Resource { return u.Reg }
func (u *acmeUser) GetPrivateKey() crypto.PrivateKey        { return u.key }

func accountKey(dir string) string {
	h := sha256.Sum256([]byte(dir))
	return "acme-account-" + hex.EncodeToString(h[:6])
}

// acmeAccount loads the account for a CA, or makes a new key for it. A new
// email means a new registration.
func (s *Service) acmeAccount(dir, email string) (*acmeUser, error) {
	key := accountKey(dir)
	var u acmeUser
	err := s.db.Get(store.Secrets, key, &u)
	if err == nil {
		raw, err := s.box.Open(u.Key, "secrets/"+key)
		if err != nil {
			return nil, err
		}
		block, _ := pem.Decode(raw)
		if block == nil {
			return nil, errors.New("ключ ACME-аккаунта повреждён")
		}
		if u.key, err = x509.ParseECPrivateKey(block.Bytes); err != nil {
			return nil, err
		}
		if u.Email != email {
			u.Email, u.Reg = email, nil
		}
		return &u, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	pk, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalECPrivateKey(pk)
	if err != nil {
		return nil, err
	}
	u = acmeUser{Email: email, key: pk, Key: s.box.Seal(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), "secrets/"+key)}
	return &u, s.db.Put(store.Secrets, key, &u)
}

func (s *Service) directory(st Settings) (string, bool) {
	if s.opts.Directory != "" {
		return s.opts.Directory, false
	}
	if st.Staging {
		return lego.LEDirectoryStaging, true
	}
	return lego.LEDirectoryProduction, false
}

// obtainLego gets a certificate from the CA through DNS-01.
func (s *Service) obtainLego(c *Cert, a *Account, creds map[string]string) ([]byte, []byte, bool, error) {
	st := s.Settings()
	dir, staging := s.directory(st)
	user, err := s.acmeAccount(dir, st.Email)
	if err != nil {
		return nil, nil, false, err
	}
	cfg := lego.NewConfig(user)
	cfg.CADirURL = dir
	cfg.UserAgent = s.opts.UserAgent
	cfg.Certificate.KeyType = certcrypto.EC256
	if c.KeyType == KeyRSA2048 {
		cfg.Certificate.KeyType = certcrypto.RSA2048
	}
	client, err := lego.NewClient(cfg)
	if err != nil {
		return nil, nil, false, fmt.Errorf("центр сертификации недоступен: %w", err)
	}
	if user.Reg == nil {
		s.setStep(c.ID, "Регистрирую аккаунт Let's Encrypt")
		reg, err := client.Registration.Register(registration.RegisterOptions{TermsOfServiceAgreed: true})
		if err != nil {
			return nil, nil, false, fmt.Errorf("регистрация в Let's Encrypt: %w", err)
		}
		user.Reg = reg
		if err := s.db.Put(store.Secrets, accountKey(dir), user); err != nil {
			return nil, nil, false, err
		}
	}
	prov, err := newProvider(a.Provider, creds, s.http)
	if err != nil {
		return nil, nil, false, err
	}
	resolvers := s.opts.Resolvers
	if len(resolvers) == 0 {
		resolvers = []string{"1.1.1.1:53", "8.8.8.8:53"}
	}
	if err := client.Challenge.SetDNS01Provider(prov, dns01.AddRecursiveNameservers(resolvers), dohPreCheck(s.http)); err != nil {
		return nil, nil, false, err
	}
	res, err := client.Certificate.Obtain(certificate.ObtainRequest{Domains: c.Domains, Bundle: true})
	if err != nil {
		return nil, nil, false, err
	}
	return res.Certificate, res.PrivateKey, staging, nil
}

// ---- lego's log as progress ------------------------------------------------------

var legoSteps = []struct{ in, step string }{
	{"Obtaining bundled SAN certificate", "Заказываю сертификат"},
	{"Obtaining SAN certificate", "Заказываю сертификат"},
	{"Preparing to solve DNS-01", "Добавляю TXT-записи в DNS"},
	{"Trying to solve DNS-01", "Жду, пока TXT-записи разойдутся по DNS"},
	{"Waiting for DNS record propagation", "Жду, пока TXT-записи разойдутся по DNS"},
	{"Checking DNS record propagation", "Жду, пока TXT-записи разойдутся по DNS"},
	{"The server validated our request", "Let's Encrypt проверил домен"},
	{"Cleaning DNS-01 challenge", "Убираю TXT-записи"},
	{"Validations succeeded; requesting certificates", "Получаю сертификат"},
	{"Server responded with a certificate", "Сертификат получен"},
}

type legoLogger struct{ s *Service }

func (l legoLogger) line(msg string) {
	for _, st := range legoSteps {
		if strings.Contains(msg, st.in) {
			l.s.mu.Lock()
			if id := l.s.current; id != "" {
				l.s.running[id] = st.step
			}
			l.s.mu.Unlock()
			break
		}
	}
	l.s.log.Debug("acme", "msg", strings.TrimSpace(msg))
}

func (l legoLogger) Fatal(args ...any)                 { l.line(fmt.Sprint(args...)) }
func (l legoLogger) Fatalln(args ...any)               { l.line(fmt.Sprintln(args...)) }
func (l legoLogger) Fatalf(format string, args ...any) { l.line(fmt.Sprintf(format, args...)) }
func (l legoLogger) Print(args ...any)                 { l.line(fmt.Sprint(args...)) }
func (l legoLogger) Println(args ...any)               { l.line(fmt.Sprintln(args...)) }
func (l legoLogger) Printf(format string, args ...any) { l.line(fmt.Sprintf(format, args...)) }

var hookOnce sync.Once

// hookLegoLog sends lego's log (a global) to the first service: the panel
// has one.
func hookLegoLog(s *Service) {
	hookOnce.Do(func() { legolog.Logger = legoLogger{s} })
}

func (s *Service) setStep(id, step string) {
	s.mu.Lock()
	s.running[id] = step
	s.mu.Unlock()
}

// ---- issuing -------------------------------------------------------------------------

// parseIssued checks the chain against the key and reads the leaf.
func parseIssued(chain, key []byte) (*x509.Certificate, error) {
	pair, err := tls.X509KeyPair(chain, key)
	if err != nil {
		return nil, fmt.Errorf("сертификат не подходит к ключу: %w", err)
	}
	return x509.ParseCertificate(pair.Certificate[0])
}

func Fingerprint(leaf *x509.Certificate) string {
	h := sha256.Sum256(leaf.Raw)
	return hex.EncodeToString(h[:])
}

// issue gets a certificate for c now. It records the outcome on the record.
func (s *Service) issue(id string) {
	s.issueMu.Lock()
	defer s.issueMu.Unlock()
	c, err := s.get(id)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.running[id] = "Готовлюсь"
	s.current = id
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.running, id)
		s.current = ""
		s.mu.Unlock()
	}()
	renewal := c.Issued != nil
	s.log.Info("issuing certificate", "cert", c.Name, "domains", strings.Join(c.Domains, ","), "renewal", renewal)

	chain, key, staging, err := func() ([]byte, []byte, bool, error) {
		a, creds, err := s.account(c.Account)
		if err != nil {
			return nil, nil, false, fmt.Errorf("DNS-доступ: %w", err)
		}
		return s.obtain(c, a, creds)
	}()
	var leaf *x509.Certificate
	if err == nil {
		leaf, err = parseIssued(chain, key)
	}
	now := s.now().UTC()
	if err != nil {
		msg := errText(err)
		s.log.Warn("certificate not issued", "cert", c.Name, "err", msg)
		var attempts int
		var next time.Time
		_, _ = store.Modify(s.db, store.Certs, id, func(c *Cert) error {
			c.Attempts++
			c.Error, c.Force = msg, false
			c.NextAttempt = now.Add(retryDelay(c.Attempts))
			attempts, next = c.Attempts, c.NextAttempt
			return nil
		})
		if attempts == 1 || attempts == 3 || attempts%6 == 0 {
			s.notify(failureMessage(c, msg, renewal, next.Sub(now)))
		}
		return
	}
	issuer := leaf.Issuer.CommonName
	if issuer == "" && len(leaf.Issuer.Organization) > 0 {
		issuer = leaf.Issuer.Organization[0]
	}
	iss := &Issued{
		Fingerprint: Fingerprint(leaf), Serial: leaf.SerialNumber.Text(16), Issuer: issuer,
		Domains: leaf.DNSNames, NotBefore: leaf.NotBefore.UTC(), NotAfter: leaf.NotAfter.UTC(), IssuedAt: now,
		Staging: staging, For: requestKey(c.Domains, c.KeyType), Chain: string(chain),
		Key: s.box.Seal(key, "cert/"+id),
	}
	_, err = store.Modify(s.db, store.Certs, id, func(c *Cert) error {
		c.Issued, c.Error, c.Attempts, c.NextAttempt, c.Force = iss, "", 0, time.Time{}, false
		return nil
	})
	if err != nil {
		s.log.Error("certificate not saved", "cert", c.Name, "err", err)
		return
	}
	s.log.Info("certificate issued", "cert", c.Name, "until", iss.NotAfter.Format(time.DateOnly), "staging", staging)
	s.notify(successMessage(c, iss, renewal))
}

// errText shortens lego's errors: they repeat the domain and wrap a lot.
func errText(err error) string {
	msg := err.Error()
	if e, ok := apperr.As(err); ok {
		msg = e.Msg
	}
	msg = strings.ReplaceAll(msg, "\n", " ")
	if len(msg) > 600 {
		msg = msg[:600] + "…"
	}
	return msg
}

func (s *Service) notify(text string) {
	if s.Notify != nil {
		s.Notify(text)
	}
}

func successMessage(c *Cert, i *Issued, renewal bool) string {
	what := "выпущен"
	if renewal {
		what = "продлён"
	}
	test := ""
	if i.Staging {
		test = " (тестовый, браузеры ему не доверяют)"
	}
	return fmt.Sprintf("🔐 Сертификат <b>%s</b> %s%s, действует до %s.\n%s",
		html.EscapeString(c.Name), what, test, i.NotAfter.Format("02.01.2006"), html.EscapeString(strings.Join(c.Domains, ", ")))
}

func failureMessage(c *Cert, msg string, renewal bool, next time.Duration) string {
	what := "выпустить"
	tail := ""
	if renewal && c.Issued != nil {
		what = "продлить"
		tail = fmt.Sprintf("\nТекущий действует до %s.", c.Issued.NotAfter.Format("02.01.2006"))
	}
	return fmt.Sprintf("⚠️ Не удалось %s сертификат <b>%s</b>: %s\nСледующая попытка через %s.%s",
		what, html.EscapeString(c.Name), html.EscapeString(msg), next.Round(time.Minute), tail)
}

// due tells whether c needs a certificate now.
func (s *Service) due(c *Cert, now time.Time) bool {
	if c.Force {
		return true
	}
	if now.Before(c.NextAttempt) {
		return false
	}
	if c.Issued == nil || c.Issued.For != requestKey(c.Domains, c.KeyType) {
		return true
	}
	return !now.Before(renewAt(c.Issued))
}

// Renew asks for a new certificate now, also after failures.
func (s *Service) Renew(id string) (*View, error) {
	_, err := store.Modify(s.db, store.Certs, id, func(c *Cert) error {
		c.NextAttempt, c.Force = time.Time{}, true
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

func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// CheckNow issues and renews whatever is due and returns when done.
func (s *Service) CheckNow(ctx context.Context) { s.check(ctx) }

// check issues and renews whatever is due, one at a time.
func (s *Service) check(ctx context.Context) {
	all, err := s.load()
	if err != nil {
		s.log.Error("certificates", "err", err)
		return
	}
	now := s.now()
	for i := range all {
		if ctx.Err() != nil {
			return
		}
		if s.due(&all[i], now) {
			s.issue(all[i].ID)
		}
	}
}

// Run keeps certificates issued until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	s.check(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.wake:
		}
		s.check(ctx)
	}
}
