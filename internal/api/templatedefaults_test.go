package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// A template's hidden defaults are the operator's: an account that does not
// manage templates is told they exist, and can leave them alone.
func TestHiddenDefaultsAreNotShown(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	setupAdmin(t, ts.URL, admin)
	createUser(t, admin, ts.URL, map[string]any{"username": "alice", "password": "alicepw12"})
	alice := loginAs(t, ts.URL, "alice", "alicepw12")

	if _, err := st.UpsertTemplate(&models.Template{
		Slug: "keyed", Name: "Keyed", DataPath: "/data",
		Images:  []models.TemplateImage{{Ref: "example/game:1", Default: true}},
		Install: &models.InstallScript{Image: "alpine:3", Script: "echo hidden-in-script"},
		Variables: []models.TemplateVariable{
			{EnvVariable: "API_KEY", Type: models.VarString, Default: "hidden-key", Secret: true, Viewable: true, Required: true},
			{EnvVariable: "LICENCE", Type: models.VarString, Default: "hidden-licence", Editable: true, Required: true},
			{EnvVariable: "MOTD", Type: models.VarString, Default: "shown", Viewable: true, Editable: true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	read := func(c *http.Client, path string) string {
		t.Helper()
		r, err := c.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", path, r.StatusCode, b)
		}
		return string(b)
	}
	for _, path := range []string{"/api/templates", "/api/templates/keyed"} {
		got := read(alice, path)
		if strings.Contains(got, "hidden-") {
			t.Errorf("%s shows a hidden default or the install script: %s", path, got)
		}
		for _, want := range []string{`"hasDefault":true`, `"hasInstall":true`, `"default":"shown"`} {
			if !strings.Contains(got, want) {
				t.Errorf("%s lacks %s", path, want)
			}
		}
		if got := read(admin, path); strings.Count(got, "hidden-") != 3 {
			t.Errorf("%s keeps something from those who manage templates: %s", path, got)
		}
	}

	// The form sends back blank what it was not shown: the default applies.
	r := post(t, alice, ts.URL+"/api/servers", map[string]any{"name": "s", "template": "keyed", "memory": "512Mi", "env": map[string]string{"LICENCE": ""}})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d", r.StatusCode)
	}
	var created struct {
		ID  uint
		Env map[string]string
	}
	_ = json.NewDecoder(r.Body).Decode(&created)
	path := "/api/servers/" + itoa(created.ID)
	for name, got := range map[string]string{"server": read(alice, path), "list": read(alice, "/api/servers")} {
		if strings.Contains(got, "hidden-") || !strings.Contains(got, `"MOTD":"shown"`) {
			t.Errorf("the owner's %s shows %s", name, got)
		}
	}
	if created.Env["LICENCE"] != "" {
		t.Error("the answer to the creation shows it")
	}
	if got := read(admin, path); !strings.Contains(got, "hidden-licence") {
		t.Errorf("a servers' administrator does not read it: %s", got)
	}

	// So does an edit, and an owner may still replace what they cannot read.
	for _, step := range []struct{ send, want string }{{"", "hidden-licence"}, {"mine", "mine"}} {
		if r := doPatch(t, alice, ts.URL+path, map[string]any{"env": map[string]string{"LICENCE": step.send, "MOTD": "x"}}); r.StatusCode != http.StatusOK {
			t.Fatalf("edit = %d", r.StatusCode)
		}
		srv, err := st.GetServer(created.ID)
		if err != nil {
			t.Fatal(err)
		}
		if srv.Env["LICENCE"] != step.want || srv.Env["MOTD"] != "x" {
			t.Errorf("after sending %q: %v", step.send, srv.Env)
		}
	}
}

// A hidden value stays so when the server moves to a template that shows the
// variable, or when its own no longer declares it.
func TestAHiddenValueIsNotRevealedLater(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	setupAdmin(t, ts.URL, admin)
	createUser(t, admin, ts.URL, map[string]any{"username": "alice", "password": "alicepw12"})
	alice := loginAs(t, ts.URL, "alice", "alicepw12")
	tmpl := func(slug string, vars ...models.TemplateVariable) *models.Template {
		return &models.Template{Slug: slug, Name: slug, DataPath: "/data", Images: []models.TemplateImage{{Ref: "example/game:1", Default: true}}, Variables: vars}
	}
	for _, x := range []*models.Template{
		tmpl("hides", models.TemplateVariable{EnvVariable: "KEY", Default: "hidden-key"},
			models.TemplateVariable{EnvVariable: "SEALED", Default: "hidden-too", Secret: true}, models.TemplateVariable{EnvVariable: "MOTD", Default: "a", Viewable: true, Editable: true}),
		tmpl("shows", models.TemplateVariable{EnvVariable: "KEY", Viewable: true, Editable: true},
			models.TemplateVariable{EnvVariable: "SEALED", Viewable: true, Editable: true}, models.TemplateVariable{EnvVariable: "MOTD", Default: "b", Viewable: true, Editable: true}),
	} {
		if _, err := st.UpsertTemplate(x); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name   string
		change func(path string)
	}{
		{"switch", func(path string) {
			r := post(t, alice, ts.URL+path+"/reinstall", map[string]any{"template": "shows"})
			defer r.Body.Close()
			var got struct{ Reset []string }
			if _ = json.NewDecoder(r.Body).Decode(&got); r.StatusCode != http.StatusOK || strings.Join(got.Reset, " ") != "KEY SEALED" {
				t.Errorf("switch = %d, reset %v", r.StatusCode, got.Reset)
			}
		}},
		{"edited template", func(string) {
			if _, err := st.UpsertTemplate(tmpl("hides", models.TemplateVariable{EnvVariable: "MOTD", Default: "a", Viewable: true, Editable: true})); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		r := post(t, alice, ts.URL+"/api/servers", map[string]any{"name": "s", "template": "hides", "memory": "512Mi"})
		var created struct{ ID uint }
		_ = json.NewDecoder(r.Body).Decode(&created)
		r.Body.Close()
		path := "/api/servers/" + itoa(created.ID)
		c.change(path)
		var got struct{ Env map[string]string }
		getJSON(t, alice, ts.URL+path, &got)
		if got.Env["KEY"] != "" || got.Env["SEALED"] != "" || got.Env["MOTD"] != "a" {
			t.Errorf("%s: the owner reads %v", c.name, got.Env)
		}
	}
}
