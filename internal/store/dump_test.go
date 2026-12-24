package store

import (
	"os"
	"path/filepath"
	"slices"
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
	// What a run cut short left behind is not in the way.
	if err := os.WriteFile(PartialDump(dir, "q"), []byte("cut short"), 0o600); err != nil {
		t.Fatal(err)
	}
	to, err := DumpPanel(DriverSQLite, dsn, dir, "q", 7, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if got := names(t, dir); !slices.Equal(got, []string{"q-20260102T030405Z.db"}) {
		t.Fatalf("files = %v, want the copy alone", got)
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
	write(filepath.Base(PartialDump(dir, "q")))
	to, err := DumpPanel(DriverPostgres, "", dir, "q", 2, time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC))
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
	if _, err := DumpPanel(DriverSQLite, missing, dir, "q", 1, time.Now()); err == nil {
		t.Error("a missing database was copied")
	}
	if _, err := os.Stat(missing); err == nil {
		t.Error("the missing database was created")
	}
	if _, err := DumpPanel(DriverPostgres, "", dir, "q", 1, time.Now()); err == nil {
		t.Error("a dump that pg_dump did not write was filed")
	}
	if err := os.WriteFile(PartialDump(dir, "q"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := DumpPanel(DriverPostgres, "", dir, "q", 1, time.Now()); err == nil {
		t.Error("an empty dump was filed")
	}
	if err := os.WriteFile(PartialDump(dir, "q"), []byte("PGDMP"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := DumpPanel(DriverPostgres, "", dir, "q", 0, time.Now()); err == nil {
		t.Error("keeping no copy was accepted")
	}
	got := names(t, dir)
	for _, n := range old {
		if !slices.Contains(got, n) {
			t.Errorf("%s is gone: %v", n, got)
		}
	}
}
