package dbprovision

import (
	"context"
	"log"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// CleanupStore is what the cleaner reads and writes.
type CleanupStore interface {
	DueDatabaseCleanups(now time.Time) ([]models.DatabaseCleanup, error)
	GetDatabaseHost(id uint) (*models.DatabaseHost, error)
	DatabaseHostAdminPassword(h *models.DatabaseHost) (string, error)
	FinishDatabaseCleanup(id uint) error
	PostponeDatabaseCleanup(id uint, next time.Time, msg string) error
}

// Cleaner drops the databases deleted servers left on their hosts, and keeps
// trying while a host does not answer.
type Cleaner struct {
	Store CleanupStore
	// Deprovision is Deprovision, replaced in tests.
	Deprovision func(ctx context.Context, c Conn, dbName, user, remote string) error
	Now         func() time.Time
	// Timeout bounds one database's drop.
	Timeout time.Duration
}

// NewCleaner returns a Cleaner with the real Deprovision.
func NewCleaner(st CleanupStore) *Cleaner {
	return &Cleaner{Store: st, Deprovision: Deprovision, Now: time.Now, Timeout: 15 * time.Second}
}

// Run drops what is due every interval until ctx ends.
func (c *Cleaner) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		c.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick tries the databases that are due.
func (c *Cleaner) Tick(ctx context.Context) {
	due, err := c.Store.DueDatabaseCleanups(c.Now())
	if err != nil {
		log.Printf("list databases to drop: %v", err)
		return
	}
	c.Drop(ctx, due)
}

// Drop drops these databases, forgets those that are gone and postpones the
// others. A host that fails one is not asked for the rest: it would cost a
// timeout each.
func (c *Cleaner) Drop(ctx context.Context, cleanups []models.DatabaseCleanup) {
	failed := map[uint]bool{}
	for i := range cleanups {
		d := &cleanups[i]
		if failed[d.HostID] {
			continue
		}
		err := c.drop(ctx, d)
		if ctx.Err() != nil {
			return // interrupted: that says nothing about the host
		}
		if err == nil {
			err = c.Store.FinishDatabaseCleanup(d.ID)
		}
		if err == nil {
			continue
		}
		failed[d.HostID] = true
		wait := retryAfter(d.Attempts)
		log.Printf("drop database %s of deleted server %s: %v; next try in %s", d.DatabaseName, d.Slug, err, wait)
		if err := c.Store.PostponeDatabaseCleanup(d.ID, c.Now().Add(wait), err.Error()); err != nil {
			log.Printf("postpone dropping database %s: %v", d.DatabaseName, err)
		}
	}
}

func (c *Cleaner) drop(ctx context.Context, d *models.DatabaseCleanup) error {
	h, err := c.Store.GetDatabaseHost(d.HostID)
	if err != nil {
		return err
	}
	pw, err := c.Store.DatabaseHostAdminPassword(h)
	if err != nil {
		return err
	}
	dctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	return c.Deprovision(dctx, HostConn(h, pw), d.DatabaseName, d.Username, d.Remote)
}

// retryAfter doubles from a minute up to an hour.
func retryAfter(attempts int) time.Duration {
	if attempts >= 6 {
		return time.Hour
	}
	return time.Minute << max(attempts, 0)
}
