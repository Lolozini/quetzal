package backup

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
)

// Each sentence a database script ends with has its code, and the values in it.
func TestADatabaseFailureHasACode(t *testing.T) {
	vars := strings.NewReplacer("$DB_NAME", "s1_a", "$IMPORT_PATH", "dumps/a b.sql", "$(lasterr)", "ERROR 1045: Access denied")
	fatal := regexp.MustCompile(`fatal "([^"]*)"`)
	seen := 0
	for _, script := range []string{dumpScript, loadScript, importScript} {
		for _, m := range fatal.FindAllStringSubmatch(script, -1) {
			seen++
			said := vars.Replace(m[1])
			n := databaseNote(said)
			if n.String() != said {
				t.Errorf("%q reads %q", said, n)
			}
			if n.Code == "job_output" || n.Code == "" {
				t.Errorf("%q has no code of its own", said)
			}
			for k, want := range map[string]string{"database": "s1_a", "file": "dumps/a b.sql", "detail": "ERROR 1045: Access denied"} {
				if got, ok := n.Params[k]; ok && got != want {
					t.Errorf("%q: %s = %q, want %q", said, k, got, want)
				}
			}
		}
	}
	if seen < 12 {
		t.Errorf("only %d sentences found in the scripts", seen)
	}
	if n := databaseNote("bash: mariadb: command not found"); n.Code != "job_output" || n.Params["detail"] != "bash: mariadb: command not found" {
		t.Errorf("another failure: %+v", n)
	}
}

// The notes say no more than the message does to whoever reads them: not in the
// event, which view access is enough for, nor to someone without the
// permission the quoted words take.
func TestNotesLeaveOutWhatTheirMessageDoes(t *testing.T) {
	m, st, srv, _, _ := dbFixture(t, true)
	for _, dir := range []models.BackupDirection{models.DirBackup, models.DirRestore, models.DirDatabaseImport} {
		b := &models.Backup{ServerID: srv.ID, Direction: dir, Phase: models.BackupRunning}
		if err := st.CreateBackup(b); err != nil {
			t.Fatal(err)
		}
		if err := m.finish(b, models.BackupFailed, 0, databaseNote("database s1_a could not be dumped: near 'secret-word'")); err != nil {
			t.Fatal(err)
		}
		es, err := st.ListEventsForServer(srv.ID, 0, 1)
		if err != nil || len(es) != 1 {
			t.Fatal(es, err)
		}
		said, _ := json.Marshal(es[0].Notes)
		if strings.Contains(string(said), "secret-word") || !strings.Contains(string(said), `"cause":[{"code":"database_not_dumped","params":{"database":"s1_a"}}]`) {
			t.Errorf("%s: the event's notes are %s", dir, said)
		}
		got, err := st.GetBackup(b.ID)
		if err != nil {
			t.Fatal(err)
		}
		whole, _ := json.Marshal(NotesFor(got.Message, got.Notes, true, false))
		cut, _ := json.Marshal(NotesFor(got.Message, got.Notes, false, true))
		if !strings.Contains(string(whole), "secret-word") || strings.Contains(string(cut), "secret-word") {
			t.Errorf("%s: with the databases permission %s, without %s", dir, whole, cut)
		}
	}
}

// A value is cleaned and cut as the message is: PostgreSQL refuses the bytes a
// client may quote.
func TestNotesAreStoredAsPlainText(t *testing.T) {
	msg, notes := plainNotes(note.Of(outputNote("caf\xe9\x00" + strings.Repeat("a", 2*maxMessage))))
	d, _ := notes[0].Params["detail"].(string)
	if !strings.HasPrefix(d, "caf\uFFFDa") || len(d) > maxMessage+len("…") || msg != d {
		t.Errorf("detail of %d bytes, starting %q; message of %d", len(d), d[:8], len(msg))
	}
}

// An operation held for an administrator has its code beside its message, as
// every other has: a version from before the notes that ends the operation
// writes another message there, and the code is not read as what that one says.
func TestAHeldOperationsCodeGoesWithItsMessage(t *testing.T) {
	m, st, srv, _, _ := dbFixture(t, true)
	b := &models.Backup{ServerID: srv.ID, Direction: models.DirRestore, Phase: models.BackupRunning}
	if err := st.CreateBackup(b); err != nil {
		t.Fatal(err)
	}
	m.holdOperation(b, "job_missing", "the operation Job is missing")
	got, err := st.GetBackup(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Notes) != 1 || got.Notes[0].Code != "job_missing" {
		t.Fatalf("held: notes %+v", got.Notes)
	}
	if err := st.DB().Model(&models.Backup{}).Where("id = ?", b.ID).
		Updates(map[string]any{"phase": models.BackupSucceeded, "message": "restore completed"}).Error; err != nil {
		t.Fatal(err)
	}
	if got, err = st.GetBackup(b.ID); err != nil {
		t.Fatal(err)
	}
	if got.Message != "restore completed" || len(got.Notes) != 0 {
		t.Errorf("ended by a version without notes: %q is still read with the %d notes of the message before", got.Message, len(got.Notes))
	}
}
