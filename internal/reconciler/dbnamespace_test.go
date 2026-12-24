package reconciler

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/lolozini/quetzal/internal/models"
)

// A managed database takes a namespace Quetzal made, never one it finds.
func TestAManagedDatabaseLeavesForeignNamespacesAlone(t *testing.T) {
	st := reconStore(t)
	h := &models.DatabaseHost{Name: "prod", Kind: models.DBHostManaged, Namespace: "quetzal-db-prod", StorageSize: "1Gi"}
	if err := st.CreateDatabaseHost(h, "root-password"); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		there *corev1.Namespace
		taken bool
	}{
		"nothing there": {nil, true},
		"made by hand":  {&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "quetzal-db-prod", UID: "1", Labels: map[string]string{"team": "ops"}}}, false},
		"this host's":   {&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "quetzal-db-prod", UID: "1", Labels: managedDBLabels(h)}}, true},
	} {
		var objs []runtime.Object
		if c.there != nil {
			objs = append(objs, c.there)
		}
		cl := fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithRuntimeObjects(objs...).Build()
		r := New(cl, st)
		if err := r.ReconcileDatabaseHosts(context.Background()); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var ns corev1.Namespace
		if err := cl.Get(context.Background(), client.ObjectKey{Name: "quetzal-db-prod"}, &ns); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := ns.Labels[dbHostLabel] != ""; got != c.taken {
			t.Errorf("%s: taken = %v, want %v (labels %v)", name, got, c.taken, ns.Labels)
		}
	}
}
