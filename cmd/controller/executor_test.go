package main

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/lolozini/quetzal/internal/cluster"
	"github.com/lolozini/quetzal/internal/console"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
	"github.com/lolozini/quetzal/internal/testdb"
)

// A backup asked for by a schedule carries that schedule's retention, if it has
// one of its own, and is an ordinary backup of the server's otherwise.
func TestExecutorBackupCarriesTheSchedulesRetention(t *testing.T) {
	st, err := store.Open(store.Config{Driver: store.Driver(testdb.Driver()), DSN: testdb.DSN(t, "x.db"), Silent: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	srv := &models.Server{Slug: "x", Namespace: "x"}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	e := &executor{st: st}
	for _, c := range []struct{ keep, wantSchedule, wantKeep int }{{0, 0, 0}, {12, 4, 12}} {
		id, err := e.Backup(context.Background(), srv, &models.Schedule{ID: 4, KeepLast: c.keep})
		if err != nil {
			t.Fatal(err)
		}
		b, err := st.GetBackup(id)
		if err != nil || int(b.RetentionScheduleID) != c.wantSchedule || b.KeepLast != c.wantKeep {
			t.Errorf("a schedule keeping %d made %+v (%v), want schedule %d keeping %d", c.keep, b, err, c.wantSchedule, c.wantKeep)
		}
		if err := st.DeleteBackup(id); err != nil {
			t.Fatal(err)
		}
	}
}

// A task runs on the server as it is, not as it was when the scheduler read it.
func TestExecutorLeavesASuspensionAlone(t *testing.T) {
	st, err := store.Open(store.Config{Driver: store.Driver(testdb.Driver()), DSN: testdb.DSN(t, "suspended.db"), Silent: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	srv := &models.Server{Slug: "s", Namespace: "s", DesiredState: models.StateRunning}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	if err := st.SuspendServer(srv.ID); err != nil {
		t.Fatal(err)
	}
	e := &executor{st: st}
	for name, run := range map[string]func(context.Context, *models.Server) error{"start": e.Start, "stop": e.Stop, "restart": e.Restart} {
		_ = run(context.Background(), srv)
		if got, _ := st.GetServer(srv.ID); got.DesiredState != models.StateSuspended || got.RestartRequestedAt != nil {
			t.Errorf("after a %s: %s, restart %v", name, got.DesiredState, got.RestartRequestedAt)
		}
	}
}

// What a schedule's status says of a command that was not sent does not name
// the cluster's address; what the API server answered is about the server and
// is shown.
func TestACommandsErrorDoesNotNameTheCluster(t *testing.T) {
	refused := &url.Error{Op: "Get", URL: "https://10.9.8.7:6443/api/v1/namespaces/x/pods", Err: errors.New("dial tcp 10.9.8.7:6443: connect: connection refused")}
	cs := fake.NewSimpleClientset()
	var answer error = refused
	cs.PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) { return answer != nil, nil, answer })
	reg := cluster.New(nil, cluster.Clients{Clientset: cs, Config: &rest.Config{}})
	e := &executor{reg: reg}
	srv := &models.Server{Slug: "x", Namespace: "x"}
	err := e.Command(context.Background(), srv, "say hi")
	if err == nil || strings.Contains(err.Error(), "10.9.8.7") || strings.Contains(err.Error(), "6443") {
		t.Errorf("a connection error reads %v", err)
	}
	answer = apierrors.NewForbidden(schema.GroupResource{Resource: "pods"}, "", errors.New("quota"))
	if err := e.Command(context.Background(), srv, "say hi"); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Errorf("the API server's answer reads %v", err)
	}
	answer = nil
	if err := e.Command(context.Background(), srv, "say hi"); !errors.Is(err, console.ErrNoPod) {
		t.Errorf("a stopped server reads %v", err)
	}
}
