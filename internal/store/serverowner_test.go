package store

import (
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// A channel people read counts a server's events against its owner, which
// each of the server's events records; a server since deleted, or none, has
// none.
func TestServerOwner(t *testing.T) {
	s := newTestStore(t)
	u := &models.User{Username: "owner", PasswordHash: "x"}
	if err := s.CreateUser(u); err != nil {
		t.Fatalf("user: %v", err)
	}
	srv := &models.Server{Slug: "owned", Namespace: "ns-owned", OwnerID: u.ID}
	if err := s.CreateServer(srv); err != nil {
		t.Fatalf("server: %v", err)
	}
	if got, err := s.ServerOwner(srv.ID); err != nil || got != u.ID {
		t.Errorf("ServerOwner = %d, %v; want %d", got, err, u.ID)
	}
	if got, err := s.ServerOwner(0); err != nil || got != 0 {
		t.Errorf("ServerOwner(0) = %d, %v; want 0", got, err)
	}
	e := &models.Event{ServerID: srv.ID, Type: "server.power", UserID: 99}
	if err := s.AddEvent(e); err != nil {
		t.Fatalf("event: %v", err)
	}
	if e.OwnerID != u.ID {
		t.Errorf("a server's event recorded owner %d, want %d", e.OwnerID, u.ID)
	}
	if err := s.DeleteServer(srv.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if got, err := s.ServerOwner(srv.ID); err != nil || got != 0 {
		t.Errorf("a deleted server's owner = %d, %v; want 0", got, err)
	}
}

// Deleting a server records its namespace, which orphan collection then knows
// the panel let go of.
func TestDeletingAServerLeavesATombstone(t *testing.T) {
	s := newTestStore(t)
	srv := &models.Server{Slug: "gone-a1b2", Namespace: "quetzal-srv-gone-a1b2"}
	if err := s.CreateServer(srv); err != nil {
		t.Fatalf("server: %v", err)
	}
	if got, err := s.ServerTombstones(); err != nil || got[srv.Namespace] {
		t.Fatalf("a live server has a tombstone: %v, %v", got, err)
	}
	if err := s.DeleteServer(srv.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if got, err := s.ServerTombstones(); err != nil || !got[srv.Namespace] {
		t.Errorf("a deleted server left no tombstone: %v, %v", got, err)
	}
}
