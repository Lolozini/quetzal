package reconciler

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/lolozini/quetzal/internal/models"
)

// The namespace of a managed database is collected when this database deleted
// the host it was made for. It is kept when this database never knew that host,
// as after a restore of the panel's database, whatever was deleted since under
// the same name or the same number.
func TestAManagedDatabaseIsCollectedOnlyOnceItsHostIsDeleted(t *testing.T) {
	now := time.Now()
	for name, tc := range map[string]struct {
		known bool          // a host of that namespace was deleted
		label uint          // added to the number of that host
		made  time.Duration // after the host
		kept  bool
	}{
		"deleted here":          {true, 0, time.Minute, false},
		"never known":           {false, 0, time.Minute, true},
		"another host's":        {true, 1, time.Minute, true},
		"made since":            {true, 0, 3 * time.Hour, true},
		"there before the host": {true, 0, -time.Hour, true},
	} {
		t.Run(name, func(t *testing.T) {
			st := reconStore(t)
			h := &models.DatabaseHost{Name: "h", Kind: models.DBHostManaged, Namespace: "quetzal-db-h", StorageSize: "1Gi", CreatedAt: now.Add(-2 * time.Hour)}
			if err := st.CreateDatabaseHost(h, "rootpw"); err != nil {
				t.Fatal(err)
			}
			labels := managedDBLabels(&models.DatabaseHost{ID: h.ID + tc.label})
			labels[InstanceLabel] = "inst"
			if !tc.known {
				st = reconStore(t)
			} else if err := st.DeleteDatabaseHost(h.ID); err != nil {
				t.Fatal(err)
			}
			cl := fakeCluster(interceptor.Funcs{})
			if err := cl.Create(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
				Name: "quetzal-db-h", CreationTimestamp: metav1.NewTime(h.CreatedAt.Add(tc.made)), Labels: labels,
			}}); err != nil {
				t.Fatal(err)
			}
			r := newTestReconciler(cl, st)
			r.InstanceID, r.ControlPlaneNamespace, r.Memo = "inst", "quetzal", NewMemo()
			if err := r.ReconcileDatabaseHosts(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := get(t, cl, "", "quetzal-db-h", &corev1.Namespace{}); got != tc.kept {
				t.Errorf("there = %v, want %v", got, tc.kept)
			}
		})
	}
}
