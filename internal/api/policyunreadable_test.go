package api_test

import (
	"net/http"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
)

// A two-factor requirement that cannot be read is not one that is off.
func TestAnUnreadableTwoFactorPolicyHolds(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	createUser(t, admin, ts.URL, map[string]any{"username": "alice", "password": "alicepw12"})
	alice := loginAs(t, ts.URL, "alice", "alicepw12")
	aliceID := userID(t, admin, ts.URL, "alice")
	srv := &models.Server{Slug: "s", Namespace: "s", OwnerID: aliceID}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	if err := st.AddSSHKey(&models.SSHKey{UserID: aliceID, Fingerprint: "f", PublicKey: "k"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(store.SettingRequire2FA, store.Require2FAAll); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Exec("ALTER TABLE settings RENAME TO settings_away").Error; err != nil {
		t.Fatal(err)
	}
	if r := doMethod(t, alice, http.MethodGet, ts.URL+"/api/servers", nil); r.StatusCode != http.StatusInternalServerError {
		t.Errorf("without a second factor = %d, want 500", r.StatusCode)
	}
	if keys, err := st.ListAuthorizedSSHKeys(srv.ID); err == nil {
		t.Errorf("%d keys let in under a policy nobody could read", len(keys))
	}
	// Whoever has enrolled is not held back.
	if err := st.DB().Model(&models.User{}).Where("id = ?", aliceID).Update("totp_enabled", true).Error; err != nil {
		t.Fatal(err)
	}
	if r := doMethod(t, alice, http.MethodGet, ts.URL+"/api/servers", nil); r.StatusCode != http.StatusOK {
		t.Errorf("with a second factor = %d, want 200", r.StatusCode)
	}
}
