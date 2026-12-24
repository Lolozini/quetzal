package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
	"github.com/lolozini/quetzal/internal/totp"
)

// twoFactorIssuer labels the account in authenticator apps.
const twoFactorIssuer = "Quetzal"

// verifyTwoFactor reports whether code is a valid current TOTP code or an
// unused recovery code for the user. A matching recovery code is consumed.
func (s *Server) verifyTwoFactor(u *models.User, code string) bool {
	code = strings.TrimSpace(code)
	if code == "" {
		return false
	}
	if secret, err := s.Store.UserTOTPSecret(u); err == nil && secret != "" {
		if step, ok := totp.Validate(secret, code); ok {
			// The code is right. It is only accepted if its time step has not
			// been spent: a code is valid for its whole window, so one observed
			// over a shoulder or left in a screenshot would otherwise still work
			// alongside the legitimate login that used it.
			fresh, err := s.Store.ConsumeTOTPStep(u.ID, step)
			return err == nil && fresh
		}
	}
	ok, _ := s.Store.ConsumeRecoveryCode(u.ID, code)
	return ok
}

// handle2FASetup starts enrollment: it generates and stores a pending secret and
// returns it (with an otpauth URI) for the user to add to their authenticator.
// Enrollment is not active until confirmed via handle2FAEnable.
func (s *Server) handle2FASetup(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	if u.TOTPEnabled {
		writeCode(w, http.StatusConflict, "two_factor_already_enabled", "two-factor authentication is already enabled")
		return
	}
	secret, err := totp.GenerateSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not generate secret")
		return
	}
	if err := s.Store.SetUserTOTPSecret(u.ID, secret); err != nil {
		if errors.Is(err, store.ErrTOTPChanged) {
			writeCode(w, http.StatusConflict, "two_factor_already_enabled", "two-factor authentication is already enabled")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not store secret")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"secret": secret,
		"uri":    totp.URI(secret, twoFactorIssuer, u.Username),
	})
}

// handle2FAEnable confirms enrollment with a valid code and the account's
// password, activates 2FA, and returns freshly generated single-use recovery
// codes (shown only once).
func (s *Server) handle2FAEnable(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	var req struct {
		Code string `json:"code"`
		// Password proves it is the account's owner who turns two-factor on: a
		// stolen session that could enrol its own authenticator would lock the
		// owner out, and a password reset does not clear a second factor.
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	if u.TOTPEnabled {
		writeCode(w, http.StatusConflict, "two_factor_already_enabled", "two-factor authentication is already enabled")
		return
	}
	// Two-factor is off here, so the password is the whole proof asked for.
	if !s.reauthenticate(w, u, req.Password, "") {
		return
	}
	secret, err := s.Store.UserTOTPSecret(u)
	if err != nil || secret == "" {
		writeCode(w, http.StatusBadRequest, "two_factor_not_started", "start enrollment first")
		return
	}
	step, ok := totp.Validate(secret, req.Code)
	if !ok {
		writeCode(w, http.StatusBadRequest, "two_factor_code_invalid", "invalid code")
		return
	}
	// Spend the step here too, so the code that switched 2FA on cannot also be
	// the code that logs someone in a moment later.
	if fresh, err := s.Store.ConsumeTOTPStep(u.ID, step); err != nil || !fresh {
		writeCode(w, http.StatusBadRequest, "two_factor_code_invalid", "invalid code")
		return
	}
	plain, hashes, err := totp.NewRecoveryCodes(10)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not generate recovery codes")
		return
	}
	if err := s.Store.ConfirmUserTOTP(u, hashes); err != nil {
		if errors.Is(err, store.ErrTOTPChanged) {
			writeCode(w, http.StatusConflict, "two_factor_changed", "the two-factor setup was started again meanwhile: start over, with the new code to scan")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not enable two-factor")
		return
	}
	s.audit(r, 0, "2fa.enable", u.Username)
	writeJSON(w, http.StatusOK, map[string]any{"recoveryCodes": plain})
}

// handle2FADisable turns off 2FA for the current user after re-verifying a
// current TOTP or recovery code (so a hijacked live session can't silently
// remove it).
func (s *Server) handle2FADisable(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	if !s.allowSensitiveAuth(w, u) {
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	if !u.TOTPEnabled {
		writeCode(w, http.StatusBadRequest, "two_factor_not_enabled", "two-factor authentication is not enabled")
		return
	}
	if !s.verifyTwoFactor(u, req.Code) {
		writeCode(w, http.StatusBadRequest, "two_factor_code_invalid", "invalid code")
		return
	}
	if err := s.Store.DisableUserTOTP(u.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "could not disable two-factor")
		return
	}
	s.audit(r, 0, "2fa.disable", u.Username)
	w.WriteHeader(http.StatusNoContent)
}

// handleAdminDisable2FA lets an admin clear another user's 2FA, the recovery
// path when a user loses their authenticator and all recovery codes.
func (s *Server) handleAdminDisable2FA(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermUsers) {
		return
	}
	uid, ok := pathID(r, "uid")
	if !ok {
		writeCode(w, http.StatusBadRequest, "invalid_id", "invalid id")
		return
	}
	target, err := s.Store.GetUser(uid)
	if err != nil {
		writeCode(w, http.StatusNotFound, "user_not_found", "user not found")
		return
	}
	// Same boundary the update and delete paths draw: a scoped users-admin
	// manages regular users and must not reach an account with admin standing.
	// Stripping its second factor leaves that account defended by a password
	// alone, and the owner only finds out at their next login.
	err = s.Store.AsCaller(callerOf(r), []uint{target.ID}, func(tx *store.Store, caller *models.User) error {
		now, err := tx.GetUser(target.ID)
		if err != nil {
			return err
		}
		if !caller.HasAdminPerm(models.AdminPermUsers) {
			return errAdminRequired
		}
		if !caller.IsAdmin && hasStanding(now) {
			return &httpErr{http.StatusForbidden, apierr.New("admin_account_superadmin_only", "only a superadmin can modify an admin account")}
		}
		// One's own second factor is switched off at /api/me/2fa/disable, which
		// takes a session and a code. Here an API key could do it: a superadmin's
		// key, leaked, stripped its own account's second factor, and with the
		// password reset beside it gave a login that outlives the key.
		if now.ID == caller.ID {
			return &httpErr{http.StatusForbidden, apierr.New("two_factor_own_account", "switch off your own two-factor authentication from your account page")}
		}
		if hasStanding(now) && viaAPIKey(r) {
			return errSessionRequiredAdmin
		}
		return tx.DisableUserTOTP(now.ID)
	})
	if errors.Is(err, store.ErrNotFound) {
		writeCode(w, http.StatusNotFound, "user_not_found", "user not found")
		return
	}
	if err != nil {
		writeRefusal(w, err)
		return
	}
	s.audit(r, 0, "2fa.admin-reset", target.Username)
	w.WriteHeader(http.StatusNoContent)
}
