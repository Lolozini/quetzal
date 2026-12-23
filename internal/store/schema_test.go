package store

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"gorm.io/gorm"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/testdb"
)

var updateSchema = flag.Bool("update", false, "rewrite testdata/schema/current.txt")

func openEmpty(t *testing.T) *Store {
	t.Helper()
	s, err := Open(Config{
		Driver: Driver(testdb.Driver()), DSN: testdb.DSN(t, "schema.db"), Silent: true,
		SecretKey: []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// describeSchema lists every column with its type, and every index.
func describeSchema(t *testing.T, s *Store) []string {
	t.Helper()
	m := s.db.Migrator()
	tables, err := m.GetTables()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, table := range tables {
		if strings.HasPrefix(table, "sqlite_") {
			continue
		}
		cols, err := m.ColumnTypes(table)
		if err != nil {
			t.Fatalf("columns of %s: %v", table, err)
		}
		for _, c := range cols {
			typ, _ := c.ColumnType()
			out = append(out, fmt.Sprintf("%s.%s %s", table, c.Name(), strings.ToLower(typ)))
		}
	}
	q := "SELECT name FROM sqlite_master WHERE type = 'index' AND name NOT LIKE 'sqlite_%'"
	if testdb.Postgres() {
		q = "SELECT indexname FROM pg_indexes WHERE schemaname = 'public'"
	}
	var indexes []string
	if err := s.db.Raw(q).Scan(&indexes).Error; err != nil {
		t.Fatal(err)
	}
	for _, i := range indexes {
		out = append(out, "index "+i)
	}
	sort.Strings(out)
	return out
}

func missing(from, in []string) []string {
	have := map[string]bool{}
	for _, l := range in {
		have[l] = true
	}
	var out []string
	for _, l := range from {
		if !have[l] {
			out = append(out, l)
		}
	}
	return out
}

// Migrations only ever ran on the schema that the same code had just made. The
// dumps are databases written by the released versions, with an account, a
// server and what hangs on it: they must come out with the schema a new
// install gets and with their data readable.
func TestADatabaseFromAnEarlierReleaseIsUpgraded(t *testing.T) {
	fresh := openEmpty(t)
	if err := fresh.Migrate(); err != nil {
		t.Fatal(err)
	}
	want := describeSchema(t, fresh)

	for _, tc := range []struct {
		release string
		// hadStorageQuota is false before 0.21.3, which gave accounts one.
		hadStorageQuota bool
	}{
		{"v0.20.0", false},
		{"v0.21.5", true},
	} {
		t.Run(tc.release, func(t *testing.T) {
			dump, err := os.ReadFile(filepath.Join("testdata", "schema", tc.release+"."+testdb.Driver()+".sql"))
			if err != nil {
				t.Fatal(err)
			}
			s := openEmpty(t)
			db, err := s.db.DB()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(string(dump)); err != nil {
				t.Fatalf("load the dump: %v", err)
			}
			for pass := 1; pass <= 2; pass++ { // the second start changes nothing
				if err := s.Migrate(); err != nil {
					t.Fatalf("migrate, pass %d: %v", pass, err)
				}
				got := describeSchema(t, s)
				if m := missing(want, got); len(m) > 0 {
					t.Errorf("pass %d: a new install has, and the upgraded database lacks: %v", pass, m)
				}
			}
			if v, r, err := s.schemaOf(); err != nil || v != SchemaVersion || r != schemaOldestReader {
				t.Errorf("schema = %d, readable from %d (%v), want %d and %d", v, r, err, SchemaVersion, schemaOldestReader)
			}

			srv, err := s.GetServerBySlug("old-one")
			if err != nil {
				t.Fatal(err)
			}
			if srv.Status.Phase != models.PhaseRunning || srv.DesiredState != models.StateRunning ||
				srv.Env["MOTD"] != "it's here" || len(srv.Ports) != 1 || srv.Ports[0].Port != 25565 {
				t.Errorf("server read back as %+v", srv)
			}
			if sec, err := s.OpenSecrets(srv.SecretEnvEnc); err != nil || sec["TOKEN"] != "s3cret" {
				t.Errorf("its secrets = %v (%v)", sec, err)
			}
			for name, model := range map[string]any{
				"schedule": &models.Schedule{}, "backup": &models.Backup{},
				"database": &models.ServerDatabase{}, "port": &models.PortAllocation{},
			} {
				var n int64
				if err := s.db.Model(model).Where("server_id = ?", srv.ID).Count(&n).Error; err != nil || n != 1 {
					t.Errorf("%d %s rows (%v), want 1", n, name, err)
				}
			}
			hosts, err := s.ListDatabaseHosts()
			if err != nil || len(hosts) != 1 {
				t.Fatalf("database hosts = %v (%v)", hosts, err)
			}
			if pw, err := s.DatabaseHostAdminPassword(&hosts[0]); err != nil || pw != "hostpw" {
				t.Errorf("the host's password = %q (%v)", pw, err)
			}
			if !tc.hadStorageQuota {
				// What the upgrade must not take from those who were there.
				u, err := s.GetUserByUsername("player")
				if err != nil || u.MaxStorageMB != models.QuotaUnlimited || u.MaxServers != 2 {
					t.Errorf("player = %+v (%v), want no storage limit and 2 servers", u, err)
				}
				if !hosts[0].AddressTrusted {
					t.Error("the database host is no longer reached")
				}
			}
		})
	}
}

// An older binary started on a database that a newer one migrated went on as
// if nothing had happened.
func TestADatabaseFromANewerReleaseIsNotTouched(t *testing.T) {
	s := newTestStore(t)
	// A column this version does not know, and one it would put back.
	if err := s.db.Exec("ALTER TABLE schedules DROP COLUMN timezone").Error; err != nil {
		t.Fatal(err)
	}
	set := func(v string) {
		t.Helper()
		if err := s.SetSetting("schema.version", v); err != nil {
			t.Fatal(err)
		}
	}
	unchanged := func(v string) {
		t.Helper()
		if s.db.Migrator().HasColumn("schedules", "timezone") {
			t.Error("the newer schema was migrated back")
		}
		if got, err := s.GetSetting("schema.version"); err != nil || got != v {
			t.Errorf("schema.version = %q (%v), want %q", got, err, v)
		}
	}

	set("1000 1000")
	if err := s.Migrate(); !errors.Is(err, ErrSchemaTooNew) {
		t.Errorf("a database this version cannot read: %v, want ErrSchemaTooNew", err)
	}
	unchanged("1000 1000")

	// A rollback over a change that this version can live with starts.
	set("1000 1")
	if err := s.Migrate(); err != nil {
		t.Errorf("a newer database this version can read: %v", err)
	}
	unchanged("1000 1")

	set("garbage")
	if err := s.Migrate(); err == nil {
		t.Error("an unreadable schema version was ignored")
	}
}

// A pod of the old version that starts during an upgrade checks the database
// before the new version has migrated it, and is done after: it put its own
// number back over the new one, and the check meant nothing from then on.
func TestAnOlderBinaryNeverLowersTheSchemaVersion(t *testing.T) {
	for _, tc := range []struct {
		newer  string
		refuse bool
	}{{"1000 1000", true}, {"1000 1", false}} {
		t.Run(tc.newer, func(t *testing.T) {
			s := newTestStore(t)
			checked, upgraded := false, false
			if err := s.db.Callback().Query().After("gorm:query").Register("test:upgrade", func(tx *gorm.DB) {
				if tx.Statement.Table == "settings" {
					checked = true
					return
				}
				if !checked || upgraded {
					return
				}
				upgraded = true
				if err := s.db.Exec("UPDATE settings SET value = ? WHERE key = ?", tc.newer, "schema.version").Error; err != nil {
					t.Errorf("the newer version's migration: %v", err)
				}
			}); err != nil {
				t.Fatal(err)
			}
			err := s.Migrate()
			if !upgraded {
				t.Fatal("nothing ran between the check and the end of the migration")
			}
			if tc.refuse != errors.Is(err, ErrSchemaTooNew) || (!tc.refuse && err != nil) {
				t.Errorf("migrate = %v, want refused = %v", err, tc.refuse)
			}
			if got, err := s.GetSetting("schema.version"); err != nil || got != tc.newer {
				t.Errorf("schema.version = %q (%v), want %q kept", got, err, tc.newer)
			}
		})
	}
}

// The schema changes with a field added to a model, and nothing asked for its
// number. testdata/schema/current.txt is what SchemaVersion stands for.
func TestTheSchemaIsNumbered(t *testing.T) {
	if testdb.Postgres() {
		t.Skip("recorded for SQLite")
	}
	s := newTestStore(t)
	got := append([]string{fmt.Sprintf("schema %d", SchemaVersion)}, describeSchema(t, s)...)
	file := filepath.Join("testdata", "schema", "current.txt")
	if *updateSchema {
		if err := os.WriteFile(file, []byte(strings.Join(got, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Split(strings.TrimSpace(string(b)), "\n")
	if added, gone := missing(got, want), missing(want, got); len(added)+len(gone) > 0 {
		t.Errorf("the schema changed: added %v, gone %v.\n"+
			"Raise SchemaVersion if a release has the recorded one (and schemaOldestReader if older code cannot live with the change), then run\n"+
			"go test ./internal/store -run TestTheSchemaIsNumbered -update", added, gone)
	}
}
