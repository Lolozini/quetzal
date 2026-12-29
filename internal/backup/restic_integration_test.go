package backup

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/lolozini/quetzal/internal/models"
)

// These tests execute the generated shell scripts against a real local restic
// repository. QUETZAL_TEST_RESTIC names the binary, not a replacement command.
func realRestic(t *testing.T) (run func(string) (string, error), snapshots func() [][]string) {
	t.Helper()
	binary := os.Getenv("QUETZAL_TEST_RESTIC")
	if binary == "" {
		t.Skip("set QUETZAL_TEST_RESTIC to a restic binary")
	}
	binary, err := exec.LookPath(binary)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	data := filepath.Join(root, "data")
	dumps := filepath.Join(root, "dumps")
	for _, dir := range []string{bin, data, dumps} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(binary, filepath.Join(bin, "restic")); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{data, dumps} {
		if err := os.WriteFile(filepath.Join(dir, "sample"), []byte("durable data"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	env := append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "RESTIC_REPOSITORY="+filepath.Join(root, "repo"), "RESTIC_PASSWORD=test-password", "RESTIC_CACHE_DIR="+filepath.Join(root, "cache"))
	run = func(script string) (string, error) {
		script = strings.ReplaceAll(script, mountPath, data)
		script = strings.ReplaceAll(script, dumpsPath, dumps)
		cmd := exec.Command("sh", "-c", script)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Logf("restic script: %v\n%s", err, out)
		}
		return string(out), err
	}
	snapshots = func() [][]string {
		cmd := exec.Command(binary, "snapshots", "--json")
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		var all []struct {
			Tags []string `json:"tags"`
		}
		if err := json.Unmarshal(out, &all); err != nil {
			t.Fatal(err)
		}
		var tags [][]string
		for _, snapshot := range all {
			tags = append(tags, snapshot.Tags)
		}
		return tags
	}
	return run, snapshots
}

func TestResticRetryDoesNotDuplicateSnapshot(t *testing.T) {
	run, snapshots := realRestic(t)
	p := Params{Slug: "retry", BackupID: 1, Direction: models.DirBackup, KeepLast: 2}
	script := BuildJob(p).Spec.Template.Spec.Containers[0].Command[2]
	first, err := run(script)
	if err != nil {
		t.Fatal(err)
	}
	if size := ParseBackupSize(first); size != int64(len("durable data")) {
		t.Fatalf("new snapshot size = %d, want the file's bytes", size)
	}
	// A completed snapshot can outlive its pod: retrying the same operation
	// after losing that pod must not occupy a second retention slot.
	retry, err := run(script)
	if err != nil {
		t.Fatal(err)
	}
	if size := ParseBackupSize(retry); size != ParseBackupSize(first) {
		t.Fatalf("retried snapshot size = %d, want %d", size, ParseBackupSize(first))
	}
	if got := snapshots(); len(got) != 1 {
		t.Fatalf("retry created duplicate recovery points: %v", got)
	}
}

func TestResticRetentionTracksChangingDatabasePaths(t *testing.T) {
	run, snapshots := realRestic(t)
	m, st, srv, _, cs := dbFixture(t, true)
	cfg, _ := st.GetBackupConfig()
	cfg.KeepLast = 1
	if err := st.SaveBackupConfig(cfg, "", "", ""); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for round := range 2 {
		b := &models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: models.BackupPending}
		if err := st.CreateBackup(b); err != nil {
			t.Fatal(err)
		}
		m.processPending(ctx)
		b, _ = st.GetBackup(b.ID)
		p := Params{Slug: srv.Slug, BackupID: b.ID, Direction: models.DirBackup, KeepLast: 1}
		if round == 1 {
			p.Databases = []DatabaseParams{{Name: "game"}}
		}
		if _, err := run(BuildJob(p).Spec.Template.Spec.Containers[0].Command[2]); err != nil {
			t.Fatal(err)
		}
		finishJob(t, cs, b.JobName, "", false)
		m.processRunning(ctx)
		m.processDeleting(ctx)
		deleting, err := st.ListBackupsByPhase(models.BackupDeleting)
		if err != nil {
			t.Fatal(err)
		}
		for _, old := range deleting {
			job, err := cs.BatchV1().Jobs(dbNS).Get(ctx, old.JobName, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := run(job.Spec.Template.Spec.Containers[0].Command[2]); err != nil {
				t.Fatal(err)
			}
			finishJob(t, cs, old.JobName, "", false)
		}
		m.processDeleting(ctx)
	}
	if got := snapshots(); len(got) != 1 {
		t.Fatalf("path groups retained untracked snapshots: %v", got)
	}
	rows, err := st.ListBackupsForServer(srv.ID)
	if err != nil || len(rows) != 1 || rows[0].Phase != models.BackupSucceeded {
		t.Fatalf("recovery history differs from repository: %+v %v", rows, err)
	}
}

// A lock whose restic was killed does not stop the server's next operations;
// that of one still at work does, and is left alone.
func TestResticGoesPastAnAbandonedLock(t *testing.T) {
	run, _ := realRestic(t)
	script := func(p Params) string { return BuildJob(p).Spec.Template.Spec.Containers[0].Command[2] }
	copyOf := func(id uint) Params {
		return Params{Slug: "locked", BackupID: id, Direction: models.DirBackup, KeepLast: 2}
	}
	drop := copyOf(1)
	drop.Forget = true
	for id := uint(1); id <= 2; id++ {
		if _, err := run(script(copyOf(id))); err != nil {
			t.Fatal(err)
		}
	}
	// A backup that waits for its input holds a lock.
	out, err := run(`mkfifo "$RESTIC_REPOSITORY.in"
(exec 3<>"$RESTIC_REPOSITORY.in"; exec restic backup --stdin <&3 >/dev/null 2>&1) &
pid=$!
while [ -z "$(ls "$RESTIC_REPOSITORY/locks")" ]; do sleep 0.1; done
rc=0
(` + script(drop) + `) || rc=$?
kill -9 $pid; wait $pid
[ "$rc" = 11 ]`)
	if err != nil {
		t.Fatalf("a deletion beside a live backup: %v\n%s", err, out)
	}
	if out, err := run(`ls "$RESTIC_REPOSITORY/locks" | wc -l`); err != nil || strings.TrimSpace(out) != "1" {
		t.Fatalf("locks left by the killed backup = %q, %v; want its one", out, err)
	}
	if out, err := run(script(drop)); err != nil {
		t.Errorf("a deletion after a killed backup: %v\n%s", err, out)
	}
}
