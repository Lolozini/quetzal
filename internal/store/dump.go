package store

import (
	"errors"
	"fmt"
	"io"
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
// pg_dump has already written the copy at from, in a place of the pod's own,
// and it is only filed here. Either way a copy has its final name once it is
// whole, so one cut short is never taken for a backup, nor counted as one of
// those kept.
//
// Each run writes to a file of its own until then. They used to share one, and
// of two runs at once -- one made by hand while the night's is under way -- the
// first to end gave a name to the file the other was still writing.
func DumpPanel(driver Driver, dsn, from, dir, name string, keep int, now time.Time) (string, error) {
	if keep < 1 {
		return "", fmt.Errorf("keep %d: at least one copy has to be kept", keep)
	}
	ext := ".dump"
	if driver == DriverSQLite {
		ext = ".db"
		// Opening it would create it, and an empty copy would push out the real ones.
		if _, err := os.Stat(sqlitePath(dsn)); err != nil {
			return "", fmt.Errorf("the panel's database: %w", err)
		}
	}
	removeStalePartials(dir, name, now)
	// Private from the start, and nobody else's: CreateTemp makes it 0600.
	f, err := os.CreateTemp(dir, "."+name+".*"+partialSuffix)
	if err != nil {
		return "", err
	}
	partial := f.Name()
	to := filepath.Join(dir, name+"-"+now.UTC().Format("20060102T150405Z")+ext)
	err = func() error {
		if driver == DriverSQLite {
			// SQLite accepts an empty file to write to.
			if err := f.Close(); err != nil {
				return err
			}
			if err := dumpSQLite(dsn, partial); err != nil {
				return err
			}
		} else if err := copyInto(f, from); err != nil {
			return fmt.Errorf("the copy pg_dump made: %w", err)
		}
		if err := settle(partial); err != nil {
			return fmt.Errorf("the copy of the database: %w", err)
		}
		return os.Rename(partial, to)
	}()
	if err != nil {
		// Not left to fill the volume: the next run would fail for it.
		_ = os.Remove(partial)
		return "", err
	}
	syncDir(dir)
	return to, pruneDumps(dir, name, keep)
}

const partialSuffix = ".partial"

// stalePartial is how old a run's unfinished file is before another run
// deletes it: no run lasts that long (the chart gives its Job an hour), so it
// is what one that was killed left.
const stalePartial = 2 * time.Hour

// removeStalePartials deletes what runs of that name that were cut short left
// behind. One still being written is left alone.
func removeStalePartials(dir, name string, now time.Time) {
	left, _ := filepath.Glob(filepath.Join(dir, "."+name+".*"+partialSuffix))
	for _, p := range left {
		info, err := os.Lstat(p)
		if err != nil || !info.Mode().IsRegular() || now.Sub(info.ModTime()) < stalePartial {
			continue
		}
		if err := os.Remove(p); err == nil {
			log.Printf("deleted %s, which a run cut short had left", filepath.Base(p))
		}
	}
}

// copyInto writes the file at from into f, and closes f.
func copyInto(f *os.File, from string) error {
	defer f.Close()
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	if _, err := io.Copy(f, src); err != nil {
		return err
	}
	return f.Close()
}

// syncDir has a new name on disk too. Not every filesystem can; the copy is
// whole either way.
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

func sqlitePath(dsn string) string {
	path, _, _ := strings.Cut(strings.TrimPrefix(dsn, "file:"), "?")
	return path
}

// dumpSQLite copies a SQLite database the panel is using into the empty file
// at to. A copy of the file would miss what its write-ahead log still holds;
// VACUUM INTO reads it all in one transaction, which holds back no writer.
func dumpSQLite(dsn, to string) error {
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
