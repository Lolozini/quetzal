package store

import (
	"errors"

	"github.com/lolozini/quetzal/internal/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const installLogKey = "log"

// SaveInstallLog replaces the kept log of l's server, its text sealed.
func (s *Store) SaveInstallLog(l *models.InstallLog) error {
	sealed, err := s.SealSecrets(map[string]string{installLogKey: l.Log})
	if err != nil {
		return err
	}
	l.LogEnc = sealed
	return s.db.Transaction(func(tx *gorm.DB) error {
		// A server deleted during the pass that read the log leaves none behind.
		if _, err := lockServer(tx, l.ServerID); err != nil {
			return err
		}
		return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "server_id"}}, UpdateAll: true}).Create(l).Error
	})
}

// GetInstallLog returns the kept log of a server's last install.
func (s *Store) GetInstallLog(serverID uint) (*models.InstallLog, error) {
	var l models.InstallLog
	if err := s.db.First(&l, "server_id = ?", serverID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	text, err := s.OpenSecrets(l.LogEnc)
	if err != nil {
		return nil, err
	}
	l.Log = text[installLogKey]
	return &l, nil
}

// InstallLogRun says which run the kept log of a server is of, "" for none.
func (s *Store) InstallLogRun(serverID uint) (string, error) {
	var runs []string
	err := s.db.Model(&models.InstallLog{}).Where("server_id = ?", serverID).Pluck("run_id", &runs).Error
	if err != nil || len(runs) == 0 {
		return "", err
	}
	return runs[0], nil
}
