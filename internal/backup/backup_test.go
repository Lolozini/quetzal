package backup

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8slabels "k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/reconciler"
)

// TestServerHasPodsDetectsDataPod guards the RWO-safety invariant: a restore
// must be deferred while ANY pod mounts the data volume — including the always-on
// data-manager pod, which carries DataLabel (not ServerLabel). If this check
// missed it, a restore could run concurrently with the data-manager and corrupt
// the volume (the reconciler scales the data-manager down during a restore).
func TestServerHasPodsDetectsDataPod(t *testing.T) {
	const ns, slug = "quetzal-srv-s1", "s1"
	mkPod := func(name, labelKey string) *corev1.Pod {
		return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: ns, Labels: map[string]string{labelKey: slug},
		}}
	}

	// Only the data-manager pod present -> must report true.
	cs := fake.NewSimpleClientset(mkPod("data-manager-abc", reconciler.DataLabel))
	if has, err := serverHasPods(context.Background(), cs, ns, slug); err != nil || !has {
		t.Fatalf("data-only: has=%v err=%v, want true", has, err)
	}

	// Only the workload pod present -> true (existing behavior).
	cs = fake.NewSimpleClientset(mkPod("server-abc", reconciler.ServerLabel))
	if has, err := serverHasPods(context.Background(), cs, ns, slug); err != nil || !has {
		t.Fatalf("workload-only: has=%v err=%v, want true", has, err)
	}

	// Only an earlier operation's pod, still going -> true: it may mount the
	// volume, and no longer carries the server's label.
	job := BuildJob(Params{Namespace: ns, Slug: slug, BackupID: 7, Direction: models.DirBackup})
	cs = fake.NewSimpleClientset(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "quetzal-backup-7-x", Namespace: ns, Labels: job.Spec.Template.Labels}})
	if has, err := serverHasPods(context.Background(), cs, ns, slug); err != nil || !has {
		t.Fatalf("operation-only: has=%v err=%v, want true", has, err)
	}

	// Only an activator pod (does not mount data) -> false.
	cs = fake.NewSimpleClientset(mkPod("activator-xyz", reconciler.ActivatorLabel))
	if has, err := serverHasPods(context.Background(), cs, ns, slug); err != nil || has {
		t.Fatalf("activator-only: has=%v err=%v, want false", has, err)
	}

	// Nothing -> false.
	cs = fake.NewSimpleClientset()
	if has, err := serverHasPods(context.Background(), cs, ns, slug); err != nil || has {
		t.Fatalf("empty: has=%v err=%v, want false", has, err)
	}
}

func TestRepository(t *testing.T) {
	cfg := &models.BackupConfig{Endpoint: "minio.minio.svc:9000", Bucket: "quetzal", Prefix: "/games/", UseSSL: false}
	// Per-server repository: prefix + slug appended.
	if got, want := Repository(cfg, "s1"), "s3:http://minio.minio.svc:9000/quetzal/games/s1"; got != want {
		t.Errorf("repo = %q, want %q", got, want)
	}
	cfg.UseSSL = true
	cfg.Prefix = ""
	if got, want := Repository(cfg, "valheim"), "s3:https://minio.minio.svc:9000/quetzal/valheim"; got != want {
		t.Errorf("repo = %q, want %q", got, want)
	}
}

func TestBuildJobDataVolume(t *testing.T) {
	// Data is always the server's PVC.
	pvc := BuildJob(Params{Slug: "s1", BackupID: 1, Direction: models.DirBackup})
	if v := pvc.Spec.Template.Spec.Volumes[0]; v.PersistentVolumeClaim == nil {
		t.Errorf("expected PVC volume, got %+v", v)
	}
}

func TestBuildJobCoLocation(t *testing.T) {
	ns := map[string]string{"disktype": "ssd"}
	// Backup co-locates with the data-manager (which still holds the RWO volume).
	b := BuildJob(Params{Slug: "s1", BackupID: 1, Direction: models.DirBackup, NodeSelector: ns})
	ps := b.Spec.Template.Spec
	if ps.NodeSelector["disktype"] != "ssd" {
		t.Errorf("backup NodeSelector = %v, want it propagated", ps.NodeSelector)
	}
	if ps.Affinity == nil || ps.Affinity.PodAffinity == nil ||
		len(ps.Affinity.PodAffinity.RequiredDuringSchedulingIgnoredDuringExecution) == 0 {
		t.Fatal("backup Job must co-locate (podAffinity) with the data-manager")
	}
	term := ps.Affinity.PodAffinity.RequiredDuringSchedulingIgnoredDuringExecution[0]
	if term.LabelSelector.MatchLabels[reconciler.DataLabel] != "s1" || term.TopologyKey != "kubernetes.io/hostname" {
		t.Errorf("backup affinity term = %+v", term)
	}
	// Restore runs after all data pods are gone (volume free) -> no podAffinity.
	r := BuildJob(Params{Slug: "s1", BackupID: 2, Direction: models.DirRestore, SourceID: 1, NodeSelector: ns})
	if r.Spec.Template.Spec.Affinity != nil {
		t.Errorf("restore Job should have no podAffinity, got %+v", r.Spec.Template.Spec.Affinity)
	}
	if r.Spec.Template.Spec.NodeSelector["disktype"] != "ssd" {
		t.Errorf("restore NodeSelector = %v, want it propagated", r.Spec.Template.Spec.NodeSelector)
	}
}

func TestBuildJobBackup(t *testing.T) {
	p := Params{
		Image: "restic/restic:test", Namespace: "quetzal-srv-s1", Slug: "s1",
		BackupID: 42, Direction: models.DirBackup, KeepLast: 5,
	}
	job := BuildJob(p)
	if job.Name != "quetzal-backup-42" {
		t.Errorf("job name = %q", job.Name)
	}
	c := job.Spec.Template.Spec.Containers[0]
	if c.Image != "restic/restic:test" {
		t.Errorf("image = %q", c.Image)
	}
	// Data volume mounted read-only from the server's PVC.
	vm := c.VolumeMounts[0]
	if vm.MountPath != "/data" || !vm.ReadOnly {
		t.Errorf("volume mount = %+v, want /data read-only", vm)
	}
	if v := job.Spec.Template.Spec.Volumes[0]; v.PersistentVolumeClaim == nil || v.PersistentVolumeClaim.ClaimName != "data" {
		t.Errorf("volume = %+v, want PVC data", v)
	}
	if len(c.EnvFrom) != 1 || c.EnvFrom[0].SecretRef == nil {
		t.Errorf("env should come from the creds secret: %+v", c.EnvFrom)
	}
}

func TestBuildJobRestore(t *testing.T) {
	p := Params{Slug: "s1", BackupID: 7, SourceID: 3, Direction: models.DirRestore}
	job := BuildJob(p)
	if job.Name != "quetzal-restore-7" {
		t.Errorf("job name = %q", job.Name)
	}
	script := job.Spec.Template.Spec.Containers[0].Command[2]
	for _, want := range []string{"restic restore latest", `--tag "bid-3"`, "--target /"} {
		if !strings.Contains(script, want) {
			t.Errorf("restore script missing %q:\n%s", want, script)
		}
	}
	// Restore needs write access.
	if job.Spec.Template.Spec.Containers[0].VolumeMounts[0].ReadOnly {
		t.Error("restore volume must be writable")
	}
}

func TestBuildSecret(t *testing.T) {
	p := Params{Namespace: "ns", Repository: "s3:http://x/b", RepoPassword: "pw", AccessKey: "ak", SecretKey: "sk", Region: "gra"}
	sec := BuildSecret(p)
	if sec.Name != CredsSecretName || sec.Namespace != "ns" {
		t.Errorf("secret meta = %s/%s", sec.Namespace, sec.Name)
	}
	want := map[string]string{
		"RESTIC_REPOSITORY": "s3:http://x/b", "RESTIC_PASSWORD": "pw",
		"AWS_ACCESS_KEY_ID": "ak", "AWS_SECRET_ACCESS_KEY": "sk", "AWS_DEFAULT_REGION": "gra",
	}
	for k, v := range want {
		if sec.StringData[k] != v {
			t.Errorf("secret[%s] = %q, want %q", k, sec.StringData[k], v)
		}
	}
}

func TestParseBackupSize(t *testing.T) {
	logs := `{"message_type":"status","percent_done":0.5}
{"message_type":"summary","files_new":3,"total_bytes_processed":1048576,"snapshot_id":"abc"}
`
	if got := ParseBackupSize(logs); got != 1048576 {
		t.Errorf("size = %d, want 1048576", got)
	}
	if got := ParseBackupSize("no json here"); got != 0 {
		t.Errorf("size = %d, want 0", got)
	}
}

// A forget only rewrites the repository: it must mount nothing (so it never
// contends for the ReadWriteOnce data volume), carry no node placement, target
// exactly the snapshot being deleted, and get a Job name of its own.
func TestBuildJobForget(t *testing.T) {
	p := Params{
		Slug: "s1", BackupID: 7, Direction: models.DirBackup, Forget: true,
		NodeSelector: map[string]string{"disktype": "ssd"},
	}
	j := BuildJob(p)
	ps := j.Spec.Template.Spec
	if len(ps.Volumes) != 0 {
		t.Errorf("forget Job mounts %d volume(s), want none", len(ps.Volumes))
	}
	if len(ps.Containers[0].VolumeMounts) != 0 {
		t.Errorf("forget container has mounts: %+v", ps.Containers[0].VolumeMounts)
	}
	if ps.Affinity != nil {
		t.Errorf("forget Job should have no podAffinity, got %+v", ps.Affinity)
	}
	if ps.NodeSelector != nil {
		t.Errorf("forget Job should not be pinned to a node, got %v", ps.NodeSelector)
	}
	script := ps.Containers[0].Command[2]
	if !strings.Contains(script, `--tag "bid-7"`) || !strings.Contains(script, "forget") || !strings.Contains(script, "--prune") {
		t.Errorf("forget script does not remove the tagged snapshot:\n%s", script)
	}
	// restic rejects a forget with no retention policy, whatever the filters
	// select: "no policy was specified, no snapshots will be removed", exit 1.
	// Asserting the tag and --prune are present is not enough — that is what the
	// first version of this test did, and the command never worked once.
	if !strings.Contains(script, "--unsafe-allow-remove-all") {
		t.Errorf("forget script has no policy and no --unsafe-allow-remove-all, so restic will refuse it:\n%s", script)
	}
	if strings.Contains(script, "restic backup") || strings.Contains(script, "restic restore") {
		t.Errorf("forget script should not back up or restore:\n%s", script)
	}
	if got, want := JobName(p), "quetzal-forget-7"; got != want {
		t.Errorf("JobName = %q, want %q (must not collide with the backup Job)", got, want)
	}
}

// A backup that fails is only actionable if the record says why. When a Job
// retries, the newest attempt can die before its container starts — a missing
// secret, an image that will not pull — and produce no logs at all, which used
// to leave the user with a bare "backup job failed". The reason Kubernetes
// recorded on the pod is then the whole story.
func TestContainerFailureExplainsAPodThatNeverRan(t *testing.T) {
	waiting := &corev1.Pod{Status: corev1.PodStatus{
		ContainerStatuses: []corev1.ContainerStatus{{
			State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{
				Reason:  "CreateContainerConfigError",
				Message: `secret "quetzal-backup-creds" not found`,
			}},
		}},
	}}
	got := containerFailure(waiting)
	if !strings.Contains(got, "quetzal-backup-creds") || !strings.Contains(got, "CreateContainerConfigError") {
		t.Errorf("waiting reason = %q, want the reason and the message", got)
	}

	terminated := &corev1.Pod{Status: corev1.PodStatus{
		ContainerStatuses: []corev1.ContainerStatus{{
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				Reason: "OOMKilled", ExitCode: 137,
			}},
		}},
	}}
	if got := containerFailure(terminated); !strings.Contains(got, "OOMKilled") {
		t.Errorf("terminated reason = %q, want OOMKilled", got)
	}

	// A container that ran and exited cleanly has nothing to add: whatever
	// happened is in the logs, and inventing a reason here would mask them.
	ok := &corev1.Pod{Status: corev1.PodStatus{
		ContainerStatuses: []corev1.ContainerStatus{{
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				Reason: "Completed", ExitCode: 0,
			}},
		}},
	}}
	if got := containerFailure(ok); got != "" {
		t.Errorf("completed container = %q, want empty", got)
	}
}

// A restore has to leave the volume matching the snapshot. Without --delete a
// file created after the snapshot survives, so rolling a server back after a bad
// mod install kept the mod's files — defeating the point of the restore, and
// contradicting what the panel tells the user is about to happen.
//
// The include filter is not cosmetic: restic refuses "--target / --delete"
// without one, because the snapshot's root holds only the data directory and an
// unfiltered delete would take that directory's siblings at / with it.
func TestBuildJobRestoreMatchesTheSnapshot(t *testing.T) {
	j := BuildJob(Params{Slug: "s1", BackupID: 9, SourceID: 4, Direction: models.DirRestore})
	script := j.Spec.Template.Spec.Containers[0].Command[2]
	if !strings.Contains(script, "restic restore") || !strings.Contains(script, `--tag "bid-4"`) {
		t.Fatalf("not a restore of the source snapshot:\n%s", script)
	}
	if !strings.Contains(script, "--delete") {
		t.Errorf("restore merges into the volume instead of matching the snapshot:\n%s", script)
	}
	if !strings.Contains(script, "--include "+mountPath) {
		t.Errorf("restore deletes without scoping to the data path, which restic refuses:\n%s", script)
	}
	if !strings.Contains(script, "--target /") {
		t.Errorf("restore does not target / (restic stores absolute paths):\n%s", script)
	}
}

// Deleting a server used to drop its backup rows and leave every snapshot in the
// bucket: unreachable from the panel, and billed for ever. The purge Job runs in
// the control plane's namespace because the server's is being torn down, which it
// can only do by touching nothing but the repository.
func TestBuildJobPurge(t *testing.T) {
	p := Params{
		Slug: "s1", Namespace: "quetzal", Purge: true,
		NodeSelector: map[string]string{"disktype": "ssd"},
	}
	j := BuildJob(p)
	if j.Name != "quetzal-purge-s1" {
		t.Errorf("job name = %q, want it named after the server (its backup rows are gone)", j.Name)
	}
	if j.Namespace != "quetzal" {
		t.Errorf("job namespace = %q, want the control plane's", j.Namespace)
	}
	ps := j.Spec.Template.Spec
	if len(ps.Volumes) != 0 || len(ps.Containers[0].VolumeMounts) != 0 {
		t.Errorf("purge Job touches the data volume, so it cannot outlive the namespace: %+v", ps.Volumes)
	}
	if ps.NodeSelector != nil || ps.Affinity != nil {
		t.Errorf("purge Job is pinned to the server's placement: %v %+v", ps.NodeSelector, ps.Affinity)
	}
	if got := SecretName(p); got != CredsSecretName+"-s1" {
		t.Errorf("purge creds secret = %q, want a per-server name (purges share one namespace)", got)
	}
	script := ps.Containers[0].Command[2]
	if !strings.Contains(script, `--host "s1"`) || !strings.Contains(script, "--unsafe-allow-remove-all") ||
		!strings.Contains(script, "--prune") {
		t.Errorf("purge does not drop every snapshot for the server:\n%s", script)
	}
	if strings.Contains(script, "--tag") {
		t.Errorf("purge filters by tag, so it would leave the other snapshots behind:\n%s", script)
	}
	// A server deleted before its first backup has no repository at all, which
	// restic reports as exit 10 — that alone is not a failure. Every other
	// non-zero code has to stay one: swallowing them would report a successful
	// purge while the snapshots are still in the bucket, the exact outcome this
	// job exists to prevent (wrong credentials, for instance, is exit 1).
	if !strings.Contains(script, `[ "$rc" = 10 ] && exit 0`) {
		t.Errorf("purge does not treat a missing repository as nothing to do:\n%s", script)
	}
	if !strings.Contains(script, `[ "$rc" = 0 ] || exit "$rc"`) {
		t.Errorf("purge swallows real failures as success:\n%s", script)
	}
	if strings.Contains(script, "2>&1") {
		t.Errorf("purge hides restic's error from the pod log:\n%s", script)
	}
}

// A backup's message is readable by anyone with view access to the server — the
// weakest per-server permission — while the backup target is admin-only. restic
// names the repository in most of its errors, so reporting its output verbatim
// handed every subuser the operator's object store endpoint, bucket and prefix.
// On a panel with customers that is a disclosure; the part of the message worth
// reading survives redaction.
func TestRedactRepositoryKeepsTheErrorAndDropsTheURL(t *testing.T) {
	repo := "s3:https://s3.example.cloud/ops-backups/prod/customer-srv-a1b2"
	msg := "Fatal: create key in repository at " + repo + " failed: Stat: Access Denied."
	got := redactRepository(msg, repo)
	for _, secret := range []string{"s3.example.cloud", "ops-backups", "customer-srv-a1b2"} {
		if strings.Contains(got, secret) {
			t.Errorf("redacted message still leaks %q: %s", secret, got)
		}
	}
	if !strings.Contains(got, "Access Denied") {
		t.Errorf("redaction ate the actual error: %s", got)
	}
	// restic prints the URL without its scheme prefix in some messages.
	bare := strings.TrimPrefix(repo, "s3:")
	if got := redactRepository("unable to open config file: "+bare+"/config", repo); strings.Contains(got, "ops-backups") {
		t.Errorf("bare URL not redacted: %s", got)
	}
	// Nothing to match must not mangle the message.
	if got := redactRepository("no space left on device", repo); got != "no space left on device" {
		t.Errorf("unrelated message altered: %s", got)
	}
	if got := redactRepository("anything", ""); got != "anything" {
		t.Errorf("empty repository altered the message: %s", got)
	}
}

// A restore marks the restored data installed at the server's current install
// generation. The snapshot carries the marker of its own day, and when that was
// before the last reinstall the next start re-ran the install over the restored
// data -- wiping it first if that reinstall had asked for a wipe.
func TestRestoreMarksTheDataInstalled(t *testing.T) {
	root := t.TempDir()
	bin := t.TempDir()
	// A restic that "restores" a snapshot whose marker is from generation 1.
	fake := "#!/bin/sh\nprintf 1 > " + root + "/.quetzal-installed\n"
	if err := os.WriteFile(filepath.Join(bin, "restic"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	job := BuildJob(Params{Slug: "s1", BackupID: 9, SourceID: 4, Direction: models.DirRestore, InstallGen: 3})
	script := strings.ReplaceAll(job.Spec.Template.Spec.Containers[0].Command[2], mountPath, root)
	cmd := exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("restore script: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(filepath.Join(root, ".quetzal-installed")); string(b) != "3" {
		t.Errorf("marker after restore = %q, want 3", b)
	}

	// Whatever the snapshot holds under the marker's name, a pipe included, the
	// restore ends with the marker.
	for name, put := range map[string]string{
		"a pipe":      "rm -f M; mkfifo M",
		"a directory": "rm -f M; mkdir -p M/x",
		"a link":      "rm -f M; ln -s /nowhere/marker M",
	} {
		marker := filepath.Join(root, ".quetzal-installed")
		if err := os.WriteFile(filepath.Join(bin, "restic"), []byte("#!/bin/sh\n"+strings.ReplaceAll(put, "M", marker)+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := exec.CommandContext(ctx, "sh", "-c", script)
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		cancel()
		if fi, err := os.Lstat(marker); err != nil || !fi.Mode().IsRegular() {
			t.Errorf("%s: the marker is not a file: %v", name, err)
			_ = os.RemoveAll(marker)
			continue
		}
		if b, _ := os.ReadFile(marker); string(b) != "3" {
			t.Errorf("%s: marker after restore = %q, want 3", name, b)
		}
	}
	// A failed restore writes nothing (set -e stops before the marker).
	if err := os.WriteFile(filepath.Join(bin, "restic"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(root, ".quetzal-installed"))
	cmd = exec.Command("sh", "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
	if err := cmd.Run(); err == nil {
		t.Error("a failed restore exited 0")
	}
	if _, err := os.Stat(filepath.Join(root, ".quetzal-installed")); err == nil {
		t.Error("a failed restore marked the server installed")
	}
}

func TestJobOutcome(t *testing.T) {
	one := int32(1)
	cond := func(ty batchv1.JobConditionType) []batchv1.JobCondition {
		return []batchv1.JobCondition{{Type: ty, Status: corev1.ConditionTrue}}
	}
	cases := []struct {
		name         string
		status       batchv1.JobStatus
		done, failed bool
	}{
		{"running", batchv1.JobStatus{Active: 1}, false, false},
		// The first pod failed and the Job is retrying: not a verdict yet.
		{"retrying", batchv1.JobStatus{Failed: 1, Active: 1}, false, false},
		{"succeeded on retry", batchv1.JobStatus{Failed: 1, Succeeded: 1}, true, false},
		{"complete condition", batchv1.JobStatus{Conditions: cond(batchv1.JobComplete)}, true, false},
		{"failed condition", batchv1.JobStatus{Failed: 2, Conditions: cond(batchv1.JobFailed)}, false, true},
		// Deadline exceeded: failed with no pod failure counted.
		{"deadline", batchv1.JobStatus{Conditions: cond(batchv1.JobFailed)}, false, true},
		{"retries exhausted, no condition yet", batchv1.JobStatus{Failed: 2}, false, true},
	}
	for _, c := range cases {
		job := &batchv1.Job{Spec: batchv1.JobSpec{BackoffLimit: &one}, Status: c.status}
		done, failed := jobOutcome(job)
		if done != c.done || failed != c.failed {
			t.Errorf("%s: done=%v failed=%v, want %v %v", c.name, done, failed, c.done, c.failed)
		}
	}
}

func TestParseBackupSizeFromRetriedSnapshot(t *testing.T) {
	logs := `[{"time":"2026-10-07T12:00:00Z","summary":{"total_bytes_processed":1200}},{"time":"2026-10-06T12:00:00Z","summary":{"total_bytes_processed":400}}]`
	if got := ParseBackupSize(logs); got != 1200 {
		t.Fatalf("latest reused snapshot size = %d, want 1200", got)
	}
	logs = "[]\nnot JSON\n" + `{"message_type":"summary","total_bytes_processed":42}`
	if got := ParseBackupSize(logs); got != 42 {
		t.Fatalf("backup after empty snapshot search size = %d, want 42", got)
	}
}

// The Jobs' policy is worth nothing unless it selects the pods of every Job,
// whatever it does.
func TestJobPodsAreSelectedByTheJobsPolicy(t *testing.T) {
	np := reconciler.BuildJobsNetworkPolicy(&models.Server{Namespace: "ns"}, nil)
	sel, err := metav1.LabelSelectorAsSelector(&np.Spec.PodSelector)
	if err != nil {
		t.Fatalf("selector: %v", err)
	}
	for _, p := range []Params{
		{Slug: "s1", BackupID: 1, Direction: models.DirBackup},
		{Slug: "s1", BackupID: 2, Direction: models.DirRestore},
		{Slug: "s1", BackupID: 3, Direction: models.DirDatabaseImport, Databases: twoDatabases()[:1], ImportPath: "/dumps/a.sql"},
		{Slug: "s1", BackupID: 4, Forget: true},
	} {
		job := BuildJob(p)
		if !sel.Matches(k8slabels.Set(job.Spec.Template.Labels)) {
			t.Errorf("%s: the Jobs policy does not select %v", JobName(p), job.Spec.Template.Labels)
		}
	}
}

// An operation's pods carried the server's label, which the game's Service
// selects: while a backup ran, its pod was an endpoint players were sent to,
// the console could deliver a stop command to restic instead of the game, and
// the kill action deleted it. They carry none of the game's labels now.
func TestOperationPodsAreNotTakenForTheGame(t *testing.T) {
	s := &models.Server{Slug: "s1", Namespace: "quetzal-srv-s1"}
	tmpl := &models.Template{Ports: []models.PortSpec{{Port: 25565, Protocol: "TCP"}}}
	svc := reconciler.BuildService(s, tmpl, false)
	sel := k8slabels.SelectorFromSet(svc.Spec.Selector)
	for _, p := range []Params{
		{Slug: "s1", BackupID: 1, Direction: models.DirBackup},
		{Slug: "s1", BackupID: 2, Direction: models.DirRestore},
		{Slug: "s1", BackupID: 3, Forget: true},
	} {
		pod := BuildJob(p).Spec.Template.Labels
		if sel.Matches(k8slabels.Set(pod)) {
			t.Errorf("%s: the game's Service selects the operation's pods %v", JobName(p), pod)
		}
		if _, ok := pod[reconciler.ServerLabel]; ok {
			t.Errorf("%s: the operation's pods carry the server's label, which the console and the kill action look for", JobName(p))
		}
	}
}
