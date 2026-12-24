package api_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// Every amount a request carries is held to a range before anything is computed
// from it, and refused with a code of its own.
func TestAmountsOutOfRangeAreRefused(t *testing.T) {
	ts, admin := newTestServer(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	createUser(t, admin, ts.URL, map[string]any{"username": "tina", "password": "tinapw1234"})
	tina := loginAs(t, ts.URL, "tina", "tinapw1234")
	createUser(t, admin, ts.URL, map[string]any{"username": "quin", "password": "quinpw1234", "maxCPUMilli": 2000, "maxMemoryMB": 4096, "maxStorageMB": 20480})
	quin := loginAs(t, ts.URL, "quin", "quinpw1234")

	// An amount worked out in full would not answer in time.
	for _, c := range []*http.Client{admin, tina, quin} {
		c.Timeout = 20 * time.Second
	}

	server := func(memory, cpu, size string) map[string]any {
		return map[string]any{"name": "s", "template": "generic-process", "memory": memory, "cpu": cpu, "storage": map[string]string{"size": size}}
	}
	r := post(t, tina, ts.URL+"/api/servers", server("512Mi", "1", "1Gi"))
	var srv models.Server
	_ = json.NewDecoder(r.Body).Decode(&srv)
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d", r.StatusCode)
	}
	r = post(t, admin, ts.URL+"/api/database-hosts", map[string]any{"name": "db", "kind": "managed", "storageSize": "1Gi"})
	var host models.DatabaseHost
	_ = json.NewDecoder(r.Body).Decode(&host)
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("create host = %d", r.StatusCode)
	}

	one := "/api/servers/" + itoa(srv.ID)
	for _, amount := range []string{"1e2000000000", "1e-2000000000", "9E"} {
		for _, c := range []struct {
			name   string
			client *http.Client
			method string
			path   string
			body   any
		}{
			{"memory", tina, "POST", "/api/servers", server(amount, "1", "1Gi")},
			{"cpu", tina, "POST", "/api/servers", server("512Mi", amount, "1Gi")},
			{"storage", tina, "POST", "/api/servers", server("512Mi", "1", amount)},
			{"memory, with quotas", quin, "POST", "/api/servers", server(amount, "1", "1Gi")},
			{"cpu, with quotas", quin, "POST", "/api/servers", server("512Mi", amount, "1Gi")},
			{"storage, with quotas", quin, "POST", "/api/servers", server("512Mi", "1", amount)},
			{"new memory", tina, "PATCH", one, map[string]any{"resources": map[string]string{"memory": amount, "cpu": "1"}}},
			{"new cpu", tina, "PATCH", one, map[string]any{"resources": map[string]string{"memory": "512Mi", "cpu": amount}}},
			{"a managed host's storage", admin, "POST", "/api/database-hosts", map[string]any{"name": "db2", "kind": "managed", "storageSize": amount}},
			{"a managed host's new storage", admin, "PATCH", "/api/database-hosts/" + itoa(host.ID), map[string]any{"storageSize": amount}},
		} {
			r := doMethod(t, c.client, c.method, ts.URL+c.path, c.body)
			var got struct{ Code string }
			_ = json.NewDecoder(r.Body).Decode(&got)
			r.Body.Close()
			if r.StatusCode != http.StatusBadRequest || got.Code != "quantity_out_of_range" {
				t.Errorf("%s %s = %d %s, want 400 quantity_out_of_range", c.name, amount, r.StatusCode, got.Code)
			}
		}
	}
}
