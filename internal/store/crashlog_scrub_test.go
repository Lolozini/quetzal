package store

import (
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// Before Status.CrashLog, a crash message quoted the game's log, and everyone
// who may view the server read it in its status and its server.crashed events:
// a log is console data, which can echo the server's secret variables. The
// line comes out of what an earlier controller wrote, and nothing else moves.
func TestOldCrashMessagesLoseTheirLogLine(t *testing.T) {
	s := newTestStore(t)
	srv := &models.Server{Slug: "mc", Namespace: "ns", DesiredState: models.StateRunning}
	if err := s.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	const secret = "token=made-up-for-this-test"
	if err := s.UpdateServerStatus(srv.ID, models.Status{Phase: models.PhaseCrashed, CrashCount: 3,
		Message: "the game exited with code 1; its log ends with: ERROR: failed to authenticate with " + secret}); err != nil {
		t.Fatal(err)
	}
	crashed := &models.Event{ServerID: srv.ID, Type: models.EventServerCrashed,
		Message: "mc: crashed (3 restarts): the game exited with code 1; its log ends with: ERROR: failed to authenticate with " + secret}
	oom := &models.Event{ServerID: srv.ID, Type: models.EventServerCrashed,
		Message: "mc: crashed: the game exited with code 0, out of memory: java.lang.OutOfMemoryError " + secret + " — give it more memory"}
	clean := &models.Event{ServerID: srv.ID, Type: models.EventServerCrashed, Message: "mc: crashed: the game exited with code 2"}
	other := &models.Event{ServerID: srv.ID, Type: models.EventServerRestarted, Message: "mc: container restarted; its log ends with: not a crash"}
	for _, e := range []*models.Event{crashed, oom, clean, other} {
		if err := s.AddEvent(e); err != nil {
			t.Fatal(err)
		}
	}

	for range 2 { // the second pass finds nothing left to do
		if err := s.scrubLegacyCrashLogs(); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.GetServer(srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status.Message != "the game exited with code 1" || got.Status.Phase != models.PhaseCrashed || got.Status.CrashCount != 3 {
		t.Errorf("status = %+v, want the message without the log line and the rest as it was", got.Status)
	}
	want := map[uint]string{
		crashed.ID: "mc: crashed (3 restarts): the game exited with code 1",
		oom.ID:     "mc: crashed: the game exited with code 0, out of memory — give it more memory",
		clean.ID:   clean.Message,
		other.ID:   other.Message,
	}
	es, err := s.ListEventsForServer(srv.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != len(want) {
		t.Fatalf("%d events, want %d", len(es), len(want))
	}
	for _, e := range es {
		if e.Message != want[e.ID] {
			t.Errorf("event %d (%s) = %q, want %q", e.ID, e.Type, e.Message, want[e.ID])
		}
	}
}

// The line is whatever the game printed, so it can hold the other form's
// marker: the first marker is the one the controller wrote.
func TestWithoutLegacyCrashLog(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"exited with code 1; its log ends with: ERROR: alloc failed, out of memory: pw=x", "exited with code 1"},
		{"exited with code 0, out of memory: OutOfMemoryError; its log ends with: pw=x — give it more memory", "exited with code 0, out of memory — give it more memory"},
		{"exited with code 0, out of memory: OutOfMemoryError pw=x — give it more memory; SFTP is enabled", "exited with code 0, out of memory — give it more memory; SFTP is enabled"},
		{"exited with code 1; SFTP is enabled", "exited with code 1; SFTP is enabled"},
	} {
		got, changed := withoutLegacyCrashLog(c.in)
		if got != c.want || changed != (c.in != c.want) {
			t.Errorf("%q: %q, %v; want %q", c.in, got, changed, c.want)
		}
	}
}
