package store

import (
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"

	"gorm.io/gorm"

	"github.com/lolozini/quetzal/internal/models"
)

const (
	// SchemaVersion numbers the schema this code writes. Raise it by one, once
	// per release, when a model's columns change or Migrate rewrites data
	// (TestTheSchemaIsNumbered notices the columns).
	SchemaVersion = 1

	// schemaOldestReader is the oldest SchemaVersion whose code still works on
	// this schema, so that a rollback to it starts. A column or a table that
	// older code merely does not know leaves it alone; raise it to SchemaVersion
	// when something older code reads was renamed, removed or given another
	// meaning.
	schemaOldestReader = 1
)

// settingSchema holds "<version> <oldest reader>" of the code that last
// migrated the database. A database older than the numbering has none.
const settingSchema = "schema.version"

// ErrSchemaTooNew is a database that a newer Quetzal migrated to a schema this
// one would misread.
var ErrSchemaTooNew = errors.New("the database was migrated by a newer version of Quetzal, which this one cannot run on: " +
	"run that version again, or restore the database backup taken before the upgrade")

// schemaOf returns the number of the database's schema and of the oldest one
// whose code can use it, both 0 for a database without a number.
func (s *Store) schemaOf() (version, oldestReader int, err error) {
	if !s.db.Migrator().HasTable(&models.Setting{}) {
		return 0, 0, nil
	}
	var row models.Setting
	if err := s.db.Where("key = ?", settingSchema).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, 0, nil
		}
		return 0, 0, fmt.Errorf("read the schema version: %w", err)
	}
	v, r, _ := strings.Cut(row.Value, " ")
	version, err = strconv.Atoi(v)
	if err == nil {
		oldestReader, err = strconv.Atoi(r)
	}
	if err != nil {
		return 0, 0, fmt.Errorf("read the schema version: %q is not one", row.Value)
	}
	return version, oldestReader, nil
}

// schemaIsNewer reports whether a newer version migrated the database, in which
// case this one must leave the schema as it is. It fails if this version
// cannot run on it.
func (s *Store) schemaIsNewer() (bool, error) {
	version, oldestReader, err := s.schemaOf()
	if err != nil {
		return false, err
	}
	if oldestReader > SchemaVersion {
		return false, fmt.Errorf("%w (schema %d, this version knows %d)", ErrSchemaTooNew, version, SchemaVersion)
	}
	if version > SchemaVersion {
		log.Printf("the database has schema %d and this version knows %d: running on it without migrating", version, SchemaVersion)
		return true, nil
	}
	return false, nil
}

// recordSchema numbers the schema once it is migrated.
func (s *Store) recordSchema() error {
	return s.SetSetting(settingSchema, fmt.Sprintf("%d %d", SchemaVersion, schemaOldestReader))
}
