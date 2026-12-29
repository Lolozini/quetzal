package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/objectstore"
)

// Deleting a backup must respect what the record still owns. An operation in
// flight holds a Job — and a restore also holds the exclusive write mount on the
// data volume, which the reconciler only keeps clear while the row exists — so
// dropping it would corrupt the volume. A succeeded backup owns a restic
// snapshot, so it goes through the Deleting phase instead of vanishing while its
// data stays in the bucket.
func TestDeleteBackupRespectsInFlightAndSnapshots(t *testing.T) {
	srv, admin, st := newTestServerStore(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})

	var created struct{ ID uint }
	r := post(t, admin, srv.URL+"/api/servers", map[string]any{"name": "s", "template": "generic-process"})
	if err := json.NewDecoder(r.Body).Decode(&created); err != nil {
		t.Fatalf("create server: %v", err)
	}
	base := srv.URL + "/api/servers/" + itoa(created.ID) + "/backups/"

	seed := func(d models.BackupDirection, p models.BackupPhase) *models.Backup {
		t.Helper()
		b := &models.Backup{ServerID: created.ID, Direction: d, Phase: p}
		if err := st.CreateBackup(b); err != nil {
			t.Fatalf("seed backup: %v", err)
		}
		return b
	}
	del := func(id uint) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodDelete, base+itoa(id), nil)
		resp, err := admin.Do(req)
		if err != nil {
			t.Fatalf("DELETE: %v", err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	// A running restore must not be deletable: the reconciler keeps the data
	// manager scaled down only while this row exists.
	running := seed(models.DirRestore, models.BackupRunning)
	if got := del(running.ID); got != http.StatusConflict {
		t.Errorf("delete running restore = %d, want 409", got)
	}
	if b, err := st.GetBackup(running.ID); err != nil || b.Phase != models.BackupRunning {
		t.Errorf("running restore was disturbed: %+v (err %v)", b, err)
	}
	// One that has not started owns neither yet, and is called off.
	for _, d := range []models.BackupDirection{models.DirBackup, models.DirRestore} {
		pending := seed(d, models.BackupPending)
		if got := del(pending.ID); got != http.StatusNoContent {
			t.Errorf("cancel pending %s = %d, want 204", d, got)
		}
		if _, err := st.GetBackup(pending.ID); err == nil {
			t.Errorf("cancelled %s still listed", d)
		}
	}

	// A succeeded backup owns a snapshot: the row survives as Deleting until the
	// controller has forgotten it from the repository.
	done := seed(models.DirBackup, models.BackupSucceeded)
	if got := del(done.ID); got != http.StatusAccepted {
		t.Errorf("delete succeeded backup = %d, want 202", got)
	}
	b, err := st.GetBackup(done.ID)
	if err != nil {
		t.Fatalf("succeeded backup disappeared before its snapshot was forgotten: %v", err)
	}
	if b.Phase != models.BackupDeleting {
		t.Errorf("phase = %q, want Deleting", b.Phase)
	}

	// Nothing to forget for a failed operation: it goes straight away.
	failed := seed(models.DirBackup, models.BackupFailed)
	if got := del(failed.ID); got != http.StatusNoContent {
		t.Errorf("delete failed backup = %d, want 204", got)
	}
	if _, err := st.GetBackup(failed.ID); err == nil {
		t.Error("failed backup record still present")
	}
}

// Deleting a server has to take its snapshots with it. The backup rows are
// dropped a moment later, so anything left in the bucket is unreachable from the
// panel from then on — invisible, unrestorable, and still billed. The purge Job
// therefore has to be created before the rows go, and in the control plane's
// namespace, because the server's is about to be torn down.
func TestDeleteServerPurgesItsSnapshots(t *testing.T) {
	srv, admin, st, apiSrv, cs := newTestServerFull(t)
	apiSrv.Namespace = "quetzal"
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})

	if r := put(t, admin, srv.URL+"/api/backup-config", map[string]any{
		"endpoint": "s3.example", "bucket": "b", "prefix": "p", "region": "r", "useSSL": true,
		"keepLast": 3, "accessKey": "ak", "secretKey": "sk", "repoPassword": "rp",
	}); r.StatusCode != http.StatusNoContent && r.StatusCode != http.StatusOK {
		t.Fatalf("configure backups = %d", r.StatusCode)
	}

	newServer := func(name string) (uint, string) {
		t.Helper()
		var created struct {
			ID   uint
			Slug string
		}
		r := post(t, admin, srv.URL+"/api/servers", map[string]any{"name": name, "template": "generic-process"})
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create server = %d", r.StatusCode)
		}
		json.NewDecoder(r.Body).Decode(&created)
		r.Body.Close()
		return created.ID, created.Slug
	}
	deleteServer := func(id uint) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/servers/"+itoa(id), nil)
		resp, err := admin.Do(req)
		if err != nil {
			t.Fatalf("delete server: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("delete server = %d, want 204", resp.StatusCode)
		}
	}
	purgeJobs := func() []string {
		t.Helper()
		jobs, err := cs.BatchV1().Jobs("quetzal").List(context.Background(), metav1.ListOptions{})
		if err != nil {
			t.Fatalf("list jobs: %v", err)
		}
		var names []string
		for _, j := range jobs.Items {
			names = append(names, j.Name)
		}
		return names
	}

	// A server that completed a backup owns a snapshot: deleting it must purge.
	withSnapshot, slug := newServer("has-backup")
	if err := st.CreateBackup(&models.Backup{
		ServerID: withSnapshot, Direction: models.DirBackup, Phase: models.BackupSucceeded,
	}); err != nil {
		t.Fatalf("seed backup: %v", err)
	}
	deleteServer(withSnapshot)
	want := "quetzal-purge-" + slug
	if got := purgeJobs(); len(got) != 1 || got[0] != want {
		t.Fatalf("purge jobs = %v, want [%s]", got, want)
	}
	// The credentials it needs must be there too, under a name of its own, and
	// owned by the Job. These Secrets normally live in the server's namespace and
	// go when it is deleted; this one is in the control plane's, which nothing
	// tears down, so without an owner every deleted server would leave its
	// object-store credentials behind for good.
	sec, err := cs.CoreV1().Secrets("quetzal").Get(context.Background(),
		"quetzal-backup-creds-"+slug, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("purge Job has no credentials: %v", err)
	}
	owned := false
	for _, o := range sec.OwnerReferences {
		if o.Kind == "Job" && o.Name == want {
			owned = true
		}
	}
	if !owned {
		t.Errorf("creds secret is not owned by its Job, so nothing collects it: %+v", sec.OwnerReferences)
	}

	// A server that never completed one has no repository, so nothing to purge.
	noSnapshot, _ := newServer("no-backup")
	if err := st.CreateBackup(&models.Backup{
		ServerID: noSnapshot, Direction: models.DirBackup, Phase: models.BackupFailed,
	}); err != nil {
		t.Fatalf("seed backup: %v", err)
	}
	deleteServer(noSnapshot)
	if got := purgeJobs(); len(got) != 1 {
		t.Errorf("a server with no completed backup was purged anyway: %v", got)
	}
}

// restic creates a bucket that is not there, so a typo in the name does not
// fail: it starts a second bucket and sends the backups into it, and the
// mistake looks like success until someone goes looking for the data. Checking
// at the moment the target is configured is the only point where the difference
// is still knowable.
func TestBackupTargetIsVerifiedBeforeItIsStored(t *testing.T) {
	srv, admin, _, apiSrv, _ := newTestServerFull(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})

	var seen objectstore.Target
	var answer error
	apiSrv.CheckBucket = func(_ context.Context, tgt objectstore.Target) error {
		seen = tgt
		return answer
	}
	save := func() int {
		t.Helper()
		return put(t, admin, srv.URL+"/api/backup-config", map[string]any{
			"endpoint": "s3.example", "bucket": "typo-bucket", "region": "fr-par", "useSSL": true,
			"keepLast": 3, "accessKey": "ak", "secretKey": "sk", "repoPassword": "rp",
		}).StatusCode
	}

	answer = errors.New(`bucket "typo-bucket" does not exist`)
	if code := save(); code != http.StatusBadRequest {
		t.Fatalf("a missing bucket was accepted: %d", code)
	}
	if cfg, err := apiSrv.Store.GetBackupConfig(); err == nil && cfg != nil && cfg.Bucket != "" {
		t.Errorf("the rejected target was stored anyway: %+v", cfg)
	}
	if seen.Bucket != "typo-bucket" || seen.Endpoint != "s3.example" || seen.Access != "ak" {
		t.Errorf("checked the wrong target: %+v", seen)
	}

	// Not being able to reach the object store is not the same as the target
	// being wrong: refusing here would leave an operator unable to configure
	// backups because the panel briefly could not connect.
	answer = fmt.Errorf("%w: dial tcp: i/o timeout", objectstore.ErrIndeterminate)
	if code := save(); code != http.StatusOK {
		t.Errorf("an unreachable object store blocked the configuration, or passed without a warning: %d", code)
	}

	answer = nil
	if code := save(); code != http.StatusNoContent {
		t.Errorf("a good target was refused: %d", code)
	}
}

// A target the panel cannot reach is saved, and the admin is now told so: it
// used to go into the log alone, and "unreachable.invalid" was accepted
// without a word.
func TestAnUncheckedBackupTargetComesWithAWarning(t *testing.T) {
	srv, admin, _, apiSrv, _ := newTestServerFull(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	apiSrv.CheckBucket = func(context.Context, objectstore.Target) error {
		return fmt.Errorf("%w: dial tcp: lookup unreachable.invalid: no such host", objectstore.ErrIndeterminate)
	}
	r := put(t, admin, srv.URL+"/api/backup-config", map[string]any{
		"endpoint": "unreachable.invalid:9000", "bucket": "b", "useSSL": false,
		"accessKey": "ak", "secretKey": "sk", "repoPassword": "rp",
	})
	defer r.Body.Close()
	var body struct{ Warning string }
	_ = json.NewDecoder(r.Body).Decode(&body)
	if r.StatusCode != http.StatusOK || !strings.Contains(body.Warning, "could not reach") || !strings.Contains(body.Warning, "no such host") {
		t.Errorf("saving an unreachable target = %d %q, want 200 and a warning that says why", r.StatusCode, body.Warning)
	}
	if cfg, err := apiSrv.Store.GetBackupConfig(); err != nil || cfg.Endpoint != "unreachable.invalid:9000" {
		t.Errorf("the target was not saved: %+v, %v", cfg, err)
	}
}

// Changing the backup target left the old backups listed as restorable, and
// restoring one failed with "the backup repository" and nothing else: the
// panel did not know where each backup went. It records that now, and a backup
// made to a previous target is marked, cannot be restored, and is deleted
// without a snapshot deletion that could only fail.
func TestBackupsFromAPreviousTargetAreNotRestorable(t *testing.T) {
	srv, admin, st, _, _ := newTestServerFull(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"})
	target := func(bucket string) {
		t.Helper()
		if r := put(t, admin, srv.URL+"/api/backup-config", map[string]any{
			"endpoint": "s3.example", "bucket": bucket, "useSSL": true,
			"accessKey": "ak", "secretKey": "sk", "repoPassword": "rp",
		}); r.StatusCode != http.StatusNoContent {
			t.Fatalf("set target %s = %d", bucket, r.StatusCode)
		}
	}
	target("old-bucket")
	var created struct{ ID uint }
	json.NewDecoder(post(t, admin, srv.URL+"/api/servers", map[string]any{"name": "w", "template": "generic-process"}).Body).Decode(&created)
	base := srv.URL + "/api/servers/" + itoa(created.ID) + "/backups"
	// A backup from before targets were recorded, and one that knows it.
	legacy := &models.Backup{ServerID: created.ID, Direction: models.DirBackup, Phase: models.BackupSucceeded}
	if err := st.CreateBackup(legacy); err != nil {
		t.Fatalf("seed: %v", err)
	}

	listed := func() map[uint]bool {
		t.Helper()
		var bs []models.Backup
		getJSON(t, admin, base, &bs)
		out := map[uint]bool{}
		for _, b := range bs {
			out[b.ID] = b.OtherTarget
		}
		return out
	}
	if listed()[legacy.ID] {
		t.Fatal("a backup of the current target is marked as from another")
	}

	target("new-bucket")
	if !listed()[legacy.ID] {
		t.Fatal("after the target changed, its old backup is not marked")
	}
	r := post(t, admin, base+"/"+itoa(legacy.ID)+"/restore", nil)
	var e struct{ Error string }
	_ = json.NewDecoder(r.Body).Decode(&e)
	if r.StatusCode != http.StatusConflict || !strings.Contains(e.Error, "no longer uses") {
		t.Errorf("restoring a backup from the previous target = %d %q, want 409 saying why", r.StatusCode, e.Error)
	}

	// Back to the old target: the backup is restorable again.
	target("old-bucket")
	if listed()[legacy.ID] {
		t.Error("back on its target, the backup is still marked as from another")
	}

	target("new-bucket")
	if code := deleteAs(t, admin, base+"/"+itoa(legacy.ID)); code != http.StatusNoContent {
		t.Errorf("deleting a backup from the previous target = %d, want 204 at once", code)
	}
	if _, err := st.GetBackup(legacy.ID); err == nil {
		t.Error("the record is still there, waiting on a snapshot deletion that cannot run")
	}

	// One whose deletion had begun before the target changed goes the same way,
	// unless a Job of it is still there.
	target("old-bucket")
	left := &models.Backup{ServerID: created.ID, Direction: models.DirBackup, Phase: models.BackupDeleting, Target: "elsewhere", JobName: "quetzal-forget-9"}
	if err := st.CreateBackup(left); err != nil {
		t.Fatal(err)
	}
	for _, there := range []bool{true, false} {
		if code := deleteAs(t, admin, base+"/"+itoa(left.ID)); code != http.StatusNoContent {
			t.Errorf("deleting a backup left deleting = %d, want 204", code)
		}
		if _, err := st.GetBackup(left.ID); (err == nil) != there {
			t.Errorf("the record is there = %v, want %v", err == nil, there)
		}
		if err := st.ReleaseBackupDeletion(left.ID, left.JobName); err != nil {
			t.Fatal(err)
		}
	}
}
