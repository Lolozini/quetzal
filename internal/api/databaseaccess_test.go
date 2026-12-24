package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// Whoever could read a server's database passwords keeps them when their access
// goes: the server's activity says so, for its owner to change them.
func TestLosingTheDatabasesIsSaid(t *testing.T) {
	ts, admin, st := newTestServerStore(t)
	setupAdmin(t, ts.URL, admin)
	createUser(t, admin, ts.URL, map[string]any{"username": "bob", "password": "bobpw1234"})
	bob := userID(t, admin, ts.URL, "bob")
	server := func(slug string, databases bool) uint {
		srv := &models.Server{Slug: slug, Namespace: slug, OwnerID: 1}
		if err := st.CreateServer(srv); err != nil {
			t.Fatal(err)
		}
		if databases {
			if err := st.DB().Create(&models.ServerDatabase{ServerID: srv.ID, HostID: 1, DatabaseName: slug, Username: slug}).Error; err != nil {
				t.Fatal(err)
			}
		}
		return srv.ID
	}
	with, without := server("with", true), server("without", false)
	path := func(id uint) string { return ts.URL + "/api/servers/" + itoa(id) + "/access" }
	grant := func(id uint, perms ...string) {
		t.Helper()
		if r := post(t, admin, path(id), map[string]any{"username": "bob", "permissions": perms}); r.StatusCode != http.StatusNoContent {
			t.Fatalf("grant = %d", r.StatusCode)
		}
	}
	said := func(id uint, what string, want bool) {
		t.Helper()
		if last := mustAudit(t, st, id)[0]; strings.Contains(last, "rotate them") != want {
			t.Errorf("%s: %q, want it to call for new passwords: %v", what, last, want)
		}
	}
	revoke := func(id uint) {
		t.Helper()
		if r := doMethod(t, admin, http.MethodDelete, path(id)+"/"+itoa(bob), nil); r.StatusCode != http.StatusNoContent {
			t.Fatalf("revoke = %d", r.StatusCode)
		}
	}

	grant(with, "view", "databases")
	said(with, "granted", false)
	grant(with, "view", "databases", "files")
	said(with, "kept", false)
	grant(with, "view")
	said(with, "reduced", true)
	revoke(with)
	said(with, "revoked without the permission", false)
	grant(with, "databases")
	revoke(with)
	said(with, "revoked", true)
	grant(without, "databases")
	revoke(without)
	said(without, "revoked on a server without databases", false)

	grant(with, "databases")
	if r := doMethod(t, admin, http.MethodDelete, ts.URL+"/api/users/"+itoa(bob), nil); r.StatusCode != http.StatusNoContent {
		t.Fatalf("delete = %d", r.StatusCode)
	}
	said(with, "account deleted", true)
}
