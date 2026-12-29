package backup

import (
	"context"
	"errors"
	"testing"

	"gorm.io/gorm"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
)

// failReads makes the nth read of a table fail once on holds, or all of them for
// 0, as a database that drops a connection does.
func failReads(t *testing.T, st *store.Store, table string, nth int) (on *bool) {
	t.Helper()
	on = new(bool)
	seen := 0
	if err := st.DB().Callback().Query().Before("gorm:query").Register("test:"+table, func(tx *gorm.DB) {
		if !*on || tx.Statement.Table != table {
			return
		}
		if seen++; nth == 0 || seen == nth {
			_ = tx.AddError(errors.New("connection reset"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	return on
}

// An operation waits out a read that fails: only what is really gone fails it.
func TestAReadThatFailsLeavesAnOperationWaiting(t *testing.T) {
	for _, table := range []string{"servers", "backup_configs"} {
		t.Run(table, func(t *testing.T) {
			m, st, srv, _, _ := dbFixture(t, true)
			b := &models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: models.BackupPending}
			if err := st.CreateBackup(b); err != nil {
				t.Fatal(err)
			}
			on := failReads(t, st, table, 0)
			*on = true
			m.Process(context.Background())
			*on = false
			if got, _ := st.GetBackup(b.ID); got.Phase != models.BackupPending {
				t.Fatalf("after a read that failed: %s %q", got.Phase, got.Message)
			}
			m.Process(context.Background())
			if got, _ := st.GetBackup(b.ID); got.Phase != models.BackupRunning {
				t.Errorf("once the database answers: %s %q", got.Phase, got.Message)
			}
		})
	}
}

// No operation starts while which servers are busy cannot be read.
func TestNothingStartsWhileTheBusyServersAreUnknown(t *testing.T) {
	for _, phase := range []models.BackupPhase{models.BackupPending, models.BackupDeleting} {
		t.Run(string(phase), func(t *testing.T) {
			m, st, srv, _, cs := dbFixture(t, true)
			cfg, _ := st.GetBackupConfig()
			ctx := context.Background()
			if err := st.CreateBackup(&models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: models.BackupPending}); err != nil {
				t.Fatal(err)
			}
			m.Process(ctx)
			if err := st.CreateBackup(&models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: phase, Target: TargetID(cfg)}); err != nil {
				t.Fatal(err)
			}
			*failReads(t, st, "backups", 2) = true // what waits is read, then not what runs
			if phase == models.BackupPending {
				m.processPending(ctx)
			} else {
				m.processDeleting(ctx)
			}
			jobs, err := cs.BatchV1().Jobs(dbNS).List(ctx, metav1.ListOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if len(jobs.Items) != 1 {
				t.Errorf("%d Jobs on one repository, want only the one that ran", len(jobs.Items))
			}
		})
	}
}
