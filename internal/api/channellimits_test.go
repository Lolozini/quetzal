package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// A channel holds what its type needs and no more, and there is an end to how
// many a server, or the panel, has. Each refusal says what the limit is.
func TestChannelLimits(t *testing.T) {
	srv, admin := newTestServer(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	var made models.Server
	decodeBody(t, post(t, admin, srv.URL+"/api/servers", map[string]any{"name": "one", "template": "minecraft-paper", "memory": "1Gi"}), &made)

	type answer struct {
		ID     uint
		Code   string
		Params map[string]any
		Events []string
	}
	url := srv.URL + "/api/notifications/channels"
	create := func(serverID uint, name string, events []string, cfg map[string]string) (int, answer) {
		t.Helper()
		r := post(t, admin, url, map[string]any{"name": name, "type": "webhook", "enabled": true, "serverId": serverID, "events": events, "config": cfg})
		var a answer
		decodeBody(t, r, &a)
		return r.StatusCode, a
	}
	hook := map[string]string{"url": "https://hooks.example.com/q"}
	long := strings.Repeat("a", models.MaxChannelSettingLength+1)

	for _, tc := range []struct {
		name, code string
		channel    string
		cfg        map[string]string
	}{
		{"an unknown setting", "channel_setting_unknown", "ops", map[string]string{"url": hook["url"], "note": "x"}},
		{"a long setting", "channel_setting_too_long", "ops", map[string]string{"url": hook["url"], "secret": long}},
		{"a long name", "name_too_long", strings.Repeat("é", models.MaxChannelNameLength+1), hook},
		{"a name of two lines", "name_multiline", "a\nb", hook},
	} {
		if code, a := create(made.ID, tc.channel, nil, tc.cfg); code != http.StatusBadRequest || a.Code != tc.code {
			t.Errorf("%s = %d %q, want 400 %s", tc.name, code, a.Code, tc.code)
		}
	}

	// At the limits, it is taken; a filter named twice counts once.
	code, first := create(made.ID, strings.Repeat("é", models.MaxChannelNameLength), []string{"server.power", "server.power"},
		map[string]string{"url": hook["url"], "secret": long[1:]})
	if code != http.StatusCreated || len(first.Events) != 1 {
		t.Fatalf("a channel at the limits = %d %+v", code, first)
	}
	// An update is held to the same.
	for want, body := range map[string]map[string]any{
		"channel_setting_unknown":  {"config": map[string]string{"note": "x"}},
		"channel_setting_too_long": {"config": map[string]string{"secret": long}},
		"name_too_long":            {"name": strings.Repeat("a", models.MaxChannelNameLength+1)},
	} {
		r := doPatch(t, admin, fmt.Sprintf("%s/%d", url, first.ID), body)
		var a answer
		decodeBody(t, r, &a)
		if r.StatusCode != http.StatusBadRequest || a.Code != want {
			t.Errorf("update = %d %q, want 400 %s", r.StatusCode, a.Code, want)
		}
	}

	for _, tc := range []struct {
		serverID     uint
		have, atMost int
	}{{made.ID, 1, models.MaxChannelsPerServer}, {0, 0, models.MaxGlobalChannels}} {
		for i := tc.have; i < tc.atMost; i++ {
			if code, a := create(tc.serverID, "x", nil, hook); code != http.StatusCreated {
				t.Fatalf("channel %d of server %d = %d %q", i+1, tc.serverID, code, a.Code)
			}
		}
		code, a := create(tc.serverID, "x", nil, hook)
		if code != http.StatusConflict || a.Code != "channel_limit_reached" || a.Params["max"] != float64(tc.atMost) {
			t.Errorf("a channel too many on server %d = %d %+v, want 409 with the limit %d", tc.serverID, code, a, tc.atMost)
		}
	}
}
