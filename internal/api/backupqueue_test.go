package api_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
	"github.com/lolozini/quetzal/internal/store"
)

func backupsOf(t *testing.T) (admin *http.Client, base string, id uint, st *store.Store) {
	t.Helper()
	srv, admin, st := newTestServerStore(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	if err := st.SaveBackupConfig(&models.BackupConfig{Endpoint: "s3.example", Bucket: "b", KeepLast: 3}, "ak", "sk", "pw"); err != nil {
		t.Fatal(err)
	}
	var created struct{ ID uint }
	r := post(t, admin, srv.URL+"/api/servers", map[string]any{"name": "s", "template": "generic-process"})
	if err := json.NewDecoder(r.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	return admin, srv.URL + "/api/servers/" + itoa(created.ID), created.ID, st
}

// A suspension ends what its server had waiting, leaves what runs, and what an
// administrator asks for afterwards waits as usual.
func TestASuspensionCallsOffWhatWaits(t *testing.T) {
	admin, base, id, st := backupsOf(t)
	if err := st.SetDesiredState(id, models.StateStopped); err != nil {
		t.Fatal(err)
	}
	rows := map[string]*models.Backup{
		"backup":  {Direction: models.DirBackup, Phase: models.BackupPending},
		"import":  {Direction: models.DirDatabaseImport, Phase: models.BackupPending},
		"restore": {Direction: models.DirRestore, Phase: models.BackupPending},
		"running": {Direction: models.DirBackup, Phase: models.BackupRunning},
	}
	for _, b := range rows {
		b.ServerID = id
		if err := st.CreateBackup(b); err != nil {
			t.Fatal(err)
		}
	}
	if r := post(t, admin, base+"/suspend", nil); r.StatusCode != http.StatusOK {
		t.Fatalf("suspend = %d", r.StatusCode)
	}
	for name, b := range rows {
		got, err := st.GetBackup(b.ID)
		if err != nil {
			t.Fatal(err)
		}
		if name == "running" {
			if got.Phase != models.BackupRunning {
				t.Errorf("the running backup is %s", got.Phase)
			}
		} else if got.Phase != models.BackupFailed || got.Message != store.SuspendedMessage.String() || got.CompletedAt == nil {
			t.Errorf("%s = %s, %q", name, got.Phase, got.Message)
		}
	}
	var asked struct{ ID uint }
	r := post(t, admin, base+"/backups", nil)
	_ = json.NewDecoder(r.Body).Decode(&asked)
	r.Body.Close()
	if got, err := st.GetBackup(asked.ID); err != nil || got.Phase != models.BackupPending {
		t.Errorf("an administrator's backup of a suspended server = %+v, %v", got, err)
	}
}

// The backups' routes do not know a database import: it is the databases', and
// takes their permission.
func TestAnImportIsNotReachedAsABackup(t *testing.T) {
	admin, base, id, st := backupsOf(t)
	for _, phase := range []models.BackupPhase{models.BackupPending, models.BackupFailed} {
		b := &models.Backup{ServerID: id, Direction: models.DirDatabaseImport, Phase: phase}
		if err := st.CreateBackup(b); err != nil {
			t.Fatal(err)
		}
		if code := deleteAs(t, admin, base+"/backups/"+itoa(b.ID)); code != http.StatusNotFound {
			t.Errorf("delete a %s import as a backup = %d, want 404", phase, code)
		}
		if got, err := st.GetBackup(b.ID); err != nil || got.Phase != phase {
			t.Errorf("the import is now %+v, %v", got, err)
		}
	}
}

// The list of backups gives each member what their permissions open: the
// database client's error with databases, the ignore file's text with files.
func TestTheBackupListFollowsThePermissions(t *testing.T) {
	admin, base, id, st := backupsOf(t)
	host, _, _ := strings.Cut(base, "/api/")
	for _, b := range []*models.Backup{
		{Phase: models.BackupFailed, Message: "database s1_a could not be dumped: db-error",
			Notes: note.Of(note.Newf("database_not_dumped", note.Params{"database": "s1_a", "detail": "db-error in a note"}, "x"))},
		{Phase: models.BackupSucceeded, Ignored: "/ignored-path/", Message: "every file was copied: .quetzalignore was not applied: line 1: ignore-line",
			Notes: note.Of(note.Newf("ignore_file_invalid", note.Params{"file": ".quetzalignore", "detail": "ignore-line in a note"}, "x"))},
	} {
		b.ServerID, b.Direction = id, models.DirBackup
		if err := st.CreateBackup(b); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		permissions     []string
		database, files bool
	}{
		"viewer": {[]string{"view"}, false, false},
		"dba":    {[]string{"view", "databases"}, true, false},
		"filer":  {[]string{"view", "files"}, false, true},
	} {
		createUser(t, admin, host, map[string]any{"username": name, "password": "supersecret"})
		if r := post(t, admin, base+"/access", map[string]any{"username": name, "permissions": c.permissions}); r.StatusCode != http.StatusNoContent {
			t.Fatalf("grant = %d", r.StatusCode)
		}
		r, err := loginAs(t, host, name, "supersecret").Get(base + "/backups")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(r.Body)
		r.Body.Close()
		for word, want := range map[string]bool{"could not be dumped": true, `"code":"database_not_dumped"`: true,
			"db-error": c.database, "db-error in a note": c.database, "ignore-line in a note": c.files, "ignored-path": c.files, "ignore-line": c.files} {
			if got := strings.Contains(string(body), word); got != want {
				t.Errorf("%s reads %q: %v, want %v", name, word, got, want)
			}
		}
	}
}
