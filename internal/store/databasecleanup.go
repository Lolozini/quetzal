package store

import (
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/lolozini/quetzal/internal/models"
)

// cleanupHeadStart is left to whoever deleted the server to drop its databases
// itself before the controller takes them up.
const cleanupHeadStart = time.Minute

// queueDatabaseCleanups replaces a server's database rows by what is owed to
// their hosts.
func queueDatabaseCleanups(tx *gorm.DB, serverID uint, slug string, now time.Time) error {
	var ds []models.ServerDatabase
	if err := tx.Where("server_id = ?", serverID).Order("id asc").Find(&ds).Error; err != nil {
		return err
	}
	for i := range ds {
		if err := tx.Create(&models.DatabaseCleanup{
			Slug: slug, HostID: ds[i].HostID,
			DatabaseName: ds[i].DatabaseName, Username: ds[i].Username, Remote: ds[i].Remote,
			NextAttempt: now.Add(cleanupHeadStart),
		}).Error; err != nil {
			return err
		}
		if err := tx.Delete(&models.ServerDatabase{}, ds[i].ID).Error; err != nil {
			return err
		}
	}
	return nil
}

// QueueDatabaseDrop replaces one database's row, and the records of its
// imports, by what is owed to its host, and returns that.
func (s *Store) QueueDatabaseDrop(id uint) (*models.DatabaseCleanup, error) {
	var c models.DatabaseCleanup
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var d models.ServerDatabase
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&d, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		var slugs []string
		if err := tx.Model(&models.Server{}).Where("id = ?", d.ServerID).Pluck("slug", &slugs).Error; err != nil {
			return err
		}
		c = models.DatabaseCleanup{
			HostID: d.HostID, DatabaseName: d.DatabaseName, Username: d.Username, Remote: d.Remote,
			NextAttempt: time.Now().Add(cleanupHeadStart),
		}
		if len(slugs) > 0 {
			c.Slug = slugs[0]
		}
		if err := tx.Create(&c).Error; err != nil {
			return err
		}
		if err := tx.Where("database_id = ? AND direction = ?", id, models.DirDatabaseImport).
			Delete(&models.Backup{}).Error; err != nil {
			return err
		}
		return tx.Delete(&models.ServerDatabase{}, id).Error
	})
	return &c, err
}

// DatabaseCleanupsOf returns the databases a server left to drop.
func (s *Store) DatabaseCleanupsOf(slug string) ([]models.DatabaseCleanup, error) {
	var cs []models.DatabaseCleanup
	err := s.db.Where("slug = ?", slug).Order("id asc").Find(&cs).Error
	return cs, err
}

// DueDatabaseCleanups returns the databases to try dropping now, on the hosts
// that are still registered.
func (s *Store) DueDatabaseCleanups(now time.Time) ([]models.DatabaseCleanup, error) {
	var cs []models.DatabaseCleanup
	err := s.db.Where("next_attempt <= ?", now).
		Where("host_id IN (?)", s.db.Model(&models.DatabaseHost{}).Select("id")).
		Order("id asc").Find(&cs).Error
	return cs, err
}

// FinishDatabaseCleanup forgets a database that was dropped.
func (s *Store) FinishDatabaseCleanup(id uint) error {
	return s.db.Delete(&models.DatabaseCleanup{}, id).Error
}

// PostponeDatabaseCleanup records a failed drop and when to try again.
func (s *Store) PostponeDatabaseCleanup(id uint, next time.Time, msg string) error {
	return s.db.Model(&models.DatabaseCleanup{}).Where("id = ?", id).Updates(map[string]any{
		"attempts": gorm.Expr("attempts + 1"), "next_attempt": next, "last_error": msg,
	}).Error
}
