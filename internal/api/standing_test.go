package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/lolozini/quetzal/internal/models"
)

// signedIn is a request of u's, from a session of its own.
func signedIn(t *testing.T, s *Server, u *models.User, method, body string) *http.Request {
	t.Helper()
	token := "session-" + u.Username + "-" + t.Name()
	if _, err := s.Store.GetSession(hashToken(token)); err != nil {
		if err := s.Store.CreateSession(&models.Session{Token: hashToken(token), UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}, u.PasswordHash); err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, "/", strings.NewReader(body))
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	fresh, err := s.Store.GetUser(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	return asUser(r, fresh)
}

// justBeforeTheWrite runs change once, when the handler under test is through
// with its first checks and opens the transaction it writes in.
func justBeforeTheWrite(t *testing.T, s *Server, change func(db *gorm.DB)) {
	t.Helper()
	done := false
	name := "test:before_write:" + t.Name()
	if err := s.Store.DB().Callback().Query().Before("gorm:query").Register(name, func(tx *gorm.DB) {
		_, locking := tx.Statement.Clauses["FOR"]
		if done || !locking {
			return
		}
		done = true
		// Through the same transaction, before its first read: to it, what
		// another one committed just before it began.
		change(tx.Session(&gorm.Session{NewDB: true, SkipHooks: true}))
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.Store.DB().Callback().Query().Remove(name)
		if !done {
			t.Error("the change was never made: the handler wrote outside a transaction, or not at all")
		}
	})
}

// An account's standing, and the caller's, are read as the change is written.
func TestAccountChangesDependOnTheStandingAtTheWrite(t *testing.T) {
	const newPassword = `{"password":"password456"}`
	set := func(id uint, column string, v any) func(*gorm.DB) {
		return func(db *gorm.DB) {
			db.Exec("UPDATE users SET "+column+" = ? WHERE id = ?", v, id)
		}
	}
	type accounts struct{ boss, helper, alice *models.User }
	for name, c := range map[string]struct {
		handler func(*Server) http.HandlerFunc
		body    string
		by      func(accounts) *models.User
		on      func(accounts) *models.User
		change  func(a accounts, role uint) func(*gorm.DB)
		status  int
	}{
		"password of an account just given a role": {
			func(s *Server) http.HandlerFunc { return s.handleUpdateUser }, newPassword,
			func(a accounts) *models.User { return a.helper }, func(a accounts) *models.User { return a.alice },
			func(a accounts, role uint) func(*gorm.DB) { return set(a.alice.ID, "admin_role_id", role) }, http.StatusForbidden},
		"quotas of an account just made superadmin": {
			func(s *Server) http.HandlerFunc { return s.handleUpdateUser }, `{"maxServers":3}`,
			func(a accounts) *models.User { return a.helper }, func(a accounts) *models.User { return a.alice },
			func(a accounts, _ uint) func(*gorm.DB) { return set(a.alice.ID, "is_admin", true) }, http.StatusForbidden},
		"two-factor of an account just given a role": {
			func(s *Server) http.HandlerFunc { return s.handleAdminDisable2FA }, "",
			func(a accounts) *models.User { return a.helper }, func(a accounts) *models.User { return a.alice },
			func(a accounts, role uint) func(*gorm.DB) { return set(a.alice.ID, "admin_role_id", role) }, http.StatusForbidden},
		"deletion of an account just given a role": {
			func(s *Server) http.HandlerFunc { return s.handleDeleteUser }, "",
			func(a accounts) *models.User { return a.helper }, func(a accounts) *models.User { return a.alice },
			func(a accounts, role uint) func(*gorm.DB) { return set(a.alice.ID, "admin_role_id", role) }, http.StatusForbidden},
		"an account's own quotas by a superadmin just demoted": {
			func(s *Server) http.HandlerFunc { return s.handleUpdateUser }, `{"maxServers":-1}`,
			func(a accounts) *models.User { return a.boss }, func(a accounts) *models.User { return a.boss },
			func(a accounts, _ uint) func(*gorm.DB) { return set(a.boss.ID, "is_admin", false) }, http.StatusForbidden},
		"a superadmin made by one just demoted": {
			func(s *Server) http.HandlerFunc { return s.handleCreateUser }, `{"username":"second","password":"password456","isAdmin":true}`,
			func(a accounts) *models.User { return a.boss }, func(a accounts) *models.User { return a.boss },
			func(a accounts, _ uint) func(*gorm.DB) { return set(a.boss.ID, "is_admin", false) }, http.StatusForbidden},
		"a superadmin made from a session just ended": {
			func(s *Server) http.HandlerFunc { return s.handleCreateUser }, `{"username":"second","password":"password456","isAdmin":true}`,
			func(a accounts) *models.User { return a.boss }, func(a accounts) *models.User { return a.boss },
			func(accounts, uint) func(*gorm.DB) {
				return func(db *gorm.DB) { db.Exec("DELETE FROM sessions") }
			}, http.StatusUnauthorized},
	} {
		t.Run(name, func(t *testing.T) {
			s, alice := identityServer(t)
			role := &models.AdminRole{Name: "helpers", Permissions: []string{models.AdminPermUsers}}
			if err := s.Store.CreateAdminRole(role); err != nil {
				t.Fatal(err)
			}
			a := accounts{uploadUser(t, s.Store, "boss"), uploadUser(t, s.Store, "helper"), alice}
			if err := s.Store.DB().Exec("UPDATE users SET is_admin = ? WHERE id = ?", true, a.boss.ID).Error; err != nil {
				t.Fatal(err)
			}
			if err := s.Store.SetUserAdminRole(a.helper.ID, &role.ID); err != nil {
				t.Fatal(err)
			}
			if err := s.Store.EnableUserTOTP(a.alice.ID, nil); err != nil {
				t.Fatal(err)
			}
			r := signedIn(t, s, c.by(a), http.MethodPatch, c.body)
			r.SetPathValue("uid", fmt.Sprint(c.on(a).ID))
			justBeforeTheWrite(t, s, c.change(a, role.ID))
			w := httptest.NewRecorder()
			c.handler(s)(w, r)
			if w.Code != c.status {
				t.Errorf("answered %d %s, want %d", w.Code, w.Body, c.status)
			}
			got, err := s.Store.GetUser(a.alice.ID)
			if err != nil {
				t.Fatalf("the account is gone: %v", err)
			}
			if got.PasswordHash != alice.PasswordHash || !got.TOTPEnabled || got.MaxServers != alice.MaxServers {
				t.Error("the account was changed")
			}
			if n, _ := s.Store.CountUsers(); n != 3 {
				t.Errorf("%d accounts, want the 3 there were", n)
			}
		})
	}
}

// A field that a request leaves out keeps the value it has at the write.
func TestAnAccountKeepsWhatARequestLeavesOut(t *testing.T) {
	s, alice := identityServer(t)
	boss := uploadUser(t, s.Store, "boss")
	if err := s.Store.DB().Exec("UPDATE users SET is_admin = ? WHERE id = ?", true, boss.ID).Error; err != nil {
		t.Fatal(err)
	}
	r := signedIn(t, s, boss, http.MethodPatch, `{"maxServers":3}`)
	r.SetPathValue("uid", fmt.Sprint(alice.ID))
	justBeforeTheWrite(t, s, func(db *gorm.DB) {
		db.Exec("UPDATE users SET is_admin = ?, max_memory_mb = 77 WHERE id = ?", true, alice.ID)
	})
	w := httptest.NewRecorder()
	s.handleUpdateUser(w, r)
	got, _ := s.Store.GetUser(alice.ID)
	if w.Code != http.StatusOK || !got.IsAdmin || got.MaxMemoryMB != 77 || got.MaxServers != 3 {
		t.Errorf("answered %d; superadmin %v, memory %d, servers %d, want what another request set kept", w.Code, got.IsAdmin, got.MaxMemoryMB, got.MaxServers)
	}
}
