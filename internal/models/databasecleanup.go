package models

import "time"

// DatabaseCleanup is a database a deleted server left on its host, still to be
// dropped there. Deleting the server writes it in the same transaction that
// removes the ServerDatabase row, so what is owed to the host is neither lost
// when the host does not answer nor paid for a server that was not deleted.
type DatabaseCleanup struct {
	ID        uint `gorm:"primaryKey"`
	CreatedAt time.Time

	// Slug is the server's, for the logs: its row is gone.
	Slug   string `gorm:"size:64;index"`
	HostID uint   `gorm:"index"`

	DatabaseName string
	Username     string
	Remote       string

	// Attempts counts the drops that failed, and NextAttempt is when to try
	// again.
	Attempts    int
	NextAttempt time.Time
	LastError   string
}
