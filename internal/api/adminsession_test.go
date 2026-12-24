package api_test

import (
	"net/http"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
)

// keyClient is a client that has an API key of the account c is signed in to,
// and no session.
func keyClient(t *testing.T, c *http.Client, base string) *http.Client {
	t.Helper()
	var made struct {
		Token string `json:"token"`
	}
	decodeBody(t, post(t, c, base+"/api/apikeys", map[string]string{"name": "script"}), &made)
	if made.Token == "" {
		t.Fatal("no API key was made")
	}
	return &http.Client{Transport: withBearer(made.Token)}
}

type withBearer string

func (b withBearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// What reset links go through, and who needs a second factor, decide who owns
// an account: a superadmin changes them signed in.
func TestAnAPIKeyDoesNotChangeMailOrSignInSettings(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	setupAdmin(t, ts.URL, admin)
	key := keyClient(t, admin, ts.URL)
	mail := map[string]string{"host": "smtp.example.com", "from": "panel@example.com", "publicUrl": "https://panel.example.com"}

	for path, body := range map[string]any{
		"/api/email-settings":    mail,
		"/api/security-settings": map[string]any{"requireTwoFactor": "off", "inviteSignup": true},
	} {
		r := doMethod(t, key, http.MethodPut, ts.URL+path, body)
		var got struct{ Code string }
		decodeBody(t, r, &got)
		if r.StatusCode != http.StatusForbidden || got.Code != "session_required_admin" {
			t.Errorf("PUT %s with an API key = %d %q, want 403 session_required_admin", path, r.StatusCode, got.Code)
		}
		if r := doMethod(t, key, http.MethodGet, ts.URL+path, nil); r.StatusCode != http.StatusOK {
			t.Errorf("GET %s with an API key = %d, want 200", path, r.StatusCode)
		}
	}
	if cfg, _ := st.GetSMTPConfig(); len(cfg) != 0 {
		t.Errorf("the mail settings were changed: host %q", cfg["host"])
	}
	if v, _ := st.GetSetting(store.SettingPublicURL); v != "" {
		t.Errorf("the public URL was changed to %q", v)
	}
	if r := doMethod(t, admin, http.MethodPut, ts.URL+"/api/email-settings", mail); r.StatusCode != http.StatusNoContent {
		t.Errorf("a session = %d, want 204", r.StatusCode)
	}
}

// The stored mail password goes to the server it was given for.
func TestTheMailPasswordIsKeptForItsServer(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	setupAdmin(t, ts.URL, admin)
	set := func(change map[string]string) *http.Response {
		body := map[string]string{"host": "smtp.example.com", "port": "587", "username": "panel", "tls": "starttls",
			"from": "panel@example.com", "publicUrl": "https://panel.example.com"}
		for k, v := range change {
			body[k] = v
		}
		return doMethod(t, admin, http.MethodPut, ts.URL+"/api/email-settings", body)
	}
	if r := set(map[string]string{"password": "relay-pw"}); r.StatusCode != http.StatusNoContent {
		t.Fatalf("set = %d", r.StatusCode)
	}
	if r := set(map[string]string{"from": "Quetzal <panel@example.com>"}); r.StatusCode != http.StatusNoContent {
		t.Fatalf("a change of sender = %d, want 204", r.StatusCode)
	}
	for field, v := range map[string]string{"host": "other.example.net", "port": "2525", "username": "other", "tls": "none"} {
		r := set(map[string]string{field: v, "publicUrl": "https://other.example.net"})
		var got struct{ Code string }
		decodeBody(t, r, &got)
		if r.StatusCode != http.StatusBadRequest || got.Code != "smtp_password_required" {
			t.Errorf("another %s without the password = %d %q, want 400 smtp_password_required", field, r.StatusCode, got.Code)
		}
	}
	cfg, _ := st.GetSMTPConfig()
	if cfg["host"] != "smtp.example.com" || cfg["password"] != "relay-pw" {
		t.Error("the refused changes were not left out, or the password was lost")
	}
	if v, _ := st.GetSetting(store.SettingPublicURL); v != "https://panel.example.com" {
		t.Errorf("a refused change set the public URL to %q", v)
	}
	if r := set(map[string]string{"host": "other.example.net", "password": "new-pw"}); r.StatusCode != http.StatusNoContent {
		t.Errorf("another host with its password = %d, want 204", r.StatusCode)
	}
	// A relay that asks for no account needs none of it.
	if r := set(map[string]string{"host": "relay.internal", "username": ""}); r.StatusCode != http.StatusNoContent {
		t.Errorf("a relay without an account = %d, want 204", r.StatusCode)
	}
	if cfg, _ := st.GetSMTPConfig(); cfg["password"] != "" {
		t.Error("the password went along to a relay without an account")
	}
}

// What a role allows, and who administers the panel, change from a session.
func TestAnAPIKeyDoesNotChangeRolesOrAdministrators(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	setupAdmin(t, ts.URL, admin)
	role := &models.AdminRole{Name: "log", Permissions: []string{models.AdminPermAudit}}
	if err := st.CreateAdminRole(role); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"helper", "alice"} {
		createUser(t, admin, ts.URL, map[string]any{"username": name, "password": "password123"})
	}
	helper, alice := userID(t, admin, ts.URL, "helper"), userID(t, admin, ts.URL, "alice")
	if err := st.SetUserAdminRole(helper, &role.ID); err != nil {
		t.Fatal(err)
	}
	key := keyClient(t, admin, ts.URL)
	wide := map[string]any{"name": "log", "permissions": models.AllAdminPermissions}
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/api/admin-roles", map[string]any{"name": "more", "permissions": models.AllAdminPermissions}},
		{http.MethodPut, "/api/admin-roles/" + itoa(role.ID), wide},
		{http.MethodDelete, "/api/admin-roles/" + itoa(role.ID), nil},
		{http.MethodDelete, "/api/users/" + itoa(helper), nil},
	} {
		r := doMethod(t, key, c.method, ts.URL+c.path, c.body)
		if r.StatusCode != http.StatusForbidden {
			t.Errorf("%s %s with an API key = %d, want 403", c.method, c.path, r.StatusCode)
		}
	}
	if u, err := st.GetUser(helper); err != nil || len(u.AdminPerms) != 1 {
		t.Errorf("the role's holder: %v, %v", u, err)
	}
	if roles, _ := st.ListAdminRoles(); len(roles) != 1 {
		t.Errorf("%d roles, want 1", len(roles))
	}
	// Scripts still manage ordinary accounts, and a session the roles.
	if r := doMethod(t, key, http.MethodDelete, ts.URL+"/api/users/"+itoa(alice), nil); r.StatusCode != http.StatusNoContent {
		t.Errorf("deleting an ordinary account with a key = %d, want 204", r.StatusCode)
	}
	if r := doPut(t, admin, ts.URL+"/api/admin-roles/"+itoa(role.ID), wide); r.StatusCode != http.StatusOK {
		t.Errorf("a role changed from a session = %d, want 200", r.StatusCode)
	}
}
