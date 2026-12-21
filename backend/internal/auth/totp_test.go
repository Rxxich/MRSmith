package auth

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"mrsmith/internal/store"
)

func TestTOTPVectors(t *testing.T) {
	// RFC 6238, SHA-1 secret "12345678901234567890", last six digits.
	secret := []byte("12345678901234567890")
	for unix, want := range map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 2000000000: "279037"} {
		if got := totpAt(secret, unix/30); got != want {
			t.Errorf("at %d: %s, want %s", unix, got, want)
		}
	}
}

func codeNow(t *testing.T, secretB32 string, at time.Time) string {
	t.Helper()
	raw, err := b32.DecodeString(secretB32)
	if err != nil {
		t.Fatal(err)
	}
	return totpAt(raw, at.Unix()/totpPeriod)
}

func TestTOTPLogin(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db, time.Hour, time.Hour)
	if err := s.createUser("owner", "a-long-password-1", false); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	user := func() *User {
		var u User
		db.Get(store.Users, "owner", &u)
		return &u
	}

	setup, err := s.StartTOTP(user())
	if err != nil || setup.Size < 21 || setup.QR == "" || len(setup.Secret) != 32 {
		t.Fatalf("setup: %+v %v", setup, err)
	}
	// not on until confirmed
	if _, _, _, err := s.Login(ctx, "owner", "a-long-password-1", "", "1.1.1.1", ""); err != nil {
		t.Fatalf("login before confirming: %v", err)
	}
	if _, err := s.EnableTOTP(user(), "000000"); err == nil {
		t.Fatal("a wrong code turned codes on")
	}
	codes, err := s.EnableTOTP(user(), codeNow(t, setup.Secret, time.Now()))
	if err != nil || len(codes) != recoveryCount {
		t.Fatalf("enable: %v %v", codes, err)
	}

	// the step used to confirm cannot sign in again: wait for the next one
	if _, _, _, err := s.Login(ctx, "owner", "a-long-password-1", "", "1.1.1.2", ""); !errors.Is(err, ErrCodeRequired) {
		t.Fatalf("no code: %v", err)
	}
	if _, _, _, err := s.Login(ctx, "owner", "wrong", "123456", "1.1.1.2", ""); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("wrong password with a code: %v", err)
	}
	if _, _, _, err := s.Login(ctx, "owner", "a-long-password-1", "999999", "1.1.1.3", ""); !errors.Is(err, ErrBadCode) {
		t.Fatalf("bad code: %v", err)
	}
	next := time.Now().Add(totpPeriod * time.Second)
	u := user()
	if !checkCode(u, codeNow(t, setup.Secret, next), next) {
		t.Fatal("next step refused")
	}
	if checkCode(u, codeNow(t, setup.Secret, next), next) {
		t.Fatal("a code was accepted twice")
	}

	// a recovery code works once, with spaces and in capitals too
	if _, _, _, err := s.Login(ctx, "owner", "a-long-password-1", " "+codes[0]+" ", "1.1.1.4", ""); err != nil {
		t.Fatalf("recovery code: %v", err)
	}
	if len(user().TOTPRecovery) != recoveryCount-1 {
		t.Fatalf("recovery codes left: %d", len(user().TOTPRecovery))
	}
	if _, _, _, err := s.Login(ctx, "owner", "a-long-password-1", codes[0], "1.1.1.5", ""); !errors.Is(err, ErrBadCode) {
		t.Fatalf("used recovery code: %v", err)
	}

	if err := s.DisableTOTP(ctx, user(), "nope"); err == nil {
		t.Fatal("turned off without the password")
	}
	if err := s.DisableTOTP(ctx, user(), "a-long-password-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.Login(ctx, "owner", "a-long-password-1", "", "1.1.1.6", ""); err != nil {
		t.Fatalf("after turning off: %v", err)
	}

	// reset-password on the server turns codes off for a lost phone
	setup, _ = s.StartTOTP(user())
	s.EnableTOTP(user(), codeNow(t, setup.Secret, time.Now()))
	if err := s.ResetPassword("owner", io.Discard); err != nil {
		t.Fatal(err)
	}
	if u := user(); u.TOTPSecret != "" || u.TOTPRecovery != nil {
		t.Fatalf("reset kept codes: %+v", u)
	}
}
