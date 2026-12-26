package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"mrsmith/internal/apperr"
	"mrsmith/internal/store"
)

type User struct {
	ID                string    `json:"id"`
	Username          string    `json:"username"`
	PassHash          string    `json:"passHash"`
	CreatedAt         time.Time `json:"createdAt"`
	PasswordChangedAt time.Time `json:"passwordChangedAt"`
	// MustChangePassword is set while the password is still the generated one.
	MustChangePassword bool `json:"mustChangePassword"`
	// Sign-in codes: the secret (base32), one waiting for confirmation,
	// hashed recovery codes and the last time step used (no replays).
	TOTPSecret    string    `json:"totpSecret,omitempty"`
	TOTPPending   string    `json:"totpPending,omitempty"`
	TOTPRecovery  []string  `json:"totpRecovery,omitempty"`
	TOTPLastStep  int64     `json:"totpLastStep,omitempty"`
	TOTPEnabledAt time.Time `json:"totpEnabledAt,omitzero"`
	// Known are the addresses this user has signed in from (a /64 of IPv6)
	// and when last.
	Known map[string]time.Time `json:"known,omitempty"`
}

type Session struct {
	ID        string    `json:"id"`
	TokenHash string    `json:"tokenHash"`
	UserID    string    `json:"userId"`
	CSRF      string    `json:"csrf"`
	CreatedAt time.Time `json:"createdAt"`
	LastSeen  time.Time `json:"lastSeen"`
	ExpiresAt time.Time `json:"expiresAt"`
	IP        string    `json:"ip"`
	UserAgent string    `json:"userAgent"`
	// NewIP: nobody has signed in from there before. Only Login sets it.
	NewIP bool `json:"-"`
}

var (
	ErrInvalidCredentials = apperr.New(http.StatusUnauthorized, "неверный логин или пароль")
	ErrNoSession          = apperr.New(http.StatusUnauthorized, "нужно войти")
	ErrWrongPassword      = apperr.New(http.StatusBadRequest, "текущий пароль указан неверно")
)

// BlockedError tells the client how long to wait before the next attempt.
type BlockedError struct{ Wait time.Duration }

func (e *BlockedError) Error() string {
	return fmt.Sprintf("слишком много неудачных попыток, повторите через %s", e.Wait.Round(time.Second))
}

var usernameRe = regexp.MustCompile(`^[a-zA-Z0-9._-]{3,64}$`)

type Service struct {
	db        *store.DB
	ttl, idle time.Duration
	byIP      *limiter
	byUser    *limiter
	confirms  *limiter // wrong current passwords in the settings, by user
	hashSem   chan struct{}
	dummyHash string
}

func New(db *store.DB, ttl, idle time.Duration) *Service {
	dummy, _ := HashPassword(GeneratePassword())
	return &Service{
		db:   db,
		ttl:  ttl,
		idle: idle,
		// 5 failures per IP in 15 min -> 5 min block, doubling up to 24 h.
		byIP: newLimiter(5, 15*time.Minute, 5*time.Minute, 24*time.Hour),
		// 20 failures per username from anywhere -> 5 min block, up to 1 h.
		// Kept short so an attacker cannot lock the owner out for long.
		byUser:    newLimiter(20, 15*time.Minute, 5*time.Minute, time.Hour),
		confirms:  newLimiter(5, 15*time.Minute, 5*time.Minute, time.Hour),
		hashSem:   make(chan struct{}, 2),
		dummyHash: dummy,
	}
}

func userKey(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

// Bootstrap creates the first administrator with a generated login and
// password when no user exists yet, and prints them once to out. Nothing
// secret ever has to live in configuration files.
func (s *Service) Bootstrap(out io.Writer) (username, password string, err error) {
	if s.db.Count(store.Users) > 0 {
		return "", "", nil
	}
	username = "smith-" + randomName(6)
	password = GeneratePassword()
	if err := s.createUser(username, password, true); err != nil {
		return "", "", err
	}
	printCredentials(out, "создан администратор", username, password)
	return username, password, nil
}

// printCredentials shows a login and password in a block that is easy to
// spot in container logs.
func printCredentials(out io.Writer, title, username, password string) {
	line := strings.Repeat("=", 64)
	fmt.Fprintf(out, "\n%s\n MRSmith: %s\n\n   логин:  %s\n   пароль: %s\n\n"+
		" Войдите и смените пароль в настройках. Эти данные больше не будут показаны.\n%s\n\n",
		line, title, username, password, line)
}

func randomName(n int) string {
	const alphabet = "abcdefghijkmnpqrstuvwxyz23456789"
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

func (s *Service) createUser(username, password string, mustChange bool) error {
	hash, err := HashPassword(password)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	u := &User{ID: store.NewID(), Username: username, PassHash: hash, CreatedAt: now, PasswordChangedAt: now, MustChangePassword: mustChange}
	ok, err := s.db.Insert(store.Users, userKey(username), u)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("пользователь %s уже существует", username)
	}
	return nil
}

// turn waits for one of the few places to check a password in. The limits on
// attempts are looked at and counted inside it: requests sent all at once
// would otherwise pass them before the first one fails.
func (s *Service) turn(ctx context.Context) (done func(), err error) {
	select {
	case s.hashSem <- struct{}{}:
		return func() { <-s.hashSem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// confirm checks the current password before a change of the account.
func (s *Service) confirm(ctx context.Context, user *User, password string) error {
	done, err := s.turn(ctx)
	if err != nil {
		return err
	}
	defer done()
	if wait := s.confirms.blocked(user.ID, time.Now()); wait > 0 {
		return &BlockedError{wait}
	}
	if ok, err := VerifyPassword(user.PassHash, password); err != nil || !ok {
		s.confirms.fail(user.ID, time.Now())
		return ErrWrongPassword
	}
	s.confirms.success(user.ID)
	return nil
}

// Login checks credentials and opens a session. The returned token is only
// ever stored hashed.
func (s *Service) Login(ctx context.Context, username, password, code, ip, ua string) (string, *Session, *User, error) {
	displayIP := ip
	key := userKey(username)
	ip = ipKey(ip)
	blocked := func(now time.Time) error {
		if wait := max(s.byIP.blocked(ip, now), s.byUser.blocked(key, now)); wait > 0 {
			return &BlockedError{wait}
		}
		return nil
	}
	if err := blocked(time.Now()); err != nil {
		return "", nil, nil, err
	}
	done, err := s.turn(ctx)
	if err != nil {
		return "", nil, nil, err
	}
	defer done()
	now := time.Now()
	if err := blocked(now); err != nil {
		return "", nil, nil, err
	}
	if len(password) > MaxPasswordLen*4 || len(username) > 128 {
		s.byIP.fail(ip, now)
		return "", nil, nil, ErrInvalidCredentials
	}
	var u User
	err = s.db.Get(store.Users, key, &u)
	hash := u.PassHash
	if err != nil {
		hash = s.dummyHash // equalise timing for unknown users
	}
	ok, verr := VerifyPassword(hash, password)
	if err != nil || verr != nil || !ok {
		s.byIP.fail(ip, now)
		s.byUser.fail(key, now)
		return "", nil, nil, ErrInvalidCredentials
	}
	// The second step: a code from the app, when the owner turned codes on.
	if u.TOTPSecret != "" {
		if strings.TrimSpace(code) == "" {
			return "", nil, nil, ErrCodeRequired
		}
		// Checked and crossed out in one go: of two sign-ins with the same
		// code only one gets in.
		cur, err := store.Modify(s.db, store.Users, key, func(cur *User) error {
			if len(code) > 64 || !checkCode(cur, code, now) {
				return ErrBadCode
			}
			return nil
		})
		if errors.Is(err, ErrBadCode) {
			s.byIP.fail(ip, now)
			s.byUser.fail(key, now)
		}
		if err != nil {
			return "", nil, nil, err
		}
		u = *cur
	}
	s.byIP.success(ip)
	s.byUser.success(key)

	token := randomToken()
	sess := &Session{
		ID:        store.NewID(),
		TokenHash: hashToken(token),
		UserID:    u.ID,
		CSRF:      store.RandomHex(32),
		CreatedAt: now.UTC(),
		LastSeen:  now.UTC(),
		ExpiresAt: now.Add(s.ttl).UTC(),
		IP:        displayIP,
		UserAgent: truncate(ua, 300),
	}
	if sess.NewIP, err = s.remember(&u, key, ip, now); err != nil {
		return "", nil, nil, err
	}
	if err := s.db.Put(store.Sessions, sess.TokenHash, sess); err != nil {
		return "", nil, nil, err
	}
	return token, sess, &u, nil
}

const (
	knownFor = 90 * 24 * time.Hour // an address not used so long is new again
	knownMax = 200
)

// remember notes the address of a sign-in and tells whether it is new.
func (s *Service) remember(u *User, key, ip string, now time.Time) (isNew bool, err error) {
	var open []Session
	if u.Known == nil { // the first sign-in since the panel keeps them
		if open, err = s.Sessions(u.ID); err != nil {
			return false, err
		}
	}
	_, err = store.Modify(s.db, store.Users, key, func(cur *User) error {
		known := map[string]time.Time{}
		for _, x := range open {
			known[ipKey(x.IP)] = x.LastSeen
		}
		for a, at := range cur.Known {
			known[a] = at
		}
		for a, at := range known {
			if now.Sub(at) > knownFor {
				delete(known, a)
			}
		}
		_, ok := known[ip]
		isNew = !ok
		known[ip] = now.UTC()
		for len(known) > knownMax {
			oldest := ip
			for a, at := range known {
				if at.Before(known[oldest]) {
					oldest = a
				}
			}
			delete(known, oldest)
		}
		cur.Known = known
		return nil
	})
	return isNew, err
}

// Authenticate resolves a session token.
func (s *Service) Authenticate(token string) (*Session, *User, error) {
	if token == "" || len(token) > 128 {
		return nil, nil, ErrNoSession
	}
	th := hashToken(token)
	var sess Session
	if err := s.db.Get(store.Sessions, th, &sess); err != nil {
		return nil, nil, ErrNoSession
	}
	now := time.Now()
	if now.After(sess.ExpiresAt) || now.Sub(sess.LastSeen) > s.idle {
		_ = s.db.Delete(store.Sessions, th)
		return nil, nil, ErrNoSession
	}
	u, err := s.userByID(sess.UserID)
	if err != nil {
		_ = s.db.Delete(store.Sessions, th)
		return nil, nil, ErrNoSession
	}
	if now.Sub(sess.LastSeen) > time.Minute {
		sess.LastSeen = now.UTC()
		// Writing back what was read above would bring to life a session that
		// was ended meanwhile.
		_, err := store.Modify(s.db, store.Sessions, th, func(x *Session) error {
			x.LastSeen = sess.LastSeen
			return nil
		})
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil, ErrNoSession
		}
	}
	return &sess, u, nil
}

func (s *Service) userByID(id string) (*User, error) {
	users, err := store.List[User](s.db, store.Users, "")
	if err != nil {
		return nil, err
	}
	for i := range users {
		if users[i].ID == id {
			return &users[i], nil
		}
	}
	return nil, store.ErrNotFound
}

func (s *Service) Logout(token string) {
	if token != "" {
		_ = s.db.Delete(store.Sessions, hashToken(token))
	}
}

func (s *Service) ChangePassword(ctx context.Context, user *User, current, next string, keepSession string) error {
	if err := s.confirm(ctx, user, current); err != nil {
		return err
	}
	if err := CheckPasswordPolicy(next); err != nil {
		return err
	}
	if current == next {
		return apperr.Bad("новый пароль совпадает с текущим")
	}
	hash, err := HashPassword(next)
	if err != nil {
		return err
	}
	if _, err := store.Modify(s.db, store.Users, userKey(user.Username), func(u *User) error {
		u.PassHash = hash
		u.PasswordChangedAt = time.Now().UTC()
		u.MustChangePassword = false
		return nil
	}); err != nil {
		return err
	}
	s.revokeAll(user.ID, keepSession)
	return nil
}

// ChangeUsername renames the account after checking the current password.
func (s *Service) ChangeUsername(ctx context.Context, user *User, next, password string) error {
	next = strings.TrimSpace(next)
	if !usernameRe.MatchString(next) {
		return apperr.Bad("логин: от 3 до 64 символов — латиница, цифры, точка, дефис, подчёркивание")
	}
	if err := s.confirm(ctx, user, password); err != nil {
		return err
	}
	if userKey(next) == userKey(user.Username) {
		_, err := store.Modify(s.db, store.Users, userKey(user.Username), func(u *User) error {
			u.Username = next
			return nil
		})
		return err
	}
	_, moved, err := store.Rekey(s.db, store.Users, userKey(user.Username), userKey(next), func(u *User) { u.Username = next })
	if err != nil {
		return err
	}
	if !moved {
		return apperr.Conflict("такой логин уже занят")
	}
	return nil
}

// ResetPassword sets a new random password and ends every session. Used by
// the command line, for owners locked out of the panel. With an empty
// username the only account is reset.
func (s *Service) ResetPassword(username string, out io.Writer) error {
	if username == "" {
		users, err := store.List[User](s.db, store.Users, "")
		if err != nil {
			return err
		}
		if len(users) != 1 {
			return fmt.Errorf("укажите логин: mrsmith reset-password <логин>")
		}
		username = users[0].Username
	}
	pw := GeneratePassword()
	hash, err := HashPassword(pw)
	if err != nil {
		return err
	}
	u, err := store.Modify(s.db, store.Users, userKey(username), func(u *User) error {
		u.PassHash = hash
		u.PasswordChangedAt = time.Now().UTC()
		u.MustChangePassword = true
		// Whoever runs this on the server owns it: a lost phone must not lock them out.
		u.TOTPSecret, u.TOTPPending, u.TOTPRecovery, u.TOTPLastStep, u.TOTPEnabledAt = "", "", nil, 0, time.Time{}
		return nil
	})
	if err != nil {
		return fmt.Errorf("пользователь %q не найден", username)
	}
	s.revokeAll(u.ID, "")
	printCredentials(out, "пароль сброшен, вход по коду выключен, все сессии завершены", u.Username, pw)
	return nil
}

func (s *Service) Sessions(userID string) ([]Session, error) {
	all, err := store.List[Session](s.db, store.Sessions, "")
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, x := range all {
		if x.UserID == userID {
			out = append(out, x)
		}
	}
	return out, nil
}

func (s *Service) Revoke(userID, sessionID string) error {
	all, err := store.List[Session](s.db, store.Sessions, "")
	if err != nil {
		return err
	}
	for _, x := range all {
		if x.UserID == userID && x.ID == sessionID {
			return s.db.Delete(store.Sessions, x.TokenHash)
		}
	}
	return store.ErrNotFound
}

func (s *Service) revokeAll(userID, keepSessionID string) {
	all, _ := store.List[Session](s.db, store.Sessions, "")
	for _, x := range all {
		if x.UserID == userID && x.ID != keepSessionID {
			_ = s.db.Delete(store.Sessions, x.TokenHash)
		}
	}
}

// Cleanup removes expired sessions and stale limiter entries.
func (s *Service) Cleanup() {
	now := time.Now()
	all, _ := store.List[Session](s.db, store.Sessions, "")
	for _, x := range all {
		if now.After(x.ExpiresAt) || now.Sub(x.LastSeen) > s.idle {
			_ = s.db.Delete(store.Sessions, x.TokenHash)
		}
	}
	s.byIP.sweep(now)
	s.byUser.sweep(now)
	s.confirms.sweep(now)
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

func truncate(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "")
	}
	return s
}
