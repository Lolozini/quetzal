package store

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
)

// Notes are kept beside their message, in every row that has one, and go when
// it does.
func TestNotesAreKeptWithTheirMessage(t *testing.T) {
	s := newTestStore(t)
	said := note.Of(note.Newf("x", note.Params{"files": []string{"a", "b"}, "detail": "caf\xe9\x00"}, "x").Because(note.New("y", "y")))
	const want = `[{"code":"x","params":{"detail":"caf` + "\uFFFD\uFFFD" + `","files":["a","b"]},"cause":[{"code":"y"}]}]`
	is := func(what string, got note.List, want string) {
		t.Helper()
		if b, _ := json.Marshal(got); string(b) != want {
			t.Errorf("%s: notes %s, want %s", what, b, want)
		}
	}

	if err := s.AddAudit(&models.AuditEntry{Action: "a", Detail: said.String(), Notes: said}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddEvent(&models.Event{Type: "a", Message: said.String(), Notes: said}); err != nil {
		t.Fatal(err)
	}
	audit, err := s.ListAudit(0, 1)
	if err != nil {
		t.Fatal(err)
	}
	is("audit", audit[0].Notes, want)
	id, _ := s.LatestEventID()
	events, err := s.EventsAfter(id-1, 1)
	if err != nil {
		t.Fatal(err)
	}
	is("event", events[0].Notes, want)

	// Too long for a line of the activity: the text, cut, is what is left.
	long := make([]string, 100)
	for i := range long {
		long[i] = strings.Repeat("a", 1000)
	}
	if err := s.AddAudit(&models.AuditEntry{Action: "a", Notes: note.Of(note.Newf("x", note.Params{"files": long}, "x"))}); err != nil {
		t.Fatal(err)
	}
	if audit, err = s.ListAudit(0, 1); err != nil {
		t.Fatal(err)
	}
	is("a long entry", audit[0].Notes, "null")

	srv := &models.Server{Slug: "a", Namespace: "a"}
	if err := s.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	b := &models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: models.BackupSucceeded,
		Message: "x", Notes: note.Of(note.New("x", "x"))}
	if err := s.CreateBackup(b); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetBackup(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	is("backup", got.Notes, `[{"code":"x"}]`)
	if err := s.MarkBackupDeleting(b.ID); err != nil {
		t.Fatal(err)
	}
	if got, err = s.GetBackup(b.ID); err != nil || got.Message != "" {
		t.Fatalf("message %q, %v", got.Message, err)
	}
	is("a backup being deleted", got.Notes, "null")
}
