package store

import (
	"errors"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// The power state is decided on the row as it is when it is written, whatever
// the caller read before.
func TestPowerStateChangesDependOnTheRow(t *testing.T) {
	st := newTestStore(t)
	transfer := &models.TransferState{Phase: models.TransferBackingUp, PrevState: models.StateRunning}
	start := func(id uint) error { return st.StartServer(id, time.Now()) }
	for i, c := range []struct {
		name     string
		from     models.DesiredState
		transfer *models.TransferState
		change   func(uint) error
		want     error
		to       models.DesiredState
	}{
		{"start", models.StateStopped, nil, start, nil, models.StateRunning},
		{"start, suspended", models.StateSuspended, nil, start, ErrServerSuspended, models.StateSuspended},
		{"start, in transfer", models.StateStopped, transfer, start, ErrTransferActive, models.StateStopped},
		{"stop", models.StateRunning, nil, st.StopServer, nil, models.StateStopped},
		{"stop, suspended", models.StateSuspended, nil, st.StopServer, ErrServerSuspended, models.StateSuspended},
		{"suspend", models.StateRunning, nil, st.SuspendServer, nil, models.StateSuspended},
		{"suspend, in transfer", models.StateStopped, transfer, st.SuspendServer, ErrTransferActive, models.StateStopped},
		{"unsuspend", models.StateSuspended, nil, st.UnsuspendServer, nil, models.StateStopped},
		{"unsuspend, running", models.StateRunning, nil, st.UnsuspendServer, ErrServerNotSuspended, models.StateRunning},
	} {
		slug := "power" + string(rune('a'+i))
		srv := &models.Server{Slug: slug, Namespace: slug, DesiredState: c.from, Transfer: c.transfer}
		if err := st.CreateServer(srv); err != nil {
			t.Fatal(err)
		}
		if err := c.change(srv.ID); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
		got, err := st.GetServer(srv.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.DesiredState != c.to {
			t.Errorf("%s: state %s, want %s", c.name, got.DesiredState, c.to)
		}
	}
	if err := st.StopServer(9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("no such server: %v", err)
	}
}
