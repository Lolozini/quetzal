package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"gorm.io/gorm"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/notify"
	"github.com/lolozini/quetzal/internal/store"
)

// Access to a server is given by whoever may give it at the moment it is written.
func TestAccessIsGivenByWhoeverStillMay(t *testing.T) {
	for name, c := range map[string]struct {
		change string
		status int
	}{
		"handed over":   {"UPDATE servers SET owner_id = 999", http.StatusNotFound},
		"suspended":     {"UPDATE servers SET desired_state = '" + string(models.StateSuspended) + "'", http.StatusConflict},
		"signed out":    {"DELETE FROM sessions", http.StatusUnauthorized},
		"none of these": {"UPDATE servers SET display_name = 'other'", 0},
	} {
		for _, route := range []string{"grant", "invite"} {
			t.Run(route+", "+name, func(t *testing.T) {
				s, alice := identityServer(t)
				bob := uploadUser(t, s.Store, "bob")
				s.Mailer = func(context.Context, map[string]string, []string, notify.Mail) error { return nil }
				if err := s.Store.SetSMTPConfig(map[string]string{"host": "smtp.example", "from": "p@example.com"}); err != nil {
					t.Fatal(err)
				}
				if err := s.Store.SetSetting(store.SettingPublicURL, "https://panel.example"); err != nil {
					t.Fatal(err)
				}
				srv := &models.Server{Slug: "s", Namespace: "s", OwnerID: alice.ID, DesiredState: models.StateRunning}
				if err := s.Store.CreateServer(srv); err != nil {
					t.Fatal(err)
				}
				handler, body, want := s.handleGrantAccess, `{"username":"bob","permissions":["view"]}`, http.StatusNoContent
				if route == "invite" {
					handler, body, want = s.handleCreateInvite, `{"email":"carol@example.com","permissions":["view"]}`, http.StatusCreated
				}
				if c.status != 0 {
					want = c.status
				}
				r := signedIn(t, s, alice, http.MethodPost, body)
				r.SetPathValue("id", "1")
				justBeforeTheWrite(t, s, func(db *gorm.DB) {
					if err := db.Exec(c.change).Error; err != nil {
						t.Error(err)
					}
				})
				w := httptest.NewRecorder()
				handler(w, r)
				if w.Code != want {
					t.Errorf("answered %d %s, want %d", w.Code, w.Body, want)
				}
				_, err := s.Store.GetServerAccess(srv.ID, bob.ID)
				invites, _ := s.Store.CountServerInvites(srv.ID)
				if given := err == nil || invites > 0; given != (c.status == 0) {
					t.Errorf("access given: %v, want %v", given, c.status == 0)
				}
			})
		}
	}
}
