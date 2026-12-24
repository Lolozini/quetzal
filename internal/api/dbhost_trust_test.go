package api_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// F43: an administrator holding only the database-hosts permission set a
// host's address, and with it the servers' egress to any namespace or private
// address. A host's addresses are trusted when a superadmin sets them, and no
// longer once anyone else changes them.
func TestOnlyASuperadminsDatabaseHostAddressesAreTrusted(t *testing.T) {
	ts, admin, st, apiSrv, _ := newTestServerFull(t)
	apiSrv.CheckDatabaseHost = func(context.Context, *models.DatabaseHost) {} // no connection leaves the test
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	roleID := createRole(t, admin, ts.URL, "dba", []string{models.AdminPermDatabaseHosts})
	createUser(t, admin, ts.URL, map[string]any{"username": "dana", "password": "danapass1"})
	dana, _ := st.GetUserByUsername("dana")
	if r := setUserRole(t, admin, ts.URL, dana.ID, &roleID); r.StatusCode != http.StatusOK {
		t.Fatalf("assign role = %d", r.StatusCode)
	}
	danaC := loginAs(t, ts.URL, "dana", "danapass1")

	create := func(c *http.Client, name string) *models.DatabaseHost {
		t.Helper()
		r := post(t, c, ts.URL+"/api/database-hosts", map[string]any{
			"name": name, "kind": "external", "host": "192.168.1.50", "port": 3306, "adminUser": "root", "adminPassword": "pw",
		})
		r.Body.Close()
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create %s = %d", name, r.StatusCode)
		}
		hosts, err := st.ListDatabaseHosts()
		if err != nil {
			t.Fatal(err)
		}
		for i := range hosts {
			if hosts[i].Name == name {
				return &hosts[i]
			}
		}
		t.Fatalf("host %s not stored", name)
		return nil
	}
	trusted := func(id uint) bool {
		t.Helper()
		h, err := st.GetDatabaseHost(id)
		if err != nil {
			t.Fatal(err)
		}
		return h.AddressTrusted
	}
	patch := func(c *http.Client, id uint, body map[string]any) {
		t.Helper()
		r := doPatch(t, c, ts.URL+"/api/database-hosts/"+itoa(id), body)
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("PATCH %v = %d", body, r.StatusCode)
		}
	}

	theirs := create(danaC, "theirs")
	if trusted(theirs.ID) {
		t.Error("a database-hosts administrator's address was trusted")
	}
	ours := create(admin, "ours")
	if !trusted(ours.ID) {
		t.Fatal("a superadmin's address was not trusted")
	}
	patch(danaC, ours.ID, map[string]any{"name": "renamed", "connectHost": "", "connectPort": 0})
	if !trusted(ours.ID) {
		t.Error("renaming a host took away the trust in its addresses")
	}
	patch(danaC, ours.ID, map[string]any{"name": "renamed", "connectHost": "x.monitoring.svc", "connectPort": 9090})
	if trusted(ours.ID) {
		t.Error("an address a database-hosts administrator changed stayed trusted")
	}
	patch(admin, ours.ID, map[string]any{"name": "renamed", "connectHost": "db.lan", "connectPort": 3306})
	if !trusted(ours.ID) {
		t.Error("an address a superadmin set was not trusted")
	}

	// Saving the host for something else does not approve, unseen, an
	// address someone else set; only a superadmin's approval does.
	patch(danaC, ours.ID, map[string]any{"name": "renamed", "connectHost": "x.monitoring.svc", "connectPort": 9090})
	patch(admin, ours.ID, map[string]any{"name": "renamed again", "connectHost": "x.monitoring.svc", "connectPort": 9090, "maxDatabases": 5})
	if trusted(ours.ID) {
		t.Error("a superadmin renaming the host approved an address they did not set")
	}
	patch(danaC, ours.ID, map[string]any{"connectHost": "x.monitoring.svc", "connectPort": 9090, "maxDatabases": 5, "approveAddress": true})
	if trusted(ours.ID) {
		t.Error("a database-hosts administrator approved their own address")
	}
	// An approval names what it approves: one without the host and port, or
	// with others than the stored ones, is refused.
	for _, body := range []map[string]any{
		{"connectHost": "x.monitoring.svc", "connectPort": 9090, "maxDatabases": 5, "approveAddress": true},
		{"host": "192.168.1.99", "port": 3306, "adminPassword": "pw", "connectHost": "x.monitoring.svc", "connectPort": 9090, "maxDatabases": 5, "approveAddress": true},
	} {
		r := doPatch(t, admin, ts.URL+"/api/database-hosts/"+itoa(ours.ID), body)
		r.Body.Close()
		if r.StatusCode != http.StatusConflict {
			t.Errorf("an approval of %v = %d, want 409", body, r.StatusCode)
		}
	}
	if trusted(ours.ID) {
		t.Error("an approval of other addresses than the stored ones trusted them")
	}
	patch(admin, ours.ID, map[string]any{"host": "192.168.1.50", "port": 3306, "connectHost": "x.monitoring.svc", "connectPort": 9090, "maxDatabases": 5, "approveAddress": true})
	if !trusted(ours.ID) {
		t.Error("a superadmin's approval did not trust the addresses")
	}
}

// A host's name is one line of text: it is shown beside the address a
// superadmin approves.
func TestADatabaseHostsNameIsOneLine(t *testing.T) {
	ts, admin, st, apiSrv, _ := newTestServerFull(t)
	apiSrv.CheckDatabaseHost = func(context.Context, *models.DatabaseHost) {}
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	body := func(name string) map[string]any {
		return map[string]any{"name": name, "kind": "external", "host": "192.168.1.50", "port": 3306, "adminUser": "root", "adminPassword": "pw"}
	}
	post(t, admin, ts.URL+"/api/database-hosts", body("fine")).Body.Close()
	hosts, err := st.ListDatabaseHosts()
	if err != nil || len(hosts) != 1 {
		t.Fatalf("hosts = %v (%v)", hosts, err)
	}
	for _, name := range []string{"db.example.com:3306\n\n\nsee below", strings.Repeat("x", 191)} {
		for _, r := range []*http.Response{
			post(t, admin, ts.URL+"/api/database-hosts", body(name)),
			doPatch(t, admin, ts.URL+"/api/database-hosts/"+itoa(hosts[0].ID), map[string]any{"name": name}),
		} {
			r.Body.Close()
			if r.StatusCode != http.StatusBadRequest {
				t.Errorf("a name of %d characters = %d, want 400", len(name), r.StatusCode)
			}
		}
	}
}
