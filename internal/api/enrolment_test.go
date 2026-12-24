package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/totp"
)

// Two-factor comes on with the secret the code was for, and for whoever proved
// they hold the account, whatever else reaches it meanwhile.
func TestTwoFactorComesOnWithTheSecretThatWasProved(t *testing.T) {
	for name, meanwhile := range map[string]func(*Server, *models.User) error{
		"set up again": func(s *Server, u *models.User) error { return s.Store.SetUserTOTPSecret(u.ID, "ANOTHERSECRET") },
		"password changed": func(s *Server, u *models.User) error {
			return s.Store.UpdateUserPassword(u.ID, "new", u.PasswordHash, "")
		},
		"nothing": nil,
	} {
		t.Run(name, func(t *testing.T) {
			s, u := identityServer(t)
			secret, _ := totp.GenerateSecret()
			if err := s.Store.SetUserTOTPSecret(u.ID, secret); err != nil {
				t.Fatal(err)
			}
			code, err := totp.Code(secret, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			r := signedIn(t, s, u, http.MethodPost, fmt.Sprintf(`{"code":%q,"password":"alicepw1234"}`, code))
			// Between the last check and the write: as the code is spent.
			done := meanwhile == nil
			if err := s.Store.DB().Callback().Update().After("gorm:commit_or_rollback_transaction").Register("test:meanwhile", func(tx *gorm.DB) {
				if !done && tx.Statement.Table == "users" {
					done = true
					if err := meanwhile(s, u); err != nil {
						t.Error(err)
					}
				}
			}); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			s.handle2FAEnable(w, r)
			want := http.StatusConflict
			if meanwhile == nil {
				want = http.StatusOK
			}
			got, _ := s.Store.GetUser(u.ID)
			if w.Code != want || got.TOTPEnabled != (want == http.StatusOK) {
				t.Errorf("answered %d %s, two-factor on: %v; want %d", w.Code, w.Body, got.TOTPEnabled, want)
			}
		})
	}
}

// A setup that was under way when two-factor came on does not take it off.
func TestASetupLeavesTwoFactorOn(t *testing.T) {
	s, u := identityServer(t)
	r := signedIn(t, s, u, http.MethodPost, "")
	if err := s.Store.SetUserTOTPSecret(u.ID, "PROVED"); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.EnableUserTOTP(u.ID, nil); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.handle2FASetup(w, r)
	got, _ := s.Store.GetUser(u.ID)
	secret, _ := s.Store.UserTOTPSecret(got)
	if w.Code != http.StatusConflict || !got.TOTPEnabled || secret != "PROVED" {
		t.Errorf("answered %d; two-factor on: %v, with the proved secret: %v", w.Code, got.TOTPEnabled, secret == "PROVED")
	}
}
