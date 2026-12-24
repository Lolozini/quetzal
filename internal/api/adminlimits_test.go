package api_test

import (
	"encoding/json"
	"net/http"
	"testing"
)

// A subuser of an administrator's server lowers its limits, and does not raise
// or remove them: no quota holds them back there.
func TestASubuserKeepsWithinAnAdministratorsLimits(t *testing.T) {
	ts, admin, _ := newTestServerStore(t)
	setupAdmin(t, ts.URL, admin)
	createUser(t, admin, ts.URL, map[string]any{"username": "bob", "password": "bobpw1234"})
	bob := loginAs(t, ts.URL, "bob", "bobpw1234")
	create := func(memory, cpu string) string {
		r := post(t, admin, ts.URL+"/api/servers", map[string]any{"name": "s", "template": "generic-process", "memory": memory, "cpu": cpu})
		var got struct{ ID uint }
		_ = json.NewDecoder(r.Body).Decode(&got)
		url := ts.URL + "/api/servers/" + itoa(got.ID)
		if r := post(t, admin, url+"/access", map[string]any{"username": "bob", "permissions": []string{"view", "settings"}}); r.StatusCode != http.StatusNoContent {
			t.Fatalf("grant = %d", r.StatusCode)
		}
		return url
	}
	set := func(c *http.Client, url, memory, cpu string) int {
		return doPatch(t, c, url, map[string]any{"resources": map[string]string{"memory": memory, "cpu": cpu}}).StatusCode
	}
	bounded, free := create("2Gi", "2"), create("", "")
	for _, c := range []struct {
		url, memory, cpu string
		want             int
	}{
		{bounded, "", "", 403}, {bounded, "2Gi", "", 403}, {bounded, "2Gi", "0", 403}, {bounded, "3Gi", "2", 403}, {bounded, "2Gi", "2100m", 403},
		{bounded, "2048Mi", "2000m", 200}, {bounded, "1Gi", "1", 200},
		{free, "1Gi", "", 200},
	} {
		if got := set(bob, c.url, c.memory, c.cpu); got != c.want {
			t.Errorf("bob sets %q %q = %d, want %d", c.memory, c.cpu, got, c.want)
		}
	}
	if got := set(admin, bounded, "", ""); got != 200 {
		t.Errorf("the administrator removes the limits = %d", got)
	}
}
