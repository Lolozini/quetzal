package api_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"gorm.io/gorm"

	"github.com/lolozini/quetzal/internal/models"
)

// An edit that names several things keeps two promises at once: refused, it
// changes nothing, and it leaves alone a link to a server its author does not
// see, whatever happens to that link or to their rights as it is saved.
func TestAnEditWithLinksIsWholeAndKeepsTheHiddenOnes(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	setupAdmin(t, ts.URL, admin)
	c := map[string]*http.Client{"admin": admin}
	for _, name := range []string{"alice", "bob", "carol"} {
		createUser(t, admin, ts.URL, map[string]any{"username": name, "password": name + "pw1234"})
		c[name] = loginAs(t, ts.URL, name, name+"pw1234")
	}
	create := func(who, name string) models.Server {
		t.Helper()
		var srv models.Server
		r := post(t, c[who], ts.URL+"/api/servers", map[string]any{"name": name, "template": "generic-process", "memory": "512Mi"})
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create = %d", r.StatusCode)
		}
		if err := json.NewDecoder(r.Body).Decode(&srv); err != nil {
			t.Fatal(err)
		}
		return srv
	}
	// Bob may edit Alice's proxy, but sees neither her lobby nor her other one.
	proxy, lobby, other := create("alice", "proxy"), create("alice", "lobby"), create("alice", "other")
	his, carols := create("bob", "his"), create("carol", "hers")
	for who, srv := range map[string]models.Server{"alice": proxy, "carol": carols} {
		if r := post(t, c[who], ts.URL+"/api/servers/"+itoa(srv.ID)+"/access", map[string]any{"username": "bob", "permissions": []string{"view", "settings"}}); r.StatusCode != http.StatusNoContent {
			t.Fatalf("grant = %d", r.StatusCode)
		}
	}
	now := func() *models.Server {
		t.Helper()
		srv, err := st.GetServer(proxy.ID)
		if err != nil {
			t.Fatal(err)
		}
		return srv
	}
	state := func() string {
		srv := now()
		b, _ := json.Marshal([]any{srv.DisplayName, srv.Hibernation, srv.SFTP, srv.EULAAccepted, srv.Reaches, srv.Env, srv.Resources, srv.Image, srv.Startup, srv.Expose, srv.Ports})
		return string(b)
	}
	patch := func(who string, body map[string]any) (int, string) {
		t.Helper()
		r := doPatch(t, c[who], ts.URL+"/api/servers/"+itoa(proxy.ID), body)
		var out map[string]any
		_ = json.NewDecoder(r.Body).Decode(&out)
		return r.StatusCode, fmt.Sprint(out["code"])
	}
	accepted := func(who string, body map[string]any) {
		t.Helper()
		if status, code := patch(who, body); status != http.StatusOK {
			t.Fatalf("%v = %d %s", body, status, code)
		}
	}
	accepted("alice", map[string]any{"reaches": []string{lobby.Slug}})

	before := state()
	for name, bad := range map[string]map[string]any{
		"image":         {"image": "nobody/offers-this:1"},
		"startup":       {"startup": "sleep 1"},
		"ports":         {"ports": []any{map[string]any{"name": "g", "port": 0}}},
		"memory":        {"resources": map[string]any{"memory": "lots"}},
		"a hidden link": {"reaches": []string{lobby.Slug, other.Slug}},
		"itself":        {"reaches": []string{lobby.Slug, proxy.Slug}},
	} {
		body := map[string]any{"name": "renamed", "sftp": map[string]any{"enabled": true}, "eulaAccepted": true, "reaches": []string{lobby.Slug, his.Slug}}
		for k, v := range bad {
			body[k] = v
		}
		if status, code := patch("bob", body); status < 400 || status >= 500 || state() != before {
			t.Errorf("%s: %d %s\n%s\nwas\n%s", name, status, code, state(), before)
		}
	}

	accepted("bob", map[string]any{"name": "renamed", "reaches": []string{lobby.Slug, his.Slug}, "resources": map[string]any{"memory": "256Mi", "cpu": "1"}})
	if srv := now(); srv.DisplayName != "renamed" || srv.Resources.Memory != "256Mi" || !slices.Equal(srv.Reaches, []string{lobby.Slug, his.Slug}) {
		t.Errorf("accepted, and yet: %q %+v %v", srv.DisplayName, srv.Resources, srv.Reaches)
	}

	// meanwhile runs once the name is saved: after the links were checked, and
	// before they are saved.
	var meanwhile func()
	if err := st.DB().Callback().Update().After("gorm:commit_or_rollback_transaction").Register("test:meanwhile", func(tx *gorm.DB) {
		if f := meanwhile; f != nil && tx.Statement.Table == "servers" {
			meanwhile = nil
			f()
		}
	}); err != nil {
		t.Fatal(err)
	}
	meanwhile = func() {
		if err := st.StopReaching(proxy.ID, lobby.Slug); err != nil {
			t.Error(err)
		}
	}
	accepted("bob", map[string]any{"name": "two", "reaches": []string{lobby.Slug, his.Slug}})
	if got := now().Reaches; meanwhile != nil || !slices.Equal(got, []string{his.Slug}) {
		t.Errorf("a hidden link taken off meanwhile: %v, want only %s", got, his.Slug)
	}

	accepted("alice", map[string]any{"reaches": []string{lobby.Slug}})
	bob, err := st.GetUserByUsername("bob")
	if err != nil {
		t.Fatal(err)
	}
	meanwhile = func() {
		if err := st.RevokeAccess(carols.ID, bob.ID); err != nil {
			t.Error(err)
		}
	}
	accepted("bob", map[string]any{"name": "three", "reaches": []string{lobby.Slug, carols.Slug}})
	if got := now().Reaches; meanwhile != nil || !slices.Equal(got, []string{lobby.Slug}) {
		t.Errorf("an access lost meanwhile: %v, want only %s", got, lobby.Slug)
	}

	// A node port already taken is refused as it is saved.
	network := func(m map[string]any) map[string]any {
		m["expose"], m["nodePorts"] = map[string]any{"type": "NodePort"}, map[string]int{"25565": 30005}
		m["ports"] = []any{map[string]any{"name": "g", "port": 25565, "protocol": "TCP"}}
		return m
	}
	if r := doPatch(t, admin, ts.URL+"/api/servers/"+itoa(other.ID), network(map[string]any{})); r.StatusCode != http.StatusOK {
		t.Fatalf("the other server's node port = %d", r.StatusCode)
	}
	before = state()
	if status, code := patch("admin", network(map[string]any{"name": "four", "reaches": []string{lobby.Slug, other.Slug}, "resources": map[string]any{"memory": "300Mi", "cpu": "1"}})); status != http.StatusConflict || code != "node_port_taken" || state() != before {
		t.Errorf("a node port taken: %d %s\n%s\nwas\n%s", status, code, state(), before)
	}
}
