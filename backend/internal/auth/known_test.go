package auth

import (
	"context"
	"testing"
	"time"

	"mrsmith/internal/store"
)

// A sign-in is news only from an address not used before; the sessions open
// when the panel was updated count as used.
func TestNewAddress(t *testing.T) {
	db, err := store.Open(t.TempDir() + "/a.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(db, time.Hour, time.Hour)
	const pass = "a-long-password-1"
	if err := s.createUser("owner", pass, false); err != nil {
		t.Fatal(err)
	}
	var u User
	if err := db.Get(store.Users, "owner", &u); err != nil {
		t.Fatal(err)
	}
	if err := db.Put(store.Sessions, "old", &Session{ID: "old", TokenHash: "old", UserID: u.ID, IP: "1.1.1.1", LastSeen: time.Now()}); err != nil {
		t.Fatal(err)
	}
	for i, x := range []struct {
		ip    string
		isNew bool
	}{
		{"1.1.1.1", false}, {"2.2.2.2", true}, {"2.2.2.2", false},
		{"2001:db8:1:2::5", true}, {"2001:db8:1:2:aaaa::9", false}, {"2001:db8:1:3::5", true},
	} {
		_, sess, _, err := s.Login(context.Background(), "owner", pass, "", x.ip, "")
		if err != nil {
			t.Fatal(err)
		}
		if sess.NewIP != x.isNew {
			t.Errorf("%d: %s is new: %v", i, x.ip, sess.NewIP)
		}
	}
	if _, err := store.Modify(db, store.Users, "owner", func(u *User) error {
		u.Known["2.2.2.2"] = time.Now().Add(-knownFor - time.Hour)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, sess, _, _ := s.Login(context.Background(), "owner", pass, "", "2.2.2.2", ""); !sess.NewIP {
		t.Error("an address not used for months is new again")
	}
}
