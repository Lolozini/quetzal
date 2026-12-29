package backup

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/lolozini/quetzal/internal/models"
)

// failedDeletion has a server whose snapshot deletion always fails, and asks for
// a backup, after the target changed or not.
func failedDeletion(t *testing.T, change bool) {
	t.Helper()
	m, st, srv, _, cs := dbFixture(t, true)
	cfg, _ := st.GetBackupConfig()
	ctx := context.Background()
	del := &models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: models.BackupDeleting, Target: TargetID(cfg)}
	if err := st.CreateBackup(del); err != nil {
		t.Fatal(err)
	}
	m.Process(ctx)
	fail := func() {
		d, _ := st.GetBackup(del.ID)
		if _, err := cs.BatchV1().Jobs(dbNS).Get(ctx, d.JobName, metav1.GetOptions{}); err != nil {
			return
		}
		finishJob(t, cs, d.JobName, "restic", false)
		m.Process(ctx)
		// Kubernetes collects the deleted Job's pod.
		_ = cs.CoreV1().Pods(dbNS).Delete(ctx, d.JobName+"-x", metav1.DeleteOptions{})
	}
	fail()
	if change {
		cfg.Bucket = "another"
		if err := st.SaveBackupConfig(cfg, "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	fresh := &models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: models.BackupPending}
	if err := st.CreateBackup(fresh); err != nil {
		t.Fatal(err)
	}
	for range 20 {
		m.Process(ctx)
		if got, _ := st.GetBackup(fresh.ID); got.Phase != models.BackupPending {
			return
		}
		fail()
	}
	d, _ := st.GetBackup(del.ID)
	got, _ := st.GetBackup(fresh.ID)
	t.Fatalf("after 20 passes the new backup is still %s %q (deletion: %s, job %q, %q)", got.Phase, got.Message, d.Phase, d.JobName, d.Message)
}

// A snapshot that cannot be deleted does not stop its server's backups.
func TestAFailingDeletionLetsBackupsThrough(t *testing.T) { failedDeletion(t, false) }

// Nor does one whose target the panel has left.
func TestADeletionLeftByAnotherTargetLetsBackupsThrough(t *testing.T) { failedDeletion(t, true) }
