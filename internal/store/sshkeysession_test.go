package store

import (
	"errors"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// A key goes in on the strength of a session, as long as that session lasts.
func TestAnSSHKeyNeedsItsSession(t *testing.T) {
	st := newTestStore(t)
	users := make([]*models.User, 2)
	for i, name := range []string{"alice", "bob"} {
		users[i] = &models.User{Username: name, PasswordHash: "x"}
		if err := st.CreateUser(users[i]); err != nil {
			t.Fatal(err)
		}
	}
	alice := users[0]
	for _, s := range []models.Session{
		{Token: "live", UserID: alice.ID, ExpiresAt: time.Now().Add(time.Hour)},
		{Token: "over", UserID: alice.ID, ExpiresAt: time.Now().Add(-time.Hour)},
		{Token: "bobs", UserID: users[1].ID, ExpiresAt: time.Now().Add(time.Hour)},
	} {
		if err := st.db.Create(&s).Error; err != nil {
			t.Fatal(err)
		}
	}
	add := func(session, fp string) error {
		return st.AddSSHKeyFrom(session, &models.SSHKey{UserID: alice.ID, Fingerprint: fp, PublicKey: "k"})
	}
	if err := add("live", "a"); err != nil {
		t.Fatalf("with a session: %v", err)
	}
	for _, session := range []string{"", "over", "bobs", "unknown"} {
		if err := add(session, "b"); !errors.Is(err, ErrCredentialsChanged) {
			t.Errorf("with session %q: %v, want ErrCredentialsChanged", session, err)
		}
	}

	pr := &models.PasswordReset{UserID: alice.ID, TokenHash: "h", ExpiresAt: time.Now().Add(time.Hour)}
	if err := st.db.Create(pr).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.ResetPassword(pr, "y"); err != nil {
		t.Fatal(err)
	}
	if err := add("live", "c"); !errors.Is(err, ErrCredentialsChanged) {
		t.Errorf("after a reset: %v, want ErrCredentialsChanged", err)
	}
	if keys, _ := st.ListSSHKeysForUser(alice.ID); len(keys) != 0 {
		t.Errorf("%d keys after a reset, want none", len(keys))
	}
}
