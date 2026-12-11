package api_test

import (
	"encoding/json"
	"net/http"
	"testing"
)

// A channel's stored secret was kept whatever the update changed, so whoever
// could edit the channel pointed its SMTP host (or webhook URL) at a server of
// their own and had the panel hand it the password the API never shows. The
// secret now stays only while the endpoint it was entered for does.
func TestChannelSecretIsDroppedWhenItsEndpointChanges(t *testing.T) {
	srv, admin, st := newTestServerStore(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})

	create := func(typ string, cfg map[string]string) uint {
		t.Helper()
		r := post(t, admin, srv.URL+"/api/notifications/channels", map[string]any{
			"name": typ, "type": typ, "enabled": true, "serverId": 0, "config": cfg,
		})
		defer r.Body.Close()
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create %s = %d", typ, r.StatusCode)
		}
		var ch struct{ ID uint }
		_ = json.NewDecoder(r.Body).Decode(&ch)
		return ch.ID
	}
	patch := func(id uint, cfg map[string]string) {
		t.Helper()
		r := doPatch(t, admin, srv.URL+"/api/notifications/channels/"+itoa(id), map[string]any{"config": cfg})
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("PATCH %v = %d, want 200", cfg, r.StatusCode)
		}
	}
	stored := func(id uint, key string) string {
		t.Helper()
		ch, err := st.GetChannel(id)
		if err != nil {
			t.Fatalf("get channel %d: %v", id, err)
		}
		cfg, err := st.ChannelConfig(ch)
		if err != nil {
			t.Fatalf("channel %d config: %v", id, err)
		}
		return cfg[key]
	}
	email := func(extra map[string]string) map[string]string {
		out := map[string]string{
			"host": "192.0.2.10", "port": "465", "tls": "tls",
			"from": "quetzal@example.com", "to": "ops@example.com", "username": "owner",
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}

	id := create("email", email(map[string]string{"password": "made-up-pw-1"}))
	// The form sends every public field back with the secret left blank: the
	// same endpoint keeps its password.
	patch(id, email(map[string]string{"password": "", "to": "team@example.com"}))
	if got := stored(id, "password"); got != "made-up-pw-1" {
		t.Fatalf("password after an edit that keeps the endpoint = %q, want it kept", got)
	}
	for _, move := range []map[string]string{
		{"host": "198.51.100.7"},
		{"port": "587", "tls": "starttls"},
		{"tls": "none"},
	} {
		id := create("email", email(map[string]string{"password": "made-up-pw-1"}))
		patch(id, move)
		if got := stored(id, "password"); got != "" {
			t.Errorf("password after %v = %q, want it dropped", move, got)
		}
		if got := stored(id, "username"); got != "owner" {
			t.Errorf("username after %v = %q, want it kept", move, got)
		}
	}
	// A new endpoint with the password typed again keeps that new password.
	id = create("email", email(map[string]string{"password": "made-up-pw-1"}))
	patch(id, map[string]string{"host": "198.51.100.7", "password": "made-up-pw-2"})
	if got := stored(id, "password"); got != "made-up-pw-2" {
		t.Errorf("password typed with the new host = %q, want made-up-pw-2", got)
	}

	hook := create("webhook", map[string]string{"url": "https://192.0.2.10/hook", "secret": "made-up-signing"})
	patch(hook, map[string]string{"url": "", "secret": ""})
	if got := stored(hook, "secret"); got != "made-up-signing" {
		t.Fatalf("webhook secret after an edit that keeps the URL = %q, want it kept", got)
	}
	patch(hook, map[string]string{"url": "https://198.51.100.7/hook"})
	if got := stored(hook, "secret"); got != "" {
		t.Errorf("webhook secret after the URL changed = %q, want it dropped", got)
	}
	if got := stored(hook, "url"); got != "https://198.51.100.7/hook" {
		t.Errorf("webhook url after the change = %q", got)
	}
}
