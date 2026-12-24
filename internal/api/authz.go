package api

import (
	"log"
	"net/http"
	"slices"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
)

// can reports whether a user holds a permission on a server. Admins and the
// owner hold all permissions; subusers hold their granted subset.
func (s *Server) can(u *models.User, srv *models.Server, perm string) bool {
	if u == nil {
		return false
	}
	if u.HasAdminPerm(models.AdminPermServers) || srv.OwnerID == u.ID {
		return true
	}
	acc, err := s.Store.GetServerAccess(srv.ID, u.ID)
	if err != nil {
		return false
	}
	return acc.Has(perm)
}

// serverView is a server as the API answers one user about it: with what that
// user may do on it. The panel showed the owner's page to everyone and let the
// API refuse: a subuser given the files saw no Files tab, and one without
// power saw power buttons that answered 403.
type serverView struct {
	*models.Server
	// MyPermissions is every permission for the owner and the servers'
	// administrators, a subuser's grant otherwise.
	MyPermissions []string `json:"myPermissions"`
}

func (s *Server) viewOf(u *models.User, srv *models.Server) serverView {
	perms := s.permissionsOn(u, srv)
	if !slices.Contains(perms, models.PermSettings) {
		srv = withoutEnv(srv)
	} else if !u.HasAdminPerm(models.AdminPermServers) {
		cp := *srv
		cp.Env = shownEnv(srv.Env, s.shownVariables()(srv.TemplateID))
		srv = &cp
	}
	if srv.Status.CrashLog != "" && !slices.Contains(perms, models.PermConsole) {
		srv = withoutCrashLog(srv)
	}
	return serverView{Server: srv, MyPermissions: perms}
}

// withoutEnv is srv with its environment left out, for a reader who may not
// change it (PermSettings). A variable an imported egg did not mark secret is
// kept there in clear -- an RCON or admin password, a Steam login -- and a
// subuser allowed only to see the server read it whole.
func withoutEnv(srv *models.Server) *models.Server {
	cp := *srv
	cp.Env = nil
	return &cp
}

// shownVariables returns the names of the variables a template shows its
// servers' owners, by template, each template read once.
func (s *Server) shownVariables() func(templateID uint) map[string]bool {
	seen := map[uint]map[string]bool{}
	return func(id uint) map[string]bool {
		if shown, ok := seen[id]; ok {
			return shown
		}
		shown := map[string]bool{}
		if t, err := s.Store.GetTemplate(id); err == nil {
			for _, v := range t.Variables {
				if !v.Hidden() {
					shown[v.EnvVariable] = true
				}
			}
		}
		seen[id] = shown
		return shown
	}
}

// shownEnv is the part of env that shown names. A variable the template no
// longer declares is left out: nothing says any more whether it was hidden.
func shownEnv(env map[string]string, shown map[string]bool) map[string]string {
	out := map[string]string{}
	for k, v := range env {
		if shown[k] {
			out[k] = v
		}
	}
	return out
}

// withoutCrashLog is srv without the line of its game's log that its status
// keeps after a crash. A log is console data, which can echo the server's
// secret variables, and a reader without the console is not given it.
func withoutCrashLog(srv *models.Server) *models.Server {
	cp := *srv
	cp.Status.CrashLog = ""
	return &cp
}

// permissionsOn lists the permissions u holds on srv, as can decides them.
func (s *Server) permissionsOn(u *models.User, srv *models.Server) []string {
	out := []string{}
	if u == nil {
		return out
	}
	if u.HasAdminPerm(models.AdminPermServers) || srv.OwnerID == u.ID {
		return append(out, models.AllPermissions...)
	}
	acc, err := s.Store.GetServerAccess(srv.ID, u.ID)
	if err != nil {
		return out
	}
	for _, p := range models.AllPermissions {
		if acc.Has(p) {
			out = append(out, p)
		}
	}
	return out
}

// requireServer loads the server in the path and checks the current user holds
// `perm` on it. To avoid leaking existence, a user with no access at all gets
// 404; one who can view but lacks the specific permission gets 403, and 409
// for anything but viewing while the server is suspended.
func (s *Server) requireServer(w http.ResponseWriter, r *http.Request, perm string) (*models.Server, bool) {
	srv, ok := s.lookupServer(w, r)
	if !ok {
		return nil, false
	}
	u := userFrom(r.Context())
	if s.can(u, srv, perm) {
		if perm != models.PermView && refuseSuspended(w, u, srv) {
			return nil, false
		}
		return srv, true
	}
	if s.can(u, srv, models.PermView) {
		writeCode(w, http.StatusForbidden, "permission_denied", "insufficient permissions")
	} else {
		writeCode(w, http.StatusNotFound, "server_not_found", "server not found")
	}
	return nil, false
}

// refuseSuspended answers 409 and returns true when an administrator has
// suspended srv and u is not one. A suspended server is frozen for its owner and
// subusers until the suspension is lifted: they may look at it and nothing more.
// Only power and files used to be refused, so the owner of a server suspended
// for abuse could still delete it, data and all, before anyone looked into it,
// or rotate its backups out one "Backup now" at a time.
func refuseSuspended(w http.ResponseWriter, u *models.User, srv *models.Server) bool {
	if !srv.Suspended() || u.HasAdminPerm(models.AdminPermServers) {
		return false
	}
	writeCode(w, http.StatusConflict, "server_suspended", "server is suspended by an administrator")
	return true
}

// requireAdmin gates an action to superadmins (User.IsAdmin). Reserved for
// managing the admin-privilege system itself (admin roles, granting/revoking
// admin status). Capability-scoped actions use requireAdminPerm instead.
func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	u := userFrom(r.Context())
	if u == nil || !u.IsAdmin {
		writeCode(w, http.StatusForbidden, "admin_required", "admin privileges required")
		return false
	}
	return true
}

// isSuperadmin gates one part of an action that requireAdminPerm allows. A
// delegated permission lets its holder manage something, never read every
// tenant's data or secrets through it, so what decides where those go or which
// code handles them is the superadmin's.
func isSuperadmin(r *http.Request) bool {
	u := userFrom(r.Context())
	return u != nil && u.IsAdmin
}

// requireAdminPerm gates an action to users holding a specific admin permission.
// Superadmins hold all of them; scoped admins hold the subset from their role.
func (s *Server) requireAdminPerm(w http.ResponseWriter, r *http.Request, perm string) bool {
	if u := userFrom(r.Context()); u.HasAdminPerm(perm) {
		return true
	}
	writeCode(w, http.StatusForbidden, "admin_required", "admin privileges required")
	return false
}

// audit records a mutating action (best-effort; failures never block) and emits
// a matching event so the action can fan out to notification channels.
func (s *Server) audit(r *http.Request, serverID uint, action, detail string) {
	s.auditNote(r, serverID, action, note.Text(detail))
}

// auditNote is audit for a detail that is a sentence, or a value the panel
// words in the reader's language. A name or a path goes to audit.
func (s *Server) auditNote(r *http.Request, serverID uint, action string, said ...note.Note) {
	u := userFrom(r.Context())
	l := note.Of(said...)
	e := &models.AuditEntry{ServerID: serverID, Action: action, Detail: l.String(), Notes: l.Coded()}
	if u != nil {
		e.UserID = u.ID
		e.Username = u.Username
	}
	if err := s.Store.AddAudit(e); err != nil {
		log.Printf("audit: %s by user %d on server %d not recorded: %v", action, e.UserID, serverID, err)
	}
	s.emit(r, serverID, action, l, nil)
}

// emit appends an event and, when notifications are enabled, nudges the
// dispatcher for prompt delivery. Best-effort: failures never block the action.
// For server-scoped events the server slug is prepended to the message so
// notifications read naturally without a lookup downstream.
func (s *Server) emit(r *http.Request, serverID uint, eventType string, said note.List, data map[string]string) {
	message := said.String()
	e := &models.Event{ServerID: serverID, Type: eventType, Message: message, Notes: said.Coded(), Data: data}
	if u := userFrom(r.Context()); u != nil {
		e.UserID = u.ID
		e.Username = u.Username
	}
	if serverID != 0 {
		if srv, err := s.Store.GetServer(serverID); err == nil {
			if message != "" {
				e.Message = srv.Slug + ": " + message
			} else {
				e.Message = srv.Slug
			}
		}
	}
	if err := s.Store.AddEvent(e); err != nil {
		log.Printf("event: %s by user %d on server %d not recorded: %v", eventType, e.UserID, serverID, err)
		return
	}
	if s.Dispatch != nil {
		s.Dispatch.Notify()
	}
}

// onOff is what the activity says of a switch, in the words its action has
// always used.
func onOff(on bool, yes, no string) note.Note {
	if on {
		return note.New("turned_on", yes)
	}
	return note.New("turned_off", no)
}
