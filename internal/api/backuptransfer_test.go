package api_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// A cluster transfer depends on its own backup and restore records until it is
// done. The restore record dropped while the transfer committed -- when it can
// no longer be cancelled -- left FinishServerTransfer failing for good, and the
// server frozen with it: no power, no edits, no files. Those records cannot be
// deleted until the transfer has finished.
func TestDeleteBackupRefusesTheTransferRecords(t *testing.T) {
	srv, admin, st := newTestServerStore(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})

	var created struct{ ID uint }
	r := post(t, admin, srv.URL+"/api/servers", map[string]any{"name": "s", "template": "generic-process"})
	if err := json.NewDecoder(r.Body).Decode(&created); err != nil {
		t.Fatalf("create server: %v", err)
	}
	r.Body.Close()
	base := srv.URL + "/api/servers/" + itoa(created.ID) + "/backups/"

	reload := func() *models.Server {
		t.Helper()
		s, err := st.GetServer(created.ID)
		if err != nil {
			t.Fatalf("reload: %v", err)
		}
		return s
	}
	succeed := func(id uint) {
		t.Helper()
		b, err := st.GetBackup(id)
		if err != nil {
			t.Fatalf("get operation %d: %v", id, err)
		}
		b.Phase = models.BackupSucceeded
		if err := st.UpdateBackup(b); err != nil {
			t.Fatalf("complete operation %d: %v", id, err)
		}
	}
	refused := func(what string, id uint, phase models.BackupPhase) {
		t.Helper()
		if code := deleteAs(t, admin, base+itoa(id)); code != http.StatusConflict {
			t.Errorf("delete %s = %d, want 409", what, code)
		}
		if b, err := st.GetBackup(id); err != nil || b.Phase != phase {
			t.Errorf("%s was disturbed: %+v (err %v)", what, b, err)
		}
	}

	if err := st.DB().Create(&models.Cluster{ID: reload().ClusterID + 1, Slug: "there", Name: "there"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := st.BeginServerTransfer(created.ID, reload().ClusterID+1, time.Now()); err != nil {
		t.Fatalf("begin transfer: %v", err)
	}

	// Backing up: the transfer's backup is neither called off nor forgotten.
	if err := st.CreateTransferOperation(created.ID, models.DirBackup); err != nil {
		t.Fatalf("enqueue the transfer's backup: %v", err)
	}
	backupID := reload().Transfer.BackupID
	refused("the transfer's pending backup", backupID, models.BackupPending)
	succeed(backupID)
	if err := st.AdvanceServerTransfer(created.ID); err != nil {
		t.Fatalf("advance transfer: %v", err)
	}
	refused("the transfer's backup while it restores", backupID, models.BackupSucceeded)

	// Committing: the restore record is what lets the transfer finish.
	if err := st.CreateTransferOperation(created.ID, models.DirRestore); err != nil {
		t.Fatalf("enqueue the transfer's restore: %v", err)
	}
	restoreID := reload().Transfer.RestoreID
	refused("the transfer's pending restore", restoreID, models.BackupPending)
	succeed(restoreID)
	if err := st.CommitServerTransfer(created.ID); err != nil {
		t.Fatalf("commit transfer: %v", err)
	}
	refused("the restore of a committing transfer", restoreID, models.BackupSucceeded)

	if err := st.FinishServerTransfer(created.ID, false); err != nil {
		t.Fatalf("the transfer could not finish: %v", err)
	}
	if s := reload(); s.Transfer != nil {
		t.Fatalf("transfer not cleared: %+v", s.Transfer)
	}

	// Once the transfer is done, its restore record is history like any other.
	if code := deleteAs(t, admin, base+itoa(restoreID)); code != http.StatusNoContent {
		t.Errorf("delete the restore of a finished transfer = %d, want 204", code)
	}
	if _, err := st.GetBackup(restoreID); err == nil {
		t.Error("the restore of a finished transfer is still listed")
	}
}
