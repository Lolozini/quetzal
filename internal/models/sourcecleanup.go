package models

import "time"

// SourceCleanup is the copy a transfer left on the cluster a server came from,
// to be deleted. It is written in the transaction that hands the server over to
// its new cluster, so that the server runs again without waiting for a cluster
// that may be gone, and the old copy is not forgotten: it stays there, stopped,
// until the controller has seen its namespace gone.
type SourceCleanup struct {
	ID        uint      `gorm:"primaryKey" json:"-"`
	CreatedAt time.Time `json:"since"`

	Slug      string `gorm:"size:64" json:"server"`
	Namespace string `gorm:"size:63;uniqueIndex:idx_source_cleanup" json:"namespace"`
	ClusterID uint   `gorm:"uniqueIndex:idx_source_cleanup" json:"clusterId"`

	// NamespaceUID is the namespace the snapshot was taken in, the only one to
	// delete. It is empty for a transfer that an earlier version began: any made
	// before StartedAt then is.
	NamespaceUID string    `json:"-"`
	StartedAt    time.Time `json:"-"`

	// Waiting is why the last try did not delete it, for the controller's log
	// and an administrator.
	Waiting string `json:"-"`
	// Announced is set once the wait was long enough to be told.
	Announced bool `json:"-"`
}
