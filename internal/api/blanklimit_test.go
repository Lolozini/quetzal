package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// A blank limit is checked as none, and stored as none.
func TestABlankLimitIsStoredAsNone(t *testing.T) {
	ts, admin := newTestServer(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	limits := func(r *http.Response, want int) models.Resources {
		t.Helper()
		defer r.Body.Close()
		var srv models.Server
		_ = json.NewDecoder(r.Body).Decode(&srv)
		if r.StatusCode != want {
			t.Fatalf("status %d, want %d", r.StatusCode, want)
		}
		return srv.Resources
	}
	got := limits(post(t, admin, ts.URL+"/api/servers", map[string]any{
		"name": "s", "template": "generic-process", "memory": "512Mi", "cpu": " ", "storage": map[string]string{"size": "1Gi"}}), http.StatusCreated)
	if got.CPU != "" {
		t.Errorf("created with cpu %q, want none", got.CPU)
	}
	got = limits(doMethod(t, admin, "PATCH", ts.URL+"/api/servers/1", map[string]any{
		"resources": map[string]string{"memory": " ", "cpu": "\t"}}), http.StatusOK)
	if got.CPU != "" || got.Memory != "" {
		t.Errorf("edited to %+q, want none", got)
	}
}
