package reconciler

import (
	"context"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/lolozini/quetzal/internal/models"
)

// refusingApplies is a client whose server-side applies are answered with err
// for the objects match picks; every other write goes through.
func refusingApplies(cl client.Client, err error, match func(client.Object) bool) client.Client {
	return interceptor.NewClient(cl.(client.WithWatch), interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if patch.Type() == client.Apply.Type() && match(obj) {
				return err
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
	})
}

func isGame(o client.Object) bool {
	_, ok := o.(*appsv1.Deployment)
	return ok && o.GetName() == workloadName
}

// Going to zero takes nothing but the replica count: whatever else of the
// server the cluster refuses, or whichever step fails, its game goes down.
func TestTheGameGoesDownWhateverElseIsRefused(t *testing.T) {
	tooLarge := apierrors.NewRequestEntityTooLargeError("limit is 3145728")
	for name, match := range map[string]func(client.Object) bool{
		"its Deployment":     isGame,
		"every other object": func(o client.Object) bool { _, ns := o.(*corev1.Namespace); return !ns },
		"its resource quota": func(o client.Object) bool { _, ok := o.(*corev1.ResourceQuota); return ok },
	} {
		for state, down := range map[models.DesiredState]func(*testing.T, *Reconciler, uint){
			models.StateSuspended: func(t *testing.T, r *Reconciler, id uint) {
				if err := r.Store.SetDesiredState(id, models.StateSuspended); err != nil {
					t.Fatal(err)
				}
			},
			models.StateStopped: func(t *testing.T, r *Reconciler, id uint) {
				if err := r.Store.SetDesiredState(id, models.StateStopped); err != nil {
					t.Fatal(err)
				}
			},
			"asleep": func(t *testing.T, r *Reconciler, id uint) {
				if err := r.Store.DB().Model(&models.Server{}).Where("id = ?", id).Update("hibernated", true).Error; err != nil {
					t.Fatal(err)
				}
			},
		} {
			t.Run(name+"/"+string(state), func(t *testing.T) {
				r, _, cl, srv, rec := runningServer(t)
				r.Client = refusingApplies(cl, tooLarge, match)
				down(t, r, srv.ID)
				if err := r.ReconcileServer(context.Background(), srv.ID); err == nil {
					t.Error("a refused object did not fail the pass")
				}
				if n := gameReplicas(t, cl, srv); n != 0 {
					t.Fatalf("replicas = %d, want 0", n)
				}
				if len(rec.sent) != 1 {
					t.Errorf("stop commands sent: %q, want one", rec.sent)
				}
			})
		}
	}
}

// The next start applies the Deployment again, also when it is the one the
// controller remembers applying before the stop.
func TestAStartAfterAScaleDownIsApplied(t *testing.T) {
	r, st, cl, srv, _ := runningServer(t)
	r.Memo = NewMemo()
	reconcileOK(t, r, srv.ID)
	if err := st.SetDesiredState(srv.ID, models.StateStopped); err != nil {
		t.Fatal(err)
	}
	r.Client = refusingApplies(cl, apierrors.NewRequestEntityTooLargeError("no"), isGame)
	if err := r.ReconcileServer(context.Background(), srv.ID); err == nil {
		t.Fatal("a refused Deployment did not fail the pass")
	}
	r.Client = cl
	if err := st.SetDesiredState(srv.ID, models.StateRunning); err != nil {
		t.Fatal(err)
	}
	reconcileOK(t, r, srv.ID)
	if n := gameReplicas(t, cl, srv); n != 1 {
		t.Errorf("replicas = %d, want the server started", n)
	}
}

// A game that could not be stopped is not passed off as down.
func TestAFailedStopIsSaid(t *testing.T) {
	r, st, cl, srv, _ := runningServer(t)
	r.Client = interceptor.NewClient(cl.(client.WithWatch), interceptor.Funcs{
		Patch: func(_ context.Context, _ client.WithWatch, _ client.Object, _ client.Patch, _ ...client.PatchOption) error {
			return apierrors.NewInternalError(context.DeadlineExceeded)
		},
	})
	if err := st.SetDesiredState(srv.ID, models.StateSuspended); err != nil {
		t.Fatal(err)
	}
	srv, _ = st.GetServer(srv.ID)
	tmpl, _ := st.GetTemplate(srv.TemplateID)
	err := r.scaleDown(context.Background(), srv, tmpl)
	if err == nil {
		t.Fatal("a refused scale-down went unnoticed")
	}
	if n := failureNotice(failed(stepStop, err)).String(); !strings.Contains(n, "may still be running") {
		t.Errorf("notice %q does not say the game may still be up", n)
	}
}
