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

// A server that had more databases than the limit before there was one keeps
// them: they are read, their passwords change and they are deleted as before.
// It gets another once it has fewer than the limit, counting those its hosts
// have not dropped yet; a host that is gone for good is deleted, and what it
// still had to drop with it.
func TestAServerOverTheLimitKeepsItsDatabases(t *testing.T) {
	s := newTestStore(t)
	srv := &models.Server{Slug: "old", Namespace: "ns-old"}
	if err := s.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	off := &models.DatabaseHost{Name: "switched off"}
	on := &models.DatabaseHost{Name: "answers"}
	for _, h := range []*models.DatabaseHost{off, on} {
		if err := s.CreateDatabaseHost(h, "pw"); err != nil {
			t.Fatal(err)
		}
	}
	// As the version before left them: no limit was checked.
	const had = models.MaxDatabasesPerServer + 2
	var ids []uint
	for i := range had {
		enc, err := s.sealValue("oldpassword")
		if err != nil {
			t.Fatal(err)
		}
		d := &models.ServerDatabase{ServerID: srv.ID, HostID: off.ID, DatabaseName: fmt.Sprintf("s1_%d", i), Username: fmt.Sprintf("u1_%d", i), Remote: "%", PasswordEnc: enc}
		if err := s.db.Create(d).Error; err != nil {
			t.Fatal(err)
		}
		ids = append(ids, d.ID)
	}
	if ds, err := s.ListServerDatabases(srv.ID); err != nil || len(ds) != had {
		t.Fatalf("listed %d databases (%v), want %d", len(ds), err, had)
	}
	if err := s.RotateServerDatabasePassword(ids[0], "newpassword", func(*models.ServerDatabase, string) error { return nil }); err != nil {
		t.Errorf("rotating one of them = %v", err)
	}
	add := func() error {
		return s.CreateServerDatabase(&models.ServerDatabase{ServerID: srv.ID, HostID: on.ID, DatabaseName: "new", Username: "new", Remote: "%"}, "password")
	}
	if err := add(); !errors.Is(err, ErrTooManyDatabases) {
		t.Errorf("one more = %v, want ErrTooManyDatabases", err)
	}
	// Three deleted while their host is off: it has dropped none.
	for _, id := range ids[:3] {
		if _, err := s.QueueDatabaseDrop(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := add(); !errors.Is(err, ErrTooManyDatabases) {
		t.Errorf("with %d left and 3 not dropped yet = %v, want ErrTooManyDatabases", had-3, err)
	}
	// The host never comes back: its last databases are deleted, then the host.
	for _, id := range ids[3:] {
		if _, err := s.QueueDatabaseDrop(id); err != nil {
			t.Fatal(err)
		}
	}
	if err := add(); !errors.Is(err, ErrTooManyDatabases) {
		t.Errorf("with %d databases a host has not dropped = %v, want ErrTooManyDatabases", had, err)
	}
	if err := s.DeleteDatabaseHost(off.ID); err != nil {
		t.Fatal(err)
	}
	if err := add(); err != nil {
		t.Errorf("once the host is deleted = %v", err)
	}
}
