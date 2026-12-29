package store

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/lolozini/quetzal/internal/models"
)

// ---- database hosts (admin-managed registry) ----

// ListDatabaseHosts returns all registered hosts.
func (s *Store) ListDatabaseHosts() ([]models.DatabaseHost, error) {
	var hs []models.DatabaseHost
	err := s.db.Order("id asc").Find(&hs).Error
	return hs, err
}

// GetDatabaseHost returns a host by ID, or ErrNotFound.
func (s *Store) GetDatabaseHost(id uint) (*models.DatabaseHost, error) {
	var h models.DatabaseHost
	if err := s.db.First(&h, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &h, nil
}

// CreateDatabaseHost stores a host, sealing the admin password.
func (s *Store) CreateDatabaseHost(h *models.DatabaseHost, adminPassword string) error {
	enc, err := s.sealValue(adminPassword)
	if err != nil {
		return err
	}
	h.AdminPasswordEnc = enc
	if h.Kind != models.DBHostManaged {
		return s.db.Create(h).Error
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := lockManagedDatabaseNamespaces(tx); err != nil {
			return err
		}
		// The generated ID determines the default namespace. Inserting and
		// checking in the same transaction rolls back conflicting defaults too.
		if err := tx.Create(h).Error; err != nil {
			return err
		}
		return checkManagedDatabaseNamespace(tx, h)
	})
}

// UpdateDatabaseHost updates mutable fields. A non-nil adminPassword replaces the
// stored secret; nil keeps it.
func (s *Store) UpdateDatabaseHost(h *models.DatabaseHost, adminPassword *string) error {
	if adminPassword != nil {
		enc, err := s.sealValue(*adminPassword)
		if err != nil {
			return err
		}
		h.AdminPasswordEnc = enc
	}
	if h.Kind != models.DBHostManaged {
		return s.db.Save(h).Error
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := lockManagedDatabaseNamespaces(tx); err != nil {
			return err
		}
		if err := checkManagedDatabaseNamespace(tx, h); err != nil {
			return err
		}
		return tx.Save(h).Error
	})
}

// ErrDatabaseHostNamespaceInUse refuses two hosts that would reconcile or
// garbage-collect the same namespace, including derived defaults.
var ErrDatabaseHostNamespaceInUse = errors.New("managed database namespace is already assigned to another host")

func lockManagedDatabaseNamespaces(tx *gorm.DB) error {
	if tx.Dialector.Name() != "postgres" {
		return nil // SQLite write transactions already exclude each other.
	}
	const managedNamespaceLock = 0x5155444e // "QUDN", distinct from node ports.
	return tx.Exec("SELECT pg_advisory_xact_lock(?)", managedNamespaceLock).Error
}

func checkManagedDatabaseNamespace(tx *gorm.DB, host *models.DatabaseHost) error {
	var hosts []models.DatabaseHost
	if err := tx.Select("id", "namespace").Where("kind = ? AND id <> ?", models.DBHostManaged, host.ID).Find(&hosts).Error; err != nil {
		return err
	}
	namespace := host.ManagedNamespace()
	for i := range hosts {
		if hosts[i].ManagedNamespace() == namespace {
			return ErrDatabaseHostNamespaceInUse
		}
	}
	return nil
}

// SetDatabaseHostStatus records the result of a connectivity probe.
func (s *Store) SetDatabaseHostStatus(id uint, reachable bool, msg string) error {
	now := time.Now()
	return s.db.Model(&models.DatabaseHost{ID: id}).
		Select("reachable", "status_message", "last_checked_at").
		Updates(models.DatabaseHost{Reachable: reachable, StatusMessage: msg, LastCheckedAt: &now}).Error
}

// ErrDatabaseHostInUse refuses to remove a host that holds servers' databases.
var ErrDatabaseHostInUse = errors.New("the database host still has databases")

// DeleteDatabaseHost removes a host row, and with it the databases of deleted
// servers still to be dropped there: nothing can reach them any more. The
// namespace of a managed one is then the panel's to collect
// (models.ServerTombstone). One that still has a server's database is kept
// (ErrDatabaseHostInUse): the row is locked, as CreateServerDatabase does, so
// that none is added meanwhile.
func (s *Store) DeleteDatabaseHost(id uint) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		var h models.DatabaseHost
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "created_at", "kind", "namespace").First(&h, id).Error; err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		} else if h.Kind == models.DBHostManaged {
			gone := models.DatabaseHostTombstone(&h, time.Now())
			if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&gone).Error; err != nil {
				return err
			}
		}
		var left int64
		if err := tx.Model(&models.ServerDatabase{}).Where("host_id = ?", id).Count(&left).Error; err != nil {
			return err
		}
		if left > 0 {
			return ErrDatabaseHostInUse
		}
		if err := tx.Where("host_id = ?", id).Delete(&models.DatabaseCleanup{}).Error; err != nil {
			return err
		}
		return tx.Delete(&models.DatabaseHost{}, id).Error
	})
}

// DatabaseHostTombstones returns what the managed hosts the panel deleted left,
// by namespace.
func (s *Store) DatabaseHostTombstones() (map[string]models.ServerTombstone, error) {
	var rows []models.ServerTombstone
	if err := s.db.Find(&rows).Error; err != nil {
		return nil, err
	}
	out := map[string]models.ServerTombstone{}
	for _, t := range rows {
		if models.IsManagedDBNamespace(t.Namespace) {
			out[t.Namespace] = t
		}
	}
	return out, nil
}

// DatabaseHostAdminPassword returns the decrypted admin password for a host.
func (s *Store) DatabaseHostAdminPassword(h *models.DatabaseHost) (string, error) {
	return s.openValue(h.AdminPasswordEnc)
}

// CountDatabasesOnHost counts databases provisioned on a host (for quotas and to
// guard deletion).
func (s *Store) CountDatabasesOnHost(hostID uint) (int64, error) {
	var n int64
	err := s.db.Model(&models.ServerDatabase{}).Where("host_id = ?", hostID).Count(&n).Error
	return n, err
}

// ---- per-server databases ----

// ListServerDatabases returns a server's databases.
// ServerNamespacesUsingHost returns the namespaces of the servers holding a
// database on a host, deduplicated. It is what the managed database's ingress
// policy is built from: exactly the tenants that have a reason to reach it.
func (s *Store) ServerNamespacesUsingHost(hostID uint) ([]string, error) {
	var serverIDs []uint
	if err := s.db.Model(&models.ServerDatabase{}).
		Where("host_id = ?", hostID).Pluck("server_id", &serverIDs).Error; err != nil {
		return nil, err
	}
	if len(serverIDs) == 0 {
		return nil, nil
	}
	var namespaces []string
	if err := s.db.Model(&models.Server{}).
		Where("id IN ?", serverIDs).Pluck("namespace", &namespaces).Error; err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(namespaces))
	for _, ns := range namespaces {
		if ns == "" || seen[ns] {
			continue
		}
		seen[ns] = true
		out = append(out, ns)
	}
	sort.Strings(out) // stable order, so the policy does not churn between resyncs
	return out, nil
}

func (s *Store) ListServerDatabases(serverID uint) ([]models.ServerDatabase, error) {
	var ds []models.ServerDatabase
	err := s.db.Where("server_id = ?", serverID).Order("id asc").Find(&ds).Error
	return ds, err
}

// GetServerDatabase returns one database by ID, or ErrNotFound.
func (s *Store) GetServerDatabase(id uint) (*models.ServerDatabase, error) {
	var d models.ServerDatabase
	if err := s.db.First(&d, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &d, nil
}

// ErrDatabaseHostFull means a host has no unreserved database capacity.
var ErrDatabaseHostFull = errors.New("database host is at capacity")

// ErrTooManyDatabases means the server already has MaxDatabasesPerServer
// databases.
var ErrTooManyDatabases = fmt.Errorf("a server can have at most %d databases", models.MaxDatabasesPerServer)

// DatabaseSlotsUsed counts what takes room on a host: its databases, and those
// deleted from the panel that it still has to drop.
func (s *Store) DatabaseSlotsUsed(hostID uint) (int64, error) { return databaseSlotsUsed(s.db, hostID) }

func databaseSlotsUsed(tx *gorm.DB, hostID uint) (int64, error) {
	var live, left int64
	if err := tx.Model(&models.ServerDatabase{}).Where("host_id = ?", hostID).Count(&live).Error; err != nil {
		return 0, err
	}
	err := tx.Model(&models.DatabaseCleanup{}).Where("host_id = ?", hostID).Count(&left).Error
	return live + left, err
}

// serverDatabasesUsed counts a server's databases the same way. What a former
// server of the same name left is not its own. It locks the server's row, which
// serializes the count across API replicas.
func serverDatabasesUsed(tx *gorm.DB, serverID uint) (int64, error) {
	var srv []models.Server
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", serverID).Find(&srv).Error; err != nil {
		return 0, err
	}
	var live, left int64
	if err := tx.Model(&models.ServerDatabase{}).Where("server_id = ?", serverID).Count(&live).Error; err != nil {
		return 0, err
	}
	if len(srv) == 1 {
		if err := tx.Model(&models.DatabaseCleanup{}).
			Where("slug = ? AND created_at >= ?", srv[0].Slug, srv[0].CreatedAt).Count(&left).Error; err != nil {
			return 0, err
		}
	}
	return live + left, nil
}

// CreateServerDatabase reserves a host slot and stores the sealed credentials
// before remote provisioning. The host row serializes capacity decisions across
// API replicas; SQLite already serializes write transactions.
func (s *Store) CreateServerDatabase(d *models.ServerDatabase, password string) error {
	enc, err := s.sealValue(password)
	if err != nil {
		return err
	}
	d.PasswordEnc = enc
	return s.db.Transaction(func(tx *gorm.DB) error {
		used, err := serverDatabasesUsed(tx, d.ServerID)
		if err != nil {
			return err
		}
		if used >= models.MaxDatabasesPerServer {
			return ErrTooManyDatabases
		}
		var host models.DatabaseHost
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&host, d.HostID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if host.MaxDatabases > 0 {
			count, err := databaseSlotsUsed(tx, host.ID)
			if err != nil {
				return err
			}
			if count >= int64(host.MaxDatabases) {
				return ErrDatabaseHostFull
			}
		}
		return tx.Create(d).Error
	})
}

// ErrDatabaseRotationRemote distinguishes remote failures from persistence
// failures. Compensation failures remain explicit in the returned error.
var ErrDatabaseRotationRemote = errors.New("could not rotate database password")

// ErrDatabaseRotationActive means another rotation of the same password is
// under way.
var ErrDatabaseRotationActive = errors.New("this database's password is already being changed")

// rotationClaim is how long a rotation keeps the others out: the time its two
// calls to the host may take, and some. One that died leaves it to run out.
const rotationClaim = time.Minute

// RotateServerDatabasePassword changes the password on the host, then stores
// it. No transaction is open while the host is asked: under SQLite it would
// keep every other write of the panel waiting. A claim on the row keeps a
// second rotation out instead, across replicas; it is written first, so a
// database that takes no writes leaves the remote account as it was. When the
// host fails, or the new password cannot be stored, the old one is put back;
// rotate must permit that even after the original request is canceled.
func (s *Store) RotateServerDatabasePassword(id uint, password string, rotate func(*models.ServerDatabase, string) error) error {
	enc, err := s.sealValue(password)
	if err != nil {
		return err
	}
	now := time.Now()
	claim := now.Add(rotationClaim).UnixNano()
	res := s.db.Model(&models.ServerDatabase{}).
		Where("id = ? AND rotating_until <= ?", id, now.UnixNano()).Update("rotating_until", claim)
	if res.Error != nil {
		return res.Error
	}
	current, err := s.GetServerDatabase(id)
	if err != nil {
		return err
	}
	if res.RowsAffected == 0 {
		return ErrDatabaseRotationActive
	}
	// Whatever is written next is written only while the claim is this one's.
	held := func() *gorm.DB {
		return s.db.Model(&models.ServerDatabase{}).Where("id = ? AND rotating_until = ?", id, claim)
	}
	oldPassword, err := s.ServerDatabasePassword(current)
	if err != nil {
		held().Update("rotating_until", 0)
		return err
	}
	if err := rotate(current, password); err != nil {
		restoreErr := rotate(current, oldPassword)
		held().Update("rotating_until", 0)
		if restoreErr != nil {
			return fmt.Errorf("%w: %v; restoring the previous password failed: %v; remote credentials require reconciliation", ErrDatabaseRotationRemote, err, restoreErr)
		}
		return fmt.Errorf("%w: %w", ErrDatabaseRotationRemote, err)
	}
	res = held().Updates(map[string]any{"password_enc": enc, "rotating_until": 0})
	if res.Error == nil && res.RowsAffected == 1 {
		return nil
	}
	failure := res.Error
	if failure == nil {
		failure = errors.New("the database was deleted, or its password changed again, meanwhile")
	}
	// The write may have gone through and its answer been lost: what the row
	// says decides which password the host should have.
	stored, err := s.GetServerDatabase(id)
	switch {
	case errors.Is(err, ErrNotFound):
		return ErrNotFound
	case err != nil:
		return fmt.Errorf("password rotation outcome is uncertain; remote credentials require reconciliation: %w", failure)
	case stored.PasswordEnc == enc:
		return nil
	case stored.RotatingUntil != claim:
		return fmt.Errorf("password rotation overtaken by another: %w", failure)
	}
	if err := rotate(current, oldPassword); err != nil {
		// What the host answered is in there: a remote failure, as above.
		return fmt.Errorf("%w: store the new password: %w; restoring the previous one failed: %v; remote credentials require reconciliation", ErrDatabaseRotationRemote, failure, err)
	}
	held().Update("rotating_until", 0)
	return fmt.Errorf("store the new password: %w", failure)
}

// DeleteServerDatabase removes a database row.
func (s *Store) DeleteServerDatabase(id uint) error {
	return s.db.Delete(&models.ServerDatabase{}, id).Error
}

// ServerDatabasePassword returns the decrypted user password.
func (s *Store) ServerDatabasePassword(d *models.ServerDatabase) (string, error) {
	return s.openValue(d.PasswordEnc)
}
