package store

import (
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// An account that gains administrator standing keeps nothing that someone else
// could have left on it while it was an ordinary one.
func TestAnAccountGivenStandingStartsAfresh(t *testing.T) {
	role := func(s *Store, t *testing.T, name string) *uint {
		r := &models.AdminRole{Name: name, Permissions: []string{models.AdminPermServers}}
		if err := s.CreateAdminRole(r); err != nil {
			t.Fatal(err)
		}
		return &r.ID
	}
	superadmin := func(s *Store, id uint) error { return s.UpdateUserAdminFields(id, true, 0, 0, 0, 0) }
	for name, c := range map[string]struct {
		verified, had bool
		give          func(s *Store, t *testing.T, id uint) error
		keeps, email  bool
	}{
		"a role":     {give: func(s *Store, t *testing.T, id uint) error { return s.SetUserAdminRole(id, role(s, t, "r")) }},
		"superadmin": {give: func(s *Store, _ *testing.T, id uint) error { return superadmin(s, id) }},
		"superadmin, with a confirmed address": {verified: true, email: true,
			give: func(s *Store, _ *testing.T, id uint) error { return superadmin(s, id) }},
		"another role": {had: true, keeps: true, email: true,
			give: func(s *Store, t *testing.T, id uint) error { return s.SetUserAdminRole(id, role(s, t, "r")) }},
		"superadmin, from a role": {had: true, keeps: true, email: true,
			give: func(s *Store, _ *testing.T, id uint) error { return superadmin(s, id) }},
		"no more than quotas": {keeps: true, email: true,
			give: func(s *Store, _ *testing.T, id uint) error { return s.UpdateUserAdminFields(id, false, 3, 0, 0, 0) }},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestStore(t)
			u := &models.User{Username: "alice", PasswordHash: "pw", Email: "a@example.com", EmailVerified: c.verified}
			if err := s.CreateUser(u); err != nil {
				t.Fatal(err)
			}
			if c.had {
				if err := s.DB().Model(u).Update("admin_role_id", role(s, t, "had")).Error; err != nil {
					t.Fatal(err)
				}
			}
			later := time.Now().Add(time.Hour)
			for _, err := range []error{
				s.CreateSession(&models.Session{Token: "s", UserID: u.ID, ExpiresAt: later}, "pw"),
				s.CreateAPIKey(&models.APIKey{UserID: u.ID, Name: "k", Hash: "k"}),
				s.AddSSHKey(&models.SSHKey{UserID: u.ID, Name: "k", PublicKey: "k", Fingerprint: "k"}),
				s.CreatePasswordReset(&models.PasswordReset{UserID: u.ID, TokenHash: "r", ExpiresAt: later}, u),
			} {
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := c.give(s, t, u.ID); err != nil {
				t.Fatal(err)
			}
			for what, m := range map[string]any{"sessions": &models.Session{}, "API keys": &models.APIKey{}, "SSH keys": &models.SSHKey{}, "reset links": &models.PasswordReset{}} {
				var n int64
				s.DB().Model(m).Where("user_id = ?", u.ID).Count(&n)
				if (n == 1) != c.keeps {
					t.Errorf("%d %s left, want them kept: %v", n, what, c.keeps)
				}
			}
			got, _ := s.GetUser(u.ID)
			if (got.Email != "") != c.email || got.PasswordHash != "pw" {
				t.Errorf("address %q, want it kept: %v; password kept: %v", got.Email, c.email, got.PasswordHash == "pw")
			}
		})
	}
}

// An administrator's reset ends what the old password's holder could have left.
func TestAnAdministratorsResetEndsTheKeys(t *testing.T) {
	s := newTestStore(t)
	u := &models.User{Username: "alice", PasswordHash: "pw"}
	if err := s.CreateUser(u); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateAPIKey(&models.APIKey{UserID: u.ID, Name: "k", Hash: "k"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddSSHKey(&models.SSHKey{UserID: u.ID, Name: "k", PublicKey: "k", Fingerprint: "k"}); err != nil {
		t.Fatal(err)
	}
	if err := s.ResetUserPassword(u.ID, "new", "pw"); err != nil {
		t.Fatal(err)
	}
	keys, _ := s.ListAPIKeysForUser(u.ID)
	ssh, _ := s.ListSSHKeysForUser(u.ID)
	if len(keys)+len(ssh) != 0 {
		t.Errorf("%d API keys and %d SSH keys left", len(keys), len(ssh))
	}
}
