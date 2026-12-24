package store

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/lolozini/quetzal/internal/models"
)

// MaxSSHKeysPerUser is how many SSH keys an account holds: far more than one
// per machine its owner works from, while the keys of everyone with access to a
// server's files go in one ConfigMap.
const MaxSSHKeysPerUser = 50

// ErrTooManySSHKeys is an account that holds MaxSSHKeysPerUser keys already.
var ErrTooManySSHKeys = errors.New("too many SSH keys on this account")

// AddSSHKey stores a user's SSH public key: ErrDuplicate when they already hold
// it, ErrTooManySSHKeys when they have no room for another. The account is
// locked, so that keys sent together are counted one after the other.
func (s *Store) AddSSHKey(k *models.SSHKey) error { return s.addSSHKey(k, nil) }

// AddSSHKeyFrom is AddSSHKey for the holder of a session, by its stored token:
// ErrCredentialsChanged once that session has ended. A password reset ends them
// all and deletes the account's keys, under the same lock, so none is added
// after it on the strength of a session from before.
func (s *Store) AddSSHKeyFrom(session string, k *models.SSHKey) error {
	return s.addSSHKey(k, func(tx *gorm.DB) error {
		var live int64
		if err := tx.Model(&models.Session{}).
			Where("token = ? AND user_id = ? AND expires_at > ?", session, k.UserID, time.Now()).Count(&live).Error; err != nil {
			return err
		}
		if live == 0 {
			return ErrCredentialsChanged
		}
		return nil
	})
}

func (s *Store) addSSHKey(k *models.SSHKey, allowed func(*gorm.DB) error) error {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if _, err := lockUser(tx, k.UserID); err != nil {
			return err
		}
		if allowed != nil {
			if err := allowed(tx); err != nil {
				return err
			}
		}
		var held int64
		if err := tx.Model(&models.SSHKey{}).Where("user_id = ?", k.UserID).Count(&held).Error; err != nil {
			return err
		}
		if held >= MaxSSHKeysPerUser {
			return ErrTooManySSHKeys
		}
		return tx.Create(k).Error
	})
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return ErrDuplicate
	}
	return err
}

// SSHKeyByFingerprint returns the user's key with that fingerprint.
func (s *Store) SSHKeyByFingerprint(userID uint, fingerprint string) (*models.SSHKey, error) {
	var k models.SSHKey
	err := s.db.Where("user_id = ? AND fingerprint = ?", userID, fingerprint).First(&k).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &k, err
}

// dedupSSHKeys keeps one row per key a user registered more than once, the
// oldest, before autoMigrate adds the index that forbids it again: with two
// rows for one key, deleting either left the key working through the other.
func (s *Store) dedupSSHKeys() error {
	m := s.db.Migrator()
	if !m.HasTable(&models.SSHKey{}) || m.HasIndex(&models.SSHKey{}, models.SSHKeyUniqueIndex) {
		return nil
	}
	return s.db.Exec("DELETE FROM ssh_keys WHERE id NOT IN (SELECT MIN(id) FROM ssh_keys GROUP BY user_id, fingerprint)").Error
}

// ListSSHKeysForUser returns a user's keys.
func (s *Store) ListSSHKeysForUser(userID uint) ([]models.SSHKey, error) {
	var ks []models.SSHKey
	err := s.db.Where("user_id = ?", userID).Order("id asc").Find(&ks).Error
	return ks, err
}

// GetSSHKey returns a key by ID.
func (s *Store) GetSSHKey(id uint) (*models.SSHKey, error) {
	var k models.SSHKey
	if err := s.db.First(&k, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &k, nil
}

// DeleteSSHKey removes a key.
func (s *Store) DeleteSSHKey(id uint) error {
	return s.db.Delete(&models.SSHKey{}, id).Error
}

// ListAuthorizedSSHKeys returns the SSH keys allowed to access a server's files
// over SFTP: the owner's, all admins', and any subuser granted the files
// permission. Used by the controller to build the authorized_keys file.
func (s *Store) ListAuthorizedSSHKeys(serverID uint) ([]models.SSHKey, error) {
	srv, err := s.GetServer(serverID)
	if err != nil {
		return nil, err
	}
	userIDs := map[uint]bool{srv.OwnerID: true}

	// Everyone who administers servers, not only superadmins. A scoped admin
	// holding "servers" browses and edits these files through the panel, so
	// leaving their key out made SFTP fail for them with no explanation while
	// the same access over HTTP worked.
	admins, err := s.UsersWithAdminPerm(models.AdminPermServers)
	if err != nil {
		return nil, err
	}
	for _, id := range admins {
		userIDs[id] = true
	}

	accesses, err := s.ListAccessForServer(serverID)
	if err != nil {
		return nil, err
	}
	for i := range accesses {
		if accesses[i].Has(models.PermFiles) {
			userIDs[accesses[i].UserID] = true
		}
	}

	ids := make([]uint, 0, len(userIDs))
	for id := range userIDs {
		ids = append(ids, id)
	}
	// Restrict to accounts that still exist. The owner id is taken from the
	// server row, which outlives the account it points at, so a key belonging to
	// a deleted user must not find its way back into authorized_keys.
	var users []models.User
	if err := s.db.Where("id IN ?", ids).Find(&users).Error; err != nil {
		return nil, err
	}
	// An account that owes a second factor and has not enrolled one has no way
	// in over HTTP (the API answers 403 to all but enrolment), and a key is a
	// first factor with nothing after it: the policy stopped the panel and left
	// SFTP open. A key comes back with the enrolment, on the controller's next
	// pass.
	policy, err := s.Require2FAPolicy()
	if err != nil {
		return nil, err
	}
	allowed := make([]uint, 0, len(users))
	for i := range users {
		u := &users[i]
		s.resolveAdminPerms(u)
		if !u.TOTPEnabled && Require2FACovers(policy, u) {
			continue
		}
		allowed = append(allowed, u.ID)
	}
	if len(allowed) == 0 {
		return nil, nil
	}
	var keys []models.SSHKey
	if err := s.db.Where("user_id IN ?", allowed).Order("id asc").Find(&keys).Error; err != nil {
		return nil, err
	}
	return keys, nil
}

// Require2FAPolicy reads the panel-wide second-factor policy; anything but a
// known value is off. A policy that cannot be read is an error, not an absent
// one.
func (s *Store) Require2FAPolicy() (string, error) {
	v, err := s.GetSetting(SettingRequire2FA)
	if err != nil {
		return "", fmt.Errorf("read the two-factor policy: %w", err)
	}
	switch strings.TrimSpace(v) {
	case Require2FAAdmins:
		return Require2FAAdmins, nil
	case Require2FAAll:
		return Require2FAAll, nil
	}
	return Require2FAOff, nil
}

// Require2FACovers reports whether a two-factor policy applies to u. u's admin
// permissions must be resolved (GetUser and ListUsers do).
func Require2FACovers(policy string, u *models.User) bool {
	switch policy {
	case Require2FAAll:
		return true
	case Require2FAAdmins:
		return u.IsAnyAdmin()
	}
	return false
}

// UpdateServerSFTP persists a server's SFTP configuration.
func (s *Store) UpdateServerSFTP(id uint, cfg models.SFTPConfig) error {
	return s.db.Model(&models.Server{ID: id}).Select("sftp").
		Updates(models.Server{SFTP: cfg}).Error
}

// SetServerImagePins persists the digests a server's game pod runs at
// (models.Server.ImagePins).
func (s *Store) SetServerImagePins(id uint, pins map[string]string) error {
	return s.db.Model(&models.Server{ID: id}).Select("image_pins").
		Updates(models.Server{ImagePins: pins}).Error
}

// UpdateServerReaches persists the servers a server may reach (models.Server.Reaches).
func (s *Store) UpdateServerReaches(id uint, slugs []string) error {
	return s.db.Model(&models.Server{ID: id}).Select("reaches").
		Updates(models.Server{Reaches: slugs}).Error
}

// UpdateServerEULA persists a server's Minecraft EULA acceptance. The column is
// selected explicitly so a false value is written (GORM skips zero-value struct
// fields otherwise).
func (s *Store) UpdateServerEULA(id uint, accepted bool) error {
	return s.db.Model(&models.Server{ID: id}).Select("eula_accepted").
		Updates(models.Server{EULAAccepted: accepted}).Error
}
