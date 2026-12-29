package api

import (
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
	"github.com/lolozini/quetzal/internal/store"
)

// Admin roles bundle scoped admin permissions for delegation. Managing them and
// assigning them to users is strictly superadmin territory (requireAdmin): it
// governs the admin-privilege system itself, so a scoped admin must not be able
// to widen their own access. Changing them takes a signed-in session: what a
// role allows is what every account that holds it may do.

// adminPermInfo describes a single admin permission for the UI catalog.
type adminPermInfo struct {
	Key         string `json:"key"`
	Description string `json:"description"`
}

// adminPermCatalog is the authoritative, human-readable list of admin
// permissions, kept in declaration order.
//
// What a permission leads to counts as much as what it names: managing accounts
// includes resetting a user's password, which opens that user's servers too.
var adminPermCatalog = []adminPermInfo{
	{models.AdminPermServers, "Administer every server (view, power, files, settings, delete, suspend)"},
	{models.AdminPermUsers, "Manage user accounts and their quotas, not admin status; resetting a user's password gives access to their servers"},
	{models.AdminPermTemplates, "Import, edit and delete templates (eggs)"},
	{models.AdminPermClusters, "Manage the cluster registry"},
	{models.AdminPermDatabaseHosts, "Manage database hosts"},
	{models.AdminPermNotifications, "Manage global notification channels"},
	{models.AdminPermSettings, "Configure backups and the network settings, and read the email settings (changing them is superadmin-only)"},
	{models.AdminPermAudit, "View the global activity log"},
}

// handleAdminPermissionCatalog returns the catalog of admin permissions so the
// UI can render role editors authoritatively. Available to superadmins.
func (s *Server) handleAdminPermissionCatalog(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, adminPermCatalog)
}

func (s *Server) handleListAdminRoles(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	rs, err := s.Store.ListAdminRoles()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rs)
}

type adminRoleRequest struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
}

// sanitizeAdminPerms validates and de-duplicates a permission list, preserving
// the canonical catalog order.
func sanitizeAdminPerms(in []string) ([]string, error) {
	seen := make(map[string]bool, len(in))
	for _, p := range in {
		if !models.ValidAdminPermission(p) {
			return nil, apierr.Newf("permission_invalid", apierr.Params{"permission": p}, "invalid permission: %s", p)
		}
		seen[p] = true
	}
	out := make([]string, 0, len(seen))
	for _, p := range models.AllAdminPermissions {
		if seen[p] {
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *Server) handleCreateAdminRole(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) || !adminStandingNeedsSession(w, r) {
		return
	}
	var req adminRoleRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 190 {
		writeCode(w, http.StatusBadRequest, "role_name_required", "name is required (<=190 chars)")
		return
	}
	perms, err := sanitizeAdminPerms(req.Permissions)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	role := &models.AdminRole{Name: name, Description: strings.TrimSpace(req.Description), Permissions: perms}
	if err := s.Store.CreateAdminRole(role); err != nil {
		if isUniqueViolation(err) {
			writeCode(w, http.StatusConflict, "role_name_taken", "a role with that name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, 0, "adminrole.create", role.Name)
	writeJSON(w, http.StatusCreated, role)
}

func (s *Server) handleUpdateAdminRole(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) || !adminStandingNeedsSession(w, r) {
		return
	}
	role, ok := s.lookupAdminRole(w, r)
	if !ok {
		return
	}
	var req adminRoleRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 190 {
		writeCode(w, http.StatusBadRequest, "role_name_required", "name is required (<=190 chars)")
		return
	}
	perms, err := sanitizeAdminPerms(req.Permissions)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Store.UpdateAdminRole(role.ID, name, strings.TrimSpace(req.Description), perms); err != nil {
		if isUniqueViolation(err) {
			writeCode(w, http.StatusConflict, "role_name_taken", "a role with that name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, 0, "adminrole.update", name)
	if slices.Contains(role.Permissions, models.AdminPermServers) && !slices.Contains(perms, models.AdminPermServers) {
		us, err := s.Store.ListUsers()
		if err != nil {
			log.Printf("role %s: list its accounts, to look at their servers' links again: %v", name, err)
		}
		for i := range us {
			if us[i].AdminRoleID != nil && *us[i].AdminRoleID == role.ID {
				s.closeLinksOf(r, us[i].ID)
			}
		}
	}
	updated, _ := s.Store.GetAdminRole(role.ID)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteAdminRole(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) || !adminStandingNeedsSession(w, r) {
		return
	}
	role, ok := s.lookupAdminRole(w, r)
	if !ok {
		return
	}
	n, err := s.Store.CountUsersByAdminRole(role.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n > 0 {
		writeErr(w, http.StatusConflict, apierr.Newf("role_in_use", apierr.Params{"users": n}, "role is assigned to %d user(s); reassign them first", n))
		return
	}
	if err := s.Store.DeleteAdminRole(role.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, 0, "adminrole.delete", role.Name)
	w.WriteHeader(http.StatusNoContent)
}

// handleSetUserAdminRole assigns or clears a user's scoped admin role.
func (s *Server) handleSetUserAdminRole(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) || !adminStandingNeedsSession(w, r) {
		return
	}
	target, ok := s.lookupUser(w, r)
	if !ok {
		return
	}
	var req struct {
		RoleID *uint `json:"roleId"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	detail := note.Newf("admin_role_removed", note.Params{"username": target.Username}, "%s: none", target.Username)
	err := s.Store.AsCaller(callerOf(r), []uint{target.ID}, func(tx *store.Store, caller *models.User) error {
		now, err := tx.GetUser(target.ID)
		if err != nil {
			return err
		}
		if !caller.IsAdmin {
			return errAdminRequired
		}
		if now.IsAdmin {
			return &httpErr{http.StatusConflict, apierr.New("superadmin_has_all_permissions", "superadmins already hold every admin permission")}
		}
		if req.RoleID != nil {
			role, err := tx.GetAdminRole(*req.RoleID)
			if errors.Is(err, store.ErrNotFound) {
				return &httpErr{http.StatusBadRequest, apierr.New("role_unknown", "no such role")}
			}
			if err != nil {
				return err
			}
			detail = note.Text(target.Username + ": " + role.Name)
		}
		return tx.SetUserAdminRole(target.ID, req.RoleID)
	})
	if errors.Is(err, store.ErrNotFound) {
		writeCode(w, http.StatusNotFound, "user_not_found", "user not found")
		return
	}
	if err != nil {
		writeRefusal(w, err)
		return
	}
	s.auditNote(r, 0, "user.adminrole", detail)
	s.closeLinksOf(r, target.ID)
	updated, _ := s.Store.GetUser(target.ID)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) lookupAdminRole(w http.ResponseWriter, r *http.Request) (*models.AdminRole, bool) {
	id, ok := pathID(r, "rid")
	if !ok {
		writeCode(w, http.StatusBadRequest, "invalid_id", "invalid role id")
		return nil, false
	}
	role, err := s.Store.GetAdminRole(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeCode(w, http.StatusNotFound, "role_not_found", "role not found")
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return nil, false
	}
	return role, true
}

// isUniqueViolation reports whether err is a unique-constraint violation, across
// SQLite and Postgres (matched by message since drivers differ).
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique") || strings.Contains(msg, "duplicate")
}
