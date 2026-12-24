package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// A channel made before its settings were bounded can still be saved by the
// panel, which sends every setting it shows back as it is: to disable it, to
// rename it, to change its events. Only a setting that changes is held to the
// limit.
func TestAChannelFromBeforeTheLimitsCanStillBeSaved(t *testing.T) {
	srv, admin, st, _, _ := newTestServerFull(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()

	// 250 addresses on a mail server of the channel's own, and a setting its
	// type does not have: both were accepted before.
	to := strings.TrimSuffix(strings.Repeat("someone.with.a.long.name@example.com, ", 250), ", ")
	if len(to) <= models.MaxChannelSettingLength {
		t.Fatal("the list is not longer than the limit")
	}
	old := &models.NotificationChannel{Name: "ops", Type: models.ChannelEmail, Enabled: true}
	stored := map[string]string{"host": "smtp.example.com", "port": "587", "from": "q@example.com", "to": to, "username": "", "tls": "starttls", "note": "kept from an old version"}
	if err := st.CreateChannel(old, stored); err != nil {
		t.Fatal(err)
	}
	one := srv.URL + "/api/notifications/channels/" + itoa(old.ID)
	// What the panel's form sends: the settings of the type, the secret left out.
	form := map[string]string{"host": "smtp.example.com", "port": "587", "from": "q@example.com", "to": to, "username": "", "tls": "starttls"}

	r := doPatch(t, admin, one, map[string]any{"name": "ops", "enabled": false, "events": []string{}, "config": form})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("saving the channel as disabled = %d, want 200", r.StatusCode)
	}
	got, err := st.GetChannel(old.ID)
	if err != nil || got.Enabled {
		t.Fatalf("the channel is still enabled (%v)", err)
	}
	cfg, err := st.ChannelConfig(got)
	if err != nil || cfg["to"] != to {
		t.Errorf("the list of addresses was not kept (%v)", err)
	}

	// A list that changes is held to the limit.
	form["to"] = to + ", one.more@example.com"
	r = doPatch(t, admin, one, map[string]any{"config": form})
	var refusal struct{ Code string }
	decodeBody(t, r, &refusal)
	if r.StatusCode != http.StatusBadRequest || refusal.Code != "channel_setting_too_long" {
		t.Errorf("a longer list = %d %s, want 400 channel_setting_too_long", r.StatusCode, refusal.Code)
	}
}
