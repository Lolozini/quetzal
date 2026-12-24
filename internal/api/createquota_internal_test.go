package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
	"github.com/lolozini/quetzal/internal/testdb"
	"github.com/lolozini/quetzal/templates"
)

// A creation is held to the account as it is when the server is written, not as
// the request found it.
func TestACreationIsHeldToTheAccountAsItIs(t *testing.T) {
	st, err := store.Open(store.Config{Driver: store.Driver(testdb.Driver()), DSN: testdb.DSN(t, "create.db"), Silent: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := templates.Seed(st); err != nil {
		t.Fatal(err)
	}
	s := New(st, fake.NewSimpleClientset(), &rest.Config{})
	create := func(u *models.User) int {
		r := httptest.NewRequest(http.MethodPost, "/api/servers", strings.NewReader(`{"name":"s","template":"generic-process","memory":"512Mi"}`))
		w := httptest.NewRecorder()
		s.handleCreateServer(w, r.WithContext(context.WithValue(r.Context(), userCtxKey, u)))
		return w.Code
	}
	other := uploadUser(t, st, "other")
	for name, c := range map[string]struct {
		admin  bool
		change func(id uint) error
		want   int
	}{
		"unchanged":       {false, func(uint) error { return nil }, http.StatusCreated},
		"quota lowered":   {false, func(id uint) error { return st.UpdateUserAdminFields(id, false, 0, -1, -1, -1) }, http.StatusForbidden},
		"no longer admin": {true, func(id uint) error { return st.UpdateUserAdminFields(id, false, 0, -1, -1, -1) }, http.StatusForbidden},
		"account deleted": {false, func(id uint) error { return st.DeleteUser(id, other.ID) }, http.StatusUnauthorized},
		"administrator":   {true, func(uint) error { return nil }, http.StatusCreated},
	} {
		u := &models.User{Username: strings.ReplaceAll(name, " ", "-"), IsAdmin: c.admin, MaxServers: -1, MaxMemoryMB: -1, MaxCPUMilli: -1, MaxStorageMB: -1}
		if err := st.CreateUser(u); err != nil {
			t.Fatal(err)
		}
		stale, err := st.GetUser(u.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.change(u.ID); err != nil {
			t.Fatal(err)
		}
		if got := create(stale); got != c.want {
			t.Errorf("%s: creation = %d, want %d", name, got, c.want)
		}
	}
}
