package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// Backups of a server wait up to a limit, which the refusal names; one that
// leaves the queue makes room for another.
func TestBackupsWaitUpToALimit(t *testing.T) {
	srv, admin, st := newTestServerStore(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	if err := st.SaveBackupConfig(&models.BackupConfig{Endpoint: "s3.example", Bucket: "b", KeepLast: 3}, "ak", "sk", "pw"); err != nil {
		t.Fatal(err)
	}
	var created struct{ ID uint }
	r := post(t, admin, srv.URL+"/api/servers", map[string]any{"name": "s", "template": "generic-process"})
	if err := json.NewDecoder(r.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	url := srv.URL + "/api/servers/" + itoa(created.ID) + "/backups"

	var last struct{ ID uint }
	for i := range models.MaxPendingBackups {
		r := post(t, admin, url, nil)
		if r.StatusCode != http.StatusAccepted {
			t.Fatalf("backup %d = %d, want 202", i+1, r.StatusCode)
		}
		if err := json.NewDecoder(r.Body).Decode(&last); err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
	}
	r = post(t, admin, url, nil)
	var refusal struct {
		Code   string
		Params struct{ Max int }
	}
	_ = json.NewDecoder(r.Body).Decode(&refusal)
	r.Body.Close()
	if r.StatusCode != http.StatusConflict || refusal.Code != "backups_pending_limit_reached" || refusal.Params.Max != models.MaxPendingBackups {
		t.Errorf("one more = %d %+v", r.StatusCode, refusal)
	}
	if code := deleteAs(t, admin, url+"/"+itoa(last.ID)); code != http.StatusNoContent {
		t.Fatalf("cancel = %d", code)
	}
	if r := post(t, admin, url, nil); r.StatusCode != http.StatusAccepted {
		t.Errorf("after one was cancelled = %d, want 202", r.StatusCode)
	}
}
