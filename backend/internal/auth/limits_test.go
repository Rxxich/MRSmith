package auth

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"mrsmith/internal/store"
)

func testService(t *testing.T) (*Service, func() *User) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := New(db, time.Hour, time.Hour)
	if err := s.createUser("owner", "a-long-password-1", false); err != nil {
		t.Fatal(err)
	}
	return s, func() *User {
		var u User
		if err := db.Get(store.Users, "owner", &u); err != nil {
			t.Fatal(err)
		}
		return &u
	}
}

// together runs f n times at once and counts the results by error.
func together(n int, f func(i int) error) map[string]int {
	var wg sync.WaitGroup
	var mu sync.Mutex
	got := map[string]int{}
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			err := f(i)
			var b *BlockedError
			k := "ok"
			switch {
			case errors.As(err, &b):
				k = "blocked"
			case err != nil:
				k = err.Error()
			}
			mu.Lock()
			got[k]++
			mu.Unlock()
		}()
	}
	close(start)
	wg.Wait()
	return got
}

// Guesses sent all at once count like guesses sent one by one.
func TestLimitHoldsForParallelGuesses(t *testing.T) {
	s, user := testService(t)
	ctx := context.Background()
	got := together(40, func(i int) error {
		_, _, _, err := s.Login(ctx, "owner", fmt.Sprint("guess-", i), "", "1.1.1.1", "")
		return err
	})
	// Two are checked side by side, so one more may slip through.
	if n := got[ErrInvalidCredentials.Error()]; n < 5 || n > 6 || n+got["blocked"] != 40 {
		t.Errorf("sign-in: %v", got)
	}
	got = together(40, func(i int) error { return s.confirm(ctx, user(), fmt.Sprint("guess-", i)) })
	if n := got[ErrWrongPassword.Error()]; n < 5 || n > 6 || n+got["blocked"] != 40 {
		t.Errorf("current password: %v", got)
	}
	// Whoever holds a session cannot guess on in another form.
	var b *BlockedError
	if err := s.ChangePassword(ctx, user(), "a-long-password-1", "another-password-2", ""); !errors.As(err, &b) {
		t.Errorf("change of password: %v", err)
	}
	if err := s.DisableTOTP(ctx, user(), "a-long-password-1"); !errors.As(err, &b) {
		t.Errorf("turning codes off: %v", err)
	}
	if err := s.ChangeUsername(ctx, user(), "other", "a-long-password-1"); !errors.As(err, &b) {
		t.Errorf("change of login: %v", err)
	}
}

// One code opens one session, however many requests bring it.
func TestCodeWorksOnce(t *testing.T) {
	s, user := testService(t)
	ctx := context.Background()
	setup, err := s.StartTOTP(user())
	if err != nil {
		t.Fatal(err)
	}
	codes, err := s.EnableTOTP(user(), codeNow(t, setup.Secret, time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	got := together(6, func(i int) error {
		_, _, _, err := s.Login(ctx, "owner", "a-long-password-1", codes[0], fmt.Sprint("1.1.2.", i), "")
		return err
	})
	if got["ok"] != 1 || got[ErrBadCode.Error()] != 5 {
		t.Errorf("one recovery code: %v", got)
	}
	if n := len(user().TOTPRecovery); n != recoveryCount-1 {
		t.Errorf("recovery codes left: %d", n)
	}
}

// A flood from many addresses does not reset the counters of the others.
func TestEvictKeepsTheRecent(t *testing.T) {
	l := newLimiter(3, time.Hour, time.Hour, time.Hour)
	at := time.Unix(1_800_000_000, 0)
	for range 3 {
		l.fail("blocked", at)
	}
	for i := range 98 {
		l.fail(fmt.Sprint("old", i), at.Add(time.Duration(i)*time.Second))
	}
	l.fail("recent", at.Add(time.Minute*10))
	l.evictLocked(at.Add(time.Minute * 11))
	if len(l.entries) != 89 || l.entries["blocked"] == nil || l.entries["recent"] == nil || l.entries["old0"] != nil || l.entries["old97"] == nil {
		t.Errorf("%d left, blocked %v, recent %v", len(l.entries), l.entries["blocked"], l.entries["recent"])
	}
}
