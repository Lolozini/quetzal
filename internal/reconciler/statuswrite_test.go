package reconciler

import (
	"context"
	"testing"

	"gorm.io/gorm"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
)

// Every pass wrote every server's status, the same one over and over.
func TestAStatusThatDidNotChangeIsNotWritten(t *testing.T) {
	st := reconStore(t)
	srv := &models.Server{Slug: "still", Namespace: "quetzal-srv-still", DesiredState: models.StateStopped,
		Ports: []models.PortSpec{{Name: "game", Port: 25565, Protocol: "TCP", Primary: true}}}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	writes := 0
	if err := st.DB().Callback().Update().After("gorm:update").Register("test:count", func(tx *gorm.DB) {
		if tx.Statement.Table == "servers" {
			writes++
		}
	}); err != nil {
		t.Fatal(err)
	}
	r := New(fake.NewClientBuilder().WithScheme(clientgoscheme.Scheme).Build(), st)
	pass := func(notice note.List) *models.Server {
		t.Helper()
		cur, err := st.GetServer(srv.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.writeStatus(context.Background(), cur, &models.Template{}, notice); err != nil {
			t.Fatal(err)
		}
		if cur, err = st.GetServer(srv.ID); err != nil {
			t.Fatal(err)
		}
		return cur
	}

	first := pass(nil)
	if writes != 1 || first.Status.Phase != models.PhaseStopped || len(first.Status.Endpoints) != 1 {
		t.Fatalf("first pass: %d writes, status %+v", writes, first.Status)
	}
	for range 3 {
		pass(nil)
	}
	if last := pass(nil); writes != 1 || !last.UpdatedAt.Equal(first.UpdatedAt) {
		t.Errorf("%d writes for one status; updated at %s, then %s", writes, first.UpdatedAt, last.UpdatedAt)
	}

	// A notice alone is a change, and so is its going.
	if s := pass(note.Of(note.New("x", "its Service was refused"))); writes != 2 || s.Status.Message != "its Service was refused" {
		t.Errorf("after a change: %d writes, message %q", writes, s.Status.Message)
	}
	// Its values come back from the database as JSON has them, and are the same.
	refused := note.Of(note.Newf("x", note.Params{"lines": []string{"a"}, "minutes": 5}, "its Service was refused"))
	pass(refused)
	if s := pass(refused); writes != 3 || len(s.Status.Notes) != 1 || s.Status.Notes[0].Code != "x" {
		t.Errorf("the same notes again: %d writes, notes %+v", writes, s.Status.Notes)
	}
	if s := pass(nil); writes != 4 || s.Status.Message != "" {
		t.Errorf("after it went: %d writes, message %q", writes, s.Status.Message)
	}

	// No port: an empty list of endpoints is stored as none.
	if err := st.UpdateServerNetworking(srv.ID, models.Expose{}, nil); err != nil {
		t.Fatal(err)
	}
	pass(nil)
	before := writes
	if pass(nil); writes != before {
		t.Error("a server without endpoints is written on every pass")
	}
}
