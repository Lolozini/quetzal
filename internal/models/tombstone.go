package models

import (
	"fmt"
	"time"
)

// ServerTombstone records that the panel deleted a server, and the namespace it
// lived in. Orphan collection reclaims only such a namespace: one whose server
// the database never deleted belongs to a server it does not know, such as one
// made after the backup a restored database came from, and is left for an
// administrator to judge. A count or a date could not tell them apart, since a
// restored database catches up with both as servers are made again.
//
// A managed database host leaves one too, whose slug says which host it was
// (DatabaseHostTombstone).
type ServerTombstone struct {
	Namespace string `gorm:"primaryKey;size:63"`
	Slug      string `gorm:"size:64"`
	RemovedAt time.Time
}

// DatabaseHostTombstone is what the deletion of a managed host leaves. An
// administrator chooses the namespace's name, and a restored database gives the
// same IDs again: neither is enough to say that the namespace there was this
// host's, which Owned tells.
func DatabaseHostTombstone(h *DatabaseHost, removed time.Time) ServerTombstone {
	return ServerTombstone{
		Namespace: h.ManagedNamespace(), RemovedAt: removed,
		Slug: fmt.Sprintf(hostTombstone, h.ID, h.CreatedAt.Unix()),
	}
}

const hostTombstone = "db-host-%d-%d"

// tombstoneSkew is how far apart the clocks of the panel and of the cluster may
// be.
const tombstoneSkew = 5 * time.Minute

// Owned reports whether a namespace labelled for a database host, and made at
// created, was the one of the host this tombstone stands for: that host's
// number, and made while it was there.
func (t *ServerTombstone) Owned(hostID string, created time.Time) bool {
	var id uint
	var made int64
	if _, err := fmt.Sscanf(t.Slug, hostTombstone, &id, &made); err != nil {
		return false
	}
	return hostID == fmt.Sprint(id) && !created.After(t.RemovedAt) &&
		!created.Before(time.Unix(made, 0).Add(-tombstoneSkew))
}
