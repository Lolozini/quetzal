package models

import "time"

// ServerTombstone records that the panel deleted a server, and the namespace it
// lived in. Orphan collection reclaims only such a namespace: one whose server
// the database never deleted belongs to a server it does not know, such as one
// made after the backup a restored database came from, and is left for an
// administrator to judge. A count or a date could not tell them apart, since a
// restored database catches up with both as servers are made again.
//
// A managed database host leaves one too, without a slug. An administrator may
// give its namespace's name again: one made after RemovedAt is another host's.
type ServerTombstone struct {
	Namespace string `gorm:"primaryKey;size:63"`
	Slug      string `gorm:"size:64"`
	RemovedAt time.Time
}
