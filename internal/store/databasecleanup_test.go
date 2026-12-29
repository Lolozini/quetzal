package store

import (
	"errors"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

func TestADeletedServersDatabasesAreQueuedForTheirHost(t *testing.T) {
	s := newTestStore(t)
	srv := &models.Server{Slug: "gone", Namespace: "ns-gone"}
	other := &models.Server{Slug: "stays", Namespace: "ns-stays"}
	for _, x := range []*models.Server{srv, other} {
		if err := s.CreateServer(x); err != nil {
			t.Fatal(err)
		}
	}
	host := &models.DatabaseHost{Name: "h", Host: "db.example", Port: 3306, AdminUser: "root"}
	if err := s.CreateDatabaseHost(host, "pw"); err != nil {
		t.Fatal(err)
	}
	for _, d := range []*models.ServerDatabase{
		{ServerID: srv.ID, HostID: host.ID, DatabaseName: "s1_a", Username: "u1_a", Remote: "%"},
		{ServerID: other.ID, HostID: host.ID, DatabaseName: "s2_b", Username: "u2_b", Remote: "%"},
	} {
		if err := s.CreateServerDatabase(d, "pw"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteServer(srv.ID); err != nil {
		t.Fatal(err)
	}
	if kept, err := s.ListServerDatabases(other.ID); err != nil || len(kept) != 1 {
		t.Fatalf("the other server's databases = %v (%v)", kept, err)
	}
	now := time.Now()
	if due, err := s.DueDatabaseCleanups(now); err != nil || len(due) != 0 {
		t.Errorf("due at once = %v (%v); the panel drops them first", due, err)
	}
	later := now.Add(2 * cleanupHeadStart)
	due, err := s.DueDatabaseCleanups(later)
	if err != nil || len(due) != 1 {
		t.Fatalf("due later = %v (%v), want one", due, err)
	}
	if d := due[0]; d.Slug != "gone" || d.HostID != host.ID || d.DatabaseName != "s1_a" || d.Username != "u1_a" || d.Remote != "%" {
		t.Errorf("queued %+v", d)
	}
	if err := s.PostponeDatabaseCleanup(due[0].ID, later.Add(time.Hour), "refused"); err != nil {
		t.Fatal(err)
	}
	if again, err := s.DueDatabaseCleanups(later); err != nil || len(again) != 0 {
		t.Errorf("postponed, and still due: %v (%v)", again, err)
	}
	again, err := s.DueDatabaseCleanups(later.Add(2 * time.Hour))
	if err != nil || len(again) != 1 || again[0].Attempts != 1 || again[0].LastError != "refused" {
		t.Errorf("after an hour = %+v (%v)", again, err)
	}
	// A host that is removed, once no server has a database there, takes what it
	// was owed with it.
	if err := s.db.Where("server_id = ?", other.ID).Delete(&models.ServerDatabase{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteDatabaseHost(host.ID); err != nil {
		t.Fatal(err)
	}
	if left, err := s.DatabaseCleanupsOf("gone"); err != nil || len(left) != 0 {
		t.Errorf("left for a host that is gone: %v (%v)", left, err)
	}
}

// ID 0 is no server, but it is what a panel-wide notification channel carries
// where a server's has its ID: deleting "server 0" took them all.
func TestDeletingNoServerDeletesNothing(t *testing.T) {
	s := newTestStore(t)
	if err := s.db.Create(&models.NotificationChannel{Name: "panel-wide", Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteServer(0); !errors.Is(err, ErrNotFound) {
		t.Errorf("DeleteServer(0) = %v, want ErrNotFound", err)
	}
	var n int64
	if err := s.db.Model(&models.NotificationChannel{}).Count(&n).Error; err != nil || n != 1 {
		t.Errorf("%d panel-wide channels left (%v), want 1", n, err)
	}
}
