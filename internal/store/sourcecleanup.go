package store

import (
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/lolozini/quetzal/internal/models"
)

// ErrSourceCopyLeft refuses to move a server to a cluster that still has the
// copy an earlier transfer left there.
var ErrSourceCopyLeft = errors.New("the copy of this server that an earlier transfer left on that cluster is not deleted yet")

// ListSourceCleanups returns the copies left by finished transfers, the oldest
// first.
func (s *Store) ListSourceCleanups() ([]models.SourceCleanup, error) {
	var out []models.SourceCleanup
	err := s.db.Order("id").Find(&out).Error
	return out, err
}

// GetSourceCleanup returns one of them.
func (s *Store) GetSourceCleanup(id uint) (*models.SourceCleanup, error) {
	var c models.SourceCleanup
	if err := s.db.First(&c, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &c, nil
}

// NoteSourceCleanup records why a copy is still there, and whether that was told.
func (s *Store) NoteSourceCleanup(id uint, waiting string, announced bool) error {
	return s.db.Model(&models.SourceCleanup{}).Where("id = ?", id).
		Updates(map[string]any{"waiting": waiting, "announced": announced}).Error
}

// FinishSourceCleanup forgets a copy that is gone.
func (s *Store) FinishSourceCleanup(id uint) error {
	return s.db.Delete(&models.SourceCleanup{}, id).Error
}

// NoteTransferSource records the namespace a transfer copies, before its
// snapshot is taken.
func (s *Store) NoteTransferSource(id uint, uid string) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		srv, err := lockServer(tx, id)
		if err != nil {
			return err
		}
		t := srv.Transfer
		if t == nil || t.Cancelled || t.Phase != models.TransferBackingUp || t.BackupID != 0 {
			return ErrTransferChanged
		}
		t.SourceUID = uid
		return tx.Model(&models.Server{}).Where("id = ?", id).Select("transfer").
			Updates(models.Server{Transfer: t}).Error
	})
}

// leaveSourceCopy queues the deletion of the copy a finished transfer leaves.
func leaveSourceCopy(tx *gorm.DB, srv *models.Server, t *models.TransferState) error {
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "namespace"}, {Name: "cluster_id"}},
		UpdateAll: true,
	}).Create(&models.SourceCleanup{
		Slug: srv.Slug, Namespace: srv.Namespace, ClusterID: t.SourceCluster,
		NamespaceUID: t.SourceUID, StartedAt: t.StartedAt,
	}).Error
}
