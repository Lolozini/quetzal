package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// The line a crashed run's log ends with is console data: a log can echo the
// server's secret variables, and the console and install log are refused to a
// subuser who was not given the console. The server's status keeps the line
// for the readers who hold the console, on the server and in the list, and
// leaves it out for the others.
func TestACrashLogLineGoesOnlyToConsoleHolders(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	createUser(t, admin, ts.URL, map[string]any{"username": "alice", "password": "alicepw12"})
	createUser(t, admin, ts.URL, map[string]any{"username": "bob", "password": "bobpw1234"})
	createUser(t, admin, ts.URL, map[string]any{"username": "carol", "password": "carolpw12"})
	alice := loginAs(t, ts.URL, "alice", "alicepw12")
	bob := loginAs(t, ts.URL, "bob", "bobpw1234")
	carol := loginAs(t, ts.URL, "carol", "carolpw12")

	var created struct{ ID uint }
	r := post(t, alice, ts.URL+"/api/servers", map[string]any{"name": "alice srv", "template": "generic-process", "memory": "512Mi"})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d", r.StatusCode)
	}
	json.NewDecoder(r.Body).Decode(&created)
	r.Body.Close()
	url := ts.URL + "/api/servers/" + itoa(created.ID)
	for user, perms := range map[string][]string{"bob": {"view"}, "carol": {"view", "console"}} {
		if rr := post(t, alice, url+"/access", map[string]any{"username": user, "permissions": perms}); rr.StatusCode != http.StatusNoContent {
			t.Fatalf("grant %s = %d", user, rr.StatusCode)
		}
	}

	const line = "ERROR: failed to authenticate with token=made-up-for-this-test"
	if err := st.UpdateServerStatus(created.ID, models.Status{
		Phase: models.PhaseCrashed, Message: "the game exited with code 1", CrashLog: line,
	}); err != nil {
		t.Fatal(err)
	}

	type status struct {
		Message  string `json:"message"`
		CrashLog string `json:"crashLog"`
	}
	one := func(c *http.Client) status {
		t.Helper()
		var got struct{ Status status }
		getJSON(t, c, url, &got)
		return got.Status
	}
	inList := func(c *http.Client) status {
		t.Helper()
		var got []struct {
			ID     uint
			Status status
		}
		getJSON(t, c, ts.URL+"/api/servers", &got)
		for _, s := range got {
			if s.ID == created.ID {
				return s.Status
			}
		}
		t.Fatalf("server %d not in the list", created.ID)
		return status{}
	}

	for name, c := range map[string]*http.Client{"the owner": alice, "an administrator": admin, "a subuser given the console": carol} {
		if got := one(c); got.CrashLog != line {
			t.Errorf("%s reads %q on the server, want the log line", name, got.CrashLog)
		}
		if got := inList(c); got.CrashLog != line {
			t.Errorf("%s reads %q in the list, want the log line", name, got.CrashLog)
		}
	}
	for where, got := range map[string]status{"on the server": one(bob), "in the list": inList(bob)} {
		if got.CrashLog != "" {
			t.Errorf("a view-only subuser reads the log line %s: %q", where, got.CrashLog)
		}
		if got.Message != "the game exited with code 1" {
			t.Errorf("a view-only subuser reads %q %s, want how the run ended", got.Message, where)
		}
	}
}
