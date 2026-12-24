package store

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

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

// A version from before the notes, run again over the database, rewrites the
// message of a backup and of a schedule's last run, and leaves the notes it
// does not know of. Back on this one they are no longer read: the panel shows
// notes before the message, and showed what the row said before.
func TestNotesOfAnotherMessageAreNotRead(t *testing.T) {
	s := newTestStore(t)
	srv := &models.Server{Slug: "a", Namespace: "a"}
	if err := s.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	done := note.Of(note.Newf("backup_completed", note.Params{"backup": 1}, "backup #1 completed"))
	create := func(phase models.BackupPhase, said note.List) *models.Backup {
		t.Helper()
		b := &models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: phase, Message: said.String(), Notes: said}
		if err := s.CreateBackup(b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	// Every way a message and its notes are written.
	ways := map[string]uint{"created": create(models.BackupSucceeded, done).ID}
	b := create(models.BackupRunning, nil)
	b.Message, b.Notes = done.String(), done
	if err := s.UpdateBackup(b); err != nil {
		t.Fatal(err)
	}
	ways["updated"] = b.ID
	b = create(models.BackupRunning, nil)
	b.Phase, b.Message, b.Notes = models.BackupSucceeded, done.String(), done
	if err := s.CompleteBackup(b, models.BackupRunning, 0); err != nil {
		t.Fatal(err)
	}
	ways["completed"] = b.ID
	b = create(models.BackupPending, nil)
	if ok, err := s.ClaimBackup(b.ID, "quetzal-backup-1", "abcd", nil, "", done, "", srv.ClusterID); err != nil || !ok {
		t.Fatalf("claim: %v, %v", ok, err)
	}
	ways["claimed"] = b.ID
	ways["called off"] = create(models.BackupPending, nil).ID
	if err := s.CallOffPendingOperations(srv.ID); err != nil {
		t.Fatal(err)
	}
	// Stored again as read, they are still those of their message.
	again, err := s.GetBackup(create(models.BackupSucceeded, done).ID)
	if err != nil {
		t.Fatal(err)
	}
	again.SizeBytes = 42
	if err := s.UpdateBackup(again); err != nil {
		t.Fatal(err)
	}
	ways["stored again as read"] = again.ID
	now := time.Now().UTC().Truncate(time.Microsecond)
	next := now.Add(time.Hour)
	sc := &models.Schedule{ServerID: srv.ID, Name: "nightly", Cron: "0 3 * * *", Action: models.SchedBackup, Enabled: true, NextRun: &now}
	if err := s.CreateSchedule(sc); err != nil {
		t.Fatal(err)
	}
	run := &models.ScheduleRun{Fired: now, Due: now}
	if started, err := s.StartScheduleRun(sc, run, &next); err != nil || !started {
		t.Fatalf("start the run: %v, %v", started, err)
	}
	if ok, err := s.FinishScheduleRun(sc.ID, run, done.String(), done.Coded()); err != nil || !ok {
		t.Fatalf("finish the run: %v, %v", ok, err)
	}

	// read is how many notes each row is read with, one row at a time and in
	// its list.
	read := func(want int) {
		t.Helper()
		all, err := s.ListBackupsForServer(srv.ID)
		if err != nil || len(all) != len(ways) {
			t.Fatalf("backups: %d, %v", len(all), err)
		}
		listed := map[uint]int{}
		for _, b := range all {
			listed[b.ID] = len(b.Notes)
		}
		for way, id := range ways {
			got, err := s.GetBackup(id)
			if err != nil || got.Message == "" {
				t.Fatalf("%s: %+v, %v", way, got, err)
			}
			if len(got.Notes) != want || listed[id] != want {
				t.Errorf("a backup %s, now %q: %d notes read alone and %d in the list, want %d", way, got.Message, len(got.Notes), listed[id], want)
			}
		}
		list, err := s.ListSchedulesForServer(srv.ID)
		if err != nil || len(list) != 1 {
			t.Fatalf("schedules: %+v, %v", list, err)
		}
		one, err := s.GetSchedule(sc.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(list[0].LastNotes) != want || len(one.LastNotes) != want {
			t.Errorf("the schedule, now %q: %d notes read alone and %d in the list, want %d", one.LastStatus, len(one.LastNotes), len(list[0].LastNotes), want)
		}
	}
	read(1)

	// What 0.22.0 does: the message, and not the column it has never heard of.
	if err := s.DB().Exec("UPDATE backups SET phase = ?, message = ? WHERE server_id = ?", models.BackupFailed, "restic: repository is locked", srv.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DB().Exec("UPDATE schedules SET last_status = ? WHERE id = ?", "backup #2 failed: restic: repository is locked", sc.ID).Error; err != nil {
		t.Fatal(err)
	}
	read(0)
}
