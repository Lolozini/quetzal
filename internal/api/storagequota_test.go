package api_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// Quotas bounded a tenant's servers, memory and CPU, never their storage: any
// account that may create a server could ask for a 50Ti volume, provisioned as
// asked. A tenant's volume is now at most the panel's maximum, and its owner's
// volumes together within the account's storage quota.
func TestATenantsStorageIsBounded(t *testing.T) {
	ts, admin := newTestServer(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	create := func(c *http.Client, size string) (int, string) {
		t.Helper()
		r := post(t, c, ts.URL+"/api/servers", map[string]any{
			"name": "s", "template": "generic-process", "memory": "512Mi", "storage": map[string]string{"size": size},
		})
		defer r.Body.Close()
		var e struct{ Error string }
		_ = json.NewDecoder(r.Body).Decode(&e)
		return r.StatusCode, e.Error
	}

	createUser(t, admin, ts.URL, map[string]any{"username": "tina", "password": "tinapw1234"})
	tina := loginAs(t, ts.URL, "tina", "tinapw1234")
	if code, msg := create(tina, "50Ti"); code != http.StatusForbidden || !strings.Contains(msg, "at most 100Gi") {
		t.Errorf("tenant asking for 50Ti = %d %q, want 403 naming the maximum", code, msg)
	}
	if code, msg := create(tina, "100Gi"); code != http.StatusCreated {
		t.Errorf("tenant asking for the maximum = %d %q, want 201", code, msg)
	}
	if code, msg := create(admin, "200Gi"); code != http.StatusCreated {
		t.Errorf("admin asking for 200Gi = %d %q, want 201", code, msg)
	}

	createUser(t, admin, ts.URL, map[string]any{"username": "quin", "password": "quinpw1234", "maxStorageMB": 20 * 1024})
	quin := loginAs(t, ts.URL, "quin", "quinpw1234")
	if code, msg := create(quin, "10Gi"); code != http.StatusCreated {
		t.Fatalf("first 10Gi within a 20Gi quota = %d %q", code, msg)
	}
	if code, msg := create(quin, "15Gi"); code != http.StatusForbidden || !strings.Contains(msg, "storage") {
		t.Errorf("15Gi more on a 20Gi quota = %d %q, want 403", code, msg)
	}
	if code, msg := create(quin, "10Gi"); code != http.StatusCreated {
		t.Errorf("second 10Gi, filling the quota = %d %q, want 201", code, msg)
	}
	if code, _ := create(quin, "1Mi"); code != http.StatusForbidden {
		t.Errorf("1Mi past a full quota = %d, want 403", code)
	}

	createUser(t, admin, ts.URL, map[string]any{"username": "zero", "password": "zeropw1234", "maxStorageMB": 0})
	if code, msg := create(loginAs(t, ts.URL, "zero", "zeropw1234"), "1Gi"); code != http.StatusForbidden || !strings.Contains(msg, "may not have storage") {
		t.Errorf("account with no storage = %d %q, want 403 saying so", code, msg)
	}

	// A new account's storage is unbounded, as its memory and CPU are: giving
	// it servers is all it takes, each volume within the maximum.
	var users []models.User
	getJSON(t, admin, ts.URL+"/api/users", &users)
	for _, u := range users {
		if u.Username == "tina" && u.MaxStorageMB != models.QuotaUnlimited {
			t.Errorf("new account's storage quota = %d, want unlimited", u.MaxStorageMB)
		}
		if u.Username == "quin" {
			if r := doPatch(t, admin, ts.URL+"/api/users/"+itoa(u.ID), map[string]any{"maxStorageMB": -2}); r.StatusCode != http.StatusBadRequest {
				t.Errorf("maxStorageMB -2 = %d, want 400", r.StatusCode)
			}
		}
	}
}
