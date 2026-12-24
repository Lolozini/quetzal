package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// An imported egg's credential variables (an RCON password, a Steam login) are
// kept in a server's plain environment unless the egg marks them secret. A
// subuser allowed only to see the server read them from GET /api/servers/{id}
// and GET /api/servers; only those who may change the environment read it now.
func TestOnlyThoseWhoMayChangeTheEnvironmentReadIt(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	createUser(t, admin, ts.URL, map[string]any{"username": "alice", "password": "alicepw12"})
	createUser(t, admin, ts.URL, map[string]any{"username": "bob", "password": "bobpw1234"})
	createUser(t, admin, ts.URL, map[string]any{"username": "carol", "password": "carolpw12"})
	alice := loginAs(t, ts.URL, "alice", "alicepw12")
	bob := loginAs(t, ts.URL, "bob", "bobpw1234")
	carol := loginAs(t, ts.URL, "carol", "carolpw12")

	if _, err := st.UpsertTemplate(&models.Template{Slug: "rcon", Name: "RCON", Images: []models.TemplateImage{{Ref: "alpine:3", Default: true}},
		Variables: []models.TemplateVariable{{EnvVariable: "RCON_PASS", Viewable: true, Editable: true}}}); err != nil {
		t.Fatal(err)
	}
	var created struct{ ID uint }
	r := post(t, alice, ts.URL+"/api/servers", map[string]any{"name": "alice srv", "template": "rcon", "memory": "512Mi"})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d", r.StatusCode)
	}
	json.NewDecoder(r.Body).Decode(&created)
	r.Body.Close()
	const pass = "made-up-rcon-pass"
	if err := st.UpdateServerEnv(created.ID, map[string]string{"RCON_PASS": pass}, ""); err != nil {
		t.Fatal(err)
	}
	url := ts.URL + "/api/servers/" + itoa(created.ID)
	if rr := post(t, alice, url+"/access", map[string]any{"username": "bob", "permissions": []string{"view", "console"}}); rr.StatusCode != http.StatusNoContent {
		t.Fatalf("grant bob = %d", rr.StatusCode)
	}
	if rr := post(t, alice, url+"/access", map[string]any{"username": "carol", "permissions": []string{"view", "settings"}}); rr.StatusCode != http.StatusNoContent {
		t.Fatalf("grant carol = %d", rr.StatusCode)
	}

	one := func(c *http.Client) map[string]string {
		t.Helper()
		var got struct{ Env map[string]string }
		getJSON(t, c, url, &got)
		return got.Env
	}
	listed := func(c *http.Client) map[string]string {
		t.Helper()
		var got []struct {
			ID  uint
			Env map[string]string
		}
		getJSON(t, c, ts.URL+"/api/servers", &got)
		for _, s := range got {
			if s.ID == created.ID {
				return s.Env
			}
		}
		t.Fatalf("server %d not listed", created.ID)
		return nil
	}

	if got := one(bob); got != nil {
		t.Errorf("a view-only subuser reads the environment %v", got)
	}
	if got := listed(bob); got != nil {
		t.Errorf("a view-only subuser lists the environment %v", got)
	}
	for name, c := range map[string]*http.Client{"owner": alice, "settings subuser": carol, "administrator": admin} {
		if got := one(c); got["RCON_PASS"] != pass {
			t.Errorf("the %s reads the environment %v", name, got)
		}
		if got := listed(c); got["RCON_PASS"] != pass {
			t.Errorf("the %s lists the environment %v", name, got)
		}
	}
}
