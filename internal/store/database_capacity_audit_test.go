package store

import (
	"errors"
	"fmt"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/testdb"
)

func TestDatabaseHostCapacityAcrossStoreConnections(t *testing.T) {
	cfg := Config{Driver: Driver(testdb.Driver()), DSN: testdb.DSN(t, "capacity.db"), Silent: true}
	first, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Migrate(); err != nil {
		t.Fatal(err)
	}
	second, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := &models.DatabaseHost{Name: "single-slot", Kind: models.DBHostExternal, MaxDatabases: 1}
	if err := first.CreateDatabaseHost(h, "password"); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for i, st := range []*Store{first, second} {
		go func(i int, st *Store) {
			<-start
			results <- st.CreateServerDatabase(&models.ServerDatabase{ServerID: 1, HostID: h.ID, DatabaseName: fmt.Sprintf("db%d", i), Username: fmt.Sprintf("user%d", i), Remote: "%"}, "password")
		}(i, st)
	}
	close(start)
	succeeded := 0
	for range 2 {
		if err := <-results; err == nil {
			succeeded++
		} else if !errors.Is(err, ErrDatabaseHostFull) {
			t.Errorf("unexpected reservation error: %v", err)
		}
	}
	if succeeded != 1 {
		t.Errorf("created %d databases with capacity 1", succeeded)
	}
	n, err := first.CountDatabasesOnHost(h.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("stored databases = %d, want 1", n)
	}
}

// A server has so many databases at most, on all hosts together. One deleted
// from the panel counts, for the server and its host, until the host drops it.
func TestAServersDatabasesAreLimited(t *testing.T) {
	s := newTestStore(t)
	srv := &models.Server{Slug: "many", Namespace: "ns-many"}
	other := &models.Server{Slug: "other", Namespace: "ns-other"}
	for _, x := range []*models.Server{srv, other} {
		if err := s.CreateServer(x); err != nil {
			t.Fatal(err)
		}
	}
	hosts := [2]*models.DatabaseHost{{Name: "a", MaxDatabases: models.MaxDatabasesPerServer}, {Name: "b"}}
	for _, h := range hosts {
		if err := s.CreateDatabaseHost(h, "pw"); err != nil {
			t.Fatal(err)
		}
	}
	add := func(serverID uint, h *models.DatabaseHost) (*models.ServerDatabase, error) {
		d := &models.ServerDatabase{ServerID: serverID, HostID: h.ID, DatabaseName: "db", Username: "u", Remote: "%"}
		return d, s.CreateServerDatabase(d, "password")
	}
	var last *models.ServerDatabase
	for i := range models.MaxDatabasesPerServer {
		d, err := add(srv.ID, hosts[0])
		if err != nil {
			t.Fatalf("database %d: %v", i+1, err)
		}
		last = d
	}
	if _, err := add(srv.ID, hosts[1]); !errors.Is(err, ErrTooManyDatabases) {
		t.Errorf("one more, on another host = %v, want ErrTooManyDatabases", err)
	}
	if _, err := add(other.ID, hosts[1]); err != nil {
		t.Errorf("another server's = %v", err)
	}
	left, err := s.QueueDatabaseDrop(last.ID)
	if err != nil || left.Slug != "many" || left.DatabaseName != "db" || left.HostID != hosts[0].ID {
		t.Fatalf("queued %+v (%v)", left, err)
	}
	if _, err := add(srv.ID, hosts[1]); !errors.Is(err, ErrTooManyDatabases) {
		t.Errorf("before the drop = %v, want ErrTooManyDatabases", err)
	}
	if _, err := add(other.ID, hosts[0]); !errors.Is(err, ErrDatabaseHostFull) {
		t.Errorf("on the host, before the drop = %v, want ErrDatabaseHostFull", err)
	}
	if err := s.FinishDatabaseCleanup(left.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := add(srv.ID, hosts[0]); err != nil {
		t.Errorf("after the drop = %v", err)
	}
}
