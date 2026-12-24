package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// A subuser given the settings alone sets a variable of the startup command to
// one value, not to more of the command.
func TestSettingsAloneDoNotAddToTheStartup(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	setupAdmin(t, ts.URL, admin)
	users := map[string]*http.Client{}
	for _, name := range []string{"alice", "bob", "carol"} {
		createUser(t, admin, ts.URL, map[string]any{"username": name, "password": name + "pw1234"})
		users[name] = loginAs(t, ts.URL, name, name+"pw1234")
	}
	v := func(name string) models.TemplateVariable {
		return models.TemplateVariable{EnvVariable: name, Type: models.VarString, Viewable: true, Editable: true}
	}
	if _, err := st.UpsertTemplate(&models.Template{
		Slug: "java", Name: "Java", DataPath: "/data", Startup: `java {{ARGS}} -jar {{JAR}} --motd "{{MOTD}}"`,
		Images:    []models.TemplateImage{{Ref: "example/java:1", Default: true}},
		Variables: []models.TemplateVariable{v("ARGS"), v("JAR"), v("MOTD")},
	}); err != nil {
		t.Fatal(err)
	}
	r := post(t, users["alice"], ts.URL+"/api/servers", map[string]any{"name": "s", "template": "java", "memory": "512Mi",
		"env": map[string]string{"JAR": "server.jar", "ARGS": "-Dfoo=1 -Dbar=2"}})
	var created struct{ ID uint }
	_ = json.NewDecoder(r.Body).Decode(&created)
	url := ts.URL + "/api/servers/" + itoa(created.ID)
	for who, perms := range map[string][]string{"bob": {"view", "settings"}, "carol": {"view", "settings", "files"}} {
		if r := post(t, users["alice"], url+"/access", map[string]any{"username": who, "permissions": perms}); r.StatusCode != http.StatusNoContent {
			t.Fatalf("grant %s = %d", who, r.StatusCode)
		}
	}
	for _, c := range []struct {
		who, name, value string
		want             int
	}{
		{"bob", "JAR", "-Xmx8m server.jar", 403}, {"bob", "JAR", "-version", 403}, {"bob", "JAR", "*.jar", 403},
		{"bob", "JAR", "@args", 403}, {"bob", "JAR", "+exec", 403}, {"bob", "JAR", "a;b", 403}, {"bob", "JAR", "$(id)", 403}, {"bob", "JAR", "-inf", 403}, {"bob", "JAR", "", 403},
		{"bob", "JAR", "paper-1.21.jar", 200}, {"bob", "JAR", "-1", 200},
		{"bob", "MOTD", "- hello * world", 200},
		{"bob", "ARGS", "-Dfoo=1 -Dbar=2", 200}, // as the form sends it back, unchanged
		{"bob", "ARGS", "-Dfoo=1 -Dbar=3", 403},
		{"carol", "ARGS", "-Dfoo=1 -Dbar=4", 200}, {"alice", "ARGS", "-Dfoo=1 -Dbar=5", 200}, {"admin", "ARGS", "-Dfoo=1 -Dbar=6", 200},
	} {
		client := users[c.who]
		if c.who == "admin" {
			client = admin
		}
		if r := doPatch(t, client, url, map[string]any{"env": map[string]string{c.name: c.value}}); r.StatusCode != c.want {
			t.Errorf("%s sets %s to %q = %d, want %d", c.who, c.name, c.value, r.StatusCode, c.want)
		}
	}
}
