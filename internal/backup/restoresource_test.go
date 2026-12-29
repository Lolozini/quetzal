package backup

import (
	"context"
	"errors"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
)

// A restore queued behind a running backup keeps the snapshot it restores.
func TestRetentionKeepsTheSourceOfAQueuedRestore(t *testing.T) {
	m, st, srv, _, cs := dbFixture(t, true)
	cfg, _ := st.GetBackupConfig()
	cfg.KeepLast = 1
	if err := st.SaveBackupConfig(cfg, "", "", ""); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	old := &models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: models.BackupSucceeded, Target: TargetID(cfg)}
	if err := st.CreateBackup(old); err != nil {
		t.Fatal(err)
	}
	fresh := &models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: models.BackupPending}
	if err := st.CreateBackup(fresh); err != nil {
		t.Fatal(err)
	}
	m.Process(ctx)
	fresh, _ = st.GetBackup(fresh.ID)
	if err := st.DB().Model(srv).Update("desired_state", models.StateStopped).Error; err != nil {
		t.Fatal(err)
	}
	restore := &models.Backup{ServerID: srv.ID, Direction: models.DirRestore, Phase: models.BackupPending, SourceID: old.ID}
	if err := st.CreateRestore(restore); err != nil {
		t.Fatal(err)
	}
	finishJob(t, cs, fresh.JobName, "", false)
	m.Process(ctx)
	src, err := st.GetBackup(old.ID)
	if err != nil {
		t.Fatalf("source: %v", err)
	}
	jobs, _ := cs.BatchV1().Jobs(dbNS).List(ctx, metav1.ListOptions{})
	for _, j := range jobs.Items {
		t.Logf("job %s", j.Name)
	}
	if src.Phase != models.BackupSucceeded {
		// Carry on to show what becomes of the restore.
		if src.JobName != "" {
			finishJob(t, cs, src.JobName, "", false)
		}
		for range 4 {
			m.Process(ctx)
		}
		r, _ := st.GetBackup(restore.ID)
		_, gone := st.GetBackup(old.ID)
		t.Fatalf("the restore's source is %s (job %q), then %v; the restore ends %s: %q", src.Phase, src.JobName, gone, r.Phase, r.Message)
	}
}

// Nor can that snapshot be deleted by hand while the restore waits.
func TestTheSourceOfAQueuedRestoreIsNotDeleted(t *testing.T) {
	_, st, srv, _, _ := dbFixture(t, true)
	old := &models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: models.BackupSucceeded}
	if err := st.CreateBackup(old); err != nil {
		t.Fatal(err)
	}
	restore := &models.Backup{ServerID: srv.ID, Direction: models.DirRestore, Phase: models.BackupPending, SourceID: old.ID}
	if err := st.CreateBackup(restore); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkBackupDeleting(old.ID); !errors.Is(err, store.ErrRestoreActive) {
		t.Errorf("deleting the source of a queued restore: %v, want ErrRestoreActive", err)
	}
	if ok, err := st.CancelPendingBackup(restore.ID); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := st.MarkBackupDeleting(old.ID); err != nil {
		t.Errorf("once the restore is called off: %v", err)
	}
}
