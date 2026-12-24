package api_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// channelRig is a server of alice's with bob for a subuser of its settings, vic
// who may look at it, and carl, who has nothing to do with it.
type channelRig struct {
	url                   string
	admin                 *http.Client
	alice, bob, vic, carl *http.Client
	server                models.Server
}

func newChannelRig(t *testing.T, ts string, admin *http.Client) *channelRig {
	t.Helper()
	post(t, admin, ts+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	rig := &channelRig{url: ts + "/api/notifications/channels", admin: admin}
	for name, c := range map[string]**http.Client{"alice": &rig.alice, "bob": &rig.bob, "vic": &rig.vic, "carl": &rig.carl} {
		createUser(t, admin, ts, map[string]any{"username": name, "password": name + "pw123456", "email": name + "@example.test"})
		*c = loginAs(t, ts, name, name+"pw123456")
	}
	decodeBody(t, post(t, rig.alice, ts+"/api/servers", map[string]any{"name": "s", "template": "generic-process", "memory": "512Mi"}), &rig.server)
	for name, perms := range map[string][]string{"bob": {models.PermSettings}, "vic": {models.PermView}} {
		if r := post(t, rig.alice, ts+"/api/servers/"+itoa(rig.server.ID)+"/access", map[string]any{"username": name, "permissions": perms}); r.StatusCode != http.StatusNoContent {
			t.Fatalf("access for %s = %d", name, r.StatusCode)
		}
	}
	return rig
}

func (rig *channelRig) create(t *testing.T, c *http.Client, body map[string]any) (int, string, uint) {
	t.Helper()
	b := map[string]any{"name": "c", "type": "webhook", "enabled": true, "config": map[string]string{"url": "https://hooks.example.com/q"}}
	for k, v := range body {
		b[k] = v
	}
	r := post(t, c, rig.url, b)
	var a struct {
		ID   uint
		Code string
	}
	decodeBody(t, r, &a)
	return r.StatusCode, a.Code, a.ID
}

// To an account that may not see a server, its channels and it answer as if
// they did not exist, as every other route does.
func TestChannelRoutesAnswerForAServerOneMaySee(t *testing.T) {
	ts, admin := newTestServer(t)
	rig := newChannelRig(t, ts.URL, admin)
	code, _, id := rig.create(t, rig.bob, map[string]any{"serverId": rig.server.ID})
	if code != http.StatusCreated {
		t.Fatalf("a subuser of the settings = %d, want 201", code)
	}
	_, _, global := rig.create(t, rig.admin, nil)

	for _, tc := range []struct {
		who      string
		c        *http.Client
		serverID uint
		status   int
		code     string
	}{
		{"a stranger, a server", rig.carl, rig.server.ID, 404, "server_not_found"},
		{"a stranger, no server", rig.carl, 9999, 404, "server_not_found"},
		{"one who may look", rig.vic, rig.server.ID, 403, "permission_denied"},
	} {
		if code, c, _ := rig.create(t, tc.c, map[string]any{"serverId": tc.serverID}); code != tc.status || c != tc.code {
			t.Errorf("%s = %d %s, want %d %s", tc.who, code, c, tc.status, tc.code)
		}
	}
	for _, tc := range []struct {
		who    string
		c      *http.Client
		id     uint
		status int
		code   string
	}{
		{"a stranger, a server's channel", rig.carl, id, 404, "channel_not_found"},
		{"a stranger, a global channel", rig.carl, global, 404, "channel_not_found"},
		{"a stranger, no channel", rig.carl, 9999, 404, "channel_not_found"},
		{"one who may look", rig.vic, id, 403, "permission_denied"},
		{"the owner", rig.alice, id, 200, ""},
	} {
		var a struct{ Code string }
		r, err := tc.c.Get(fmt.Sprintf("%s/%d", rig.url, tc.id))
		if err != nil {
			t.Fatal(err)
		}
		decodeBody(t, r, &a)
		if r.StatusCode != tc.status || a.Code != tc.code {
			t.Errorf("%s = %d %s, want %d %s", tc.who, r.StatusCode, a.Code, tc.status, tc.code)
		}
	}
}

// Managing the global channels lists those; the servers' own come with them for
// whoever may read them one by one.
func TestTheChannelListIsWhatOneMayRead(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	rig := newChannelRig(t, ts.URL, admin)
	rig.create(t, rig.alice, map[string]any{"serverId": rig.server.ID, "name": "alice's"})
	rig.create(t, rig.admin, map[string]any{"name": "global"})
	for name, tc := range map[string]struct {
		perms []string
		want  int
	}{
		"nora": {[]string{models.AdminPermNotifications}, 1},
		"sam":  {[]string{models.AdminPermNotifications, models.AdminPermServers}, 2},
	} {
		role := &models.AdminRole{Name: name, Permissions: tc.perms}
		if err := st.CreateAdminRole(role); err != nil {
			t.Fatal(err)
		}
		createUser(t, admin, ts.URL, map[string]any{"username": name, "password": name + "pw123456"})
		if err := st.DB().Model(&models.User{}).Where("username = ?", name).Update("admin_role_id", role.ID).Error; err != nil {
			t.Fatal(err)
		}
		var got []struct{ Name string }
		getJSON(t, loginAs(t, ts.URL, name, name+"pw123456"), rig.url, &got)
		if len(got) != tc.want {
			t.Errorf("%v lists %v, want %d channels", tc.perms, got, tc.want)
		}
	}
}
