package store

import (
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/lolozini/quetzal/internal/models"
)

// ServersReaching returns the servers given to reach the one named slug
// (models.Server.Reaches).
func (s *Store) ServersReaching(slug string) ([]models.Server, error) {
	var some []models.Server
	// The list is stored as JSON: this narrows it down, the loop decides.
	if err := s.db.Where("reaches LIKE ?", `%"`+slug+`"%`).Find(&some).Error; err != nil {
		return nil, err
	}
	return slices.DeleteFunc(some, func(srv models.Server) bool { return !slices.Contains(srv.Reaches, slug) }), nil
}

// StopReaching takes slug off the servers that server id reaches.
func (s *Store) StopReaching(id uint, slug string) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		var srv models.Server
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&srv, id).Error; err != nil {
			return err
		}
		left := slices.DeleteFunc(slices.Clone(srv.Reaches), func(r string) bool { return r == slug })
		return tx.Model(&models.Server{ID: id}).Select("reaches").Updates(models.Server{Reaches: left}).Error
	})
}
