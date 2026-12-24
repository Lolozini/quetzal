package reconciler

import (
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// A blank limit in a server's row is no limit, for its game and its install.
func TestABlankLimitIsNone(t *testing.T) {
	for _, r := range []models.Resources{{Memory: "1Gi", CPU: " "}, {Memory: "\t", CPU: "1"}, {Memory: " ", CPU: " "}} {
		want := withoutBlanks(r)
		for name, build := range map[string]func(models.Resources) int{
			"game":    func(r models.Resources) int { return len(buildResources(r).Limits) },
			"install": func(r models.Resources) int { return len(installResources(r).Limits) },
		} {
			if got := build(r); got != build(want) || got > 1 {
				t.Errorf("%s with %+q: %d limits", name, r, got)
			}
		}
	}
}

func TestAServerWithABlankLimitReconciles(t *testing.T) {
	r, st, cl, srv, _ := runningServer(t)
	if err := st.UpdateServerResources(srv.ID, models.Resources{Memory: "1Gi", CPU: " "}); err != nil {
		t.Fatal(err)
	}
	reconcileOK(t, r, srv.ID)
	if err := st.SetDesiredState(srv.ID, models.StateSuspended); err != nil {
		t.Fatal(err)
	}
	reconcileOK(t, r, srv.ID)
	if n := gameReplicas(t, cl, srv); n != 0 {
		t.Errorf("replicas = %d, want 0", n)
	}
}
