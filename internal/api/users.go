package api

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/auth"
	"github.com/lolozini/quetzal/internal/mailtmpl"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
	"github.com/lolozini/quetzal/internal/notify"
	"github.com/lolozini/quetzal/internal/store"
)

// ---- user management (admin) ----

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermUsers) {
		return
	}
	us, err := s.Store.ListUsers()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	owned, err := s.Store.CountServersByOwner()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Deleting an account hands its servers to whoever deletes it, which the
	// panel says before it asks for confirmation: it has to know how many.
	type userView struct {
		models.User
		Servers int64 `json:"servers"`
	}
	out := make([]userView, 0, len(us))
	for i := range us {
		out = append(out, userView{User: us[i], Servers: owned[us[i].ID]})
	}
	writeJSON(w, http.StatusOK, out)
}

type createUserRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Email    string `json:"email"`
	IsAdmin  bool   `json:"isAdmin"`
	// Quotas left out take the defaults of a new account: no server, and no
	// bound on memory, CPU or storage (see models.User).
	MaxServers   *int   `json:"maxServers,omitempty"`
	MaxMemoryMB  *int64 `json:"maxMemoryMB,omitempty"`
	MaxCPUMilli  *int64 `json:"maxCpuMilli,omitempty"`
	MaxStorageMB *int64 `json:"maxStorageMB,omitempty"`
}

// validQuotas reports whether quota values mean something: QuotaUnlimited, 0
// (none) or a bound.
func validQuotas(servers int, memMB, cpuMilli, storageMB int64) bool {
	return servers >= models.QuotaUnlimited && memMB >= models.QuotaUnlimited &&
		cpuMilli >= models.QuotaUnlimited && storageMB >= models.QuotaUnlimited
}

// quotasInvalid is the answer to quota values that mean nothing.
const quotasInvalid = "a quota is -1 (unlimited), 0 (none) or a bound"

// errAdminRequired is requireAdminPerm's refusal, for a check made again under
// store.AsCaller.
var errAdminRequired = &httpErr{http.StatusForbidden, apierr.New("admin_required", "admin privileges required")}

// hasStanding reports whether an account is a superadmin or holds an admin role.
func hasStanding(u *models.User) bool { return u.IsAdmin || u.AdminRoleID != nil }

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermUsers) {
		return
	}
	var req createUserRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	if req.IsAdmin && !adminStandingNeedsSession(w, r) {
		return
	}
	// Only a superadmin can mint other superadmins; a scoped users-admin can't
	// escalate by creating an admin account. Asked again as the account is made.
	allowed := func(caller *models.User) error {
		if !caller.HasAdminPerm(models.AdminPermUsers) {
			return errAdminRequired
		}
		if req.IsAdmin && !caller.IsAdmin {
			return &httpErr{http.StatusForbidden, apierr.New("admin_create_superadmin_only", "only a superadmin can create admin accounts")}
		}
		return nil
	}
	if err := allowed(userFrom(r.Context())); err != nil {
		writeRefusal(w, err)
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if err := models.ValidUsername(req.Username); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if len(req.Password) < 8 {
		writeCode(w, http.StatusBadRequest, "password_too_short", "a password is at least 8 characters")
		return
	}
	if _, err := s.Store.GetUserByUsername(req.Username); err == nil {
		writeCode(w, http.StatusConflict, "username_taken", "username already taken")
		return
	}
	email := strings.TrimSpace(req.Email)
	if email != "" && !looksLikeEmail(email) {
		writeCode(w, http.StatusBadRequest, "email_invalid", "invalid email")
		return
	}
	if !s.emailFree(w, email, 0) {
		return
	}
	// A new account is closed: it may own no server until an administrator
	// gives it some. Memory, CPU and storage are left unbounded, so giving it
	// servers is all it takes to open it (each volume stays within the panel's
	// maximum size).
	maxServers, maxMem, maxCPU, maxStorage := 0, int64(models.QuotaUnlimited), int64(models.QuotaUnlimited), int64(models.QuotaUnlimited)
	if req.MaxServers != nil {
		maxServers = *req.MaxServers
	}
	if req.MaxMemoryMB != nil {
		maxMem = *req.MaxMemoryMB
	}
	if req.MaxCPUMilli != nil {
		maxCPU = *req.MaxCPUMilli
	}
	if req.MaxStorageMB != nil {
		maxStorage = *req.MaxStorageMB
	}
	if !validQuotas(maxServers, maxMem, maxCPU, maxStorage) {
		writeCode(w, http.StatusBadRequest, "quota_invalid", quotasInvalid)
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeCredentialError(w, err)
		return
	}
	u := &models.User{
		Username: req.Username, PasswordHash: hash, Email: email, IsAdmin: req.IsAdmin,
		MaxServers: maxServers, MaxMemoryMB: maxMem, MaxCPUMilli: maxCPU, MaxStorageMB: maxStorage,
	}
	if err := s.Store.AsCaller(callerOf(r), nil, func(tx *store.Store, caller *models.User) error {
		if err := allowed(caller); err != nil {
			return err
		}
		return tx.CreateUser(u)
	}); err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			writeCode(w, http.StatusConflict, "username_taken", "username already taken")
			return
		}
		writeRefusal(w, err)
		return
	}
	s.audit(r, 0, "user.create", u.Username)
	writeJSON(w, http.StatusCreated, u)
}

// updateUserRequest is a PATCH: every field is optional and an omitted one keeps
// its stored value. The admin flag and the quotas used to be plain values, so a
// request that only reset a password -- as the API documents it can -- also set
// the account's quotas to 0, which then meant unlimited, and demoted an admin.
type updateUserRequest struct {
	IsAdmin      *bool   `json:"isAdmin,omitempty"`
	MaxServers   *int    `json:"maxServers,omitempty"`
	MaxMemoryMB  *int64  `json:"maxMemoryMB,omitempty"`
	MaxCPUMilli  *int64  `json:"maxCpuMilli,omitempty"`
	MaxStorageMB *int64  `json:"maxStorageMB,omitempty"`
	Password     *string `json:"password,omitempty"` // optional reset
	Email        *string `json:"email,omitempty"`    // optional set/clear
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermUsers) {
		return
	}
	target, ok := s.lookupUser(w, r)
	if !ok {
		return
	}
	var req updateUserRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	// What the request asks for, on the account as it is: a field left out keeps
	// the value it has when the change is written.
	wants := func(target *models.User) (isAdmin bool, servers int, mem, cpu, storage int64) {
		isAdmin, servers, mem, cpu, storage = target.IsAdmin, target.MaxServers, target.MaxMemoryMB, target.MaxCPUMilli, target.MaxStorageMB
		if req.IsAdmin != nil {
			isAdmin = *req.IsAdmin
		}
		if req.MaxServers != nil {
			servers = *req.MaxServers
		}
		if req.MaxMemoryMB != nil {
			mem = *req.MaxMemoryMB
		}
		if req.MaxCPUMilli != nil {
			cpu = *req.MaxCPUMilli
		}
		if req.MaxStorageMB != nil {
			storage = *req.MaxStorageMB
		}
		return
	}
	// Admin accounts are superadmin territory: a scoped users-admin may manage
	// regular users but must not touch any account with admin standing (a
	// superadmin OR a scoped admin) — otherwise resetting that account's
	// password would let them log in as it and escalate. They also can't grant
	// admin status. Asked now, and again as the change is written: either account
	// may have changed standing in between.
	allowed := func(caller, target *models.User) error {
		isAdmin, _, _, _, _ := wants(target)
		if !caller.HasAdminPerm(models.AdminPermUsers) {
			return errAdminRequired
		}
		if !caller.IsAdmin {
			if hasStanding(target) {
				return &httpErr{http.StatusForbidden, apierr.New("admin_account_superadmin_only", "only a superadmin can modify an admin account")}
			}
			if isAdmin {
				return &httpErr{http.StatusForbidden, apierr.New("admin_grant_superadmin_only", "only a superadmin can grant admin status")}
			}
		}
		// One's own password and address change at /api/me, which take a session
		// and the current password (and the code, with two-factor on). Here an
		// API key could: a superadmin's key, leaked, took its own account over.
		if (req.Password != nil || req.Email != nil) && target.ID == caller.ID {
			return &httpErr{http.StatusForbidden, apierr.New("own_account_page", "change your own password and email address from your account page")}
		}
		if (isAdmin != target.IsAdmin || (hasStanding(target) && (req.Password != nil || req.Email != nil))) && viaAPIKey(r) {
			return errSessionRequiredAdmin
		}
		return nil
	}
	if err := allowed(userFrom(r.Context()), target); err != nil {
		writeRefusal(w, err)
		return
	}
	// Everything is checked before anything is written, so a request refused for
	// one field does not leave the others half-applied.
	if _, servers, mem, cpu, storage := wants(target); !validQuotas(servers, mem, cpu, storage) {
		writeCode(w, http.StatusBadRequest, "quota_invalid", quotasInvalid)
		return
	}
	var hash, email string
	if req.Password != nil {
		if len(*req.Password) < 8 {
			writeCode(w, http.StatusBadRequest, "password_too_short", "password must be >=8 chars")
			return
		}
		var err error
		if hash, err = auth.HashPassword(*req.Password); err != nil {
			writeCredentialError(w, err)
			return
		}
	}
	if req.Email != nil {
		email = strings.TrimSpace(*req.Email)
		if email != "" && !looksLikeEmail(email) {
			writeCode(w, http.StatusBadRequest, "email_invalid", "invalid email")
			return
		}
		if !s.emailFree(w, email, target.ID) {
			return
		}
	}
	demoted := false
	if err := s.Store.AsCaller(callerOf(r), []uint{target.ID}, func(tx *store.Store, caller *models.User) error {
		now, err := tx.GetUser(target.ID)
		if err != nil {
			return err
		}
		if err := allowed(caller, now); err != nil {
			return err
		}
		isAdmin, servers, mem, cpu, storage := wants(now)
		// Don't allow demoting the last admin.
		if now.IsAdmin && !isAdmin {
			if n, err := tx.CountAdmins(); err != nil {
				return err
			} else if n <= 1 {
				return &httpErr{http.StatusConflict, apierr.New("last_admin_demote", "cannot demote the last admin")}
			}
		}
		demoted = now.IsAdmin && !isAdmin
		if err := tx.UpdateUserAdminFields(target.ID, isAdmin, servers, mem, cpu, storage); err != nil {
			return err
		}
		if req.Password != nil {
			if err := tx.ResetUserPassword(target.ID, hash, target.PasswordHash); err != nil {
				return err
			}
		}
		if req.Email != nil {
			return tx.UpdateUserEmail(target.ID, email)
		}
		return nil
	}); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeCode(w, http.StatusNotFound, "user_not_found", "user not found")
			return
		}
		writeRefusal(w, err)
		return
	}
	if demoted {
		s.closeLinksOf(r, target.ID)
	}
	if req.Email != nil {
		// The account's owner did not ask for it: the address they had says so.
		s.noticeToPreviousAddress(r, target, target.Email, email, mailtmpl.EmailChangedNotice)
	}
	s.audit(r, 0, "user.update", target.Username)
	updated, _ := s.Store.GetUser(target.ID)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermUsers) {
		return
	}
	target, ok := s.lookupUser(w, r)
	if !ok {
		return
	}
	me := userFrom(r.Context())
	if me != nil && me.ID == target.ID {
		writeCode(w, http.StatusConflict, "own_account_undeletable", "cannot delete your own account")
		return
	}
	var owned int64
	granted, err := s.Store.ListAccessForUser(target.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	known := map[uint]note.Note{}
	for i := range granted {
		if k := s.passwordsKnown(granted[i].ServerID, target.ID, nil); k.Code != "" {
			known[granted[i].ServerID] = k
		}
	}
	// What it could change until now, its own servers included.
	could, err := s.Store.SearchAccessibleServers(target.ID, "")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	err = s.Store.AsCaller(callerOf(r), []uint{target.ID}, func(tx *store.Store, caller *models.User) error {
		now, err := tx.GetUser(target.ID)
		if err != nil {
			return err
		}
		if !caller.HasAdminPerm(models.AdminPermUsers) {
			return errAdminRequired
		}
		// A scoped users-admin can't delete admin accounts of any kind (privilege
		// boundary): superadmins or scoped admins.
		if hasStanding(now) && !caller.IsAdmin {
			return &httpErr{http.StatusForbidden, apierr.New("admin_delete_superadmin_only", "only a superadmin can delete an admin account")}
		}
		if hasStanding(now) && viaAPIKey(r) {
			return errSessionRequiredAdmin
		}
		if now.IsAdmin {
			if n, err := tx.CountAdmins(); err != nil {
				return err
			} else if n <= 1 {
				return &httpErr{http.StatusConflict, apierr.New("last_admin_delete", "cannot delete the last admin")}
			}
		}
		// Servers outlive their owner, so the account's are handed to the admin doing
		// the deleting. That only works when they already administer every server:
		// otherwise deleting a user would be a way for a scoped users-admin to
		// inherit servers — console, files and all — they had no rights on.
		if owned, err = tx.CountServersOwnedBy(target.ID); err != nil {
			return err
		}
		if owned > 0 && !caller.HasAdminPerm(models.AdminPermServers) {
			return &httpErr{http.StatusConflict, apierr.Newf("user_owns_servers",
				apierr.Params{"username": target.Username, "servers": owned, "permission": models.AdminPermServers},
				"%s owns %d server(s); deleting the account would hand them over, which needs the %q admin permission",
				target.Username, owned, models.AdminPermServers)}
		}
		return tx.DeleteUser(target.ID, caller.ID)
	})
	if errors.Is(err, store.ErrNotFound) {
		writeCode(w, http.StatusNotFound, "user_not_found", "user not found")
		return
	}
	if err != nil {
		writeRefusal(w, err)
		return
	}
	detail := note.Text(target.Username)
	if owned > 0 {
		detail = note.Newf("user_deleted_reassigned", note.Params{"username": target.Username, "servers": owned, "to": me.Username},
			"%s (%d server(s) reassigned to %s)", target.Username, owned, me.Username)
	}
	s.auditNote(r, 0, "user.delete", detail)
	for id, k := range known {
		s.auditNote(r, id, "access.revoke", note.Newf("access_revoked", note.Params{"username": target.Username}, "%s", target.Username), k)
	}
	for i := range could {
		if could[i].OwnerID != target.ID { // those have a new owner, an administrator
			s.closeLinks(r, &could[i])
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleChangePassword lets the current user change their own password, with the
// current one and, when the account has two-factor, a code.
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	var req struct {
		OldPassword string `json:"oldPassword"`
		NewPassword string `json:"newPassword"`
		Code        string `json:"code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	// First, for a refusal not to spend the code.
	if len(req.NewPassword) < 8 {
		writeCode(w, http.StatusBadRequest, "password_too_short", "new password must be >=8 chars")
		return
	}
	if !s.reauthenticate(w, u, req.OldPassword, req.Code) {
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeCredentialError(w, err)
		return
	}
	if err := s.Store.UpdateUserPassword(u.ID, hash, u.PasswordHash, sessionHash(r)); err != nil {
		writeCredentialError(w, err)
		return
	}
	s.audit(r, 0, "user.password", u.Username)
	// The new password also retires every browser known to the account
	// (deviceMAC), this one included: it stays known under the new one.
	changed := *u
	changed.PasswordHash = hash
	s.rememberDevice(w, &changed)
	w.WriteHeader(http.StatusNoContent)
}

// reauthenticate checks the password, and the two-factor code when the account
// has one, before something that decides who owns the account. It writes the answer
// itself when they are wrong.
func (s *Server) reauthenticate(w http.ResponseWriter, u *models.User, password, code string) bool {
	if !s.allowSensitiveAuth(w, u) {
		return false
	}
	ok, err := auth.VerifyPassword(u.PasswordHash, password)
	if err != nil {
		writeCredentialError(w, err)
		return false
	}
	if !ok {
		writeCode(w, http.StatusUnauthorized, "current_password_incorrect", "current password is incorrect")
		return false
	}
	if u.TOTPEnabled && !s.verifyTwoFactor(u, code) {
		writeCode(w, http.StatusBadRequest, "two_factor_code_invalid", "invalid code")
		return false
	}
	return true
}

// noticeToPreviousAddress tells the address an account had that it is being
// changed, or was by an administrator, so its owner can act if it was not them. The new address gets its own
// mail to confirm; the old one would otherwise never hear of it. Best effort: it
// needs mail set up, and its failure does not undo the change.
func (s *Server) noticeToPreviousAddress(r *http.Request, u *models.User, previous, next string, notice func(lang, username, next, publicURL string) (notify.Mail, error)) {
	if previous == "" || strings.EqualFold(previous, next) {
		return
	}
	cfg, _ := s.confirmationMail()
	if cfg == nil || s.Mailer == nil {
		return
	}
	m, err := notice(u.Lang, u.Username, next, s.publicURL())
	if err != nil {
		log.Printf("email change notice for %s: %v", u.Username, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 20*time.Second)
	defer cancel()
	if err := s.Mailer(ctx, cfg, []string{previous}, m); err != nil {
		log.Printf("email change notice for %s: %v", u.Username, err)
	}
}

// handleSetMyLang records the language the account's owner uses the panel in,
// which the mails sent to the account are then written in.
func (s *Server) handleSetMyLang(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Lang string `json:"lang"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	if !models.ValidLang(req.Lang) {
		writeError(w, http.StatusBadRequest, `lang must be "en" or "fr"`)
		return
	}
	if err := s.Store.UpdateUserLang(userFrom(r.Context()).ID, req.Lang); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleSetMyEmail lets the current user set or clear their own email (used for
// self-service password reset). An address is one account's. When the panel
// can send mail, a new address waits for its owner to open the link mailed to
// it, and the account keeps the one it had until then (see email_confirm.go);
// without mail, it is taken as given, unconfirmed.
func (s *Server) handleSetMyEmail(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	var req struct {
		Email string `json:"email"`
		// Password (and Code, when the account has two-factor) prove it is the
		// account's owner who changes the address password resets go to: a stolen
		// session that could change it unasked would be a stolen account.
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	email := strings.TrimSpace(req.Email)
	if email != "" && !looksLikeEmail(email) {
		writeCode(w, http.StatusBadRequest, "email_invalid", "invalid email")
		return
	}
	if !strings.EqualFold(email, u.Email) && !s.reauthenticate(w, u, req.Password, req.Code) {
		return
	}
	previous := u.Email
	switch {
	case strings.EqualFold(email, u.Email):
		// Asking for the address the account has drops one it was waiting on.
		if u.PendingEmail != "" {
			if err := s.Store.CancelPendingEmail(u.ID); err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
		}
	case email == "":
		if err := s.Store.UpdateUserEmail(u.ID, ""); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.auditNote(r, 0, "user.email", note.New("email_cleared", "cleared"))
		s.noticeToPreviousAddress(r, u, previous, "", mailtmpl.EmailChangeNotice)
	default:
		// Whether another account has the address is not this account's to
		// know: answering it told anyone signed in whether a person or company
		// is a customer of the panel. With mail, the confirmation link goes out
		// whatever the address: the link checks again, and only whoever holds
		// that mailbox sees the answer. An administrator who can list the
		// accounts sees their addresses anyway, and is told at once. Without
		// mail the address is taken unconfirmed, so it has to be free now, and
		// saying so cannot be helped: a panel that minds sets up mail, which
		// password resets need anyway.
		cfg, base := s.confirmationMail()
		if (cfg == nil || u.HasAdminPerm(models.AdminPermUsers)) && !s.emailFree(w, email, u.ID) {
			return
		}
		if cfg != nil {
			if !s.sendEmailConfirmation(w, r, cfg, base, u, email) {
				return
			}
			// The address password resets go to: changing it and then asking
			// for a reset is how a stolen session becomes a stolen account.
			s.auditNote(r, 0, "user.email", note.Newf("email_confirmation_sent", note.Params{"email": email}, "confirmation sent to %s", email))
			s.noticeToPreviousAddress(r, u, previous, email, mailtmpl.EmailChangeNotice)
			break
		}
		// Whoever may set anyone's address is taken at their word for their own.
		set := s.Store.ClaimUserEmail
		if u.HasAdminPerm(models.AdminPermUsers) {
			set = s.Store.UpdateUserEmail
		}
		if err := set(u.ID, email); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.audit(r, 0, "user.email", email)
		s.noticeToPreviousAddress(r, u, previous, email, mailtmpl.EmailChangeNotice)
	}
	updated, _ := s.Store.GetUser(u.ID)
	writeJSON(w, http.StatusOK, updated)
}

// emailFree refuses, with a 409, an address another account than except has.
// Taking someone else's address was accepted, and the reset of either account
// then went to whichever was made first.
func (s *Server) emailFree(w http.ResponseWriter, email string, except uint) bool {
	taken, err := s.Store.EmailTaken(email, except)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return false
	}
	if taken {
		writeCode(w, http.StatusConflict, "email_taken", "another account uses this email address")
		return false
	}
	return true
}

// maxEmailLength is the longest address an account has: what its column holds.
const maxEmailLength = 190

// looksLikeEmail is a light sanity check (not full RFC validation): one '@' with
// non-empty local and domain parts, no whitespace, and at most maxEmailLength
// characters.
func looksLikeEmail(s string) bool {
	s = strings.TrimSpace(s)
	at := strings.IndexByte(s, '@')
	return len(s) <= maxEmailLength && at > 0 && at < len(s)-1 && !strings.ContainsAny(s, " \t\r\n")
}

func (s *Server) lookupUser(w http.ResponseWriter, r *http.Request) (*models.User, bool) {
	id, ok := pathID(r, "uid")
	if !ok {
		writeCode(w, http.StatusBadRequest, "invalid_id", "invalid user id")
		return nil, false
	}
	u, err := s.Store.GetUser(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeCode(w, http.StatusNotFound, "user_not_found", "user not found")
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return nil, false
	}
	return u, true
}

// ---- subusers (per-server access grants) ----

// requireOwnerOrAdmin loads the server and ensures the caller owns it (or is
// admin). Managing subusers is reserved to owners/admins, not other subusers.
func (s *Server) requireOwnerOrAdmin(w http.ResponseWriter, r *http.Request) (*models.Server, bool) {
	srv, ok := s.lookupServer(w, r)
	if !ok {
		return nil, false
	}
	u := userFrom(r.Context())
	if u != nil && (u.HasAdminPerm(models.AdminPermServers) || srv.OwnerID == u.ID) {
		if refuseSuspended(w, u, srv) {
			return nil, false
		}
		return srv, true
	}
	// Hide existence from users who can't even view it.
	if s.can(u, srv, models.PermView) {
		writeCode(w, http.StatusForbidden, "owner_only_access", "only the owner can manage access")
	} else {
		writeCode(w, http.StatusNotFound, "server_not_found", "server not found")
	}
	return nil, false
}

// sharing runs change, which gives someone access to a server, while the caller
// may still do so: they own the server or administer it, and it is not suspended.
// The server is held meanwhile, so that it does not change hands.
func (s *Server) sharing(r *http.Request, serverID uint, change func(tx *store.Store, srv *models.Server) error) error {
	return s.Store.AsCaller(callerOf(r), nil, func(tx *store.Store, caller *models.User) error {
		srv, err := tx.HoldServer(serverID)
		if errors.Is(err, store.ErrNotFound) {
			return errServerNotFound
		}
		if err != nil {
			return err
		}
		if admin := caller.HasAdminPerm(models.AdminPermServers); !admin {
			if srv.OwnerID != caller.ID {
				return errServerNotFound
			}
			if srv.Suspended() {
				return &httpErr{http.StatusConflict, apierr.New("server_suspended", "server is suspended by an administrator")}
			}
		}
		return change(tx, srv)
	})
}

var errServerNotFound = &httpErr{http.StatusNotFound, apierr.New("server_not_found", "server not found")}

func (s *Server) handleListAccess(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireOwnerOrAdmin(w, r)
	if !ok {
		return
	}
	as, err := s.Store.ListAccessForServer(srv.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, as)
}

type grantAccessRequest struct {
	Username    string   `json:"username"`
	Permissions []string `json:"permissions"`
}

// cleanPermissions checks the permissions asked for on a server, and returns
// each once, in the order of models.AllPermissions.
func cleanPermissions(in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, apierr.New("permission_required", "at least one permission is required")
	}
	for _, p := range in {
		if !models.ValidPermission(p) {
			p = cutText(p, 40)
			return nil, apierr.Newf("permission_invalid", apierr.Params{"permission": p}, "invalid permission: %s", p)
		}
	}
	var out []string
	for _, p := range models.AllPermissions {
		if slices.Contains(in, p) {
			out = append(out, p)
		}
	}
	return out, nil
}

// cutText is s, or its first max bytes when it is longer, on a character's end.
func cutText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return strings.ToValidUTF8(s[:max], "") + "…"
}

func (s *Server) handleGrantAccess(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireOwnerOrAdmin(w, r)
	if !ok {
		return
	}
	var req grantAccessRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	target, err := s.Store.GetUserByUsername(strings.TrimSpace(req.Username))
	if err != nil {
		writeCode(w, http.StatusNotFound, "user_not_found", "no such user")
		return
	}
	if target.ID == srv.OwnerID {
		writeCode(w, http.StatusBadRequest, "user_already_owner", "user already owns this server")
		return
	}
	perms, err := cleanPermissions(req.Permissions)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	known := s.passwordsKnown(srv.ID, target.ID, perms)
	before, _ := s.Store.GetServerAccess(srv.ID, target.ID)
	if err := s.sharing(r, srv.ID, func(tx *store.Store, now *models.Server) error {
		if target.ID == now.OwnerID {
			return &httpErr{http.StatusBadRequest, apierr.New("user_already_owner", "user already owns this server")}
		}
		return tx.GrantAccess(now.ID, target.ID, perms)
	}); err != nil {
		writeRefusal(w, err)
		return
	}
	s.auditNote(r, srv.ID, "access.grant", note.Newf("access_granted", note.Params{"username": target.Username, "permissions": perms},
		"%s: %s", target.Username, strings.Join(perms, ",")), known)
	if before != nil && before.Has(models.PermSettings) && !slices.Contains(perms, models.PermSettings) {
		s.closeLinks(r, srv)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRevokeAccess(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireOwnerOrAdmin(w, r)
	if !ok {
		return
	}
	uid, ok := pathID(r, "uid")
	if !ok {
		writeCode(w, http.StatusBadRequest, "invalid_id", "invalid user id")
		return
	}
	known := s.passwordsKnown(srv.ID, uid, nil)
	if err := s.Store.RevokeAccess(srv.ID, uid); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.auditNote(r, srv.ID, "access.revoke", note.Newf("access_revoked", note.Params{"user": uid}, "%d", uid), known)
	s.closeLinks(r, srv)
	w.WriteHeader(http.StatusNoContent)
}

// passwordsKnown is what the server's activity adds when an account that could
// read the passwords of its databases no longer may, keeping only the
// permissions keep: they go on working for whoever noted them. Changing them is
// left to the owner, as the game has to be given the new ones.
func (s *Server) passwordsKnown(serverID, userID uint, keep []string) note.Note {
	a, err := s.Store.GetServerAccess(serverID, userID)
	if err != nil || !a.Has(models.PermDatabases) || slices.Contains(keep, models.PermDatabases) {
		return note.Note{}
	}
	if ds, err := s.Store.ListServerDatabases(serverID); err != nil || len(ds) == 0 {
		return note.Note{}
	}
	return note.New("database_passwords_known", "could read the passwords of the server's databases: rotate them")
}

// ---- audit ----

func (s *Server) handleServerAudit(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermView)
	if !ok {
		return
	}
	before, limit := listWindow(r)
	es, err := s.Store.ListAuditForServer(srv.ID, before, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range es {
		es[i].Detail, es[i].Notes = maskInvited(es[i].Action, es[i].Detail), maskInvitedNotes(es[i].Action, es[i].Notes)
	}
	total, _ := s.Store.CountAudit(srv.ID)
	writeCount(w, total)
	writeJSON(w, http.StatusOK, es)
}

func (s *Server) handleGlobalAudit(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermAudit) {
		return
	}
	before, limit := listWindow(r)
	es, err := s.Store.ListAudit(before, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Label each entry with the server it concerns (the global log spans every
	// server, so the action + detail alone don't say which one).
	var ids []uint
	for i := range es {
		if es[i].ServerID != 0 {
			ids = append(ids, es[i].ServerID)
		}
	}
	if names, err := s.Store.ServerSlugsByID(ids); err == nil {
		for i := range es {
			es[i].ServerName = names[es[i].ServerID]
		}
	}
	total, _ := s.Store.CountAudit(0)
	writeCount(w, total)
	writeJSON(w, http.StatusOK, es)
}
