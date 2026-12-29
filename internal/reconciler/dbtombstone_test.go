package reconciler

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/lolozini/quetzal/internal/models"
)

// The namespace of a managed database is collected when this database deleted
// its host, and kept when it never knew it, as after a restore of the panel's
// database, or when it was made since under the name of one that was deleted.
func TestAManagedDatabaseIsCollectedOnlyOnceItsHostIsDeleted(t *testing.T) {
	st := reconStore(t)
	h := &models.DatabaseHost{Name: "known", Kind: models.DBHostManaged, StorageSize: "1Gi"}
	reused := &models.DatabaseHost{Name: "reused", Kind: models.DBHostManaged, Namespace: "quetzal-db-reused", StorageSize: "1Gi"}
	for _, host := range []*models.DatabaseHost{h, reused} {
		if err := st.CreateDatabaseHost(host, "rootpw"); err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteDatabaseHost(host.ID); err != nil {
			t.Fatal(err)
		}
	}
	cl := fakeCluster(interceptor.Funcs{})
	for name, age := range map[string]time.Duration{
		h.ManagedNamespace(): time.Hour,
		"quetzal-db-reused":  -time.Hour,
		"quetzal-db-unknown": time.Hour,
	} {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name: name, CreationTimestamp: metav1.NewTime(time.Now().Add(-age)),
			Labels: map[string]string{managedByLabel: managedByValue, dbComponentLabel: dbComponentValue, InstanceLabel: "inst"},
		}}
		if err := cl.Create(context.Background(), ns, &client.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	r := newTestReconciler(cl, st)
	r.InstanceID, r.ControlPlaneNamespace, r.Memo = "inst", "quetzal", NewMemo()
	if err := r.ReconcileDatabaseHosts(context.Background()); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{h.ManagedNamespace(): false, "quetzal-db-reused": true, "quetzal-db-unknown": true} {
		if got := get(t, cl, "", name, &corev1.Namespace{}); got != want {
			t.Errorf("namespace %s: there = %v, want %v", name, got, want)
		}
	}
}
