package api_test

import (
	"errors"
	"net/http"
	"testing"

	"gorm.io/gorm"

	"github.com/lolozini/quetzal/internal/models"
)

// The rows hanging on a server were deleted one by one, and its databases
// dropped, before the server's own: when that last write failed, the server
// lived on without its databases, schedules, backups or members.
func TestAServerThatCouldNotBeDeletedKeepsEverything(t *testing.T) {
	srv, admin, st, _, _ := newTestServerFull(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})

	s := &models.Server{Slug: "keeps", Namespace: "quetzal-srv-keeps", DesiredState: models.StateStopped}
	if err := st.CreateServer(s); err != nil {
		t.Fatal(err)
	}
	host := &models.DatabaseHost{Name: "db", Host: "127.0.0.1", Port: 1, AdminUser: "root"}
	if err := st.CreateDatabaseHost(host, "pw"); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateServerDatabase(&models.ServerDatabase{
		ServerID: s.ID, HostID: host.ID, DatabaseName: "s1_x", Username: "u1_x", Remote: "%",
	}, "pw"); err != nil {
		t.Fatal(err)
	}
	for _, row := range []any{
		&models.Schedule{ServerID: s.ID, Name: "nightly"},
		&models.Backup{ServerID: s.ID, Direction: models.DirBackup, Phase: models.BackupSucceeded},
		&models.ServerAccess{ServerID: s.ID, UserID: 99},
		&models.NotificationChannel{ServerID: s.ID, Name: "mine"},
	} {
		if err := st.DB().Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	owned := map[string]any{
		"databases": &models.ServerDatabase{}, "schedules": &models.Schedule{}, "backups": &models.Backup{},
		"members": &models.ServerAccess{}, "channels": &models.NotificationChannel{},
	}
	count := func(model any) int64 {
		t.Helper()
		var n int64
		if err := st.DB().Model(model).Where("server_id = ?", s.ID).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	del := func() int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/servers/"+itoa(s.ID), nil)
		resp, err := admin.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	refuse := true
	if err := st.DB().Callback().Delete().Before("gorm:delete").Register("test:refuse", func(tx *gorm.DB) {
		if refuse && tx.Statement.Table == "servers" {
			_ = tx.AddError(errors.New("disk full"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	if code := del(); code != http.StatusInternalServerError {
		t.Fatalf("delete whose last write fails = %d, want 500", code)
	}
	for name, model := range owned {
		if n := count(model); n != 1 {
			t.Errorf("the server is still there, with %d %s, want 1", n, name)
		}
	}
	audits, err := st.ListAudit(0, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range audits {
		if a.Action == "server.delete" {
			t.Error("a deletion that did not happen was recorded")
		}
	}

	refuse = false
	if code := del(); code != http.StatusNoContent {
		t.Fatalf("delete = %d, want 204", code)
	}
	for name, model := range owned {
		if n := count(model); n != 0 {
			t.Errorf("the server is gone, and %d %s are left", n, name)
		}
	}
	// Nothing listens on the host: what it still holds is remembered.
	left, err := st.DatabaseCleanupsOf("keeps")
	if err != nil || len(left) != 1 || left[0].DatabaseName != "s1_x" || left[0].Attempts != 1 {
		t.Errorf("databases still to drop = %+v (%v), want s1_x after one attempt", left, err)
	}
}
