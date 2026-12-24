//go:build e2e

package e2e

import (
	"cmp"
	"context"
	"os"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/reconciler"
)

// The check of NetworkPolicies, on a network plugin that applies them, as
// kind's own does. For a cluster whose plugin does not, say so in
// QUETZAL_E2E_NETWORK_POLICIES=ignored.
func TestThePolicyCheckTellsWhatTheClusterDoes(t *testing.T) {
	systemImage(t)
	ctx, c, _, rec := setup(t)
	want := models.PolicyEnforcement(cmp.Or(os.Getenv("QUETZAL_E2E_NETWORK_POLICIES"), string(models.PoliciesEnforced)))

	// Twice: the second time, what the first one left is on its way out.
	for i := range 2 {
		got, err := rec.CheckNetworkPolicies(ctx, time.Second)
		if err != nil || got != want {
			t.Fatalf("check %d: %q, %v; want %q", i+1, got, err, want)
		}
	}
	err := wait.PollUntilContextTimeout(ctx, time.Second, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		err := c.Get(ctx, client.ObjectKey{Name: reconciler.PolicyCheckNamespace}, &corev1.Namespace{})
		return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
	})
	if err != nil {
		t.Errorf("the check left its namespace: %v", err)
	}
}
