package store

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// DumpPanel writes a copy of the panel's database in dir as
// <name>-<time>.db (SQLite) or .dump (PostgreSQL), then deletes the oldest
// copies of that name past keep. It returns the file's path.
//
// A PostgreSQL database takes its own client, which this image does not have:
// pg_dump has already written the copy at PartialDump, and it is only filed
// here. Either way a copy has its final name once it is whole, so one cut short
// is never taken for a backup, nor counted as one of those kept.
func DumpPanel(driver Driver, dsn, dir, name string, keep int, now time.Time) (string, error) {
	if keep < 1 {
		return "", fmt.Errorf("keep %d: at least one copy has to be kept", keep)
	}
	partial, ext := PartialDump(dir, name), ".dump"
	if driver == DriverSQLite {
		ext = ".db"
		if err := dumpSQLite(dsn, partial); err != nil {
			return "", err
		}
	}
	if err := settle(partial); err != nil {
		return "", fmt.Errorf("the copy of the database: %w", err)
	}
	to := filepath.Join(dir, name+"-"+now.UTC().Format("20060102T150405Z")+ext)
	if err := os.Rename(partial, to); err != nil {
		return "", err
	}
	return to, pruneDumps(dir, name, keep)
}

// PartialDump is where a copy of the database is written until it is whole.
func PartialDump(dir, name string) string { return filepath.Join(dir, "."+name+".partial") }

// dumpSQLite copies a SQLite database the panel is using. A copy of the file
// would miss what its write-ahead log still holds; VACUUM INTO reads it all
// in one transaction, which holds back no writer.
func dumpSQLite(dsn, to string) error {
	path, _, _ := strings.Cut(strings.TrimPrefix(dsn, "file:"), "?")
	// Opening it would create it, and an empty copy would push out the real ones.
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("the panel's database: %w", err)
	}
	if err := os.Remove(to); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// SQLite accepts an empty file to write to: made here, it is private from
	// the start.
	f, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	db, err := gorm.Open(sqlite.Open(withBusyTimeout(dsn)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	conn, err := db.DB()
	if err != nil {
		return err
	}
	defer conn.Close()
	return db.Exec("VACUUM INTO ?", to).Error
}

// settle makes a copy private and has it on disk before it gets its name.
func settle(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return err
	} else if info.Size() == 0 {
		return errors.New("it is empty")
	}
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	return f.Sync()
}

// pruneDumps deletes the oldest copies of that name past keep. Anything else in
// the directory, another panel's copies included, is left alone.
func pruneDumps(dir, name string, keep int) error {
	ours := regexp.MustCompile(`^` + regexp.QuoteMeta(name) + `-\d{8}T\d{6}Z\.(db|dump)$`)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var dumps []string
	for _, e := range entries {
		if e.Type().IsRegular() && ours.MatchString(e.Name()) {
			dumps = append(dumps, e.Name())
		}
	}
	slices.Sort(dumps) // by time, which is all that differs before the extension
	for len(dumps) > keep {
		if err := os.Remove(filepath.Join(dir, dumps[0])); err != nil {
			return fmt.Errorf("delete an old copy: %w", err)
		}
		log.Printf("deleted the old copy %s", dumps[0])
		dumps = dumps[1:]
	}
	return nil
}
