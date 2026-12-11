package api_test

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// An external host's admin password is never shown back. Moving the host to
// another address or account must not carry it there: the next check would
// log in to the new server with it.
func TestRepointingAnExternalDatabaseHostNeedsItsPasswordAgain(t *testing.T) {
	ts, admin, st, apiSrv, _ := newTestServerFull(t)
	var mu sync.Mutex
	var checked []string
	// No connection leaves the test: the check only records where it would go.
	apiSrv.CheckDatabaseHost = func(_ context.Context, h *models.DatabaseHost) {
		mu.Lock()
		defer mu.Unlock()
		checked = append(checked, h.Host+":"+strconv.Itoa(h.Port)+"/"+h.AdminUser)
	}
	checks := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), checked...)
	}
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()

	const storedPW = "made-up-stored-pw"
	h := &models.DatabaseHost{Name: "ext", Kind: models.DBHostExternal, Host: "192.0.2.10", Port: 3306, AdminUser: "root"}
	if err := st.CreateDatabaseHost(h, storedPW); err != nil {
		t.Fatal(err)
	}
	url := ts.URL + "/api/database-hosts/" + itoa(h.ID)

	for _, body := range []map[string]any{
		{"host": "192.0.2.66", "port": 3306},
		{"port": 3307},
		{"adminUser": "other"},
	} {
		r := doPatch(t, admin, url, body)
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Errorf("PATCH %v without adminPassword = %d, want 400", body, r.StatusCode)
		}
	}
	if got := checks(); len(got) != 0 {
		t.Fatalf("refused updates still checked the host at %v", got)
	}
	stored, err := st.GetDatabaseHost(h.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Host != "192.0.2.10" || stored.Port != 3306 || stored.AdminUser != "root" {
		t.Fatalf("refused update persisted %s:%d/%s", stored.Host, stored.Port, stored.AdminUser)
	}

	// Sending the same address back, or changing nothing about it, still works.
	r := doPatch(t, admin, url, map[string]any{"name": "renamed", "host": "192.0.2.10", "port": 3306, "adminUser": "root"})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PATCH keeping the address = %d, want 200", r.StatusCode)
	}

	// A new address with its own password is accepted, and replaces the old one.
	r = doPatch(t, admin, url, map[string]any{"host": "192.0.2.66", "adminPassword": "made-up-new-pw"})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("PATCH with a new address and password = %d, want 200", r.StatusCode)
	}
	stored, err = st.GetDatabaseHost(h.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Host != "192.0.2.66" {
		t.Errorf("host = %q, want 192.0.2.66", stored.Host)
	}
	if pw, err := st.DatabaseHostAdminPassword(stored); err != nil || pw != "made-up-new-pw" {
		t.Errorf("stored password = %q (%v), want the one sent with the new address", pw, err)
	}
	if got := checks(); len(got) != 2 || got[0] != "192.0.2.10:3306/root" || got[1] != "192.0.2.66:3306/root" {
		t.Errorf("checks = %v, want the unchanged address then the new one", got)
	}
}
