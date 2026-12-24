package store

import (
	crand "crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/lolozini/quetzal/internal/models"
)

// ---- Notification channels ----

// ErrTooManyChannels means the server, or the panel for a global channel,
// already has as many as it may.
var ErrTooManyChannels = errors.New("too many notification channels")

// ChannelLimit is how many channels a server may have, or the panel for
// serverID 0.
func ChannelLimit(serverID uint) int {
	if serverID == 0 {
		return models.MaxGlobalChannels
	}
	return models.MaxChannelsPerServer
}

// settingGlobalChannels is the row the creations of global channels queue on.
const settingGlobalChannels = "notify.channels.global"

// CreateChannel stores a channel, encrypting its config map into ConfigEnc,
// unless there are ChannelLimit of them. The server's row serializes the count
// across API replicas, as in CreateSchedule; global channels have no server,
// and a setting of their own does it.
func (s *Store) CreateChannel(c *models.NotificationChannel, config map[string]string) error {
	enc, err := s.SealSecrets(config)
	if err != nil {
		return err
	}
	c.ConfigEnc = enc
	return s.db.Transaction(func(tx *gorm.DB) error {
		if c.ServerID == 0 {
			// Written first, then read under a lock, as in recordSchema: there
			// is no row to lock until one request has made it.
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).
				Create(&models.Setting{Key: settingGlobalChannels}).Error; err != nil {
				return err
			}
			var row models.Setting
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("key = ?", settingGlobalChannels).First(&row).Error; err != nil {
				return err
			}
		} else {
			var srv []models.Server
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ?", c.ServerID).Find(&srv).Error; err != nil {
				return err
			}
		}
		var n int64
		if err := tx.Model(&models.NotificationChannel{}).Where("server_id = ?", c.ServerID).Count(&n).Error; err != nil {
			return err
		}
		if n >= int64(ChannelLimit(c.ServerID)) {
			return ErrTooManyChannels
		}
		return tx.Create(c).Error
	})
}

// ErrChannelChanged means a channel's settings are no longer the ones an update
// started from.
var ErrChannelChanged = errors.New("the channel was changed meanwhile")

// UpdateChannel persists a channel's metadata and, when config is non-nil,
// re-encrypts and replaces its settings. A nil config leaves credentials intact,
// and a SetByID of 0 who set the channel up. Either is written only over the
// settings c was read with (ErrChannelChanged otherwise).
func (s *Store) UpdateChannel(c *models.NotificationChannel, config map[string]string) error {
	// The update is struct-shaped, with the columns named explicitly so zero
	// values (Enabled=false, an emptied event list) are still written. A
	// map-shaped Updates() would be simpler but bypasses the Events column's
	// encoding, storing a raw Go slice the next read cannot decode.
	cols := []string{"name", "type", "enabled", "server_id", "events"}
	upd := models.NotificationChannel{
		Name:     c.Name,
		Type:     c.Type,
		Enabled:  c.Enabled,
		ServerID: c.ServerID,
		SetByID:  c.SetByID,
		Events:   c.Events,
	}
	q := s.db.Model(&models.NotificationChannel{}).Where("id = ?", c.ID)
	if c.SetByID != 0 || config != nil {
		q = q.Where("config_enc = ?", c.ConfigEnc)
	}
	if c.SetByID != 0 {
		cols = append(cols, "set_by_id")
	}
	if config != nil {
		enc, err := s.SealSecrets(config)
		if err != nil {
			return err
		}
		upd.ConfigEnc = enc
		cols = append(cols, "config_enc")
	}
	res := q.Select(cols).Updates(upd)
	if res.Error == nil && res.RowsAffected == 0 && (c.SetByID != 0 || config != nil) {
		return ErrChannelChanged
	}
	return res.Error
}

// GetChannel returns a channel by ID.
func (s *Store) GetChannel(id uint) (*models.NotificationChannel, error) {
	var c models.NotificationChannel
	if err := s.db.First(&c, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &c, nil
}

// ChannelStillVouchedFor reports whether the account that chose where a server's
// channel sends may still change the server's settings: it owns the server, has
// that permission on it, or administers the servers.
func (s *Store) ChannelStillVouchedFor(c *models.NotificationChannel) (bool, error) {
	if c.ServerID == 0 || c.SetByID == 0 {
		return true, nil
	}
	owner, err := s.ServerOwner(c.ServerID)
	if err != nil {
		return false, err
	}
	if owner == c.SetByID {
		return true, nil
	}
	u, err := s.GetUser(c.SetByID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if u.HasAdminPerm(models.AdminPermServers) {
		return true, nil
	}
	a, err := s.GetServerAccess(c.ServerID, u.ID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil && a.Has(models.PermSettings), err
}

// ChannelConfig returns the decrypted settings map for a channel.
func (s *Store) ChannelConfig(c *models.NotificationChannel) (map[string]string, error) {
	return s.OpenSecrets(c.ConfigEnc)
}

// ListChannels returns every channel (admin/global view).
func (s *Store) ListChannels() ([]models.NotificationChannel, error) {
	var cs []models.NotificationChannel
	if err := s.db.Order("id asc").Find(&cs).Error; err != nil {
		return nil, err
	}
	return cs, nil
}

// ListChannelsForServer returns channels scoped to a server.
func (s *Store) ListChannelsForServer(serverID uint) ([]models.NotificationChannel, error) {
	var cs []models.NotificationChannel
	if err := s.db.Where("server_id = ?", serverID).Order("id asc").Find(&cs).Error; err != nil {
		return nil, err
	}
	return cs, nil
}

// EnabledChannels returns all enabled channels, used by the dispatcher to match
// against an event. They come without their settings, which only a delivery
// needs: GetChannel has them.
func (s *Store) EnabledChannels() ([]models.NotificationChannel, error) {
	var cs []models.NotificationChannel
	if err := s.db.Omit("config_enc").Where("enabled = ?", true).Find(&cs).Error; err != nil {
		return nil, err
	}
	return cs, nil
}

// RecordChannelResult notes how a delivery to a channel ended: errMsg empty for
// a success (which clears the failure streak), otherwise the reason it was
// given up on (which extends it). UpdateColumns rather than Updates, so that
// delivery traffic does not move the channel's UpdatedAt -- that stamp says
// when somebody last changed the channel.
//
// eventID is the event the channel is done with, so that it does not get it
// again; 0 for a delivery that is not an event's, such as a test.
func (s *Store) RecordChannelResult(id, eventID uint, at time.Time, errMsg string) error {
	q := s.db.Model(&models.NotificationChannel{}).Where("id = ?", id)
	cols := map[string]any{}
	if eventID != 0 {
		cols["last_event_id"] = eventID
	}
	if errMsg == "" {
		cols["failure_streak"] = 0
		cols["last_delivery_at"] = at
		return q.UpdateColumns(cols).Error
	}
	if r := []rune(errMsg); len(r) > 500 {
		errMsg = string(r[:500]) + "…"
	}
	cols["failure_streak"] = gorm.Expr("failure_streak + 1")
	cols["last_error"] = errMsg
	cols["last_error_at"] = at
	return q.UpdateColumns(cols).Error
}

// DeleteChannel removes a channel.
func (s *Store) DeleteChannel(id uint) error {
	return s.db.Delete(&models.NotificationChannel{}, id).Error
}

// ---- Events (notification outbox + activity feed) ----

// AddEvent appends an event (best-effort source for notifications; callers must
// not let a failure block the underlying action). A server's event records the
// server's owner, which the dispatcher counts it against: looked up when it is
// sent, it would be gone for a server deleted in the meantime.
func (s *Store) AddEvent(e *models.Event) error {
	e.Message, e.Notes = logText(e.Message), logNotes(e.Notes)
	if e.ServerID != 0 && e.OwnerID == 0 {
		if owner, err := s.ServerOwner(e.ServerID); err == nil {
			e.OwnerID = owner
		}
	}
	return s.db.Create(e).Error
}

// EventsAfter returns events with ID greater than after, oldest first, capped at
// limit. The dispatcher uses this to drain the outbox in order.
func (s *Store) EventsAfter(after uint, limit int) ([]models.Event, error) {
	var es []models.Event
	err := s.db.Where("id > ?", after).Order("id asc").Limit(limit).Find(&es).Error
	return es, err
}

// LatestEventID returns the highest event ID (0 if none). The dispatcher seeds
// its cursor with this on first start so it never replays historical events.
func (s *Store) LatestEventID() (uint, error) {
	var e models.Event
	err := s.db.Order("id desc").First(&e).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	return e.ID, err
}

// ListEventsForServer returns recent events for a server, newest first.
func (s *Store) ListEventsForServer(serverID, before uint, limit int) ([]models.Event, error) {
	q := s.db.Where("server_id = ?", serverID)
	if before > 0 {
		q = q.Where("id < ?", before)
	}
	var es []models.Event
	err := q.Order("id desc").Limit(limit).Find(&es).Error
	return es, err
}

// ListEvents returns recent panel-wide events, newest first.
func (s *Store) ListEvents(before uint, limit int) ([]models.Event, error) {
	q := s.db.Session(&gorm.Session{})
	if before > 0 {
		q = q.Where("id < ?", before)
	}
	var es []models.Event
	err := q.Order("id desc").Limit(limit).Find(&es).Error
	return es, err
}

// notifyCursorSetting mirrors notify.CursorSetting. It is duplicated rather than
// imported because the dispatcher depends on the store, not the other way round.
const notifyCursorSetting = "notify.cursor"

// NotifyCursor returns the id of the last event the dispatcher delivered, or 0
// when it has not run yet. Pruning must not go past it.
func (s *Store) NotifyCursor() (uint, error) {
	v, err := s.GetSetting(notifyCursorSetting)
	if err != nil || strings.TrimSpace(v) == "" {
		return 0, err
	}
	n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 0)
	if err != nil {
		return 0, fmt.Errorf("delivery cursor %q is not a number: %w", v, err)
	}
	return uint(n), nil
}

// DeleteEventsBefore prunes delivered events older than cutoff. The event table
// is an outbox the dispatcher reads with a cursor and never emptied, so it only
// ever grew: a power action, a crash, a restart each add a row, for the life of
// the install.
//
// deliveredThrough is the dispatcher's cursor, and nothing at or past it is
// touched — pruning an event that has not gone out yet would drop a notification
// silently, which is worse than the disk it saves.
func (s *Store) DeleteEventsBefore(cutoff time.Time, deliveredThrough uint) (int64, error) {
	if deliveredThrough == 0 {
		return 0, nil // nothing delivered yet; nothing is safe to drop
	}
	res := s.db.Where("created_at < ? AND id <= ?", cutoff, deliveredThrough).Delete(&models.Event{})
	return res.RowsAffected, res.Error
}

// DeleteEventsForServer removes a server's events (called on server delete).
func (s *Store) DeleteEventsForServer(serverID uint) error {
	return s.db.Where("server_id = ?", serverID).Delete(&models.Event{}).Error
}

// ---- Settings (key/value) ----

// EndpointHostFor returns the hostname to publish for servers on a cluster: the
// cluster's own override when set, otherwise the panel-wide setting, otherwise
// "" (the caller falls back to the detected node address). Each cluster fronts
// its own nodes, so a single global name would send players to the wrong one.
func EndpointHostFor(s *Store, clusterID uint) string {
	if clusterID != 0 {
		if c, err := s.GetCluster(clusterID); err == nil {
			if h := strings.TrimSpace(c.EndpointHost); h != "" {
				return h
			}
		}
	}
	h, _ := s.GetSetting(SettingEndpointHost)
	return strings.TrimSpace(h)
}

// SettingEndpointHost is an admin-configured hostname (DNS) published to players
// in a server's external endpoints instead of the raw node IP. When set it is
// used for NodePort game endpoints and the SFTP connection string; when blank
// the detected node address is used.
const SettingEndpointHost = "endpoint_host"

// SettingInstanceID identifies this control plane among any others that share a
// cluster. It is generated once and never changes.
const SettingInstanceID = "instance_id"

// InstanceID returns this control plane's stable identifier, creating it on
// first call. The identity that matters is the database's: "orphan" means "no
// server row in *my* database", so two control planes pointed at one cluster
// each consider the other's namespaces orphaned. Namespaces are labelled with
// this id so an instance only ever reclaims what it owns.
//
// Generation is transactional: a concurrent caller re-reads the row rather than
// racing to overwrite it, so the id can never differ between callers.
func (s *Store) InstanceID() (string, error) {
	var id string
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var v models.Setting
		err := tx.First(&v, "key = ?", SettingInstanceID).Error
		if err == nil && strings.TrimSpace(v.Value) != "" {
			id = strings.TrimSpace(v.Value)
			return nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		buf := make([]byte, 8)
		if _, err := crand.Read(buf); err != nil {
			return err
		}
		id = hex.EncodeToString(buf)
		return tx.Save(&models.Setting{Key: SettingInstanceID, Value: id}).Error
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

// GetSetting returns a setting value, or "" if absent.
func (s *Store) GetSetting(key string) (string, error) {
	var v models.Setting
	err := s.db.First(&v, "key = ?", key).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	return v.Value, err
}

// SetSetting upserts a setting.
func (s *Store) SetSetting(key, value string) error {
	return s.db.Save(&models.Setting{Key: key, Value: value}).Error
}

// AcquireLease takes, or renews, the named lease for holder and reports whether
// holder holds it afterwards. The lease is free when no row exists, when the
// holder's time is up, or when holder already has it. The take is a
// compare-and-swap on the row's exact previous value, so of several replicas
// racing for an expired lease exactly one wins, on SQLite and on PostgreSQL alike.
func (s *Store) AcquireLease(key, holder string, ttl time.Duration) (bool, error) {
	now := time.Now()
	want := holder + "|" + strconv.FormatInt(now.Add(ttl).UnixMilli(), 10)
	var row models.Setting
	err := s.db.First(&row, "key = ?", key).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		res := s.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&models.Setting{Key: key, Value: want})
		return res.Error == nil && res.RowsAffected == 1, res.Error
	}
	if err != nil {
		return false, err
	}
	if h, until := splitLease(row.Value); h != holder && until > now.UnixMilli() {
		return false, nil
	}
	res := s.db.Model(&models.Setting{}).Where("key = ? AND value = ?", key, row.Value).Update("value", want)
	return res.Error == nil && res.RowsAffected == 1, res.Error
}

// ReleaseLease gives the lease up at once if holder has it, so the next replica
// takes over on its next pass instead of waiting for the time to run out.
func (s *Store) ReleaseLease(key, holder string) error {
	var row models.Setting
	if err := s.db.First(&row, "key = ?", key).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	if h, _ := splitLease(row.Value); h != holder {
		return nil
	}
	return s.db.Model(&models.Setting{}).Where("key = ? AND value = ?", key, row.Value).Update("value", holder+"|0").Error
}

// splitLease reads "holder|unix-millis". A value in any other form has no holder
// and has run out, so it is free to take.
func splitLease(v string) (holder string, untilMillis int64) {
	i := strings.LastIndex(v, "|")
	if i < 0 {
		return "", 0
	}
	n, err := strconv.ParseInt(v[i+1:], 10, 64)
	if err != nil {
		return "", 0
	}
	return v[:i], n
}
