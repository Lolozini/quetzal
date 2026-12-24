package reconciler

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// File operations and SFTP run outside the owner's CPU quota: within limits of
// their own.
func TestTheDataManagerHasACPULimit(t *testing.T) {
	s, tmpl := testServerAndTemplate()
	s.SFTP.Enabled = true
	cs := BuildDataDeployment(s, tmpl, "panel:1", 1).Spec.Template.Spec.Containers
	if len(cs) != 2 {
		t.Fatalf("%d containers, want files and SFTP", len(cs))
	}
	for _, c := range cs {
		if c.Resources.Limits.Cpu().IsZero() || c.Resources.Limits.Cpu().Value() > 2 {
			t.Errorf("%s: CPU limit %s, want one of 2 at most", c.Name, c.Resources.Limits.Cpu())
		}
	}
}

// An upgrade reaches the data manager, which nothing else replaces, and leaves
// the running game alone.
func TestAnUpgradeReplacesTheDataManagerNotTheGame(t *testing.T) {
	r, st, cl, srv, _ := runningServer(t)
	helpers := func(name string) string {
		t.Helper()
		var d appsv1.Deployment
		if err := cl.Get(context.Background(), client.ObjectKey{Namespace: srv.Namespace, Name: name}, &d); err != nil {
			t.Fatal(err)
		}
		return d.Spec.Template.Spec.InitContainers[0].Image
	}
	r.ActivatorImage = panelV1
	reconcileOK(t, r, srv.ID)
	var game appsv1.Deployment
	if err := cl.Get(context.Background(), client.ObjectKey{Namespace: srv.Namespace, Name: workloadName}, &game); err != nil {
		t.Fatal(err)
	}
	game.Status.ReadyReplicas = 1
	if err := cl.Status().Update(context.Background(), &game); err != nil {
		t.Fatal(err)
	}
	next := New(cl, st)
	next.ActivatorImage = panelV2
	reconcileOK(t, next, srv.ID)
	if got := helpers(DataDeployName); got != panelV2 {
		t.Errorf("the data manager's helper is %s after the upgrade, want %s", got, panelV2)
	}
	was := game.Spec.Template
	if err := cl.Get(context.Background(), client.ObjectKeyFromObject(&game), &game); err != nil {
		t.Fatal(err)
	}
	if !equality.Semantic.DeepEqual(game.Spec.Template, was) {
		t.Error("the upgrade replaces the running game's pod")
	}
}
