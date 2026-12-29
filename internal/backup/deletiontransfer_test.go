package backup

import (
	"context"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/lolozini/quetzal/internal/models"
)

// A snapshot deletion that fails does not keep its server on its cluster, and
// none starts while the server is being moved.
func TestAServerMovesPastADeletionThatFails(t *testing.T) {
	m, st, srv, _, cs := dbFixture(t, true)
	cfg, _ := st.GetBackupConfig()
	ctx := context.Background()
	now := time.Now()
	m.Now = func() time.Time { return now }
	if err := st.DB().Create(&models.Cluster{ID: srv.ClusterID + 1, Slug: "there", Name: "there"}).Error; err != nil {
		t.Fatal(err)
	}
	del := &models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: models.BackupDeleting, Target: TargetID(cfg)}
	if err := st.CreateBackup(del); err != nil {
		t.Fatal(err)
	}
	m.Process(ctx)
	d, _ := st.GetBackup(del.ID)
	if d.JobName == "" {
		t.Fatal("the deletion never started")
	}
	if _, err := st.BeginServerTransfer(srv.ID, srv.ClusterID+1, now); err == nil {
		t.Fatal("the server moves while a deletion runs")
	}
	finishJob(t, cs, d.JobName, "restic", false)
	m.Process(ctx)
	_ = cs.CoreV1().Pods(dbNS).Delete(ctx, d.JobName+"-x", metav1.DeleteOptions{})
	m.Process(ctx)

	if _, err := st.BeginServerTransfer(srv.ID, srv.ClusterID+1, now); err != nil {
		t.Fatalf("transfer after the deletion failed = %v", err)
	}
	now = now.Add(time.Hour)
	m.Process(ctx)
	if d, _ = st.GetBackup(del.ID); d.JobName != "" {
		t.Error("a deletion started while the server is being moved")
	}
	if err := st.DB().Model(&models.Server{}).Where("id = ?", srv.ID).Update("transfer", nil).Error; err != nil {
		t.Fatal(err)
	}
	m.Process(ctx)
	if d, _ = st.GetBackup(del.ID); d.JobName == "" {
		t.Error("the deletion is not tried again after the move")
	}
}
