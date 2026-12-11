package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// Through the panel's mail server, a server's channel wrote to anyone, as
// anyone of the operator's domain, and could be tested without end: a tenant
// had the operator's relay. It now writes only to the server's owner and
// subusers, from the panel's address; only a superadministrator picks the
// sender of a global channel; and a test is counted.
func TestChannelsOnThePanelsMailServer(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	if err := st.SetSMTPConfig(map[string]string{"host": "smtp.example.test", "port": "25", "from": "panel@example.test"}); err != nil {
		t.Fatalf("smtp: %v", err)
	}
	createUser(t, admin, ts.URL, map[string]any{"username": "tina", "password": "tinapw1234", "email": "tina@example.test"})
	tina := loginAs(t, ts.URL, "tina", "tinapw1234")
	r := post(t, tina, ts.URL+"/api/servers", map[string]any{"name": "s", "template": "generic-process", "memory": "512Mi"})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create server = %d", r.StatusCode)
	}
	var srv struct{ ID uint }
	json.NewDecoder(r.Body).Decode(&srv)
	r.Body.Close()

	channel := func(c *http.Client, serverID uint, cfg map[string]string) (int, uint) {
		t.Helper()
		r := post(t, c, ts.URL+"/api/notifications/channels", map[string]any{
			"name": "mail", "type": "email", "enabled": true, "serverId": serverID, "config": cfg,
		})
		defer r.Body.Close()
		var ch struct{ ID uint }
		json.NewDecoder(r.Body).Decode(&ch)
		return r.StatusCode, ch.ID
	}
	if code, _ := channel(tina, srv.ID, map[string]string{"to": "stranger@example.org"}); code != http.StatusBadRequest {
		t.Errorf("server channel to a stranger through the panel = %d, want 400", code)
	}
	if code, _ := channel(tina, srv.ID, map[string]string{"to": "tina@example.test", "from": "ceo@example.test"}); code != http.StatusBadRequest {
		t.Errorf("server channel with a sender of its own through the panel = %d, want 400", code)
	}
	code, own := channel(tina, srv.ID, map[string]string{"to": "TINA@example.test"})
	if code != http.StatusCreated {
		t.Fatalf("server channel to its owner through the panel = %d, want 201", code)
	}
	resp := doPatch(t, tina, ts.URL+"/api/notifications/channels/"+itoa(own), map[string]any{"config": map[string]string{"to": "stranger@example.org"}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("server channel changed to a stranger = %d, want 400", resp.StatusCode)
	}
	if code, _ := channel(tina, srv.ID, map[string]string{"host": "smtp.tina.example", "from": "me@tina.example", "to": "stranger@example.org"}); code != http.StatusCreated {
		t.Errorf("server channel with an SMTP server of its own = %d, want 201", code)
	}

	// A global channel's sender is a superadministrator's to pick.
	role := &models.AdminRole{Name: "alerts", Permissions: []string{models.AdminPermNotifications}}
	if err := st.CreateAdminRole(role); err != nil {
		t.Fatalf("role: %v", err)
	}
	createUser(t, admin, ts.URL, map[string]any{"username": "nora", "password": "norapw1234"})
	if err := st.DB().Model(&models.User{}).Where("username = ?", "nora").Update("admin_role_id", role.ID).Error; err != nil {
		t.Fatalf("grant role: %v", err)
	}
	nora := loginAs(t, ts.URL, "nora", "norapw1234")
	if code, _ := channel(nora, 0, map[string]string{"to": "ops@example.org", "from": "ceo@example.test"}); code != http.StatusForbidden {
		t.Errorf("scoped admin picking the panel's sender = %d, want 403", code)
	}
	if code, _ := channel(nora, 0, map[string]string{"to": "ops@example.org"}); code != http.StatusCreated {
		t.Errorf("scoped admin's global channel = %d, want 201", code)
	}
	if code, _ := channel(admin, 0, map[string]string{"to": "ops@example.org", "from": "alerts@example.test"}); code != http.StatusCreated {
		t.Errorf("superadmin picking the panel's sender = %d, want 201", code)
	}
	// Nor does a sender come along when a channel moves onto the panel's
	// server, off one of its own.
	code, hosted := channel(nora, 0, map[string]string{"host": "smtp.nora.example", "from": "ceo@example.test", "to": "ops@example.org"})
	if code != http.StatusCreated {
		t.Fatalf("scoped admin's channel with an SMTP server of its own = %d, want 201", code)
	}
	resp = doPatch(t, nora, ts.URL+"/api/notifications/channels/"+itoa(hosted), map[string]any{"config": map[string]string{"host": ""}})
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("scoped admin moving a sender onto the panel's server = %d, want 403", resp.StatusCode)
	}

	// Each test is a delivery: they are counted by account.
	limited := false
	for i := 0; i < 25 && !limited; i++ {
		r := post(t, tina, ts.URL+"/api/notifications/channels/"+itoa(own)+"/test", nil)
		r.Body.Close()
		limited = r.StatusCode == http.StatusTooManyRequests
	}
	if !limited {
		t.Error("25 channel tests in a row were never refused")
	}
}
