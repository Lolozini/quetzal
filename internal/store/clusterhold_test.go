package store

import (
	"errors"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// A cluster and what is put on it are decided one after the other: a cluster in
// use stays, and nothing goes to one that was deleted.
func TestAClusterGoesOnlyWhenNothingUsesIt(t *testing.T) {
	s := newTestStore(t)
	cluster := func(slug string) *models.Cluster {
		t.Helper()
		c := &models.Cluster{Slug: slug, Name: slug}
		if err := s.db.Create(c).Error; err != nil {
			t.Fatal(err)
		}
		return c
	}
	owner := &models.User{Username: "owner", PasswordHash: "x"}
	if err := s.db.Create(owner).Error; err != nil {
		t.Fatal(err)
	}
	anyone := func(*models.User, []models.Server) error { return nil }
	home, target, gone := cluster("home"), cluster("target"), cluster("gone")

	srv := &models.Server{Slug: "a", Namespace: "a", OwnerID: owner.ID, ClusterID: home.ID}
	if err := s.CreateServerChecked(srv, anyone); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCluster(home.ID); !errors.Is(err, ErrClusterHasServers) {
		t.Errorf("delete a cluster with a server = %v", err)
	}
	if err := s.DeleteCluster(gone.ID); err != nil {
		t.Fatalf("delete an unused cluster = %v", err)
	}
	if err := s.CreateServerChecked(&models.Server{Slug: "b", Namespace: "b", OwnerID: owner.ID, ClusterID: gone.ID}, anyone); !errors.Is(err, ErrClusterGone) {
		t.Errorf("create a server on a deleted cluster = %v", err)
	}
	if _, err := s.BeginServerTransfer(srv.ID, gone.ID, time.Now()); !errors.Is(err, ErrClusterGone) {
		t.Errorf("move a server to a deleted cluster = %v", err)
	}
	if _, err := s.BeginServerTransfer(srv.ID, target.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCluster(target.ID); !errors.Is(err, ErrClusterInTransfer) {
		t.Errorf("delete the cluster a server moves to = %v", err)
	}
}
