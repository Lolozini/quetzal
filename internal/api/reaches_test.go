package api_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// A game server could not reach another inside the cluster, so a Velocity or
// BungeeCord proxy could only be joined to its servers through the internet,
// where they could then be joined directly. A server may now be given others
// to reach, as long as whoever does it may change them all, and they share a
// cluster.
func TestServerReachesOthersItWasGiven(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	createUser(t, admin, ts.URL, map[string]any{"username": "alice", "password": "alicepw12"})
	createUser(t, admin, ts.URL, map[string]any{"username": "bob", "password": "bobpw1234"})
	alice := loginAs(t, ts.URL, "alice", "alicepw12")
	bob := loginAs(t, ts.URL, "bob", "bobpw1234")

	create := func(c *http.Client, name string) models.Server {
		var s models.Server
		r := post(t, c, ts.URL+"/api/servers", map[string]any{"name": name, "template": "generic-process", "memory": "512Mi"})
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create %s = %d", name, r.StatusCode)
		}
		json.NewDecoder(r.Body).Decode(&s)
		return s
	}
	proxy, lobby, survival := create(alice, "proxy"), create(alice, "lobby"), create(alice, "survival")
	bobs, lent := create(bob, "bobs"), create(bob, "lent")
	if rr := post(t, bob, ts.URL+"/api/servers/"+itoa(lent.ID)+"/access", map[string]any{"username": "alice", "permissions": []string{"view"}}); rr.StatusCode != http.StatusNoContent {
		t.Fatalf("grant = %d", rr.StatusCode)
	}
	reach := func(slugs ...string) (int, models.Server) {
		if slugs == nil {
			slugs = []string{} // null would leave the field as it is
		}
		var s models.Server
		r := doPatch(t, alice, ts.URL+"/api/servers/"+itoa(proxy.ID), map[string]any{"reaches": slugs})
		json.NewDecoder(r.Body).Decode(&s)
		return r.StatusCode, s
	}

	if code, s := reach(lobby.Slug, survival.Slug, lobby.Slug); code != http.StatusOK || len(s.Reaches) != 2 {
		t.Fatalf("reach her own servers = %d %v, want 200 and both, once", code, s.Reaches)
	}
	for name, c := range map[string]struct {
		slug string
		want int
	}{
		"itself":                        {proxy.Slug, http.StatusBadRequest},
		"a server she cannot see":       {bobs.Slug, http.StatusBadRequest},
		"a server she may only look at": {lent.Slug, http.StatusForbidden},
		"a server that does not exist":  {"nowhere-0000", http.StatusBadRequest},
	} {
		if code, _ := reach(c.slug); code != c.want {
			t.Errorf("reach %s = %d, want %d", name, code, c.want)
		}
	}
	// Servers of different clusters: a NetworkPolicy does not cross one.
	far, err := st.GetServer(survival.ID)
	if err != nil {
		t.Fatal(err)
	}
	far.ClusterID = 99
	if err := st.UpdateServer(far); err != nil {
		t.Fatal(err)
	}
	if code, _ := reach(survival.Slug); code != http.StatusBadRequest {
		t.Errorf("reach a server of another cluster = %d, want 400", code)
	}

	// What was refused left what she had.
	got, err := st.GetServer(proxy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Reaches) != 2 || got.Reaches[0] != lobby.Slug {
		t.Errorf("reaches after the refusals = %v", got.Reaches)
	}
	if code, s := reach(); code != http.StatusOK || len(s.Reaches) != 0 {
		t.Errorf("reach nothing = %d %v", code, s.Reaches)
	}
}

// A link lasts as long as the access it was made with.
func TestALinkEndsWithTheAccessItTook(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	setupAdmin(t, ts.URL, admin)
	c := map[string]*http.Client{}
	for _, name := range []string{"alice", "bob", "carol"} {
		createUser(t, admin, ts.URL, map[string]any{"username": name, "password": name + "pw1234"})
		c[name] = loginAs(t, ts.URL, name, name+"pw1234")
	}
	create := func(who string) models.Server {
		var s models.Server
		r := post(t, c[who], ts.URL+"/api/servers", map[string]any{"name": who, "template": "generic-process", "memory": "512Mi"})
		_ = json.NewDecoder(r.Body).Decode(&s)
		return s
	}
	url := func(s models.Server) string { return ts.URL + "/api/servers/" + itoa(s.ID) }
	grant := func(owner, to string, s models.Server, perms ...string) {
		t.Helper()
		if r := post(t, c[owner], url(s)+"/access", map[string]any{"username": to, "permissions": perms}); r.StatusCode != http.StatusNoContent {
			t.Fatalf("grant = %d", r.StatusCode)
		}
	}
	backend, lobby := create("alice"), create("alice")
	bobs, carols := create("bob"), create("carol")
	link := func(who string, from models.Server) {
		t.Helper()
		if r := doPatch(t, c[who], url(from), map[string]any{"reaches": []string{backend.Slug}}); r.StatusCode != http.StatusOK {
			t.Fatalf("%s links = %d", who, r.StatusCode)
		}
	}
	linked := func(s models.Server) bool {
		t.Helper()
		got, err := st.GetServer(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		return len(got.Reaches) == 1
	}
	link("alice", lobby)
	revoke := func() {
		r := doMethod(t, c["alice"], http.MethodDelete, url(backend)+"/access/"+itoa(bobs.OwnerID), nil)
		if r.StatusCode != http.StatusNoContent {
			t.Fatalf("revoke = %d", r.StatusCode)
		}
	}
	for name, end := range map[string]func(){
		"revoked": revoke,
		"reduced": func() { grant("alice", "bob", backend, "view", "files") },
	} {
		grant("alice", "bob", backend, "view", "settings")
		link("bob", bobs)
		grant("alice", "bob", backend, "view", "settings", "console")
		if !linked(bobs) {
			t.Fatal("the link did not outlive an access that still allows it")
		}
		end()
		if linked(bobs) {
			t.Errorf("%s: bob's server still reaches alice's", name)
		}
		if !linked(lobby) {
			t.Errorf("%s: alice's own link is gone", name)
		}
	}
	// A link bob made on carol's server, whose settings she lent him: it stays
	// only if she could have made it.
	for _, hers := range []bool{true, false} {
		grant("alice", "bob", backend, "view", "settings")
		grant("carol", "bob", carols, "view", "settings")
		perms := []string{"view"}
		if hers {
			perms = append(perms, "settings")
		}
		grant("alice", "carol", backend, perms...)
		link("bob", carols)
		revoke()
		if linked(carols) != hers {
			t.Errorf("carol may change alice's server: %v; her server reaches it: %v", hers, !hers)
		}
	}
	// Nor does it stay because bob lost his access to carol's server first.
	grant("alice", "bob", backend, "view", "settings")
	link("bob", carols)
	if r := doMethod(t, c["carol"], http.MethodDelete, url(carols)+"/access/"+itoa(bobs.OwnerID), nil); r.StatusCode != http.StatusNoContent {
		t.Fatalf("carol takes it back = %d", r.StatusCode)
	}
	revoke()
	if linked(carols) {
		t.Error("a link nobody could make any more stands")
	}
	// Nor because bob gave alice, who may change hers, a hand on his.
	grant("alice", "bob", backend, "view", "settings")
	link("bob", bobs)
	grant("bob", "alice", bobs, "view", "settings")
	revoke()
	if linked(bobs) {
		t.Error("bob keeps his link by inviting alice")
	}
	// An administrator's own link ends with the role that allowed it.
	r := post(t, admin, ts.URL+"/api/admin-roles", map[string]any{"name": "ops", "permissions": []string{"servers"}})
	var role struct{ ID uint }
	_ = json.NewDecoder(r.Body).Decode(&role)
	setUserRole(t, admin, ts.URL, bobs.OwnerID, &role.ID)
	c["bob"] = loginAs(t, ts.URL, "bob", "bobpw1234") // a first role ends the sessions
	link("bob", bobs)
	setUserRole(t, admin, ts.URL, bobs.OwnerID, nil)
	if linked(bobs) {
		t.Error("the link of a former administrator stands")
	}
	setUserRole(t, admin, ts.URL, bobs.OwnerID, &role.ID)
	c["bob"] = loginAs(t, ts.URL, "bob", "bobpw1234") // a first role ends the sessions
	link("bob", bobs)
	doPut(t, admin, ts.URL+"/api/admin-roles/"+itoa(role.ID), map[string]any{"name": "ops", "permissions": []string{"audit"}})
	if linked(bobs) {
		t.Error("the link stands once the role loses the servers")
	}
	// And with the account.
	grant("alice", "bob", backend, "view", "settings")
	grant("carol", "bob", carols, "view", "settings")
	link("bob", carols)
	if r := doMethod(t, admin, http.MethodDelete, ts.URL+"/api/users/"+itoa(bobs.OwnerID), nil); r.StatusCode != http.StatusNoContent {
		t.Fatalf("delete bob = %d", r.StatusCode)
	}
	if linked(carols) {
		t.Error("the link of a deleted account stands")
	}
	// Both sides can read what happened.
	log, err := st.ListAuditForServer(backend.ID, 0, 200)
	if err != nil {
		t.Fatal(err)
	}
	said := map[string]bool{}
	for _, e := range log {
		said[e.Detail] = true
	}
	if !said["now reached by "+bobs.Slug] || !said["no longer reached by "+bobs.Slug] {
		t.Errorf("alice's server says nothing of the link: %v", said)
	}
}

// Whoever may change a proxy saves its links without giving up those to the
// servers they are not shown, which they can neither add nor see.
func TestALinkToAServerNotShownIsKept(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	setupAdmin(t, ts.URL, admin)
	c := map[string]*http.Client{}
	for _, name := range []string{"alice", "bob"} {
		createUser(t, admin, ts.URL, map[string]any{"username": name, "password": name + "pw1234"})
		c[name] = loginAs(t, ts.URL, name, name+"pw1234")
	}
	create := func(who, name string) models.Server {
		t.Helper()
		var s models.Server
		r := post(t, c[who], ts.URL+"/api/servers", map[string]any{"name": name, "template": "generic-process", "memory": "512Mi"})
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create = %d", r.StatusCode)
		}
		_ = json.NewDecoder(r.Body).Decode(&s)
		return s
	}
	proxy, lobby, other, his := create("alice", "proxy"), create("alice", "lobby"), create("alice", "other"), create("bob", "his")
	url := ts.URL + "/api/servers/" + itoa(proxy.ID)
	if r := post(t, c["alice"], url+"/access", map[string]any{"username": "bob", "permissions": []string{"view", "settings"}}); r.StatusCode != http.StatusNoContent {
		t.Fatalf("grant = %d", r.StatusCode)
	}
	reach := func(who string, slugs ...string) int {
		return doPatch(t, c[who], url, map[string]any{"reaches": slugs}).StatusCode
	}
	reaches := func() []string {
		t.Helper()
		got, err := st.GetServer(proxy.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got.Reaches
	}
	if code := reach("alice", lobby.Slug); code != http.StatusOK {
		t.Fatalf("alice links = %d", code)
	}
	if code := reach("bob", lobby.Slug, his.Slug); code != http.StatusOK || !slices.Equal(reaches(), []string{lobby.Slug, his.Slug}) {
		t.Errorf("bob adds his own = %d, reaches %v", code, reaches())
	}
	if code := reach("bob", lobby.Slug, other.Slug); code != http.StatusBadRequest {
		t.Errorf("bob adds one he is not shown = %d, want 400", code)
	}

	// Taken off meanwhile, it does not come back by being kept.
	if err := st.StopReaching(proxy.ID, lobby.Slug); err != nil {
		t.Fatal(err)
	}
	if got, err := st.UpdateServerReaches(proxy.ID, []string{lobby.Slug, his.Slug}, []string{lobby.Slug}); err != nil || !slices.Equal(got, []string{his.Slug}) {
		t.Errorf("a link taken off meanwhile: %v %v", got, err)
	}

	// One to a server that is gone goes with the next change.
	if _, err := st.UpdateServerReaches(proxy.ID, []string{"gone-0000", his.Slug}, nil); err != nil {
		t.Fatal(err)
	}
	if code := reach("bob", "gone-0000", his.Slug); code != http.StatusOK || !slices.Equal(reaches(), []string{his.Slug}) {
		t.Errorf("a deleted server = %d, reaches %v", code, reaches())
	}
}
