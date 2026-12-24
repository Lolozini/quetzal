package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
)

func backupsOf(t *testing.T) (admin *http.Client, base string, id uint, st *store.Store) {
	t.Helper()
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
	return admin, srv.URL + "/api/servers/" + itoa(created.ID), created.ID, st
}

// A suspension ends what its server had waiting, leaves what runs, and what an
// administrator asks for afterwards waits as usual.
func TestASuspensionCallsOffWhatWaits(t *testing.T) {
	admin, base, id, st := backupsOf(t)
	if err := st.SetDesiredState(id, models.StateStopped); err != nil {
		t.Fatal(err)
	}
	rows := map[string]*models.Backup{
		"backup":  {Direction: models.DirBackup, Phase: models.BackupPending},
		"import":  {Direction: models.DirDatabaseImport, Phase: models.BackupPending},
		"restore": {Direction: models.DirRestore, Phase: models.BackupPending},
		"running": {Direction: models.DirBackup, Phase: models.BackupRunning},
	}
	for _, b := range rows {
		b.ServerID = id
		if err := st.CreateBackup(b); err != nil {
			t.Fatal(err)
		}
	}
	if r := post(t, admin, base+"/suspend", nil); r.StatusCode != http.StatusOK {
		t.Fatalf("suspend = %d", r.StatusCode)
	}
	for name, b := range rows {
		got, err := st.GetBackup(b.ID)
		if err != nil {
			t.Fatal(err)
		}
		if name == "running" {
			if got.Phase != models.BackupRunning {
				t.Errorf("the running backup is %s", got.Phase)
			}
		} else if got.Phase != models.BackupFailed || got.Message != store.SuspendedMessage || got.CompletedAt == nil {
			t.Errorf("%s = %s, %q", name, got.Phase, got.Message)
		}
	}
	var asked struct{ ID uint }
	r := post(t, admin, base+"/backups", nil)
	_ = json.NewDecoder(r.Body).Decode(&asked)
	r.Body.Close()
	if got, err := st.GetBackup(asked.ID); err != nil || got.Phase != models.BackupPending {
		t.Errorf("an administrator's backup of a suspended server = %+v, %v", got, err)
	}
}
