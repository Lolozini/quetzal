package store

import (
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/lolozini/quetzal/internal/models"
)

// Caller is who a request comes from: the account, and the session or the API
// key it came with, by the hash that is stored.
type Caller struct {
	UserID  uint
	Session string
	APIKey  string
}

// live reports whether what the caller came with still stands for the account.
func (c Caller) live(tx *gorm.DB) (bool, error) {
	var n int64
	var err error
	switch {
	case c.Session != "":
		err = tx.Model(&models.Session{}).
			Where("token = ? AND user_id = ? AND expires_at > ?", c.Session, c.UserID, time.Now()).Count(&n).Error
	case c.APIKey != "":
		err = tx.Model(&models.APIKey{}).Where("hash = ? AND user_id = ?", c.APIKey, c.UserID).Count(&n).Error
	}
	return n > 0, err
}

// HoldServer returns a server and keeps it as it is until the transaction ends.
func (s *Store) HoldServer(id uint) (*models.Server, error) {
	var srv models.Server
	if err := s.db.Clauses(clause.Locking{Strength: "UPDATE"}).First(&srv, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &srv, nil
}

// AsCaller runs change in one transaction, holding the caller's account and the
// others it names, so that what change reads of them is what it writes over: a
// right just withdrawn, or an account just given administrator standing, is seen
// by it, and one withdrawn or given afterwards waits for it. change does all its
// reading and writing through tx. It is not run, and ErrCredentialsChanged comes
// back, when the caller's session or key has ended.
func (s *Store) AsCaller(by Caller, others []uint, change func(tx *Store, caller *models.User) error) error {
	return s.db.Transaction(func(db *gorm.DB) error {
		// In the order of their ids, whoever is the caller: two requests about
		// each other's accounts wait for one another instead of deadlocking.
		var held []models.User
		if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").
			Where("id IN ?", append([]uint{by.UserID}, others...)).Order("id asc").Find(&held).Error; err != nil {
			return err
		}
		tx := &Store{db: db, key: s.key}
		caller, err := tx.GetUser(by.UserID)
		if errors.Is(err, ErrNotFound) {
			return ErrCredentialsChanged
		}
		if err != nil {
			return err
		}
		live, err := by.live(db)
		if err != nil {
			return err
		}
		if !live {
			return ErrCredentialsChanged
		}
		return change(tx, caller)
	})
}
