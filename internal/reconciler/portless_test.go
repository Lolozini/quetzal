package reconciler

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/lolozini/quetzal/internal/models"
)

// A server whose last port is removed is no longer published.
func TestAServerWithoutPortsHasNoService(t *testing.T) {
	r, st, cl, srv, _ := runningServer(t)
	service := func() error {
		return cl.Get(context.Background(), client.ObjectKey{Namespace: srv.Namespace, Name: workloadName}, &corev1.Service{})
	}
	r.Memo = NewMemo()
	set := func(ports []models.PortSpec, expose models.ExposeType) {
		t.Helper()
		if _, err := st.SetServerNetworking(srv.ID, models.Expose{Type: expose}, ports, expose == models.ExposeNodePort, nil, nil, 30000, 30010); err != nil {
			t.Fatal(err)
		}
		reconcileOK(t, r, srv.ID)
	}
	for range 2 {
		set([]models.PortSpec{{Name: "game", Port: 25565, Protocol: "TCP"}}, models.ExposeNodePort)
		if err := service(); err != nil {
			t.Fatalf("published: %v", err)
		}
		set(nil, models.ExposeClusterIP)
		if err := service(); !apierrors.IsNotFound(err) {
			t.Errorf("without ports, its Service: %v; want none", err)
		}
	}
}
