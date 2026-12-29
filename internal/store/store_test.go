package store

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/testdb"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(Config{
		Driver:    Driver(testdb.Driver()),
		DSN:       testdb.DSN(t, "test.db"),
		Silent:    true,
		SecretKey: []byte("0123456789abcdef0123456789abcdef"),
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := s.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return s
}

func TestSetDesiredStateKeepsStatus(t *testing.T) {
	s := newTestStore(t)
	srv := &models.Server{Slug: "p", Namespace: "ns", DesiredState: models.StateRunning}
	if err := s.CreateServer(srv); err != nil {
		t.Fatalf("create: %v", err)
	}
	// Controller writes status...
	if err := s.UpdateServerStatus(srv.ID, models.Status{Phase: models.PhaseRunning}); err != nil {
		t.Fatalf("status: %v", err)
	}
	// ...then a power action changes only desiredState.
	if err := s.SetDesiredState(srv.ID, models.StateStopped); err != nil {
		t.Fatalf("set state: %v", err)
	}
	got, _ := s.GetServer(srv.ID)
	if got.DesiredState != models.StateStopped {
		t.Errorf("desiredState = %q, want Stopped", got.DesiredState)
	}
	if got.Status.Phase != models.PhaseRunning {
		t.Errorf("status was clobbered: phase = %q, want Running", got.Status.Phase)
	}
}

func TestIsConcurrentMigrationError(t *testing.T) {
	for _, s := range []string{
		"SQL logic error: duplicate column name: install_generation (1)",
		"ERROR: column \"x\" of relation \"servers\" already exists (SQLSTATE 42701)",
	} {
		if !isConcurrentMigrationError(errors.New(s)) {
			t.Errorf("expected concurrent-migration match for %q", s)
		}
	}
	for _, s := range []string{"connection refused", "no such table: servers", ""} {
		if isConcurrentMigrationError(errors.New(s)) {
			t.Errorf("did not expect match for %q", s)
		}
	}
	if isConcurrentMigrationError(nil) {
		t.Error("nil should not match")
	}
}

func TestMigrateIsIdempotent(t *testing.T) {
	s := newTestStore(t) // already migrates once
	if err := s.Migrate(); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
}

func TestGetUserByEmailCaseInsensitive(t *testing.T) {
	s := newTestStore(t)
	if err := s.CreateUser(&models.User{Username: "ann", PasswordHash: "x", Email: "Ann@Example.com"}); err != nil {
		t.Fatal(err)
	}
	if u, err := s.GetUserByEmail("ann@example.com"); err != nil || u.Username != "ann" {
		t.Fatalf("lookup = %v, %v", u, err)
	}
	if _, err := s.GetUserByEmail(""); err != ErrNotFound {
		t.Error("empty email should not match")
	}
	if err := s.UpdateUserEmail(1, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetUserByEmail("ann@example.com"); err != ErrNotFound {
		t.Error("email should be cleared")
	}
}

func TestPasswordResetTokensAndSessions(t *testing.T) {
	s := newTestStore(t)
	u := &models.User{ID: 7, Username: "reset-user", PasswordHash: "hash"}
	if err := s.CreateUser(u); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(&models.Session{Token: "a", UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}, u.PasswordHash); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(&models.Session{Token: "b", UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}, u.PasswordHash); err != nil {
		t.Fatal(err)
	}
	if err := s.CreatePasswordReset(&models.PasswordReset{UserID: u.ID, TokenHash: "live", ExpiresAt: time.Now().Add(time.Hour)}, u); err != nil {
		t.Fatal(err)
	}
	// An older expired row is a garbage-collection fixture, not fresh issuance.
	if err := s.db.Create(&models.PasswordReset{UserID: u.ID, TokenHash: "stale", ExpiresAt: time.Now().Add(-time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}

	if pr, err := s.GetPasswordResetByHash("live"); err != nil || pr.UserID != 7 {
		t.Fatalf("get live = %v, %v", pr, err)
	}
	if n, err := s.DeleteExpiredPasswordResets(); err != nil || n != 1 {
		t.Fatalf("expired purge = %d, %v, want 1", n, err)
	}
	if err := s.DeleteSessionsForUser(7); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetSession("a"); err != ErrNotFound {
		t.Error("sessions should be cleared for the user")
	}
	pr, err := s.GetPasswordResetByHash("live")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ResetPassword(pr, "new-hash"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetPasswordResetByHash("live"); err != ErrNotFound {
		t.Error("reset tokens should be cleared for the user")
	}
}

func TestSMTPConfigSeal(t *testing.T) {
	s := newTestStore(t)
	if cfg, err := s.GetSMTPConfig(); err != nil || len(cfg) != 0 {
		t.Fatalf("empty = %v, %v", cfg, err)
	}
	in := map[string]string{"host": "smtp.example", "from": "a@b", "password": "s3cret"}
	if err := s.SetSMTPConfig(in); err != nil {
		t.Fatal(err)
	}
	// Stored value must not be clear text (a SecretKey is configured).
	blob, _ := s.GetSetting(SettingSMTP)
	if strings.Contains(blob, "s3cret") {
		t.Error("SMTP password stored in clear text")
	}
	got, err := s.GetSMTPConfig()
	if err != nil || got["password"] != "s3cret" || got["host"] != "smtp.example" {
		t.Fatalf("round-trip = %v, %v", got, err)
	}
}

func TestDeleteExpiredSessions(t *testing.T) {
	s := newTestStore(t)
	u := &models.User{Username: "session-user", PasswordHash: "hash"}
	if err := s.CreateUser(u); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(&models.Session{Token: "old", UserID: u.ID, ExpiresAt: time.Now().Add(-time.Hour)}, u.PasswordHash); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateSession(&models.Session{Token: "new", UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}, u.PasswordHash); err != nil {
		t.Fatal(err)
	}
	n, err := s.DeleteExpiredSessions()
	if err != nil || n != 1 {
		t.Fatalf("deleted = %d, err = %v, want 1", n, err)
	}
	if _, err := s.GetSession("old"); err != ErrNotFound {
		t.Error("expired session should be gone")
	}
	if _, err := s.GetSession("new"); err != nil {
		t.Error("valid session should remain")
	}
}

func TestAllocateNodePortStableAndUnique(t *testing.T) {
	s := newTestStore(t)

	// Two ports on the same server get distinct, in-range allocations.
	a, err := s.AllocateNodePort(1, "game", 30000, 30002)
	if err != nil {
		t.Fatalf("alloc game: %v", err)
	}
	b, err := s.AllocateNodePort(1, "query", 30000, 30002)
	if err != nil {
		t.Fatalf("alloc query: %v", err)
	}
	if a == b {
		t.Fatalf("ports collided: %d == %d", a, b)
	}
	if a < 30000 || a > 30002 || b < 30000 || b > 30002 {
		t.Fatalf("ports out of range: %d, %d", a, b)
	}

	// Re-allocating the same (server, name) is stable.
	again, err := s.AllocateNodePort(1, "game", 30000, 30002)
	if err != nil || again != a {
		t.Fatalf("alloc not stable: %d != %d (err %v)", again, a, err)
	}

	// A second server takes the last free port; the range is then exhausted.
	c, err := s.AllocateNodePort(2, "game", 30000, 30002)
	if err != nil {
		t.Fatalf("alloc server2: %v", err)
	}
	if c == a || c == b {
		t.Fatalf("server2 port collided: %d", c)
	}
	if _, err := s.AllocateNodePort(3, "game", 30000, 30002); err == nil {
		t.Fatal("expected exhaustion error when pool is full")
	}

	// ReleaseNodePort frees just one named allocation (e.g. SFTP), leaving the
	// server's other ports intact.
	if err := s.ReleaseNodePort(1, "query"); err != nil {
		t.Fatalf("release one: %v", err)
	}
	if got, err := s.AllocateNodePort(1, "game", 30000, 30002); err != nil || got != a {
		t.Fatalf("game port should be untouched after releasing query: got %d err %v", got, err)
	}
	if _, err := s.AllocateNodePort(3, "game", 30000, 30002); err != nil {
		t.Fatalf("freed query port should be reusable: %v", err)
	}

	// Releasing server 1 frees its remaining ports for reuse.
	if err := s.ReleaseServerPorts(1); err != nil {
		t.Fatalf("release: %v", err)
	}
}

func TestAllocateNodePortRandomizedAndExhaustive(t *testing.T) {
	// Filling all but one slot must still yield the single remaining port,
	// proving the random-start scan wraps and never misses a free port.
	s := newTestStore(t)
	const lo, hi = int32(30000), int32(30004)
	got := map[int32]bool{}
	for i := 0; i < 4; i++ {
		p, err := s.AllocateNodePort(uint(i+1), "game", lo, hi)
		if err != nil {
			t.Fatalf("alloc %d: %v", i, err)
		}
		if p < lo || p > hi {
			t.Fatalf("port out of range: %d", p)
		}
		if got[p] {
			t.Fatalf("duplicate port %d", p)
		}
		got[p] = true
	}
	var free int32
	for p := lo; p <= hi; p++ {
		if !got[p] {
			free = p
		}
	}
	last, err := s.AllocateNodePort(99, "game", lo, hi)
	if err != nil {
		t.Fatalf("alloc last: %v", err)
	}
	if last != free {
		t.Fatalf("expected the sole free port %d, got %d", free, last)
	}

	// The first allocation into an empty range is not deterministically the
	// lowest port: across many fresh pools the chosen ports vary (the old
	// sequential code always returned min). A wide range makes an all-identical
	// draw astronomically unlikely, so this is effectively non-flaky.
	seen := map[int32]bool{}
	for i := 0; i < 24; i++ {
		fs := newTestStore(t)
		p, err := fs.AllocateNodePort(1, "game", 30000, 32767)
		if err != nil {
			t.Fatalf("fresh alloc: %v", err)
		}
		seen[p] = true
	}
	if len(seen) < 2 {
		t.Fatalf("node port allocation not randomized: all draws returned the same port")
	}
}

func TestServerSlugsByID(t *testing.T) {
	s := newTestStore(t)
	a := &models.Server{Slug: "alpha", Namespace: "ns-a"}
	b := &models.Server{Slug: "beta", Namespace: "ns-b"}
	if err := s.CreateServer(a); err != nil {
		t.Fatalf("create a: %v", err)
	}
	if err := s.CreateServer(b); err != nil {
		t.Fatalf("create b: %v", err)
	}
	// Known ids resolve; an unknown/deleted id (99) is simply absent.
	m, err := s.ServerSlugsByID([]uint{a.ID, b.ID, 99})
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	if m[a.ID] != "alpha" || m[b.ID] != "beta" {
		t.Fatalf("wrong slugs: %+v", m)
	}
	if _, ok := m[99]; ok {
		t.Fatalf("unknown id should be absent, got %q", m[99])
	}
	// Empty input is a no-op, not an error.
	if m, err := s.ServerSlugsByID(nil); err != nil || len(m) != 0 {
		t.Fatalf("empty lookup = %v, %v", m, err)
	}
}

func TestDeleteServerReleasesPorts(t *testing.T) {
	s := newTestStore(t)
	srv := &models.Server{Slug: "p", Namespace: "ns"}
	if err := s.CreateServer(srv); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := s.AllocateNodePort(srv.ID, "game", 30000, 30000); err != nil {
		t.Fatalf("alloc: %v", err)
	}
	if err := s.DeleteServer(srv.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	// The single port in the range must be free again.
	if _, err := s.AllocateNodePort(99, "game", 30000, 30000); err != nil {
		t.Fatalf("port not released on delete: %v", err)
	}
}

func TestBackupConfigEncryptsAndKeepsSecretsOnUpdate(t *testing.T) {
	s := newTestStore(t)
	cfg := &models.BackupConfig{Endpoint: "minio:9000", Bucket: "b", KeepLast: 5}
	if err := s.SaveBackupConfig(cfg, "AKIA", "s3kr3t", "restic-pw"); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := s.GetBackupConfig()
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	// Stored encrypted, not plaintext.
	if got.SecretKeyEnc == "" || strings.Contains(got.SecretKeyEnc, "s3kr3t") {
		t.Fatalf("secret key not encrypted: %q", got.SecretKeyEnc)
	}
	ak, sk, pw, err := s.BackupSecrets(got)
	if err != nil || ak != "AKIA" || sk != "s3kr3t" || pw != "restic-pw" {
		t.Fatalf("round-trip = %q/%q/%q err=%v", ak, sk, pw, err)
	}

	// Update non-secret fields with empty secrets -> previous secrets kept.
	if err := s.SaveBackupConfig(&models.BackupConfig{Endpoint: "minio:9000", Bucket: "b2", KeepLast: 9}, "", "", ""); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, _ = s.GetBackupConfig()
	if got.Bucket != "b2" || got.KeepLast != 9 {
		t.Errorf("non-secret update not applied: %+v", got)
	}
	ak, sk, pw, _ = s.BackupSecrets(got)
	if ak != "AKIA" || sk != "s3kr3t" || pw != "restic-pw" {
		t.Errorf("secrets should be preserved on update: %q/%q/%q", ak, sk, pw)
	}
}

func TestPruneBackupsKeepsNewest(t *testing.T) {
	s := newTestStore(t)
	srv := &models.Server{Slug: "p", Namespace: "ns"}
	_ = s.CreateServer(srv)
	for i := 0; i < 5; i++ {
		_ = s.CreateBackup(&models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: models.BackupSucceeded})
	}
	if err := s.PruneBackups(srv.ID, "", 2); err != nil {
		t.Fatalf("prune: %v", err)
	}
	bs, _ := s.ListBackupsForServer(srv.ID)
	if len(bs) != 5 {
		t.Fatalf("lost records before snapshot deletion: kept %d, want 5", len(bs))
	}
	for i, b := range bs {
		want := models.BackupSucceeded
		if i >= 2 {
			want = models.BackupDeleting
		}
		if b.Phase != want {
			t.Errorf("backup %d phase=%s want %s", b.ID, b.Phase, want)
		}
	}
}

// A schedule's own retention counts its backups alone: neither pushes the
// other's out, and deleting the schedule deletes nothing.
func TestScheduleRetentionIsCountedApart(t *testing.T) {
	s := newTestStore(t)
	srv := &models.Server{Slug: "p", Namespace: "ns"}
	_ = s.CreateServer(srv)
	monthly := &models.Schedule{ServerID: srv.ID, Name: "monthly", Cron: "0 0 1 * *", KeepLast: 3}
	if err := s.CreateSchedule(monthly); err != nil {
		t.Fatal(err)
	}
	backup := func(scheduleID uint, keep int) {
		t.Helper()
		b := &models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: models.BackupRunning,
			RetentionScheduleID: scheduleID, KeepLast: keep}
		if err := s.CreateBackup(b); err != nil {
			t.Fatal(err)
		}
		b.Phase = models.BackupSucceeded
		if err := s.CompleteBackup(b, models.BackupRunning, max(keep, 2)); err != nil { // 2: the panel's
			t.Fatal(err)
		}
	}
	kept := func() (shared, own int) {
		t.Helper()
		bs, err := s.ListBackupsForServer(srv.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range bs {
			switch {
			case b.Phase != models.BackupSucceeded:
			case b.RetentionScheduleID == 0:
				shared++
			default:
				own++
			}
		}
		return shared, own
	}
	for range 5 {
		backup(monthly.ID, 3)
	}
	for range 5 {
		backup(0, 0)
	}
	if shared, own := kept(); shared != 2 || own != 3 {
		t.Fatalf("kept %d of the server's and %d of the schedule's, want 2 and 3", shared, own)
	}

	// A new schedule must not take over the backups of the deleted one.
	if err := s.DeleteSchedule(monthly.ID); err != nil {
		t.Fatal(err)
	}
	next := &models.Schedule{ServerID: srv.ID, Name: "weekly", Cron: "0 0 * * 0", KeepLast: 1}
	if err := s.CreateSchedule(next); err != nil {
		t.Fatal(err)
	}
	if next.ID == monthly.ID {
		t.Fatalf("schedule ID %d was reused", next.ID)
	}
	backup(next.ID, 1)
	backup(0, 0)
	if shared, own := kept(); shared != 2 || own != 4 {
		t.Errorf("kept %d and %d after the schedule was deleted, want 2 and 4", shared, own)
	}
}

func TestSealOpenSecrets(t *testing.T) {
	s := newTestStore(t)
	m := map[string]string{"RCON_PASSWORD": "hunter2"}
	blob, err := s.SealSecrets(m)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if blob == "" || strings.Contains(blob, "hunter2") {
		t.Fatalf("sealed blob is empty or leaks plaintext: %q", blob)
	}
	got, err := s.OpenSecrets(blob)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if got["RCON_PASSWORD"] != "hunter2" {
		t.Errorf("round-trip mismatch: %+v", got)
	}
	// Empty map -> empty blob.
	if b, _ := s.SealSecrets(nil); b != "" {
		t.Errorf("empty map should seal to empty string, got %q", b)
	}
}

func TestServerCRUDAndStatusSerializer(t *testing.T) {
	s := newTestStore(t)

	srv := &models.Server{
		Slug:         "demo",
		DisplayName:  "Demo",
		TemplateID:   1,
		Namespace:    "quetzal-srv-demo",
		DesiredState: models.StateRunning,
		Env:          map[string]string{"FOO": "bar"},
		Storage:      models.Storage{Type: models.StoragePVC, Size: "5Gi"},
	}
	if err := s.CreateServer(srv); err != nil {
		t.Fatalf("create: %v", err)
	}

	// This is the path that previously failed: a serialized struct column.
	st := models.Status{Phase: models.PhaseRunning, Endpoints: []string{"server.ns.svc:25565"}}
	if err := s.UpdateServerStatus(srv.ID, st); err != nil {
		t.Fatalf("update status: %v", err)
	}

	got, err := s.GetServerBySlug("demo")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Status.Phase != models.PhaseRunning {
		t.Errorf("phase = %q, want Running", got.Status.Phase)
	}
	if len(got.Status.Endpoints) != 1 || got.Status.Endpoints[0] != "server.ns.svc:25565" {
		t.Errorf("endpoints = %+v", got.Status.Endpoints)
	}
	if got.Env["FOO"] != "bar" {
		t.Errorf("env not round-tripped: %+v", got.Env)
	}
}

func TestUpsertTemplateBumpsVersion(t *testing.T) {
	s := newTestStore(t)
	tmpl := &models.Template{Slug: "x", Name: "X"}
	saved, err := s.UpsertTemplate(tmpl)
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if saved.Version != 1 {
		t.Errorf("version = %d, want 1", saved.Version)
	}
	again, err := s.UpsertTemplate(&models.Template{Slug: "x", Name: "X v2"})
	if err != nil {
		t.Fatalf("upsert2: %v", err)
	}
	if again.Version != 2 {
		t.Errorf("version = %d, want 2", again.Version)
	}
}

func TestEnsureLocalClusterIdempotentAndAdopts(t *testing.T) {
	s := newTestStore(t)

	// A pre-multi-cluster server (ClusterID 0) should be adopted onto the local
	// cluster the first time EnsureLocalCluster runs.
	legacy := &models.Server{Slug: "legacy", Namespace: "ns-legacy", DesiredState: models.StateStopped}
	if err := s.CreateServer(legacy); err != nil {
		t.Fatalf("create server: %v", err)
	}

	local1, err := s.EnsureLocalCluster()
	if err != nil {
		t.Fatalf("ensure local (1): %v", err)
	}
	local2, err := s.EnsureLocalCluster()
	if err != nil {
		t.Fatalf("ensure local (2): %v", err)
	}
	if local1.ID != local2.ID {
		t.Errorf("local cluster id changed: %d != %d", local1.ID, local2.ID)
	}
	if !local1.InCluster {
		t.Errorf("local cluster should be InCluster")
	}

	clusters, err := s.ListClusters()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	inCluster := 0
	for _, c := range clusters {
		if c.InCluster {
			inCluster++
		}
	}
	if inCluster != 1 {
		t.Errorf("InCluster cluster count = %d, want 1", inCluster)
	}

	got, _ := s.GetServer(legacy.ID)
	if got.ClusterID != local1.ID {
		t.Errorf("legacy server adopted to cluster %d, want %d", got.ClusterID, local1.ID)
	}
}

func TestClusterKubeconfigEncrypted(t *testing.T) {
	s := newTestStore(t)
	const kubeconfig = "apiVersion: v1\nkind: Config\n# secret creds here\n"
	c := &models.Cluster{Slug: "edge", Name: "edge"}
	if err := s.CreateCluster(c, kubeconfig); err != nil {
		t.Fatalf("create cluster: %v", err)
	}
	stored, err := s.GetCluster(c.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if strings.Contains(stored.KubeconfigEnc, "secret creds") {
		t.Errorf("kubeconfig stored in clear text: %q", stored.KubeconfigEnc)
	}
	back, err := s.ClusterKubeconfig(stored)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if back != kubeconfig {
		t.Errorf("round-trip mismatch: %q != %q", back, kubeconfig)
	}
}

// What was found of a cluster says nothing of the one new credentials lead to.
func TestClusterPoliciesGoWithTheCredentials(t *testing.T) {
	s := newTestStore(t)
	c := &models.Cluster{Slug: "edge", Name: "edge"}
	if err := s.CreateCluster(c, "one"); err != nil {
		t.Fatal(err)
	}
	get := func() *models.Cluster {
		t.Helper()
		got, err := s.GetCluster(c.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := get()
	if err := s.SetClusterPolicies(before, models.PoliciesEnforced); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateCluster(c.ID, "renamed", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := get().NetworkPolicies; got != models.PoliciesEnforced {
		t.Errorf("after a rename: %q", got)
	}
	if err := s.UpdateCluster(c.ID, "edge", "two", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := get().NetworkPolicies; got != "" {
		t.Errorf("after another kubeconfig: %q", got)
	}
	// A check that was under way with the old ones.
	if err := s.SetClusterPolicies(before, models.PoliciesEnforced); err != nil {
		t.Fatal(err)
	}
	if got := get().NetworkPolicies; got != "" {
		t.Errorf("the old credentials' result was recorded: %q", got)
	}
}

func TestNodePortSharedByNumberAndRenameable(t *testing.T) {
	s := newTestStore(t)
	// A port number exposed on TCP and UDP resolves to one pool entry, so both
	// protocols publish the same external port (what Kubernetes allows for a
	// TCP/UDP pair, and what the same-port feature promises).
	tcp, err := s.AllocateNodePort(1, "p25565", 30000, 30010)
	if err != nil {
		t.Fatalf("alloc tcp: %v", err)
	}
	udp, err := s.AllocateNodePort(1, "p25565", 30000, 30010)
	if err != nil {
		t.Fatalf("alloc udp: %v", err)
	}
	if tcp != udp {
		t.Fatalf("same key must yield the same node port: %d != %d", tcp, udp)
	}

	// RenameNodePort adopts a legacy, name-keyed entry without changing the port.
	legacy, err := s.AllocateNodePort(2, "game", 30000, 30010)
	if err != nil {
		t.Fatalf("alloc legacy: %v", err)
	}
	if err := s.RenameNodePort(2, "game", "p27015"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	got, err := s.AllocateNodePort(2, "p27015", 30000, 30010)
	if err != nil {
		t.Fatalf("alloc after rename: %v", err)
	}
	if got != legacy {
		t.Errorf("adopted port = %d, want the original %d", got, legacy)
	}
	// The old key is gone, so it no longer pins a second port.
	if err := s.RenameNodePort(2, "game", "p27015"); err != nil {
		t.Errorf("repeat rename should be a no-op: %v", err)
	}

	// Renaming onto a key that already holds a port leaves both untouched.
	a, _ := s.AllocateNodePort(3, "p1000", 30000, 30010)
	b, _ := s.AllocateNodePort(3, "p2000", 30000, 30010)
	if err := s.RenameNodePort(3, "p1000", "p2000"); err != nil {
		t.Fatalf("conflicting rename: %v", err)
	}
	if got, _ := s.AllocateNodePort(3, "p1000", 30000, 30010); got != a {
		t.Errorf("source moved despite conflict: %d != %d", got, a)
	}
	if got, _ := s.AllocateNodePort(3, "p2000", 30000, 30010); got != b {
		t.Errorf("destination changed: %d != %d", got, b)
	}
}

func TestEndpointHostForPrefersCluster(t *testing.T) {
	s := newTestStore(t)
	a := &models.Cluster{Slug: "a", Name: "A"}
	b := &models.Cluster{Slug: "b", Name: "B"}
	if err := s.CreateCluster(a, ""); err != nil {
		t.Fatalf("create a: %v", err)
	}
	if err := s.CreateCluster(b, ""); err != nil {
		t.Fatalf("create b: %v", err)
	}

	// Nothing configured anywhere: the caller falls back to the node address.
	if h := EndpointHostFor(s, a.ID); h != "" {
		t.Fatalf("unconfigured host = %q, want empty", h)
	}
	// The panel-wide setting covers every cluster...
	if err := s.SetSetting(SettingEndpointHost, "play.example.com"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint{0, a.ID, b.ID} {
		if h := EndpointHostFor(s, id); h != "play.example.com" {
			t.Errorf("cluster %d host = %q, want the global one", id, h)
		}
	}
	// ...until a cluster pins its own, which must not leak to the other one.
	host := "play.cluster-a.example"
	if err := s.UpdateCluster(a.ID, a.Name, "", nil, &host); err != nil {
		t.Fatalf("set cluster host: %v", err)
	}
	if h := EndpointHostFor(s, a.ID); h != host {
		t.Errorf("cluster A host = %q, want its own %q", h, host)
	}
	if h := EndpointHostFor(s, b.ID); h != "play.example.com" {
		t.Errorf("cluster B host = %q, want the global one", h)
	}
}

// A start must clear hibernation and rearm the idle timer in one write:
// Replicas() stays 0 while Hibernated is set, so setting only the desired state
// would leave a hibernated server scaled to zero (the scheduled-start bug).
func TestStartServerWakesHibernated(t *testing.T) {
	st := newTestStore(t)
	srv := &models.Server{Slug: "mc", DesiredState: models.StateStopped, Hibernated: true}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	stale := time.Now().Add(-24 * time.Hour)
	if err := st.UpdateLastActive(srv.ID, stale); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := st.StartServer(srv.ID, now); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetServer(srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.DesiredState != models.StateRunning {
		t.Errorf("desired state = %q, want Running", got.DesiredState)
	}
	if got.Hibernated {
		t.Error("still hibernated after start")
	}
	if got.Replicas() != 1 {
		t.Errorf("replicas = %d, want 1 (server would not come up)", got.Replicas())
	}
	if got.LastActiveAt == nil || got.LastActiveAt.Before(now.Add(-time.Minute)) {
		t.Errorf("idle timer not rearmed: %v", got.LastActiveAt)
	}
}

// Deleting a user must revoke the SSH access that user had. Their keys are
// emitted into a server's authorized_keys by owner id, so leaving them behind
// keeps a deleted account able to log in over SFTP to the servers it owned.
func TestDeleteUserRevokesSSHAccess(t *testing.T) {
	st := newTestStore(t)
	owner := &models.User{Username: "owner", PasswordHash: "x"}
	if err := st.CreateUser(owner); err != nil {
		t.Fatal(err)
	}
	admin := &models.User{Username: "admin", PasswordHash: "x", IsAdmin: true}
	if err := st.CreateUser(admin); err != nil {
		t.Fatal(err)
	}
	srv := &models.Server{Slug: "mc", OwnerID: owner.ID}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	key := &models.SSHKey{UserID: owner.ID, Name: "laptop", PublicKey: "ssh-ed25519 AAAAC3Nz owner@host", Fingerprint: "fp1"}
	if err := st.AddSSHKey(key); err != nil {
		t.Fatal(err)
	}
	keys, err := st.ListAuthorizedSSHKeys(srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 {
		t.Fatalf("owner key should be authorized before deletion, got %d", len(keys))
	}
	if err := st.DeleteUser(owner.ID, admin.ID); err != nil {
		t.Fatal(err)
	}
	keys, err = st.ListAuthorizedSSHKeys(srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 0 {
		t.Errorf("deleted user still has SFTP access: %d key(s) authorized", len(keys))
	}
}

// The instance id identifies this database among control planes sharing a
// cluster, and namespaces are labelled with it — so it must be created once and
// never change, or an instance would stop recognising its own servers.
func TestInstanceIDIsStable(t *testing.T) {
	st := newTestStore(t)
	first, err := st.InstanceID()
	if err != nil {
		t.Fatal(err)
	}
	if first == "" {
		t.Fatal("instance id is empty")
	}
	second, err := st.InstanceID()
	if err != nil {
		t.Fatal(err)
	}
	if second != first {
		t.Errorf("instance id changed: %q then %q", first, second)
	}
	// A different database must get a different identity, otherwise two control
	// planes would claim each other's namespaces.
	other, err := newTestStore(t).InstanceID()
	if err != nil {
		t.Fatal(err)
	}
	if other == first {
		t.Errorf("two databases share the instance id %q", first)
	}
}

// Reassigning a deleted user's servers drops the new owner's now-redundant
// subuser grant on them — and nothing else. A grant they hold on someone else's
// server has to survive: the cleanup is scoped by a subquery, and a subquery
// that matched too much would quietly strip their access everywhere.
func TestDeleteUserReassignsWithoutStrippingOtherGrants(t *testing.T) {
	st := newTestStore(t)
	mk := func(name string, admin bool) *models.User {
		u := &models.User{Username: name, PasswordHash: "x", IsAdmin: admin}
		if err := st.CreateUser(u); err != nil {
			t.Fatal(err)
		}
		return u
	}
	alice, carol, admin := mk("alice", false), mk("carol", false), mk("admin", true)

	aliceSrv := &models.Server{Slug: "alice-srv", OwnerID: alice.ID}
	carolSrv := &models.Server{Slug: "carol-srv", OwnerID: carol.ID}
	for _, s := range []*models.Server{aliceSrv, carolSrv} {
		if err := st.CreateServer(s); err != nil {
			t.Fatal(err)
		}
	}
	// The admin is a subuser on both: one they are about to inherit, one not.
	for _, s := range []*models.Server{aliceSrv, carolSrv} {
		if err := st.GrantAccess(s.ID, admin.ID, []string{models.PermView}); err != nil {
			t.Fatal(err)
		}
	}

	if err := st.DeleteUser(alice.ID, admin.ID); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetServer(aliceSrv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.OwnerID != admin.ID {
		t.Errorf("owner = %d, want the admin %d", got.OwnerID, admin.ID)
	}
	if _, err := st.GetServerAccess(aliceSrv.ID, admin.ID); err == nil {
		t.Error("the new owner should not also be listed as a subuser of their own server")
	}
	if _, err := st.GetServerAccess(carolSrv.ID, admin.ID); err != nil {
		t.Errorf("grant on a server they did not inherit was removed: %v", err)
	}
	// Carol's own server is untouched.
	if got, err := st.GetServer(carolSrv.ID); err != nil || got.OwnerID != carol.ID {
		t.Errorf("carol's server changed hands: %v %+v", err, got)
	}
}

// Two requests arriving with the same TOTP code must not both be accepted. The
// check and the write are one statement for exactly this reason; a read-then-
// write would let both see the old high-water mark.
func TestConsumeTOTPStepIsAtomic(t *testing.T) {
	st := newTestStore(t)
	u := &models.User{Username: "tot", PasswordHash: "x"}
	if err := st.CreateUser(u); err != nil {
		t.Fatal(err)
	}
	const step = uint64(58_000_000)

	var wins int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, err := st.ConsumeTOTPStep(u.ID, step); err == nil && ok {
				atomic.AddInt32(&wins, 1)
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Errorf("%d concurrent uses of one code were accepted, want exactly 1", wins)
	}

	// An older step stays refused, a newer one is taken.
	if ok, _ := st.ConsumeTOTPStep(u.ID, step-1); ok {
		t.Error("an earlier step was accepted after a later one")
	}
	if ok, err := st.ConsumeTOTPStep(u.ID, step+1); err != nil || !ok {
		t.Errorf("a later step should be accepted: ok=%v err=%v", ok, err)
	}
}

// A scoped admin holding "servers" reaches every server's files through the
// panel. Their SSH key has to be in authorized_keys too, or SFTP fails for them
// with no explanation while the same access over HTTP works. An admin scoped to
// something else must stay out.
func TestAuthorizedKeysIncludeScopedServerAdmins(t *testing.T) {
	st := newTestStore(t)
	mkUser := func(name string, roleID *uint, admin bool) *models.User {
		u := &models.User{Username: name, PasswordHash: "x", IsAdmin: admin, AdminRoleID: roleID}
		if err := st.CreateUser(u); err != nil {
			t.Fatal(err)
		}
		if err := st.AddSSHKey(&models.SSHKey{
			UserID: u.ID, Name: name, PublicKey: "ssh-ed25519 AAAA " + name, Fingerprint: "fp-" + name,
		}); err != nil {
			t.Fatal(err)
		}
		return u
	}
	mkRole := func(name string, perms []string) uint {
		r := &models.AdminRole{Name: name, Permissions: perms}
		if err := st.CreateAdminRole(r); err != nil {
			t.Fatal(err)
		}
		return r.ID
	}

	serversRole := mkRole("server-admin", []string{models.AdminPermServers})
	usersRole := mkRole("user-admin", []string{models.AdminPermUsers})

	owner := mkUser("owner", nil, false)
	mkUser("super", nil, true)
	mkUser("scoped-servers", &serversRole, false)
	mkUser("scoped-users", &usersRole, false)
	mkUser("nobody", nil, false)

	srv := &models.Server{Slug: "mc", OwnerID: owner.ID}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	keys, err := st.ListAuthorizedSSHKeys(srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, k := range keys {
		got[k.Name] = true
	}
	for _, want := range []string{"owner", "super", "scoped-servers"} {
		if !got[want] {
			t.Errorf("%s should be authorized for SFTP", want)
		}
	}
	for _, unwanted := range []string{"scoped-users", "nobody"} {
		if got[unwanted] {
			t.Errorf("%s must not be authorized for SFTP", unwanted)
		}
	}
}

// The ingress policy of a managed database is built from this list, so it has to
// name every tenant with a database there and nobody else. A namespace that
// appears twice must appear once, or the policy churns between resyncs.
func TestServerNamespacesUsingHost(t *testing.T) {
	st := newTestStore(t)
	host := &models.DatabaseHost{Name: "shared", Kind: models.DBHostManaged}
	other := &models.DatabaseHost{Name: "elsewhere", Kind: models.DBHostManaged}
	for _, h := range []*models.DatabaseHost{host, other} {
		if err := st.CreateDatabaseHost(h, ""); err != nil {
			t.Fatal(err)
		}
	}
	mkServer := func(slug, ns string) *models.Server {
		s := &models.Server{Slug: slug, Namespace: ns}
		if err := st.CreateServer(s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	a := mkServer("a", "quetzal-srv-a")
	b := mkServer("b", "quetzal-srv-b")
	c := mkServer("c", "quetzal-srv-c")

	// a has two databases on the same host: its namespace must not be listed twice.
	for _, d := range []*models.ServerDatabase{
		{ServerID: a.ID, HostID: host.ID, DatabaseName: "a1", Username: "u1", Remote: "%"},
		{ServerID: a.ID, HostID: host.ID, DatabaseName: "a2", Username: "u2", Remote: "%"},
		{ServerID: b.ID, HostID: host.ID, DatabaseName: "b1", Username: "u3", Remote: "%"},
		{ServerID: c.ID, HostID: other.ID, DatabaseName: "c1", Username: "u4", Remote: "%"},
	} {
		if err := st.CreateServerDatabase(d, "pw"); err != nil {
			t.Fatal(err)
		}
	}

	got, err := st.ServerNamespacesUsingHost(host.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"quetzal-srv-a", "quetzal-srv-b"}
	if len(got) != len(want) {
		t.Fatalf("namespaces = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("namespaces = %v, want %v (sorted)", got, want)
		}
	}
	// A host nobody uses yields nothing, not everything.
	empty := &models.DatabaseHost{Name: "unused", Kind: models.DBHostManaged}
	if err := st.CreateDatabaseHost(empty, ""); err != nil {
		t.Fatal(err)
	}
	if ns, err := st.ServerNamespacesUsingHost(empty.ID); err != nil || len(ns) != 0 {
		t.Errorf("unused host = %v (%v), want none", ns, err)
	}
}

func TestWithBusyTimeout(t *testing.T) {
	cases := map[string]string{
		"quetzal.db":                            "quetzal.db?_pragma=busy_timeout(5000)",
		"/data/q.db?_pragma=journal_mode(WAL)":  "/data/q.db?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)",
		"/data/q.db?_pragma=busy_timeout(9000)": "/data/q.db?_pragma=busy_timeout(9000)",
		":memory:":                              ":memory:",
	}
	for in, want := range cases {
		if got := withBusyTimeout(in); got != want {
			t.Errorf("withBusyTimeout(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWithImmediateWrites(t *testing.T) {
	cases := map[string]string{
		"quetzal.db":                            "quetzal.db?_txlock=immediate",
		"/data/q.db?_pragma=busy_timeout(5000)": "/data/q.db?_pragma=busy_timeout(5000)&_txlock=immediate",
		"/data/q.db?_txlock=deferred":           "/data/q.db?_txlock=deferred",
	}
	for in, want := range cases {
		if got := withImmediateWrites(in); got != want {
			t.Errorf("withImmediateWrites(%q) = %q, want %q", in, got, want)
		}
	}
}

// 0 used to mean unlimited. Existing accounts keep what they could do: each 0
// becomes QuotaUnlimited, once. An account created afterwards with 0 servers
// is closed, and a later start must leave it so.
func TestQuotaMigrationRunsOnce(t *testing.T) {
	s, err := Open(Config{Driver: Driver(testdb.Driver()), DSN: testdb.DSN(t, "q.db"), Silent: true})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := s.autoMigrate(); err != nil { // the schema of a panel that predates the change
		t.Fatalf("schema: %v", err)
	}
	old := []*models.User{
		{Username: "free", PasswordHash: "x"},
		{Username: "capped", PasswordHash: "x", MaxServers: 2, MaxMemoryMB: 4096},
	}
	for _, u := range old {
		if err := s.CreateUser(u); err != nil {
			t.Fatalf("user: %v", err)
		}
	}
	if err := s.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	quotas := func(name string) [3]int64 {
		u, err := s.GetUserByUsername(name)
		if err != nil {
			t.Fatalf("get %s: %v", name, err)
		}
		return [3]int64{int64(u.MaxServers), u.MaxMemoryMB, u.MaxCPUMilli}
	}
	if got := quotas("free"); got != [3]int64{-1, -1, -1} {
		t.Errorf("free = %v, want unlimited everywhere", got)
	}
	if got := quotas("capped"); got != [3]int64{2, 4096, -1} {
		t.Errorf("capped = %v, want its bounds kept and CPU unlimited", got)
	}

	closed := &models.User{Username: "closed", PasswordHash: "x", MaxMemoryMB: -1, MaxCPUMilli: -1}
	if err := s.CreateUser(closed); err != nil {
		t.Fatalf("user: %v", err)
	}
	if err := s.Migrate(); err != nil {
		t.Fatalf("migrate again: %v", err)
	}
	if got := quotas("closed"); got[0] != 0 {
		t.Errorf("a new closed account was reopened by a later start: %v", got)
	}
}

// A database from before the unique index may hold a key twice for one user.
// The upgrade keeps the oldest row of each and puts the index in place, where
// creating it over the duplicates would have failed the migration.
func TestMigrationDropsDuplicateSSHKeys(t *testing.T) {
	st := newTestStore(t)
	for _, name := range []string{"one", "two"} {
		if err := st.CreateUser(&models.User{Username: name}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.db.Migrator().DropIndex(&models.SSHKey{}, models.SSHKeyUniqueIndex); err != nil {
		t.Fatal(err)
	}
	for _, k := range []models.SSHKey{
		{UserID: 1, Name: "laptop", PublicKey: "ssh-ed25519 AAAA1", Fingerprint: "fp1"},
		{UserID: 1, Name: "laptop again", PublicKey: "ssh-ed25519 AAAA1", Fingerprint: "fp1"},
		{UserID: 1, Name: "desktop", PublicKey: "ssh-ed25519 AAAA2", Fingerprint: "fp2"},
		{UserID: 2, Name: "the same laptop key", PublicKey: "ssh-ed25519 AAAA1", Fingerprint: "fp1"},
	} {
		if err := st.AddSSHKey(&k); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Migrate(); err != nil {
		t.Fatalf("migrate over duplicates: %v", err)
	}
	var names []string
	for _, uid := range []uint{1, 2} {
		ks, err := st.ListSSHKeysForUser(uid)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range ks {
			names = append(names, k.Name)
		}
	}
	if got := strings.Join(names, ", "); got != "laptop, desktop, the same laptop key" {
		t.Errorf("keys after the upgrade: %s", got)
	}
	if err := st.AddSSHKey(&models.SSHKey{UserID: 1, Name: "third", PublicKey: "ssh-ed25519 AAAA1", Fingerprint: "fp1"}); !errors.Is(err, ErrDuplicate) {
		t.Errorf("adding the key again after the upgrade = %v, want ErrDuplicate", err)
	}
}

// The "require two-factor" policy stops an account that has not enrolled from
// using the panel, and its SSH keys must stop too: a key is a first factor with
// nothing after it, and SFTP was left open to the very accounts the policy
// meant to hold back. Enrolling brings the key back.
func TestAuthorizedSSHKeysFollowTheTwoFactorPolicy(t *testing.T) {
	st := newTestStore(t)
	mk := func(name string, admin, totp bool) *models.User {
		t.Helper()
		u := &models.User{Username: name, PasswordHash: "x", IsAdmin: admin, TOTPEnabled: totp}
		if err := st.CreateUser(u); err != nil {
			t.Fatal(err)
		}
		if err := st.AddSSHKey(&models.SSHKey{
			UserID: u.ID, Name: name, PublicKey: "ssh-ed25519 AAAA " + name, Fingerprint: "fp-" + name,
		}); err != nil {
			t.Fatal(err)
		}
		return u
	}
	owner := mk("owner", false, false)
	mk("owner-enrolled-admin", true, true)
	mk("admin-bare", true, false)
	srv := &models.Server{Slug: "mc", OwnerID: owner.ID}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	enrolled := mk("subuser-enrolled", false, true)
	if err := st.GrantAccess(srv.ID, enrolled.ID, []string{models.PermFiles}); err != nil {
		t.Fatal(err)
	}

	names := func() map[string]bool {
		t.Helper()
		keys, err := st.ListAuthorizedSSHKeys(srv.ID)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for _, k := range keys {
			got[k.Name] = true
		}
		return got
	}
	check := func(policy string, want ...string) {
		t.Helper()
		if err := st.SetSetting(SettingRequire2FA, policy); err != nil {
			t.Fatal(err)
		}
		got := names()
		w := map[string]bool{}
		for _, n := range want {
			w[n] = true
		}
		for n := range w {
			if !got[n] {
				t.Errorf("policy %q: key %q missing, got %v", policy, n, got)
			}
		}
		for n := range got {
			if !w[n] {
				t.Errorf("policy %q: key %q authorized, it should not be (got %v)", policy, n, got)
			}
		}
	}

	check(Require2FAOff, "owner", "owner-enrolled-admin", "admin-bare", "subuser-enrolled")
	// Admins owe a second factor: the bare admin loses its key, the owner (not
	// an admin) keeps it.
	check(Require2FAAdmins, "owner", "owner-enrolled-admin", "subuser-enrolled")
	// Everyone owes one: only the enrolled accounts are left.
	check(Require2FAAll, "owner-enrolled-admin", "subuser-enrolled")

	// Enrolling brings the owner's key back.
	if err := st.db.Model(&models.User{}).Where("id = ?", owner.ID).Update("totp_enabled", true).Error; err != nil {
		t.Fatal(err)
	}
	check(Require2FAAll, "owner", "owner-enrolled-admin", "subuser-enrolled")
}

// The storage quota came in at 0, which means none: every account there was
// would have lost the volumes it could make. They are given an unbounded one,
// once; an account an administrator later closes stays closed.
func TestAccountsFromBeforeTheStorageQuotaKeepAnUnboundedOne(t *testing.T) {
	s := newTestStore(t)
	old := &models.User{Username: "old", MaxServers: 1}
	if err := s.CreateUser(old); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := s.db.Where("key = ?", settingStorageQuota).Delete(&models.Setting{}).Error; err != nil {
		t.Fatalf("unmark: %v", err)
	}
	if err := s.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	got, err := s.GetUser(old.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.MaxStorageMB != models.QuotaUnlimited {
		t.Errorf("an account from before the quota has %d MB, want unlimited", got.MaxStorageMB)
	}
	closed := &models.User{Username: "closed", MaxServers: 1}
	if err := s.CreateUser(closed); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := s.Migrate(); err != nil {
		t.Fatalf("migrate again: %v", err)
	}
	if got, _ := s.GetUser(closed.ID); got.MaxStorageMB != 0 {
		t.Errorf("an account given no storage after the migration has %d MB, want 0", got.MaxStorageMB)
	}
}

// Database hosts from before AddressTrusted existed were reached: the upgrade
// trusts them once, and a host made later is as its creator's standing says.
func TestDatabaseHostsFromBeforeTheTrustKeepTheirWay(t *testing.T) {
	s := newTestStore(t)
	old := &models.DatabaseHost{Name: "lan", Kind: models.DBHostExternal, Host: "192.168.1.50", Port: 3306, AdminUser: "root"}
	if err := s.CreateDatabaseHost(old, "pw"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := s.db.Where("key = ?", settingDBHostTrust).Delete(&models.Setting{}).Error; err != nil {
		t.Fatalf("unmark: %v", err)
	}
	if err := s.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if got, _ := s.GetDatabaseHost(old.ID); !got.AddressTrusted {
		t.Error("a host from before the trust lost its way to its servers")
	}
	later := &models.DatabaseHost{Name: "later", Kind: models.DBHostExternal, Host: "10.0.0.9", Port: 3306, AdminUser: "root"}
	if err := s.CreateDatabaseHost(later, "pw"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := s.Migrate(); err != nil {
		t.Fatalf("migrate again: %v", err)
	}
	if got, _ := s.GetDatabaseHost(later.ID); got.AddressTrusted {
		t.Error("a host made after the migration was trusted by it")
	}
}

// Retention passes over a backup whose own Job is still to be cleaned up, which
// may be for good, and still takes the others in excess.
func TestRetentionPassesOverABackupStillToClean(t *testing.T) {
	s := newTestStore(t)
	srv := &models.Server{Slug: "p", Namespace: "ns"}
	if err := s.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	var bs []*models.Backup
	for _, job := range []string{"left-behind", "", ""} {
		b := &models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: models.BackupSucceeded, JobName: job}
		if err := s.CreateBackup(b); err != nil {
			t.Fatal(err)
		}
		bs = append(bs, b)
	}
	last := &models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: models.BackupRunning}
	if err := s.CreateBackup(last); err != nil {
		t.Fatal(err)
	}
	last.Phase = models.BackupSucceeded
	if err := s.CompleteBackup(last, models.BackupRunning, 2); err != nil {
		t.Fatalf("the backup that ended is held back: %v", err)
	}
	for i, want := range []models.BackupPhase{models.BackupSucceeded, models.BackupDeleting, models.BackupSucceeded} {
		if b, err := s.GetBackup(bs[i].ID); err != nil || b.Phase != want {
			t.Errorf("backup %d: %+v, %v, want %s", i, b, err, want)
		}
	}
	// Its turn comes once it is cleaned up.
	if err := s.ClearBackupJob(bs[0].ID, "left-behind"); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneBackups(srv.ID, "", 2); err != nil {
		t.Fatal(err)
	}
	if b, err := s.GetBackup(bs[0].ID); err != nil || b.Phase != models.BackupDeleting {
		t.Errorf("once cleaned up: %+v, %v", b, err)
	}
}

// A name no account can have is one nobody has, not a database that fails.
func TestANameWithANulIsNobodys(t *testing.T) {
	if u, err := newTestStore(t).GetUserByUsername("al\x00ice"); !errors.Is(err, ErrNotFound) {
		t.Errorf("%+v, %v, want ErrNotFound", u, err)
	}
}
