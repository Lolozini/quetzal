package api_test

import (
	"encoding/json"
	"net/http"
	"testing"
)

// The feed of every event is the activity log under another name.
func TestTheEventFeedTakesTheAuditPermission(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	setupAdmin(t, ts.URL, admin)
	for name, c := range map[string]struct {
		perms []string
		want  int
	}{
		"channels": {[]string{"notifications"}, http.StatusForbidden},
		"auditor":  {[]string{"audit"}, http.StatusForbidden},
		"both":     {[]string{"notifications", "audit"}, http.StatusOK},
	} {
		createUser(t, admin, ts.URL, map[string]any{"username": name, "password": name + "pw1234"})
		r := post(t, admin, ts.URL+"/api/admin-roles", map[string]any{"name": name, "permissions": c.perms})
		var role struct{ ID uint }
		_ = json.NewDecoder(r.Body).Decode(&role)
		u, err := st.GetUserByUsername(name)
		if err != nil {
			t.Fatal(err)
		}
		if r := setUserRole(t, admin, ts.URL, u.ID, &role.ID); r.StatusCode >= 300 {
			t.Fatalf("role = %d", r.StatusCode)
		}
		got, err := loginAs(t, ts.URL, name, name+"pw1234").Get(ts.URL + "/api/events")
		if err != nil {
			t.Fatal(err)
		}
		if got.StatusCode != c.want {
			t.Errorf("%v reads the feed = %d, want %d", c.perms, got.StatusCode, c.want)
		}
	}
	if r, _ := admin.Get(ts.URL + "/api/events"); r.StatusCode != http.StatusOK {
		t.Errorf("a superadmin reads the feed = %d", r.StatusCode)
	}
}
