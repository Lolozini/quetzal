package reconciler

import (
	"context"
	"errors"
	"testing"

	"gorm.io/gorm"
	networkingv1 "k8s.io/api/networking/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/lolozini/quetzal/internal/models"
)

// The way to a backup target outlives a read of its settings that fails: a
// backup under way would lose its target.
func TestAFailedReadKeepsTheWayToTheBackupTarget(t *testing.T) {
	st := reconStore(t)
	srv := publishedServer(t, st)
	if err := st.SaveBackupConfig(&models.BackupConfig{Endpoint: "minio.minio.svc:9000", Bucket: "b"}, "ak", "sk", "pw"); err != nil {
		t.Fatal(err)
	}
	cl := fakeCluster(interceptor.Funcs{})
	r := newTestReconciler(cl, st)
	if err := r.ReconcileServer(context.Background(), srv.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Callback().Query().Before("gorm:query").Register("test:config", func(tx *gorm.DB) {
		if tx.Statement.Table == "backup_configs" {
			_ = tx.AddError(errors.New("connection reset"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.ReconcileServer(context.Background(), srv.ID); err == nil {
		t.Error("the pass says it went well")
	}
	jobs := &networkingv1.NetworkPolicy{}
	if !get(t, cl, srv.Namespace, JobsPolicyName, jobs) || !namespacePeer(jobs, "minio") {
		t.Errorf("the way to the target is gone: %+v", jobs.Spec.Egress)
	}
}
