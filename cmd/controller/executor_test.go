package main

import (
	"context"
	"testing"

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
