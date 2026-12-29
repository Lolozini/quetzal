package store

import (
	"errors"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// A host is not removed while it holds a server's database.
func TestDeletingADatabaseHostInUseIsRefused(t *testing.T) {
	s := newTestStore(t)
	h := &models.DatabaseHost{Name: "h", Kind: models.DBHostExternal, Host: "db", Port: 3306}
	if err := s.CreateDatabaseHost(h, "pw"); err != nil {
		t.Fatal(err)
	}
	srv := &models.Server{Slug: "a", Namespace: "quetzal-srv-a"}
	if err := s.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateServerDatabase(&models.ServerDatabase{ServerID: srv.ID, HostID: h.ID, DatabaseName: "d", Username: "u"}, "pw"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteDatabaseHost(h.ID); !errors.Is(err, ErrDatabaseHostInUse) {
		t.Errorf("delete = %v, want ErrDatabaseHostInUse", err)
	}
	if _, err := s.GetDatabaseHost(h.ID); err != nil {
		t.Errorf("the host is gone: %v", err)
	}
}
