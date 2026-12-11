package api_test

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/objectstore"
)

// The runner image is the container every backup, restore and purge Job runs,
// with the repository password, the object store keys and the server's
// database passwords in its environment and the server's data mounted. A
// settings-scoped admin who could choose it would read all of that on the next
// backup of any server, so changing it is superadmin-only. Saving the target
// with the image already stored stays delegated, and a change is recorded.
func TestSettingsAdminCannotChooseTheBackupRunnerImage(t *testing.T) {
	srv, admin, st, apiSrv, _ := newTestServerFull(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})

	// No request here may reach the network; a refused one may not even get
	// as far as checking the bucket.
	var checks atomic.Int32
	apiSrv.CheckBucket = func(context.Context, objectstore.Target) error {
		checks.Add(1)
		return nil
	}
	const pinned = "192.0.2.20:5000/restic:0.19.1"
	target := func(image string) map[string]any {
		return map[string]any{"endpoint": "192.0.2.10:9000", "bucket": "b", "useSSL": false, "keepLast": 3, "runnerImage": image}
	}
	first := target(pinned)
	first["accessKey"], first["secretKey"], first["repoPassword"] = "ak-made-up", "sk-made-up", "rp-made-up"
	if r := doPut(t, admin, srv.URL+"/api/backup-config", first); r.StatusCode != http.StatusNoContent {
		t.Fatalf("superadmin configures backups = %d", r.StatusCode)
	}

	role := createRole(t, admin, srv.URL, "settings-only", []string{models.AdminPermSettings})
	createUser(t, admin, srv.URL, map[string]any{"username": "sam", "password": "sampw1234"})
	setUserRole(t, admin, srv.URL, userID(t, admin, srv.URL, "sam"), &role)
	sam := loginAs(t, srv.URL, "sam", "sampw1234")

	// What the form sends back when only the target is edited.
	if r := doPut(t, sam, srv.URL+"/api/backup-config", target(pinned)); r.StatusCode != http.StatusNoContent {
		t.Errorf("settings-admin saving the target with the stored image = %d, want 204", r.StatusCode)
	}

	for _, image := range []string{"192.0.2.66:5000/attacker/img:latest", ""} {
		before := checks.Load()
		if r := doPut(t, sam, srv.URL+"/api/backup-config", target(image)); r.StatusCode != http.StatusForbidden {
			t.Errorf("settings-admin setting the runner image to %q = %d, want 403", image, r.StatusCode)
		}
		if checks.Load() != before {
			t.Errorf("a refused runner image %q still went on to check the bucket", image)
		}
		if cfg, err := st.GetBackupConfig(); err != nil || cfg.RunnerImage != pinned {
			t.Fatalf("runner image after the settings-admin's attempt = %+v, %v; want %q", cfg, err, pinned)
		}
	}

	// The superadmin still chooses it, and the change leaves a trace.
	const next = "192.0.2.20:5000/restic:0.19.2"
	if r := doPut(t, admin, srv.URL+"/api/backup-config", target(next)); r.StatusCode != http.StatusNoContent {
		t.Fatalf("superadmin changing the runner image = %d, want 204", r.StatusCode)
	}
	if cfg, err := st.GetBackupConfig(); err != nil || cfg.RunnerImage != next {
		t.Fatalf("runner image = %+v, %v; want %q", cfg, err, next)
	}
	var log []models.AuditEntry
	getJSON(t, admin, srv.URL+"/api/audit", &log)
	recorded := false
	for _, e := range log {
		if e.Action == "backup.settings.update" && e.Username == "admin" && strings.Contains(e.Detail, "runner image "+next) {
			recorded = true
		}
		if strings.Contains(e.Detail, "-made-up") {
			t.Errorf("a secret reached the audit log: %s %q", e.Action, e.Detail)
		}
	}
	if !recorded {
		t.Errorf("the runner image change left no trace in the audit log: %+v", log)
	}
}
