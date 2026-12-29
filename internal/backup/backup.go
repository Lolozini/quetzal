// Package backup builds the Kubernetes objects that back up and restore a
// server's data volume with restic, to any S3-compatible target. It is
// provider-neutral (endpoint/bucket/credentials/password are all configurable)
// and uses no sidecar: each operation is a one-shot Job that mounts the data
// PVC. restic provides encryption, deduplication, retention and restore.
package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/lolozini/quetzal/internal/images"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/reconciler"
)

const (
	// CredsSecretName is the per-namespace Secret holding restic credentials.
	CredsSecretName = "quetzal-backup-creds"
	// BackupLabel marks backup Jobs/Secrets (value = backup operation ID).
	BackupLabel         = reconciler.BackupJobLabel
	mountPath           = "/data"
	retentionAnnotation = "quetzal.dev/keep-last"
)

// Params is everything needed to render a backup/restore operation.
type Params struct {
	Image        string
	Namespace    string
	Slug         string
	BackupID     uint
	Direction    models.BackupDirection
	SourceID     uint // restore: the backup ID to restore from
	KeepLast     int
	Repository   string // restic repository URL (s3:...)
	Region       string
	AccessKey    string
	SecretKey    string
	RepoPassword string
	// NodeSelector co-locates the Job with the server's pods (it mounts the same
	// ReadWriteOnce data PVC), mirroring the game/data-manager placement.
	NodeSelector map[string]string
	// Offline backups (transfers) run only after all volume writers are gone.
	Offline bool
	// Forget turns the operation into a snapshot deletion: restic drops the
	// snapshot tagged with BackupID from the repository. It touches only the
	// repository, so unlike a backup or restore it mounts no data volume and
	// needs no node placement.
	Forget bool
	// InstallGen is the server's install generation, written into the install
	// marker after a restore (see the restore script).
	InstallGen int
	// Purge drops every snapshot the server has, for when the server itself is
	// deleted. Like Forget it only talks to the repository — which also means it
	// has no affinity to the server's cluster or namespace, so it can run in the
	// control plane's own namespace and outlive the namespace being torn down.
	Purge bool
	// Databases are the server's databases a backup dumps into its snapshot,
	// a restore loads back, or -- the one -- an import loads a file into.
	Databases []DatabaseParams
	// ImportPath is the file an import loads, relative to the volume's root;
	// ImportWipe empties the database first.
	ImportPath string
	ImportWipe bool
	// Excludes are the restic exclude patterns (see ResticExcludes) a backup
	// leaves out, or a restore leaves as they are on the volume: the paths
	// its snapshot never held.
	Excludes string
}

// excludesFile is where an operation's script writes its exclude patterns,
// handed to it in excludesEnv: as data in the environment, never as text of
// the script, since a server's users write them.
const (
	excludesFile = "/tmp/quetzal-excludes"
	excludesEnv  = "QUETZAL_EXCLUDES"
)

// literalEnv is an environment variable whose container reads value as it is
// written here. Kubernetes expands $(NAME) in a variable's value and turns $$
// into $, so text that is not the panel's own goes through this.
func literalEnv(name, value string) corev1.EnvVar {
	return corev1.EnvVar{Name: name, Value: strings.ReplaceAll(value, "$", "$$")}
}

// repoOnly reports whether the operation touches only the restic repository, and
// so needs no data volume, no node placement and no co-location.
func (p Params) repoOnly() bool { return p.Forget || p.Purge }

// Repository builds a restic S3 repository URL for a server. Each server gets
// its own repository (…/<prefix>/<slug>) so concurrent backups of different
// servers never contend on restic's exclusive forget/prune lock.
func Repository(cfg *models.BackupConfig, slug string) string {
	scheme := "https://"
	if !cfg.UseSSL {
		scheme = "http://"
	}
	repo := "s3:" + scheme + cfg.Endpoint + "/" + cfg.Bucket
	if p := strings.Trim(cfg.Prefix, "/"); p != "" {
		repo += "/" + p
	}
	if slug != "" {
		repo += "/" + slug
	}
	return repo
}

// TargetID fingerprints where a backup target keeps its snapshots: the
// endpoint, bucket and prefix that every server's repository URL is built
// from. Each backup records it, so a backup made to a target the panel has
// since left is known as such. A fingerprint rather than the location itself:
// a backup's record is readable by anyone who can view its server, and where
// the target is stays the administrators' business.
func TargetID(cfg *models.BackupConfig) string {
	loc := strings.ToLower(strings.TrimSpace(cfg.Endpoint)) + "\x00" +
		strings.TrimSpace(cfg.Bucket) + "\x00" + strings.Trim(strings.TrimSpace(cfg.Prefix), "/")
	sum := sha256.Sum256([]byte(loc))
	return hex.EncodeToString(sum[:8])
}

// OtherTargetMessage explains why a backup made to another target cannot be
// restored.
const OtherTargetMessage = "this backup was made to a backup target the panel no longer uses; it can be restored once that target is set again"

// Image returns the runner image, defaulting when unset.
func Image(cfg *models.BackupConfig) string {
	if cfg.RunnerImage != "" {
		return cfg.RunnerImage
	}
	return images.Restic
}

// JobName is the deterministic Job name for an operation. A forget gets its own
// name so it never collides with the backup Job that created the snapshot.
func JobName(p Params) string {
	if p.Purge {
		// Named after the server, not a backup: the rows are already gone by the
		// time this runs. Slugs carry a random suffix and are never reused, so it
		// stays unique in the shared namespace it runs in.
		return fmt.Sprintf("quetzal-purge-%s", p.Slug)
	}
	if p.Forget {
		return fmt.Sprintf("quetzal-forget-%d", p.BackupID)
	}
	return fmt.Sprintf("quetzal-%s-%d", p.Direction, p.BackupID)
}

// labels mark an operation's Job, its pods and its Secret. Not with the
// server's own label: that is what the game's Service selects, and what the
// console, the kill action and the wait for a stopped game look for, so a
// backup's pod was taken for the game -- an endpoint players were sent to while
// it ran, the pod a stop command was delivered to, a pod the kill action
// deleted.
func labels(p Params) map[string]string {
	return map[string]string{
		"app.kubernetes.io/managed-by": "quetzal",
		BackupLabel:                    fmt.Sprintf("%d", p.BackupID),
	}
}

// SecretName is the Secret holding an operation's restic credentials. Backups,
// restores and single-snapshot deletions run in the server's own namespace and
// can share one name. A purge runs in the control plane's namespace, alongside
// the purges of other servers, and each carries a different RESTIC_REPOSITORY —
// so it gets a name of its own rather than fighting over the shared one.
func SecretName(p Params) string {
	if p.Purge {
		return CredsSecretName + "-" + p.Slug
	}
	return CredsSecretName
}

// BuildSecret renders the credentials Secret for an operation: restic's, and
// the password of each database it works on. An import talks to its database
// only, and gets nothing of the backup target.
func BuildSecret(p Params) *corev1.Secret {
	data := map[string]string{}
	if !importsDirection(p) {
		data = map[string]string{
			"RESTIC_REPOSITORY":     p.Repository,
			"RESTIC_PASSWORD":       p.RepoPassword,
			"AWS_ACCESS_KEY_ID":     p.AccessKey,
			"AWS_SECRET_ACCESS_KEY": p.SecretKey,
			"AWS_DEFAULT_REGION":    p.Region,
		}
	}
	for i, db := range p.Databases {
		data[dbPasswordKey(i)] = db.Password
	}
	return &corev1.Secret{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Secret"},
		ObjectMeta: metav1.ObjectMeta{Name: SecretName(p), Namespace: p.Namespace, Labels: labels(p)},
		StringData: data,
	}
}

// pastStaleLocks makes the script's restic commands go past the lock that one
// killed, or refused the deletion of its own lock, left behind: it used to stop
// every operation of the server until someone removed it by hand. Exit 11 means
// the repository is locked; unlock then removes only the locks nobody has
// refreshed for 30 minutes -- a live restic does every five -- or whose process
// is gone from this very pod, so one that works elsewhere keeps its own and the
// command fails as before.
const pastStaleLocks = `restic() {
  code=0
  command restic "$@" || code=$?
  [ "$code" = 11 ] || return "$code"
  command restic unlock >&2 || return 11
  command restic "$@"
}
`

// BuildJob renders the one-shot Job for an operation: restic for a backup, a
// restore or a snapshot deletion, the MariaDB client for a database import. A
// backup of a server with databases dumps them first, in init containers, and
// restic copies the dumps with the files; a restore asked for them extracts
// the dumps with the files, and init containers load them back after restic.
func BuildJob(p Params) *batchv1.Job {
	tag := fmt.Sprintf("bid-%d", p.BackupID)
	var script string
	switch {
	case p.Purge:
		// Drop every snapshot this server has, for when the server itself is
		// deleted: its repository is per-server, so nothing else lives in it.
		//
		// A repository that was never initialised (no backup ever ran) is not an
		// error, and restic says so specifically: exit 10 means the repository
		// does not exist. Anything else — wrong credentials is exit 1 — is a real
		// failure and has to stay one. Treating every non-zero code as "nothing
		// to purge" would report success while the snapshots are still there,
		// which is the outcome this whole job exists to prevent. stderr is left
		// alone so the reason reaches the pod log.
		script = fmt.Sprintf(`set -e
rc=0
restic snapshots >/dev/null || rc=$?
[ "$rc" = 10 ] && exit 0
[ "$rc" = 0 ] || exit "$rc"
restic forget --host %q --unsafe-allow-remove-all --prune
`, p.Slug)
	case p.Forget:
		// Drop this one snapshot and reclaim its space. --prune is what actually
		// removes the data from the bucket; forgetting alone only unlinks it.
		//
		// --unsafe-allow-remove-all is required, not optional: restic refuses a
		// forget that carries no retention policy ("no policy was specified, no
		// snapshots will be removed") even when the filters select a single
		// snapshot, and exits non-zero. The filters are what make it safe here —
		// the tag is the backup's primary key, so it names exactly one snapshot,
		// and --host scopes it to this server's.
		//
		// An already-absent snapshot is not an error: a tag that matches nothing
		// still exits 0, which keeps the delete idempotent on retry.
		script = fmt.Sprintf(`set -e
restic forget --host %q --tag %q --unsafe-allow-remove-all --prune
`, p.Slug, tag)
	case p.Direction == models.DirRestore:
		srcTag := fmt.Sprintf("bid-%d", p.SourceID)
		// Restore the snapshot tagged with the source backup into the PVC. restic
		// stores absolute paths, so target "/" recreates /data.
		//
		// --delete makes the volume match the snapshot instead of merging into it.
		// Without it a file created after the snapshot survives, so rolling a
		// server back after a bad mod install left the mod's files in place — the
		// exact thing the restore was for, and not what the panel promises
		// ("current data will be overwritten by the snapshot").
		//
		// --include is mandatory, not decoration: restic refuses "--target /
		// --delete" without a filter ("must be combined with an include or exclude
		// filter"), and rightly so — the snapshot's root holds only the data
		// directory, so an unfiltered delete would take that directory's siblings
		// at / with it. Scoping the deletion to the data path keeps it to the
		// volume.
		//
		// The restored data then counts as installed, as it does on Pterodactyl:
		// the snapshot carries the install marker of its day, and a snapshot
		// older than the last reinstall carried an older generation, so the next
		// start re-ran the install over the data that had just been restored
		// (wiping it first, when that reinstall had asked for a wipe). The marker
		// is written anew, whatever the snapshot holds under its name -- a pipe
		// would be waited on -- and goes to the owner of the volume's root, which
		// is the server's user.
		//
		// A snapshot that left paths out (the server's ignore file) restores the
		// volume's own folder instead, its paths read from there, so that the
		// left-out ones can be excluded: restic refuses an exclude beside the
		// include, and deletes only what its filters let through. Those paths
		// stay as they are -- a game's files, which the snapshot never held
		// and the delete would otherwise have taken.
		restore := fmt.Sprintf("restic restore latest --host %q --tag %q --target / --delete --include %s", p.Slug, srcTag, mountPath)
		if p.Excludes != "" {
			restore = fmt.Sprintf("printf '%%s\\n' \"$%s\" > %s\nrestic restore %q --host %q --tag %q --target %s --delete --exclude-file %s",
				excludesEnv, excludesFile, "latest:"+mountPath, p.Slug, srcTag, mountPath, excludesFile)
		}
		script = fmt.Sprintf(`set -e
%s
marker=%s/.quetzal-installed
rm -rf -- "$marker"
printf '%%s' %q > "$marker"
chown "$(stat -c %%u:%%g %s)" "$marker" 2>/dev/null || true
`, restore, mountPath, strconv.Itoa(p.InstallGen), mountPath)
		if len(p.Databases) > 0 {
			// The dumps go beside the volume, for the load steps that follow.
			script += fmt.Sprintf("restic restore latest --host %q --tag %q --target %s --include %s\n",
				p.Slug, srcTag, restorePath, dumpsPath)
		}
	default: // backup
		// The first backup of a server creates its repository, and restic says
		// when there is none: exit 10. Any other failure is the answer, with its
		// own error. This used to be "snapshots || init", which hid the error of
		// the first command, then waited again for the second on a target that
		// never answered, and reported "create repository ... failed" whatever
		// had gone wrong -- a refused key, a wrong password, a missing bucket.
		// A retry must reuse its operation's snapshot, not spend another
		// retention slot. Retention is queued durably by the controller after
		// success and deletes exact tags, independent of changing path groups.
		run := fmt.Sprintf("restic backup %s --host %q --tag quetzal --tag %q --json", backupPaths(p), p.Slug, tag)
		if p.Excludes != "" {
			run = fmt.Sprintf("printf '%%s\\n' \"$%s\" > %s\n%s --exclude-file %s", excludesEnv, excludesFile, run, excludesFile)
		}
		script = fmt.Sprintf(`set -e
rc=0
restic snapshots >/dev/null || rc=$?
if [ "$rc" = 10 ]; then
  restic init
elif [ "$rc" != 0 ]; then
  exit "$rc"
fi
existing=$(restic snapshots --host %q --tag %q --json)
case "$existing" in
  '[]'|'null')
%s
    ;;
  *) printf '%%s\n' "$existing" ;;
esac
`, p.Slug, tag, run)
	}

	script = pastStaleLocks + script

	backoff := int32(1)
	// An import runs once. Its file is not idempotent -- without the wipe, its
	// INSERTs landed twice when a failed first attempt was retried -- and the
	// retry's own error ("PROCEDURE ... already exists", for what the first
	// attempt created) took the place of the one that said what was wrong.
	if importsDirection(p) {
		backoff = 0
	}
	// The Job is durable completion evidence. Only the controller may remove it
	// after committing the result; an automatic TTL could erase it during an
	// outage and make a destructive operation's outcome unknowable.
	// A Job with no deadline can stall forever -- a bucket that stopped answering
	// mid-transfer leaves restic waiting, the operation never finishes, and a
	// transfer built on it pins its server indefinitely. Six hours is far more
	// than any real backup or restore needs (a hundred gigabytes at a handful of
	// megabytes a second) and far less than never, and hitting it fails the
	// operation with a reason rather than leaving it hanging.
	deadline := int64(6 * 60 * 60)
	var annotations map[string]string
	if p.Direction == models.DirBackup && !p.repoOnly() {
		keep := p.KeepLast
		if keep <= 0 {
			keep = 7
		}
		annotations = map[string]string{retentionAnnotation: strconv.Itoa(keep)}
	}
	var ttl *int32
	if p.Purge {
		// Server teardown has already removed its records; no result remains to
		// commit for this best-effort, repository-only Job.
		seconds := int32(86400)
		ttl = &seconds
	}

	return &batchv1.Job{
		TypeMeta:   metav1.TypeMeta{APIVersion: "batch/v1", Kind: "Job"},
		ObjectMeta: metav1.ObjectMeta{Name: JobName(p), Namespace: p.Namespace, Labels: labels(p), Annotations: annotations},
		Spec: batchv1.JobSpec{
			BackoffLimit:            &backoff,
			TTLSecondsAfterFinished: ttl,
			ActiveDeadlineSeconds:   &deadline,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels(p)},
				Spec:       podSpec(p, script),
			},
		},
	}
}

// backupPaths is what a backup copies: the volume, and the dumps of the
// server's databases when it has some.
func backupPaths(p Params) string {
	if len(p.Databases) > 0 {
		return mountPath + " " + dumpsPath
	}
	return mountPath
}

// podSpec lays out an operation's pod around its restic script.
func podSpec(p Params, script string) corev1.PodSpec {
	ro := p.Direction == models.DirBackup || importsDirection(p)

	// Mount the same data the server uses: its PVC. A forget only rewrites the
	// repository, so it takes no volume at all — which also keeps it off the
	// ReadWriteOnce mount and lets it run while the server is up.
	var volumes []corev1.Volume
	var mounts []corev1.VolumeMount
	if !p.repoOnly() {
		volumes = []corev1.Volume{{
			Name: "data",
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: reconciler.DataVolume,
					ReadOnly:  ro,
				},
			},
		}}
		mounts = []corev1.VolumeMount{{Name: "data", MountPath: mountPath, ReadOnly: ro}}
	}

	// A backup mounts the volume read-only while the data-manager still holds the
	// ReadWriteOnce mount, so the Job must land on the same node -- and so does
	// an import, which reads its file from there. A restore runs only after
	// every data-mounting pod is gone (the manager defers it), so the volume is
	// free and node placement is left to the volume/NodeSelector. A forget
	// mounts nothing, so it must not inherit the volume's node pinning.
	nodeSelector := p.NodeSelector
	if p.repoOnly() {
		nodeSelector = nil
	}
	var affinity *corev1.Affinity
	if ro && !p.repoOnly() && !p.Offline {
		affinity = &corev1.Affinity{PodAffinity: &corev1.PodAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{{
				LabelSelector: &metav1.LabelSelector{MatchLabels: map[string]string{reconciler.DataLabel: p.Slug}},
				TopologyKey:   "kubernetes.io/hostname",
			}},
		}}
	}
	// Nothing here talks to the Kubernetes API.
	noToken := false
	spec := corev1.PodSpec{
		RestartPolicy:                corev1.RestartPolicyNever,
		NodeSelector:                 nodeSelector,
		Affinity:                     affinity,
		AutomountServiceAccountToken: &noToken,
		Volumes:                      volumes,
	}
	restic := corev1.Container{
		Name:    "restic",
		Image:   p.Image,
		Command: []string{"/bin/sh", "-c", script},
		EnvFrom: []corev1.EnvFromSource{{
			SecretRef: &corev1.SecretEnvSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: SecretName(p)},
			},
		}},
		Env:          resticEnv(),
		VolumeMounts: mounts,
		Resources:    jobResources(resticMemory, resticCPUs),
	}
	if p.Excludes != "" {
		restic.Env = append(restic.Env, literalEnv(excludesEnv, p.Excludes))
	}

	switch {
	case importsDirection(p):
		spec.Containers = []corev1.Container{importContainer(p, mounts)}
	case p.repoOnly() || len(p.Databases) == 0:
		spec.Containers = []corev1.Container{restic}
	case p.Direction == models.DirBackup:
		// The dumps first, then restic copies them with the files.
		spec.Volumes = append(spec.Volumes, dumpsVolumeSource())
		spec.InitContainers = dumpContainers(p)
		restic.VolumeMounts = append(restic.VolumeMounts, corev1.VolumeMount{Name: dumpsVolume, MountPath: dumpsPath, ReadOnly: true})
		spec.Containers = []corev1.Container{restic}
	default:
		// restic first -- the files, and the dumps beside them -- then the
		// databases, one after the other. Init containers run in order and
		// stop at the first that fails; the pod's own container only marks the
		// end of it.
		spec.Volumes = append(spec.Volumes, dumpsVolumeSource())
		restic.VolumeMounts = append(restic.VolumeMounts, corev1.VolumeMount{Name: dumpsVolume, MountPath: restorePath})
		spec.InitContainers = append([]corev1.Container{restic}, loadContainers(p)...)
		spec.Containers = []corev1.Container{{
			Name:      "done",
			Image:     p.Image,
			Command:   []string{"/bin/sh", "-c", "echo restored"},
			Resources: jobResources(databaseMemory, databaseCPUs),
		}}
	}
	return spec
}

// ParseBackupSize reads a new backup's summary or the metadata of a snapshot
// reused on retry. Older duplicate tags use the newest snapshot, like restore.
func ParseBackupSize(logs string) int64 {
	for _, line := range strings.Split(logs, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			var snapshots []struct {
				Time    time.Time `json:"time"`
				Summary struct {
					TotalBytes int64 `json:"total_bytes_processed"`
				} `json:"summary"`
			}
			if json.Unmarshal([]byte(line), &snapshots) == nil && len(snapshots) > 0 {
				latest := 0
				for i := 1; i < len(snapshots); i++ {
					if snapshots[i].Time.After(snapshots[latest].Time) {
						latest = i
					}
				}
				return snapshots[latest].Summary.TotalBytes
			}
			continue
		}
		if !strings.HasPrefix(line, "{") || !strings.Contains(line, "summary") {
			continue
		}
		var s struct {
			MessageType string `json:"message_type"`
			TotalBytes  int64  `json:"total_bytes_processed"`
		}
		if json.Unmarshal([]byte(line), &s) == nil && s.MessageType == "summary" {
			return s.TotalBytes
		}
	}
	return 0
}
