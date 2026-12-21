package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"rsc.io/qr"

	"mrsmith/internal/apperr"
	"mrsmith/internal/store"
)

// Sign-in codes (TOTP, RFC 6238): asked only at sign-in, never for actions.
// The owner turns them on in the settings; `mrsmith reset-password` on the
// server turns them off for a lost phone.

const (
	totpPeriod    = 30
	totpDigits    = 6
	recoveryCount = 10
)

var (
	// ErrCodeRequired asks the login form for the code (the password was right).
	ErrCodeRequired = &apperr.Error{Status: http.StatusUnauthorized, Msg: "введите код из приложения", Code: "totp_required"}
	ErrBadCode      = &apperr.Error{Status: http.StatusUnauthorized, Msg: "код не подошёл: проверьте время на телефоне или введите резервный код", Code: "totp_bad"}
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// totpAt is the code for a time step.
func totpAt(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	m := hmac.New(sha1.New, secret)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", totpDigits, v%1000000)
}

// checkTOTP finds the step a code belongs to (one step either way for a
// clock off by half a minute); 0 when none.
func checkTOTP(secretB32, code string, now time.Time, after int64) int64 {
	secret, err := b32.DecodeString(secretB32)
	if err != nil || len(code) != totpDigits {
		return 0
	}
	cur := now.Unix() / totpPeriod
	for _, st := range []int64{cur, cur - 1, cur + 1} {
		// A code is good once: a step already used is refused.
		if st > after && subtle.ConstantTimeCompare([]byte(totpAt(secret, st)), []byte(code)) == 1 {
			return st
		}
	}
	return 0
}

func cleanCode(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' {
			return -1
		}
		return r
	}, strings.TrimSpace(strings.ToLower(s)))
}

func hashRecovery(code string) string {
	h := sha256.Sum256([]byte("mrsmith-recovery|" + code))
	return hex.EncodeToString(h[:])
}

// checkCode accepts a current code or an unused recovery code and records
// the use on the user.
func checkCode(u *User, raw string, now time.Time) bool {
	code := cleanCode(raw)
	if st := checkTOTP(u.TOTPSecret, code, now, u.TOTPLastStep); st > 0 {
		u.TOTPLastStep = st
		return true
	}
	h := hashRecovery(code)
	for i, r := range u.TOTPRecovery {
		if subtle.ConstantTimeCompare([]byte(r), []byte(h)) == 1 {
			u.TOTPRecovery = append(u.TOTPRecovery[:i:i], u.TOTPRecovery[i+1:]...)
			return true
		}
	}
	return false
}

// TOTPSetup is what the settings show to add the panel to an app.
type TOTPSetup struct {
	Secret string `json:"secret"`
	URI    string `json:"uri"`
	// QR is the code as an SVG path on a Size×Size grid.
	QR   string `json:"qr"`
	Size int    `json:"size"`
}

// StartTOTP makes a new secret for the user; it works only once confirmed.
func (s *Service) StartTOTP(user *User) (*TOTPSetup, error) {
	raw := make([]byte, 20)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	secret := b32.EncodeToString(raw)
	if _, err := store.Modify(s.db, store.Users, userKey(user.Username), func(u *User) error {
		u.TOTPPending = secret
		return nil
	}); err != nil {
		return nil, err
	}
	label := url.PathEscape("MRSmith:" + user.Username)
	uri := fmt.Sprintf("otpauth://totp/%s?secret=%s&issuer=MRSmith&algorithm=SHA1&digits=%d&period=%d", label, secret, totpDigits, totpPeriod)
	code, err := qr.Encode(uri, qr.M)
	if err != nil {
		return nil, err
	}
	var path strings.Builder
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if code.Black(x, y) {
				fmt.Fprintf(&path, "M%d %dh1v1h-1z", x, y)
			}
		}
	}
	return &TOTPSetup{Secret: secret, URI: uri, QR: path.String(), Size: code.Size}, nil
}

// EnableTOTP checks a code against the new secret, turns codes on and
// returns the recovery codes, shown once.
func (s *Service) EnableTOTP(user *User, code string) ([]string, error) {
	var codes []string
	_, err := store.Modify(s.db, store.Users, userKey(user.Username), func(u *User) error {
		if u.TOTPPending == "" {
			return apperr.Bad("сначала нажмите «Включить» и отсканируйте QR-код")
		}
		st := checkTOTP(u.TOTPPending, cleanCode(code), time.Now(), 0)
		if st == 0 {
			return apperr.Bad("код не подошёл: проверьте, что время на телефоне точное")
		}
		codes = make([]string, recoveryCount)
		u.TOTPRecovery = make([]string, recoveryCount)
		for i := range codes {
			codes[i] = randomName(5) + "-" + randomName(5)
			u.TOTPRecovery[i] = hashRecovery(cleanCode(codes[i]))
		}
		u.TOTPSecret, u.TOTPPending, u.TOTPLastStep = u.TOTPPending, "", st
		u.TOTPEnabledAt = time.Now().UTC()
		return nil
	})
	return codes, err
}

// DisableTOTP turns codes off after checking the password.
func (s *Service) DisableTOTP(ctx context.Context, user *User, password string) error {
	ok, err := s.verify(ctx, user.PassHash, password)
	if err != nil || !ok {
		return ErrWrongPassword
	}
	_, err = store.Modify(s.db, store.Users, userKey(user.Username), func(u *User) error {
		u.TOTPSecret, u.TOTPPending, u.TOTPRecovery, u.TOTPLastStep, u.TOTPEnabledAt = "", "", nil, 0, time.Time{}
		return nil
	})
	return err
}
