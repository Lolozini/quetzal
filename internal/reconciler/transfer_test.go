package reconciler

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/lolozini/quetzal/internal/models"
)

// Cancelling a transfer deletes the target's namespace and waits for it to be
// gone. The controller made it again at every pass, and the server stayed
// "being transferred", out of reach of any action.
func TestACancelledTransferIsNotMadeAgainOnItsTarget(t *testing.T) {
	const source, target = 1, 2
	for _, c := range []struct {
		name  string
		phase models.TransferPhase
		on    uint
		stop  bool
		want  bool
	}{
		{"restoring", models.TransferRestoring, target, false, true},
		{"cancelled on the target", models.TransferRestoring, target, true, false},
		{"cancelled on the source", models.TransferBackingUp, source, true, true},
		// Restored, and only its old namespace left to delete: it is the
		// server's cluster for good, and nothing undoes that any more.
		{"committing", models.TransferCommitting, target, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := reconStore(t)
			tmpl, err := st.UpsertTemplate(&models.Template{
				Slug: "demo", Name: "Demo", Startup: "sleep infinity", DataPath: "/data",
				Images: []models.TemplateImage{{Ref: "alpine:3.24", Default: true}},
			})
			if err != nil {
				t.Fatal(err)
			}
			srv := &models.Server{
				Slug: "moving", TemplateID: tmpl.ID, TemplateVersion: tmpl.Version, Image: "alpine:3.24",
				Namespace: NamespaceFor("moving"), DesiredState: models.StateStopped, ClusterID: c.on,
				Storage:  models.Storage{Type: models.StoragePVC, Size: "1Gi"},
				Transfer: &models.TransferState{Phase: c.phase, SourceCluster: source, TargetCluster: target, Cancelled: c.stop},
			}
			if err := st.CreateServer(srv); err != nil {
				t.Fatal(err)
			}
			cl := fakeCluster(interceptor.Funcs{})
			if err := newTestReconciler(cl, st).ReconcileServer(context.Background(), srv.ID); err != nil {
				t.Fatal(err)
			}
			if got := get(t, cl, "", srv.Namespace, &corev1.Namespace{}); got != c.want {
				t.Errorf("namespace there: %v, want %v", got, c.want)
			}
		})
	}
}
