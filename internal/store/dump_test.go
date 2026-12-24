package store

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// leave writes a file as it was left at the time given.
func leave(t *testing.T, path, content string, at time.Time) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// The copy is taken while the panel runs, and has what is still in its
// write-ahead log only.
func TestDumpPanelCopiesADatabaseInUse(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "quetzal.db") + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	st, err := Open(Config{Driver: DriverSQLite, DSN: dsn, Silent: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Create(&models.User{Username: "alice"}).Error; err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	// What a run cut short left behind goes; another panel's does not.
	for _, n := range []string{".q.1.partial", ".q-2.1.partial"} {
		leave(t, filepath.Join(dir, n), "cut short", now.Add(-3*time.Hour))
	}
	to, err := DumpPanel(DriverSQLite, dsn, "", dir, "q", 7, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(t, dir); !slices.Equal(got, []string{".q-2.1.partial", "q-20260102T030405Z.db"}) {
		t.Fatalf("files = %v, want the copy and the other panel's file", got)
	}
	if info, err := os.Stat(to); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("copy: %v, %v, want mode 0600", info, err)
	}
	copied, err := Open(Config{Driver: DriverSQLite, DSN: to, Silent: true})
	if err != nil {
		t.Fatal(err)
	}
	var u models.User
	if err := copied.DB().Where("username = ?", "alice").First(&u).Error; err != nil {
		t.Errorf("the account is not in the copy: %v", err)
	}
	if err := copied.Migrate(); err != nil {
		t.Errorf("a panel cannot start on the copy: %v", err)
	}
}

func TestDumpPanelKeepsTheLatest(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("PGDMP"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Another panel's, whose name begins with this one's, and a stranger's.
	others := []string{"q-2-20200101T000000Z.dump", "q-notes.txt", "q-20200101T000000Z.dump.old"}
	for _, n := range others {
		write(n)
	}
	write("q-20260101T000000Z.db") // from before the panel moved to PostgreSQL
	write("q-20260102T000000Z.dump")
	write("q-20260103T000000Z.dump")
	from := filepath.Join(t.TempDir(), "panel.dump")
	leave(t, from, "PGDMP", time.Now())
	to, err := DumpPanel(DriverPostgres, "", from, dir, "q", 2, time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	want := append([]string{"q-20260103T000000Z.dump", "q-20260104T000000Z.dump"}, others...)
	slices.Sort(want)
	if got := names(t, dir); !slices.Equal(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
	if info, err := os.Stat(to); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("pg_dump's file: %v, %v, want mode 0600", info, err)
	}
}

// A run that has nothing to file deletes none of the copies there are.
func TestAFailedDumpKeepsTheOthers(t *testing.T) {
	dir := t.TempDir()
	old := []string{"q-20260101T000000Z.db", "q-20260102T000000Z.db"}
	for _, n := range old {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	missing := filepath.Join(t.TempDir(), "quetzal.db")
	if _, err := DumpPanel(DriverSQLite, missing, "", dir, "q", 1, time.Now()); err == nil {
		t.Error("a missing database was copied")
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("the missing database was created")
	}
	from := filepath.Join(t.TempDir(), "panel.dump")
	if _, err := DumpPanel(DriverPostgres, "", from, dir, "q", 1, time.Now()); err == nil {
		t.Error("a dump that pg_dump did not write was filed")
	}
	leave(t, from, "", time.Now())
	if _, err := DumpPanel(DriverPostgres, "", from, dir, "q", 1, time.Now()); err == nil {
		t.Error("an empty dump was filed")
	}
	leave(t, from, "PGDMP", time.Now())
	if _, err := DumpPanel(DriverPostgres, "", from, dir, "q", 0, time.Now()); err == nil {
		t.Error("keeping no copy was accepted")
	}
	// Nothing of a run that failed stays to fill the volume, and the copies do.
	if got := names(t, dir); !slices.Equal(got, old) {
		t.Errorf("files = %v, want %v", got, old)
	}
}

// Two runs at once -- one made by hand while the night's is under way -- each
// file a whole copy. They wrote one file between them: the first to end named
// it while the other was still writing, and the copy it had announced was
// whatever the other made of it.
func TestDumpsAtOnceEachFileAWholeCopy(t *testing.T) {
	dir, src := t.TempDir(), t.TempDir()
	const runs = 6
	want := make([][]byte, runs)
	for i := range want {
		// Of different lengths, so that one cut or continued by another shows.
		want[i] = bytes.Repeat([]byte{'a' + byte(i)}, (i+1)<<20)
		if err := os.WriteFile(filepath.Join(src, strconv.Itoa(i)), want[i], 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// One still being written by a run that is not over: left alone.
	leave(t, filepath.Join(dir, ".q.other.partial"), "under way", time.Now())
	var wg sync.WaitGroup
	got := make([]string, runs)
	errs := make([]error, runs)
	for i := range runs {
		wg.Go(func() {
			at := time.Date(2026, 1, 1, 0, 0, i, 0, time.UTC)
			got[i], errs[i] = DumpPanel(DriverPostgres, "", filepath.Join(src, strconv.Itoa(i)), dir, "q", runs, at)
		})
	}
	wg.Wait()
	for i := range runs {
		if errs[i] != nil {
			t.Fatalf("run %d: %v", i, errs[i])
		}
		if b, err := os.ReadFile(got[i]); err != nil || !bytes.Equal(b, want[i]) {
			t.Errorf("run %d filed %d bytes (%v), want its own %d", i, len(b), err, len(want[i]))
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".q.other.partial")); string(b) != "under way" {
		t.Errorf("the file of a run under way is %q", b)
	}
	if n := len(names(t, dir)); n != runs+1 {
		t.Errorf("%d files, want the %d copies and the file under way: %v", n, runs, names(t, dir))
	}
}
