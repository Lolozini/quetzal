package store

import (
	"encoding/json"
	"errors"

	"gorm.io/gorm"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/totp"
)

// SetUserTOTPSecret stores a pending (not-yet-confirmed) TOTP secret, encrypted.
// Enrollment is confirmed separately via ConfirmUserTOTP. ErrTOTPChanged when
// two-factor is on: only switching it off replaces the secret it works with.
func (s *Store) SetUserTOTPSecret(id uint, secret string) error {
	enc, err := s.sealValue(secret)
	if err != nil {
		return err
	}
	res := s.db.Model(&models.User{}).Where("id = ? AND totp_enabled = ?", id, false).
		Update("totp_secret_enc", enc)
	return oneTOTP(res)
}

// ErrTOTPChanged is a two-factor enrolment that another request changed since it
// was read.
var ErrTOTPChanged = errors.New("the two-factor enrolment changed meanwhile")

func oneTOTP(res *gorm.DB) error {
	if res.Error == nil && res.RowsAffected != 1 {
		return ErrTOTPChanged
	}
	return res.Error
}

// UserTOTPSecret returns the decrypted TOTP secret for a user.
func (s *Store) UserTOTPSecret(u *models.User) (string, error) {
	return s.openValue(u.TOTPSecretEnc)
}

// ConfirmUserTOTP is EnableUserTOTP for an enrolment proved by a code and the
// password: it takes effect on the secret and under the password that proved it,
// those of u, and on no other set since (ErrTOTPChanged).
func (s *Store) ConfirmUserTOTP(u *models.User, recoveryHashes []string) error {
	return oneTOTP(s.db.Model(&models.User{}).
		Where("id = ? AND totp_enabled = ? AND totp_secret_enc = ? AND password_hash = ?", u.ID, false, u.TOTPSecretEnc, u.PasswordHash).
		Select("totp_enabled", "recovery_codes").
		Updates(models.User{TOTPEnabled: true, RecoveryCodes: recoveryHashes}))
}

// EnableUserTOTP confirms enrollment: marks 2FA active and stores the recovery
// code hashes (replacing any previous set).
func (s *Store) EnableUserTOTP(id uint, recoveryHashes []string) error {
	return s.db.Model(&models.User{ID: id}).
		Select("totp_enabled", "recovery_codes").
		Updates(models.User{TOTPEnabled: true, RecoveryCodes: recoveryHashes}).Error
}

// DisableUserTOTP clears all two-factor material for a user.
func (s *Store) DisableUserTOTP(id uint) error {
	// The spent-step mark goes with it. A re-enrollment gets a new secret, so the
	// old mark carries no information about it — and keeping it would refuse the
	// enrolling code of anyone who turns 2FA back on inside the same 30-second
	// window, reported as "invalid code", which points nowhere.
	return s.db.Model(&models.User{ID: id}).
		Select("totp_secret_enc", "totp_enabled", "recovery_codes", "last_totp_step").
		Updates(models.User{TOTPSecretEnc: "", TOTPEnabled: false, RecoveryCodes: nil, LastTOTPStep: 0}).Error
}

// ConsumeRecoveryCode atomically checks code against the user's unused recovery
// codes and, on a match, removes it so it cannot be reused. Reports whether a
// code was consumed.
func (s *Store) ConsumeRecoveryCode(id uint, code string) (bool, error) {
	want := totp.HashRecovery(code)
	for {
		var u models.User
		if err := s.db.First(&u, id).Error; err != nil {
			return false, err
		}
		remaining := make([]string, 0, len(u.RecoveryCodes))
		found := false
		for _, h := range u.RecoveryCodes {
			if h == want {
				found = true
				continue
			}
			remaining = append(remaining, h)
		}
		if !found {
			return false, nil
		}
		previous, err := json.Marshal(u.RecoveryCodes)
		if err != nil {
			return false, err
		}
		// A competing consumer must not restore a code removed since our read.
		// On collision, reread and remove only from the current set.
		res := s.db.Model(&models.User{ID: id}).
			Where("recovery_codes = ?", string(previous)).
			Select("recovery_codes").
			Updates(models.User{RecoveryCodes: remaining})
		if res.Error != nil {
			return false, res.Error
		}
		if res.RowsAffected == 1 {
			return true, nil
		}
	}
}
