package reconciler

import (
	"context"
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/lolozini/quetzal/internal/store"
)

// A port refused because another server's Service has not let go of it yet is
// not a port taken outside Quetzal: this server gets another, and the pool
// keeps the first.
func TestAPortAnotherServerStillHoldsStaysInThePool(t *testing.T) {
	ctx := context.Background()
	for name, holder := range map[string]map[string]string{
		"another server":  {managedByLabel: managedByValue},
		"outside Quetzal": nil,
	} {
		st := reconStore(t)
		srv := publishedServer(t, st)
		cl := fakeCluster(nodePortTaken(takenPort))
		r := newTestReconciler(cl, st)
		for _, o := range []client.Object{
			&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "holder", Labels: holder}},
			&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: workloadName, Namespace: "holder"},
				Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 1, NodePort: takenPort}}}},
		} {
			if err := cl.Create(ctx, o); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.ReconcileServer(ctx, srv.ID); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, _ := st.GetServer(srv.ID); got.Ports[0].NodePort == takenPort || got.Ports[0].NodePort == 0 {
			t.Errorf("%s: published on %d, want another port", name, got.Ports[0].NodePort)
		}
		_, err := st.AllocateNodePort(srv.ID+1, "p1", takenPort, takenPort)
		if holder != nil && err != nil {
			t.Errorf("%s: the port left the pool: %v", name, err)
		}
		if holder == nil && !errors.Is(err, store.ErrNoFreeNodePort) {
			t.Errorf("%s: the port is drawn again: %v", name, err)
		}
	}
}
