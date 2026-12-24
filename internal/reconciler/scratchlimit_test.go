package reconciler

import (
	"context"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/lolozini/quetzal/internal/models"
)

// scratchLimits are the ephemeral-storage limits of a pod's game and install,
// with what they request of it.
func scratchLimits(t *testing.T, d *appsv1.Deployment) map[string]string {
	t.Helper()
	out := map[string]string{}
	spec := d.Spec.Template.Spec
	for _, c := range append(append([]corev1.Container{}, spec.InitContainers...), spec.Containers...) {
		if c.Name != workloadName && c.Name != InstallContainer {
			continue
		}
		out[c.Name] = c.Resources.Limits.StorageEphemeral().String()
		if req, ok := c.Resources.Requests[corev1.ResourceEphemeralStorage]; out[c.Name] != "0" && (!ok || !req.IsZero()) {
			t.Errorf("%s asks the node for %s of ephemeral storage, want 0", c.Name, req.String())
		}
	}
	return out
}

// What a game and an install write outside the server's volume is bounded,
// whatever the server's own limits.
func TestWhatIsWrittenOutsideTheVolumeIsBounded(t *testing.T) {
	t.Cleanup(func() { _ = SetScratchLimit("") })
	s, tmpl := testServerAndTemplate()
	tmpl.Install = &models.InstallScript{Script: "echo installing"}
	for _, res := range []models.Resources{{}, {Memory: "1Gi", CPU: "1"}} {
		s.Resources = res
		for set, want := range map[string]string{"": "10Gi", "25Gi": "25Gi", "0": "0"} {
			if err := SetScratchLimit(set); err != nil {
				t.Fatal(err)
			}
			for name, got := range scratchLimits(t, BuildDeployment(s, tmpl, "", nil)) {
				if got != want {
					t.Errorf("with %q, %+v: %s may write %s, want %s", set, res, name, got, want)
				}
			}
		}
	}
	for _, bad := range []string{"10", "-1Gi", "much"} {
		if SetScratchLimit(bad) == nil {
			t.Errorf("a limit of %q is taken", bad)
		}
	}
}

// The upgrade that brings the limit restarts nobody.
func TestTheScratchLimitWaitsForTheNextStart(t *testing.T) {
	s, tmpl := serverWithHelpers()
	tmpl.Install = &models.InstallScript{Script: "echo installing"}
	for _, res := range []models.Resources{{}, {Memory: "1Gi", CPU: "1"}} {
		s.Resources = res
		live := BuildDeployment(s, tmpl, panelV1, nil)
		undoScratchLimit(live)
		keepHelperImage(nil, live, panelV1)
		want := BuildDeployment(s, tmpl, panelV2, nil)
		if !keepHelperImage(live, want, panelV2) || !equality.Semantic.DeepEqual(want.Spec.Template, live.Spec.Template) {
			t.Errorf("%+v: the limit restarts a running server", res)
		}
	}
}

// A game stopped for it says so, in its status and once in its activity.
func TestAGameStoppedForWhatItWroteSaysSo(t *testing.T) {
	r, st, cl, srv, _ := runningServer(t)
	r.Memo = NewMemo()
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "gone", Namespace: srv.Namespace, UID: "gone", Labels: map[string]string{serverLabel: srv.Slug}},
		Status: corev1.PodStatus{Phase: corev1.PodFailed, Reason: "Evicted",
			Message:    `Container server exceeded its local ephemeral storage limit "10Gi". `,
			Conditions: []corev1.PodCondition{{Type: corev1.DisruptionTarget, LastTransitionTime: metav1.NewTime(time.Now())}}},
	}
	if err := cl.Create(context.Background(), pod); err != nil {
		t.Fatal(err)
	}
	dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: workloadName, Namespace: srv.Namespace}}
	if err := cl.Get(context.Background(), client.ObjectKeyFromObject(dep), dep); err != nil {
		t.Fatal(err)
	}
	dep.Status.ReadyReplicas = 0
	if err := cl.Status().Update(context.Background(), dep); err != nil {
		t.Fatal(err)
	}
	reconcileOK(t, r, srv.ID)
	reconcileOK(t, r, srv.ID)
	got, err := st.GetServer(srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Status.Message, "more than 10Gi outside") {
		t.Errorf("status %q", got.Status.Message)
	}
	evs, err := st.ListEventsForServer(srv.ID, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range evs {
		if strings.Contains(e.Message, "more than 10Gi outside") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d events say so, want 1", n)
	}
}
