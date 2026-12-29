package store

import (
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/lolozini/quetzal/internal/models"
)

// EnsureLocalCluster makes sure a row exists for the control plane's own
// cluster and adopts any legacy servers (ClusterID 0) onto it. It is idempotent
// and safe to call from both the apiserver and controller at startup.
func (s *Store) EnsureLocalCluster() (*models.Cluster, error) {
	var c models.Cluster
	err := s.db.Where("in_cluster = ?", true).First(&c).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		c = models.Cluster{Slug: "local", Name: "local (in-cluster)", InCluster: true, Reachable: true}
		if err := s.db.Create(&c).Error; err != nil {
			// Another process (apiserver vs controller) may have created it
			// concurrently and won the unique-slug race; re-read instead of failing.
			if e2 := s.db.Where("in_cluster = ?", true).First(&c).Error; e2 != nil {
				return nil, err
			}
		}
	case err != nil:
		return nil, err
	}
	// Adopt pre-multi-cluster servers onto the local cluster so every server has
	// a concrete cluster (grouping by ClusterID then maps 1:1 to a cluster).
	if err := s.db.Model(&models.Server{}).Where("cluster_id = ? OR cluster_id IS NULL", 0).
		Update("cluster_id", c.ID).Error; err != nil {
		return nil, err
	}
	return &c, nil
}

// ListClusters returns all registered clusters.
func (s *Store) ListClusters() ([]models.Cluster, error) {
	var cs []models.Cluster
	if err := s.db.Order("id asc").Find(&cs).Error; err != nil {
		return nil, err
	}
	return cs, nil
}

// GetCluster returns a cluster by ID.
func (s *Store) GetCluster(id uint) (*models.Cluster, error) {
	var c models.Cluster
	if err := s.db.First(&c, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &c, nil
}

// GetClusterBySlug returns a cluster by slug.
func (s *Store) GetClusterBySlug(slug string) (*models.Cluster, error) {
	var c models.Cluster
	if err := s.db.Where("slug = ?", slug).First(&c).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &c, nil
}

// CreateCluster stores a remote cluster, encrypting its kubeconfig.
func (s *Store) CreateCluster(c *models.Cluster, kubeconfig string) error {
	enc, err := s.sealValue(kubeconfig)
	if err != nil {
		return err
	}
	c.KubeconfigEnc = enc
	return s.db.Create(c).Error
}

// UpdateCluster persists a cluster's name and, when a non-empty kubeconfig is
// given, re-encrypts and replaces its credentials. A non-nil defaultStorageClass
// sets it (empty string = the cluster's own default); nil leaves it unchanged.
func (s *Store) UpdateCluster(id uint, name, kubeconfig string, defaultStorageClass, endpointHost *string) error {
	fields := map[string]any{"name": name}
	if kubeconfig != "" {
		enc, err := s.sealValue(kubeconfig)
		if err != nil {
			return err
		}
		fields["kubeconfig_enc"] = enc
		fields["network_policies"] = "" // it may be another cluster
	}
	if defaultStorageClass != nil {
		fields["default_storage_class"] = strings.TrimSpace(*defaultStorageClass)
	}
	if endpointHost != nil {
		fields["endpoint_host"] = strings.TrimSpace(*endpointHost)
	}
	return s.db.Model(&models.Cluster{}).Where("id = ?", id).Updates(fields).Error
}

// SetClusterStatus records a connectivity probe result.
func (s *Store) SetClusterStatus(id uint, reachable bool, version string, nodes int, msg string) error {
	now := time.Now()
	return s.db.Model(&models.Cluster{}).Where("id = ?", id).
		Updates(map[string]any{
			"reachable": reachable, "version": version, "node_count": nodes,
			"status_message": msg, "last_checked_at": now,
		}).Error
}

// SetClusterPolicies records whether a cluster applies NetworkPolicies, as found
// with the credentials c holds: nothing is written when they were replaced
// since, for they may lead to another cluster.
func (s *Store) SetClusterPolicies(c *models.Cluster, p models.PolicyEnforcement) error {
	return s.db.Model(&models.Cluster{}).
		Where("id = ? AND COALESCE(kubeconfig_enc, '') = ?", c.ID, c.KubeconfigEnc).
		Update("network_policies", p).Error
}

// ClusterKubeconfig returns the decrypted kubeconfig for a cluster ("" for an
// in-cluster cluster).
func (s *Store) ClusterKubeconfig(c *models.Cluster) (string, error) {
	return s.openValue(c.KubeconfigEnc)
}

// Why a cluster is not deleted, or nothing is put on it.
var (
	ErrClusterHasServers = errors.New("cluster still has servers")
	ErrClusterInTransfer = errors.New("cluster is involved in a server transfer")
	ErrClusterGone       = errors.New("cluster is no longer registered")
)

// holdCluster keeps a cluster registered until the transaction ends, for a
// server to be put on it.
func holdCluster(tx *gorm.DB, id uint) error {
	var c []models.Cluster
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ?", id).Find(&c).Error; err != nil {
		return err
	}
	if len(c) == 0 {
		return ErrClusterGone
	}
	return nil
}

// DeleteCluster removes a cluster row, unless a server is on it or a transfer
// uses it (callers must ensure it is not the local cluster). A transfer
// references both its clusters while it runs, and one of them counts no server
// of it: without that one it could neither finish nor be cancelled. The copies
// that transfers left there go unattended with it: a cluster that is gone for
// good must not hold the panel.
func (s *Store) DeleteCluster(id uint) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := holdCluster(tx, id); err != nil {
			return err
		}
		in := &Store{db: tx}
		if n, err := in.CountServersByCluster(id); err != nil {
			return err
		} else if n > 0 {
			return ErrClusterHasServers
		}
		transferring, err := in.ListServersWithTransfer()
		if err != nil {
			return err
		}
		for i := range transferring {
			if t := transferring[i].Transfer; t != nil && (t.SourceCluster == id || t.TargetCluster == id) {
				return ErrClusterInTransfer
			}
		}
		if err := tx.Where("cluster_id = ?", id).Delete(&models.SourceCleanup{}).Error; err != nil {
			return err
		}
		return tx.Delete(&models.Cluster{}, id).Error
	})
}

// CountServersByCluster returns how many servers target a cluster.
func (s *Store) CountServersByCluster(id uint) (int64, error) {
	var n int64
	err := s.db.Model(&models.Server{}).Where("cluster_id = ?", id).Count(&n).Error
	return n, err
}
