package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/lolozini/quetzal/internal/cluster"
	"github.com/lolozini/quetzal/internal/dbprovision"
	"github.com/lolozini/quetzal/internal/images"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
	"github.com/lolozini/quetzal/internal/reconciler"
	"github.com/lolozini/quetzal/internal/store"
)

// Manager drives backup/restore operations to completion: it turns Pending rows
// into Jobs and finalizes Running rows from their Job status, on whichever
// cluster each server lives. It runs in the leader controller.
type Manager struct {
	Store *store.Store
	Reg   *cluster.Registry
	Now   func() time.Time
	// ReadIgnore reads a server's IgnoreFile from its files under root: ""
	// when it has none. Nil reads it through the server's data manager.
	ReadIgnore func(ctx context.Context, c cluster.Clients, srv *models.Server, root string) (string, error)
	// Only, if set, limits Process to the servers of the clusters it accepts, 0
	// standing for an operation whose server is gone. The controller runs a
	// Manager per cluster. An operation goes by the cluster its server is on, not
	// by the one it runs on, so that one Manager alone decides what a server's
	// next operation is.
	Only func(clusterID uint) bool

	// retryDeletion holds, by backup, when a snapshot deletion that failed is
	// tried again. A Manager's passes run one at a time.
	retryDeletion map[uint]time.Time
}

// deletionRetry is how long a snapshot deletion that failed leaves its server's
// repository to the other operations before it is tried again.
const deletionRetry = 10 * time.Minute

// server returns an operation's server, and whether this Manager is the one to
// deal with it.
func (m *Manager) server(b *models.Backup) (srv *models.Server, mine bool, err error) {
	srv, err = m.Store.GetServer(b.ServerID)
	on := uint(0)
	if err == nil {
		on = srv.ClusterID
	}
	return srv, m.Only == nil || m.Only(on), err
}

// NewManager returns a backup Manager.
func NewManager(st *store.Store, reg *cluster.Registry) *Manager {
	return &Manager{Store: st, Reg: reg, Now: time.Now}
}

// Process advances all in-flight operations one step.
func (m *Manager) Process(ctx context.Context) {
	m.processCleanup(ctx)
	m.processPending(ctx)
	m.processRunning(ctx)
	m.processDeleting(ctx)
}

// busyServers is the set of servers with an operation already holding their
// restic repository lock: a Running backup/restore, or a snapshot deletion whose
// Job is live. Nothing else for that server may start until it clears, nor for
// any server while they cannot be read.
func (m *Manager) busyServers() (map[uint]bool, error) {
	run, err := m.Store.ListBackupsByPhase(models.BackupRunning)
	if err != nil {
		return nil, err
	}
	del, err := m.Store.ListBackupsByPhase(models.BackupDeleting)
	if err != nil {
		return nil, err
	}
	busy := map[uint]bool{}
	for i := range run {
		busy[run[i].ServerID] = true
	}
	for i := range del {
		if del[i].JobName != "" {
			busy[del[i].ServerID] = true
		}
	}
	return busy, nil
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) processPending(ctx context.Context) {
	pend, err := m.Store.ListBackupsByPhase(models.BackupPending)
	if err != nil || len(pend) == 0 {
		return
	}
	// A database import talks to the database alone, and runs whether backups
	// are configured or not; everything else needs the target.
	var access, secret, pass string
	var unusable note.Note
	cfg, err := m.Store.GetBackupConfig()
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		log.Printf("backup: read the target, retrying: %v", err)
		return
	}
	if err != nil {
		unusable = note.New("backups_not_configured", "backups are not configured")
	} else if access, secret, pass, err = m.Store.BackupSecrets(cfg); err != nil {
		unusable = note.Newf("backup_credentials_unreadable", note.Params{"detail": err.Error()}, "decrypt backup credentials: %v", err)
	}
	// Serialize per server: never run two operations for the same server at once
	// (they would contend on that server's restic repository lock, or load a
	// database a backup is dumping).
	busy, err := m.busyServers()
	if err != nil {
		log.Printf("backup: read what is under way, retrying: %v", err)
		return
	}
	for i := range pend {
		b := &pend[i]
		// One operation of a server is looked at, however many wait behind it.
		if busy[b.ServerID] {
			continue
		}
		srv, mine, err := m.server(b)
		if !mine {
			busy[b.ServerID] = true
			continue
		}
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			log.Printf("backup %d: read its server, retrying: %v", b.ID, err)
			busy[b.ServerID] = true
			continue
		}
		imports := b.Direction == models.DirDatabaseImport
		if !imports && unusable.Code != "" {
			m.finish(b, models.BackupFailed, 0, unusable)
			continue
		}
		if err != nil {
			m.finish(b, models.BackupFailed, 0, note.New("server_not_found", "server not found"))
			continue
		}
		if tr := srv.Transfer; tr != nil && (tr.Cancelled || (tr.BackupID != b.ID && tr.RestoreID != b.ID)) {
			continue
		}
		// Reserve the queue head while it waits; later operations cannot pass it.
		busy[b.ServerID] = true
		// The API refuses to restore a backup made to another target, but the
		// target can change between the request and this tick.
		if b.Direction == models.DirRestore {
			if src, err := m.Store.GetBackup(b.SourceID); err == nil && src.Target != "" && src.Target != TargetID(cfg) {
				m.finish(b, models.BackupFailed, 0, note.New("backup_other_target", OtherTargetMessage))
				continue
			}
		}
		clusterID := operationCluster(b, srv)
		clients, err := m.Reg.For(clusterID)
		if err != nil {
			log.Printf("backup %d: cluster unreachable, retrying: %v", b.ID, err)
			continue // leave Pending; retry next tick
		}
		cs := clients.Clientset
		// A restore overwrites the data volume in place. Never start it while a
		// pod still mounts that volume (the server must be stopped first): the
		// two read-write mounts would corrupt the data. Leave the op Pending and
		// retry once the pod has terminated. The API already refuses to enqueue a
		// restore for a running server; this also covers the stop grace period.
		if b.Direction == models.DirRestore {
			has, err := serverHasPods(ctx, cs, srv.Namespace, srv.Slug)
			if err != nil {
				continue
			}
			if has {
				// The server cannot be started while a restore waits, but a pod
				// can still hold the volume: one stuck terminating, a game
				// started before that was refused. Such a restore is called off
				// rather than left to run whenever the pod goes -- days later,
				// over everything the game wrote meanwhile.
				if m.now().Sub(b.CreatedAt) > restoreWait {
					m.finish(b, models.BackupFailed, 0, note.Newf("restore_volume_busy", note.Params{"minutes": int(restoreWait / time.Minute)},
						"it never started: the server's data was still in use %s after the request, so nothing was restored", restoreWait))
				}
				continue
			}
		}
		// An import waits for the game to be gone: it would go on writing to
		// the database while the file replaces it. The server cannot be started
		// while an import waits, so this covers the stop's grace period, and a
		// pod that will not go calls the import off, as it does a restore.
		if imports {
			up, err := gameHasPods(ctx, cs, srv.Namespace, srv.Slug)
			if err != nil {
				continue
			}
			if up {
				if m.now().Sub(b.CreatedAt) > restoreWait {
					m.finish(b, models.BackupFailed, 0, note.Newf("import_server_running", note.Params{"minutes": int(restoreWait / time.Minute)},
						"it never started: the server was still running %s after the request, so nothing was imported", restoreWait))
				}
				continue
			}
		}
		// A backup of a server on its way down waits for the game to be gone,
		// so that stopping a server and backing it up gives the copy of a
		// stopped server it was meant to: started at once, it copied the world
		// while the game was still saving it on the way out. Not forever: a pod
		// stuck terminating still gets its backup, taken live, after stopWait.
		if b.Direction == models.DirBackup && (srv.DesiredState != models.StateRunning || srv.Hibernated) && m.now().Sub(b.CreatedAt) < stopWait {
			up, err := gameHasPods(ctx, cs, srv.Namespace, srv.Slug)
			if err != nil || up {
				continue
			}
		}
		dbs, err := m.operationDatabases(srv, b)
		var stop note.Note
		if errors.As(err, &stop) {
			m.finish(b, models.BackupFailed, 0, stop)
			continue
		}
		if err != nil {
			log.Printf("backup %d: %v (retrying)", b.ID, err)
			continue
		}
		excludes, ignored, ignoreNotes, err := m.exclusions(ctx, clients, srv, b)
		if errors.As(err, &stop) {
			m.finish(b, models.BackupFailed, 0, stop)
			continue
		}
		if err != nil {
			continue // the server's files or the database will answer next tick
		}
		p := Params{
			Namespace: srv.Namespace, Slug: srv.Slug,
			BackupID: b.ID, Direction: b.Direction, SourceID: b.SourceID,
			NodeSelector: srv.NodeSelector, InstallGen: srv.InstallGeneration,
			Databases: dbs, ImportPath: b.Path, ImportWipe: b.Wipe,
			Excludes: excludes, Offline: b.Full && srv.Transfer != nil,
		}
		if !imports {
			p.Image, p.KeepLast, p.Repository, p.Region = Image(cfg), cfg.KeepLast, Repository(cfg, srv.Slug), cfg.Region
			if b.KeepLast > 0 {
				p.KeepLast = b.KeepLast // its schedule's own retention
			}
			p.AccessKey, p.SecretKey, p.RepoPassword = access, secret, pass
		}
		// Take the operation up before its Job exists: one cancelled meanwhile
		// is gone, and gets no Job.
		target := ""
		if b.Direction == models.DirBackup {
			target = TargetID(cfg)
		}
		var names []string
		if !imports && len(dbs) > 0 {
			names = DatabaseNames(dbs)
		}
		if err := ensureSecret(ctx, cs, BuildSecret(p)); err != nil {
			log.Printf("backup %d: create credentials, retrying: %v", b.ID, err)
			continue
		}
		job := BuildJob(p)
		intent, err := json.Marshal(job)
		if err != nil {
			log.Printf("backup %d: encode Job: %v", b.ID, err)
			continue
		}
		claimed, err := m.Store.ClaimBackup(b.ID, JobName(p), target, names, ignored, ignoreNotes, string(intent), clusterID)
		if err != nil {
			log.Printf("backup: claim %d: %v", b.ID, err)
			continue
		}
		if !claimed {
			m.dropCredentials(ctx, cs, srv.Namespace, b)
			continue
		}
		b.Phase, b.JobName = models.BackupRunning, JobName(p)
		if ignored != "" {
			b.Ignored = ignored
		}
		if len(ignoreNotes) > 0 {
			b.Message, b.Notes = plainNotes(ignoreNotes)
		}
		if target != "" {
			b.Target = target
		}
		if names != nil {
			b.Databases = names
		}
		created, err := cs.BatchV1().Jobs(p.Namespace).Create(ctx, job, metav1.CreateOptions{})
		if err != nil {
			if !apierrors.IsAlreadyExists(err) {
				log.Printf("backup %d: Job submission uncertain, retaining exclusion: %v", b.ID, err)
			}
			continue
		}
		if err := m.Store.ObserveBackupJob(b.ID, string(created.UID)); err != nil {
			log.Printf("backup %d: record submitted Job: %v", b.ID, err)
		}
	}
}

func (m *Manager) processRunning(ctx context.Context) {
	run, err := m.Store.ListBackupsByPhase(models.BackupRunning)
	if err != nil || len(run) == 0 {
		return
	}
	cfg, cfgErr := m.Store.GetBackupConfig()
	if cfgErr != nil || cfg == nil {
		cfg = &models.BackupConfig{} // redaction then matches nothing, as before
	}
	for i := range run {
		b := &run[i]
		srv, mine, err := m.server(b)
		if !mine {
			continue
		}
		if err != nil {
			log.Printf("backup %d: cannot resolve its server; retaining operation: %v", b.ID, err)
			continue
		}
		if tr := srv.Transfer; tr != nil && tr.Cancelled && (tr.BackupID == b.ID || tr.RestoreID == b.ID) {
			continue // transfer cancellation owns draining this operation
		}
		clients, err := m.Reg.For(operationCluster(b, srv))
		if err != nil {
			continue // cluster unreachable; retry next tick
		}
		cs := clients.Clientset
		job, err := cs.BatchV1().Jobs(srv.Namespace).Get(ctx, b.JobName, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			m.resumeSubmission(ctx, cs, srv.Namespace, b)
			continue
		}
		if err != nil {
			continue // transient; retry next tick
		}
		if b.JobUID != "" && b.JobUID != string(job.UID) {
			m.holdOperation(b, "job_replaced", "the operation Job was replaced; an administrator must inspect its pods before releasing the server")
			continue
		}
		if job.Spec.TTLSecondsAfterFinished != nil {
			// Adopt evidence from Jobs launched before durable completion.
			job.Spec.TTLSecondsAfterFinished = nil
			job, err = cs.BatchV1().Jobs(srv.Namespace).Update(ctx, job, metav1.UpdateOptions{})
			if err != nil {
				continue
			}
		}
		if b.JobUID == "" && job.UID != "" {
			if err := m.Store.ObserveBackupJob(b.ID, string(job.UID)); err != nil {
				continue
			}
		}
		done, failed := jobOutcome(job)
		switch {
		case done:
			size := int64(0)
			said := note.Of(m.restoreNote(b))
			if b.Direction == models.DirBackup {
				size = ParseBackupSize(podLogs(ctx, cs, srv.Namespace, b.JobName))
				said = note.Read(b.Message, b.Notes) // why it copied every file, when it did
			}
			if err := m.complete(b, models.BackupSucceeded, size, said, retentionPolicy(job)); err != nil {
				continue
			}
			m.cleanupFinished(ctx, cs, srv.Namespace, b)
		case failed:
			step, logs, said := failedStep(ctx, cs, srv.Namespace, b.JobName)
			switch {
			case said.Code != "":
				log.Printf("backup: %s #%d of %s failed: %s", b.Direction, b.ID, srv.Slug, said)
			case isDatabaseContainer(step):
				said = databaseNote(databaseFailure(logs))
				log.Printf("backup: %s #%d of %s failed in %s: %s", b.Direction, b.ID, srv.Slug, step, said)
			default:
				repo := jobRepository(ctx, cs, srv.Namespace, b.ID, Repository(cfg, srv.Slug))
				log.Printf("backup: %s #%d of %s failed: %s", b.Direction, b.ID, srv.Slug, failureLine(logs, repo))
				said = failureNote(logs, repo)
			}
			if said.Code == "" {
				said = note.Newf("job_failed", note.Params{"direction": b.Direction}, "%s job failed", b.Direction)
			}
			if err := m.finish(b, models.BackupFailed, 0, said); err != nil {
				continue
			}
			m.cleanupFinished(ctx, cs, srv.Namespace, b)
		}
	}
}

func operationCluster(b *models.Backup, srv *models.Server) uint {
	if b.ClusterID != nil {
		return *b.ClusterID
	}
	return srv.ClusterID
}

// A missing Job is replayable only until its first observation. No Job built
// here expires automatically: it is the evidence needed to commit the result.
func (m *Manager) resumeSubmission(ctx context.Context, cs kubernetes.Interface, ns string, b *models.Backup) {
	if b.JobUID != "" || b.JobSpec == "" {
		m.holdOperation(b, "job_missing", "the operation Job is missing; an administrator must inspect and drain its pods before releasing the server (the operation will not be replayed)")
		return
	}
	pods, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: "job-name=" + b.JobName})
	if err != nil {
		return
	}
	if len(pods.Items) != 0 {
		m.holdOperation(b, "job_missing_pods_remain", "the operation Job is missing but its pods remain; an administrator must recover the Job evidence before releasing the server")
		return
	}
	var job batchv1.Job
	if err := json.Unmarshal([]byte(b.JobSpec), &job); err != nil {
		m.holdOperation(b, "job_unreadable", "the stored operation Job cannot be decoded; administrator intervention is required")
		return
	}
	created, err := cs.BatchV1().Jobs(ns).Create(ctx, &job, metav1.CreateOptions{})
	if err != nil {
		if !apierrors.IsAlreadyExists(err) {
			log.Printf("backup %d: retry Job submission: %v", b.ID, err)
		}
		return
	}
	if err := m.Store.ObserveBackupJob(b.ID, string(created.UID)); err != nil {
		log.Printf("backup %d: record submitted Job: %v", b.ID, err)
	}
}

func (m *Manager) holdOperation(b *models.Backup, code, message string) {
	if err := m.Store.DB().Model(&models.Backup{}).
		Where("id = ? AND phase = ?", b.ID, models.BackupRunning).
		Updates(map[string]any{"message": message, "notes": note.Of(note.New(code, message)).Beside(message)}).Error; err != nil {
		log.Printf("backup %d: record blocked operation: %v", b.ID, err)
	}
}

var legacyRetention = regexp.MustCompile(`(?m)^restic forget --host .* --keep-last ([0-9]+) --prune$`)

func retentionPolicy(job *batchv1.Job) int {
	if value := job.Annotations[retentionAnnotation]; value != "" {
		keep, _ := strconv.Atoi(value)
		return keep
	}
	// Jobs launched before the annotation carry their policy in their immutable
	// generated script. Never replace that policy with the current config.
	for _, c := range job.Spec.Template.Spec.Containers {
		if len(c.Command) < 3 {
			continue
		}
		if match := legacyRetention.FindStringSubmatch(c.Command[2]); len(match) == 2 {
			keep, _ := strconv.Atoi(match[1])
			return keep
		}
	}
	return 0
}

// operationDatabases resolves the databases an operation works on: every
// database of the server for a backup; for a restore asked for them, those of
// its snapshot the server still has (by name); for an import, the one it
// loads. A note.Note ends an operation that cannot run as asked -- its
// database, or that database's host, is gone -- where any other error is waited
// out.
func (m *Manager) operationDatabases(srv *models.Server, b *models.Backup) ([]DatabaseParams, error) {
	var dbs []models.ServerDatabase
	switch {
	case b.Direction == models.DirBackup:
		all, err := m.Store.ListServerDatabases(srv.ID)
		if err != nil {
			return nil, fmt.Errorf("list the server's databases: %w", err)
		}
		dbs = all
	case b.Direction == models.DirRestore && b.WithDatabases:
		src, err := m.Store.GetBackup(b.SourceID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, note.New("restored_backup_gone", "the backup it restores no longer exists")
		}
		if err != nil {
			return nil, fmt.Errorf("read the backup: %w", err)
		}
		all, err := m.Store.ListServerDatabases(srv.ID)
		if err != nil {
			return nil, fmt.Errorf("list the server's databases: %w", err)
		}
		for _, d := range all {
			if slices.Contains(src.Databases, d.DatabaseName) {
				dbs = append(dbs, d)
			}
		}
	case b.Direction == models.DirDatabaseImport:
		d, err := m.Store.GetServerDatabase(b.DatabaseID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && d.ServerID != srv.ID) {
			return nil, note.New("import_database_gone", "the database it was to load no longer exists")
		}
		if err != nil {
			return nil, fmt.Errorf("read the database: %w", err)
		}
		dbs = []models.ServerDatabase{*d}
	}
	out := make([]DatabaseParams, 0, len(dbs))
	for i := range dbs {
		d := &dbs[i]
		host, err := m.Store.GetDatabaseHost(d.HostID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, note.Newf("database_host_gone", note.Params{"database": d.DatabaseName}, "the host of database %s no longer exists", d.DatabaseName)
		}
		if err != nil {
			return nil, fmt.Errorf("read the host of database %s: %w", d.DatabaseName, err)
		}
		pw, err := m.Store.ServerDatabasePassword(d)
		if err != nil {
			return nil, note.Newf("database_password_unreadable", note.Params{"database": d.DatabaseName, "detail": err.Error()}, "the password of database %s cannot be read: %v", d.DatabaseName, err)
		}
		// A managed host's own image: the admin's choice of registry and
		// release. Any other host, and one left on the panel's image, is
		// reached with the MariaDB release the panel deploys.
		image := images.MariaDB
		if own := strings.TrimSpace(host.Image); host.Kind == models.DBHostManaged && own != "" && own != reconciler.DefaultMariaDBImage {
			image = own
		}
		tls := dbprovision.HostConn(host, "")
		if tls.TLSMode == "" {
			tls.TLSMode = models.DBTLSVerify
		}
		out = append(out, DatabaseParams{
			Name: d.DatabaseName, Host: host.ClientHost(), Port: host.ClientPort(),
			User: d.Username, Password: pw, Image: image,
			TLSMode: tls.TLSMode, TLSCA: tls.TLSCA,
		})
	}
	return out, nil
}

// exclusions is what an operation leaves alone, as restic exclude patterns: a
// backup, the paths its server's IgnoreFile lists, with the list to record
// and, when the list cannot be applied, the notes that say why the backup
// copies every file instead; a restore, the paths its snapshot left out. An
// note.Note as an error ends the operation; another error asks to come back next tick.
func (m *Manager) exclusions(ctx context.Context, c cluster.Clients, srv *models.Server, b *models.Backup) (excludes, ignored string, notes note.List, err error) {
	switch {
	case b.Direction == models.DirBackup && !b.Full:
		read := m.ReadIgnore
		if read == nil {
			read = readIgnore
		}
		list, rerr := read(ctx, c, srv, m.dataRoot(srv))
		switch {
		case errors.Is(rerr, errNoDataManager) && m.now().Sub(b.CreatedAt) < ignoreWait:
			return "", "", nil, rerr
		case rerr != nil:
			return "", "", note.Of(note.Newf("ignore_file_unreadable", note.Params{"file": IgnoreFile, "detail": rerr.Error()}, "every file was copied: %s could not be read: %v", IgnoreFile, rerr)), nil
		}
		ex, xerr := ResticExcludes(list, mountPath)
		if xerr != nil {
			return "", "", note.Of(note.Newf("ignore_file_invalid", note.Params{"file": IgnoreFile, "detail": xerr.Error()}, "every file was copied: %s was not applied: %v", IgnoreFile, xerr)), nil
		}
		if ex == "" {
			return "", "", nil, nil
		}
		return ex, list, nil, nil
	case b.Direction == models.DirRestore:
		src, gerr := m.Store.GetBackup(b.SourceID)
		if errors.Is(gerr, store.ErrNotFound) {
			return "", "", nil, note.New("restored_backup_gone", "the backup it restores is gone")
		}
		if gerr != nil {
			return "", "", nil, gerr
		}
		ex, xerr := ResticExcludes(src.Ignored, "")
		if xerr != nil {
			// Restored without them, the volume would lose what the snapshot
			// left out: the game's own files, as often as not.
			return "", "", nil, note.Newf("restore_exclusions_unreadable", note.Params{"backup": src.ID, "detail": xerr.Error()}, "nothing was restored: the paths backup #%d left out could not be read back: %v", src.ID, xerr)
		}
		return ex, "", nil, nil
	}
	return "", "", nil, nil
}

// dataRoot is where a server's data manager mounts its files: the template's
// data path, as the file manager reads them.
func (m *Manager) dataRoot(srv *models.Server) string {
	if t, err := m.Store.GetTemplate(srv.TemplateID); err == nil && t.DataPath != "" {
		return t.DataPath
	}
	return "/data"
}

// restoreNote says which of its snapshot's databases a restore did not load
// back: those the server no longer has.
func (m *Manager) restoreNote(b *models.Backup) note.Note {
	if b.Direction != models.DirRestore || !b.WithDatabases {
		return note.Note{}
	}
	src, err := m.Store.GetBackup(b.SourceID)
	if err != nil {
		return note.Note{}
	}
	var gone []string
	for _, name := range src.Databases {
		if !slices.Contains(b.Databases, name) {
			gone = append(gone, name)
		}
	}
	switch len(gone) {
	case 0:
		return note.Note{}
	case 1:
		return note.Newf("databases_not_restored", note.Params{"databases": gone}, "database %s was not restored: the server no longer has it", gone[0])
	}
	return note.Newf("databases_not_restored", note.Params{"databases": gone}, "databases %s were not restored: the server no longer has them", strings.Join(gone, ", "))
}

// processDeleting retains ownership until a targeted, idempotent forget has
// succeeded and the record deletion is durable. A failed prune may already have
// removed the snapshot, so it must never turn the record back into Succeeded.
func (m *Manager) processDeleting(ctx context.Context) {
	del, err := m.Store.ListBackupsByPhase(models.BackupDeleting)
	if err != nil || len(del) == 0 {
		return
	}
	cfg, cfgErr := m.Store.GetBackupConfig()
	unreachable := func(b *models.Backup) bool {
		return cfgErr != nil || cfg == nil || (b.Target != "" && b.Target != TargetID(cfg))
	}
	busy, err := m.busyServers()
	if err != nil {
		log.Printf("backup: read what is under way, retrying: %v", err)
		return
	}
	for i := range del {
		b := &del[i]
		srv, mine, err := m.server(b)
		if !mine {
			continue
		}
		if err != nil {
			continue
		}
		clients, err := m.Reg.For(operationCluster(b, srv))
		if err != nil {
			continue
		}
		cs := clients.Clientset
		if b.Forgotten {
			m.cleanupForgotten(ctx, cs, srv.Namespace, b)
			continue
		}
		if b.JobName != "" {
			job, err := cs.BatchV1().Jobs(srv.Namespace).Get(ctx, b.JobName, metav1.GetOptions{})
			if err == nil {
				if job.Spec.TTLSecondsAfterFinished != nil {
					job.Spec.TTLSecondsAfterFinished = nil
					job, err = cs.BatchV1().Jobs(srv.Namespace).Update(ctx, job, metav1.UpdateOptions{})
					if err != nil {
						continue
					}
				}
				done, failed := jobOutcome(job)
				if done {
					if err := m.Store.MarkBackupForgotten(b.ID); err != nil {
						continue
					}
					m.cleanupForgotten(ctx, cs, srv.Namespace, b)
				} else if failed {
					said := note.New("backup_deletion_failed", "snapshot deletion failed; retrying (the snapshot may already have been removed)")
					b.Message, b.Notes = said.String(), note.Of(said)
					if err := m.Store.UpdateBackup(b); err != nil {
						continue
					}
					if m.retryDeletion == nil {
						m.retryDeletion = map[uint]time.Time{}
					}
					m.retryDeletion[b.ID] = m.now().Add(deletionRetry)
					if err := cleanup(ctx, cs, srv.Namespace, b); err != nil {
						log.Printf("backup: delete %d: cleanup: %v", b.ID, err)
					}
				}
				continue
			}
			if !apierrors.IsNotFound(err) {
				continue
			}
			pods, err := cs.CoreV1().Pods(srv.Namespace).List(ctx, metav1.ListOptions{LabelSelector: "job-name=" + b.JobName})
			if err != nil || len(pods.Items) != 0 {
				continue
			}
			// Nothing of the Job is left. One that failed, or that cannot be
			// submitted again for now, gives the server back to its other
			// operations rather than hold it until the snapshot can be deleted.
			if b.Message != "" || unreachable(b) {
				if err := m.Store.ReleaseBackupDeletion(b.ID, b.JobName); err != nil {
					log.Printf("backup: delete %d: %v", b.ID, err)
				}
				continue
			}
		} else if busy[b.ServerID] || srv.Transfer != nil || m.now().Before(m.retryDeletion[b.ID]) {
			continue
		}
		if unreachable(b) {
			continue // preserve ownership until the original target is reachable
		}
		access, secret, pass, err := m.Store.BackupSecrets(cfg)
		if err != nil {
			continue
		}
		p := Params{
			Image: Image(cfg), Namespace: srv.Namespace, Slug: srv.Slug,
			BackupID: b.ID, Direction: b.Direction, Forget: true,
			Repository: Repository(cfg, srv.Slug), Region: cfg.Region,
			AccessKey: access, SecretKey: secret, RepoPassword: pass,
		}
		if err := ensureSecret(ctx, cs, BuildSecret(p)); err != nil {
			continue
		}
		if b.JobName == "" {
			claimed, err := m.Store.ClaimBackupDeletion(b.ID, JobName(p), operationCluster(b, srv))
			if err != nil || !claimed {
				continue
			}
			b.JobName = JobName(p)
			delete(m.retryDeletion, b.ID)
		}
		busy[b.ServerID] = true
		if _, err := cs.BatchV1().Jobs(p.Namespace).Create(ctx, BuildJob(p), metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
			log.Printf("backup: delete %d: Job submission uncertain, retrying: %v", b.ID, err)
		}
	}
}

func (m *Manager) cleanupForgotten(ctx context.Context, cs kubernetes.Interface, ns string, b *models.Backup) {
	if err := cleanup(ctx, cs, ns, b); err != nil {
		log.Printf("backup: delete %d: cleanup: %v", b.ID, err)
		return
	}
	if err := m.Store.DeleteBackup(b.ID); err != nil {
		log.Printf("backup: delete %d: remove forgotten record: %v", b.ID, err)
	}
}

func (m *Manager) processCleanup(ctx context.Context) {
	backups, err := m.Store.ListBackupCleanup()
	if err != nil {
		return
	}
	for i := range backups {
		b := &backups[i]
		srv, mine, err := m.server(b)
		if !mine {
			continue
		}
		if err != nil {
			continue
		}
		clients, err := m.Reg.For(operationCluster(b, srv))
		if err != nil {
			continue
		}
		m.cleanupFinished(ctx, clients.Clientset, srv.Namespace, b)
	}
}

// dropCredentials removes the Secret made for an operation that was called off
// before its Job: nothing else would, until the server's next operation. One
// that is still there and not over keeps it.
func (m *Manager) dropCredentials(ctx context.Context, cs kubernetes.Interface, ns string, b *models.Backup) {
	now, err := m.Store.GetBackup(b.ID)
	if gone := errors.Is(err, store.ErrNotFound); !gone && (err != nil || now.Phase != models.BackupFailed) {
		return
	}
	if err := cleanup(ctx, cs, ns, &models.Backup{ID: b.ID}); err != nil {
		log.Printf("backup %d: remove the credentials of a cancelled operation: %v", b.ID, err)
	}
}

func (m *Manager) cleanupFinished(ctx context.Context, cs kubernetes.Interface, ns string, b *models.Backup) {
	if err := cleanup(ctx, cs, ns, b); err != nil {
		log.Printf("backup %d: terminal cleanup: %v", b.ID, err)
		return
	}
	if err := m.Store.ClearBackupJob(b.ID, b.JobName); err != nil {
		log.Printf("backup %d: acknowledge cleanup: %v", b.ID, err)
	}
}

// jobOutcome reads whether a Job has finished, and how. A failed pod is not a
// failed Job: the Job retries (BackoffLimit), and it is only failed once it has
// given up, which Kubernetes records as its Failed condition. Reading the
// failure count instead called the operation failed on the first attempt and
// deleted the Job, so the retry it was built with never ran.
func jobOutcome(job *batchv1.Job) (done, failed bool) {
	if job.Status.Succeeded > 0 {
		return true, false
	}
	for _, c := range job.Status.Conditions {
		if c.Status != corev1.ConditionTrue {
			continue
		}
		switch c.Type {
		case batchv1.JobComplete:
			return true, false
		case batchv1.JobFailed:
			return false, true
		}
	}
	// No condition yet: a Job past its retries is failed even before the
	// controller writes the condition down.
	if limit := job.Spec.BackoffLimit; limit != nil && job.Status.Failed > *limit {
		return false, true
	}
	return false, false
}

// stopWait bounds how long a backup waits for a stopping server's game to go:
// well past any stop grace a template sets, short of leaving the backup to
// wait on a pod that will not go.
const stopWait = 15 * time.Minute

// restoreWait bounds how long a restore waits for its server's volume to be
// free. The pods of a stopped server are gone in seconds: past this, something
// holds the volume that will not let go on its own.
const restoreWait = 15 * time.Minute

// gameHasPods reports whether a server's game still has a pod, terminating or
// not. The data manager's does not count: it mounts the volume for the file
// manager, and writes nothing on its own.
func gameHasPods(ctx context.Context, cs kubernetes.Interface, ns, slug string) (bool, error) {
	pods, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: reconciler.ServerLabel + "=" + slug})
	if err != nil {
		return false, err
	}
	return len(pods.Items) > 0, nil
}

// serverHasPods reports whether any pod that mounts the data volume still exists
// for a server — i.e. whether its data volume may still be mounted. That is the
// game pod (ServerLabel), the data-manager pod (DataLabel) or an earlier
// operation's pod (BackupLabel, in the server's own namespace); the activator
// never mounts data, so it is intentionally excluded. The reconciler scales the
// data-manager down while a restore is active, so this returns false once they
// are all gone and the restore Job can take the volume exclusively.
func serverHasPods(ctx context.Context, cs kubernetes.Interface, ns, slug string) (bool, error) {
	for _, sel := range []string{
		reconciler.ServerLabel + "=" + slug,
		reconciler.DataLabel + "=" + slug,
		BackupLabel,
	} {
		pods, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: sel})
		if err != nil {
			return false, err
		}
		if len(pods.Items) > 0 {
			return true, nil
		}
	}
	return false, nil
}

func ensureSecret(ctx context.Context, cs kubernetes.Interface, sec *corev1.Secret) error {
	_, err := cs.CoreV1().Secrets(sec.Namespace).Create(ctx, sec, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		existing, gerr := cs.CoreV1().Secrets(sec.Namespace).Get(ctx, sec.Name, metav1.GetOptions{})
		if gerr != nil {
			return gerr
		}
		existing.Data = nil
		existing.StringData = sec.StringData
		existing.Labels = sec.Labels
		_, uerr := cs.CoreV1().Secrets(sec.Namespace).Update(ctx, existing, metav1.UpdateOptions{})
		return uerr
	}
	return err
}

func cleanup(ctx context.Context, cs kubernetes.Interface, ns string, b *models.Backup) error {
	prop := metav1.DeletePropagationBackground
	if b.JobName != "" {
		if err := cs.BatchV1().Jobs(ns).Delete(ctx, b.JobName, metav1.DeleteOptions{PropagationPolicy: &prop}); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}
	secret, err := cs.CoreV1().Secrets(ns).Get(ctx, CredsSecretName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if secret.Labels[BackupLabel] != strconv.FormatUint(uint64(b.ID), 10) {
		return nil
	}
	// Another operation may replace the shared credentials after this Get.
	// Never let delayed cleanup delete that newer Secret revision.
	err = cs.CoreV1().Secrets(ns).Delete(ctx, secret.Name, metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &secret.UID, ResourceVersion: &secret.ResourceVersion},
	})
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}

func podLogs(ctx context.Context, cs kubernetes.Interface, ns, jobName string) string {
	pods, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: "job-name=" + jobName})
	if err != nil || len(pods.Items) == 0 {
		return ""
	}
	// A Job may retry (BackoffLimit), leaving several pods in no particular
	// order. The outcome being reported belongs to the last attempt, so try that
	// one first — but a retry can fail before its container ever starts (a
	// missing secret, an unpullable image) and then has no logs at all. Falling
	// back through the earlier attempts is what surfaces the message that
	// actually explains the failure, instead of a bare "job failed".
	order := make([]*corev1.Pod, 0, len(pods.Items))
	for i := range pods.Items {
		order = append(order, &pods.Items[i])
	}
	sort.SliceStable(order, func(i, j int) bool {
		return order[j].CreationTimestamp.Before(&order[i].CreationTimestamp)
	})
	for _, p := range order {
		data, err := containerLog(ctx, cs, ns, p.Name, "")
		if err == nil && strings.TrimSpace(data) != "" {
			return data
		}
	}
	// No attempt produced output. The reason a container never started is held
	// on the pod itself, and is usually the whole story.
	if reason := containerFailure(order[0]); reason != "" {
		return reason
	}
	return ""
}

// failedStep finds where a failed Job stopped: the container that failed in
// the last attempt that ran one, and what it printed. A pod with init
// containers stops at the first of them that fails -- a database that could
// not be dumped, before restic ever ran -- and its own logs say nothing of it.
// Without a failed container it falls back to the pod's logs (podLogs). When a
// limit stopped it, limit says which, and there are no logs.
func failedStep(ctx context.Context, cs kubernetes.Interface, ns, jobName string) (container, logs string, limit note.Note) {
	pods, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: "job-name=" + jobName})
	if err == nil {
		order := make([]*corev1.Pod, 0, len(pods.Items))
		for i := range pods.Items {
			order = append(order, &pods.Items[i])
		}
		sort.SliceStable(order, func(i, j int) bool {
			return order[j].CreationTimestamp.Before(&order[i].CreationTimestamp)
		})
		for _, p := range order {
			name := failedContainer(p)
			// Its log stops where the limit stopped it, and does not say so.
			if over := overLimit(p); over.Code != "" {
				return name, "", over
			}
			if name == "" {
				continue
			}
			data, err := containerLog(ctx, cs, ns, p.Name, name)
			if err == nil && strings.TrimSpace(data) != "" {
				return name, data, note.Note{}
			}
			if reason := containerFailure(p); reason != "" {
				return name, reason, note.Note{}
			}
		}
	}
	return "", podLogs(ctx, cs, ns, jobName), note.Note{}
}

// failedContainer names the container of a pod that exited in error, init
// containers first: they run in order and the first to fail ends the pod.
func failedContainer(pod *corev1.Pod) string {
	for _, list := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for _, st := range list {
			if t := st.State.Terminated; t != nil && t.ExitCode != 0 {
				return st.Name
			}
		}
	}
	return ""
}

// containerFailure returns why a pod's container did not run, if that is known:
// the waiting or terminated reason Kubernetes recorded. Empty when the container
// started normally (the failure is then in the logs, not here). Init containers
// come first: an image they cannot pull holds the whole pod.
func containerFailure(pod *corev1.Pod) string {
	for _, cs := range append(append([]corev1.ContainerStatus{}, pod.Status.InitContainerStatuses...), pod.Status.ContainerStatuses...) {
		st := cs.State
		switch {
		case st.Waiting != nil && st.Waiting.Reason != "":
			return strings.TrimSpace(st.Waiting.Reason + ": " + st.Waiting.Message)
		case st.Terminated != nil && st.Terminated.Reason != "" && st.Terminated.ExitCode != 0:
			return strings.TrimSpace(st.Terminated.Reason + ": " + st.Terminated.Message)
		}
	}
	return strings.TrimSpace(pod.Status.Reason + " " + pod.Status.Message)
}

func (m *Manager) finish(b *models.Backup, phase models.BackupPhase, size int64, said note.Note) error {
	return m.complete(b, phase, size, note.Of(said), 0)
}

func (m *Manager) complete(b *models.Backup, phase models.BackupPhase, size int64, said note.List, keepLast int) error {
	now := m.now()
	from := b.Phase
	b.Phase = phase
	b.SizeBytes = size
	b.Message, b.Notes = plainNotes(said)
	b.CompletedAt = &now
	if err := m.Store.CompleteBackup(b, from, keepLast); err != nil {
		log.Printf("backup: finish %d: %v", b.ID, err)
		return err
	}
	m.announce(b)
	return nil
}

// announce records how an operation ended as an event, which the notification
// channels and the server's activity log both read. Nothing did: a scheduled
// backup that failed every night, on an expired key or a full bucket, failed
// in silence. An operation whose server is gone is not announced.
func (m *Manager) announce(b *models.Backup) {
	srv, err := m.Store.GetServer(b.ServerID)
	if err != nil {
		return
	}
	var typ string
	var said note.List
	switch {
	case b.Direction == models.DirDatabaseImport:
		db := fmt.Sprintf("#%d", b.DatabaseID)
		if d, err := m.Store.GetServerDatabase(b.DatabaseID); err == nil {
			db = d.DatabaseName
		}
		p := note.Params{"file": b.Path, "database": db}
		if b.Phase == models.BackupSucceeded {
			typ, said = models.EventDatabaseImported, note.Of(note.Newf("import_completed", p, "%s loaded into database %s", b.Path, db))
		} else {
			typ, said = models.EventDatabaseImportFailed, note.Of(note.Newf("import_failed", p, "loading %s into database %s failed", b.Path, db).Because(PublicNotes(b)...))
		}
	case b.Direction == models.DirRestore && b.Phase == models.BackupSucceeded:
		typ = models.EventRestoreSucceeded
		p, text := note.Params{"backup": b.SourceID}, fmt.Sprintf("restored backup #%d", b.SourceID)
		if len(b.Databases) > 0 {
			p["databases"] = b.Databases
			text += ", with " + databaseList(b.Databases)
		}
		said = note.Of(note.Newf("restore_completed", p, "%s", text)).And(note.Read(b.Message, b.Notes)...)
	case b.Direction == models.DirRestore:
		typ, said = models.EventRestoreFailed, note.Of(note.Newf("restore_failed", note.Params{"backup": b.SourceID}, "restoring backup #%d failed", b.SourceID).Because(PublicNotes(b)...))
	case b.Phase == models.BackupSucceeded:
		typ = models.EventBackupSucceeded
		p, text := note.Params{"backup": b.ID}, fmt.Sprintf("backup #%d completed", b.ID)
		if b.SizeBytes > 0 {
			p["bytes"] = b.SizeBytes
			text += fmt.Sprintf(" (%s)", byteSize(b.SizeBytes))
		}
		if len(b.Databases) > 0 {
			p["databases"] = b.Databases
			text += ", with " + databaseList(b.Databases)
		}
		said = note.Of(note.Newf("backup_completed", p, "%s", text))
	default:
		typ, said = models.EventBackupFailed, note.Of(note.Newf("backup_failed", note.Params{"backup": b.ID}, "backup #%d failed", b.ID).Because(PublicNotes(b)...))
	}
	if err := m.Store.AddEvent(&models.Event{ServerID: srv.ID, Type: typ, Message: srv.Slug + ": " + said.String(), Notes: said.Coded()}); err != nil {
		log.Printf("backup: announce %d: %v", b.ID, err)
	}
}

// databaseList names databases in a sentence: "database s4_x", "databases
// s4_x, s4_y".
func databaseList(names []string) string {
	if len(names) == 1 {
		return "database " + names[0]
	}
	return "databases " + strings.Join(names, ", ")
}

// byteSize writes a size the way the panel shows one: 1.4 GiB, 292 MiB.
func byteSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	v := float64(n) / float64(div)
	if v >= 100 {
		return fmt.Sprintf("%.0f %ciB", v, "KMGTPE"[exp])
	}
	return fmt.Sprintf("%.1f %ciB", v, "KMGTPE"[exp])
}

// failureMessage says why a restic run failed, for the backup's record: what
// to check when the cause is one restic's error only hints at, the error line
// itself, with the repository's location redacted, otherwise.
func failureMessage(logs, repo string) string { return failureNote(logs, repo).String() }

func failureNote(logs, repo string) note.Note {
	line := failureLine(logs, repo)
	if cause := failureCause(line); cause.Code != "" {
		return cause
	}
	return outputNote(redactRepository(line, repo))
}

// failureLine picks, from a failed restic run's output, the line that says what
// went wrong: the last "Fatal:" line when there is one, else the last line that
// is not restic pointing at the repository. restic ends a missing-repository
// error with "Is there a repository at the following location?" and the URL;
// redacted, the URL was all a failed restore used to say ("the backup
// repository").
func failureLine(logs, repo string) string {
	bare := strings.TrimPrefix(repo, "s3:")
	lines := strings.Split(strings.TrimRight(logs, "\n"), "\n")
	fallback := ""
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if msg, ok := exitError(l); ok {
			l = msg
		}
		if strings.HasPrefix(l, "Fatal:") {
			return l
		}
		pointer := l == repo || (repo != "" && l == bare) || strings.HasPrefix(l, "Is there a repository at the following location")
		if fallback == "" && l != "" && !pointer {
			fallback = l
		}
	}
	return fallback
}

// exitError reads the error restic prints as JSON when a command runs with
// --json, as the backup does, since 0.18:
// {"message_type":"exit_error","code":1,"message":"Fatal: ...\nIs there a ..."}.
// It returns the message's first line, the one that says what went wrong;
// without this the whole JSON line became the backup's message.
func exitError(line string) (string, bool) {
	if !strings.HasPrefix(line, "{") {
		return "", false
	}
	var e struct {
		Type    string `json:"message_type"`
		Message string `json:"message"`
	}
	if json.Unmarshal([]byte(line), &e) != nil || e.Type != "exit_error" {
		return "", false
	}
	first, _, _ := strings.Cut(e.Message, "\n")
	return strings.TrimSpace(first), true
}

// failureCauses turn a failed run's error into what to check. restic's own
// line names the object store's address and bucket, which a backup's message
// must not (it is readable by anyone who can see the server, the target by
// administrators only), and a refused connection or a timeout said nothing of
// where to look: an unreachable target reached users as "Fatal: create
// repository ... dial tcp ...: connection refused". The controller logs the
// line itself.
var failureCauses = []struct {
	signs []string
	code  string
	cause string
}{
	{[]string{"connection refused"}, "store_refused_connection",
		"the object store refused the connection: it is not running, or the backup settings give the wrong address or port"},
	{[]string{"i/o timeout", "no route to host", "network is unreachable", "TLS handshake timeout"}, "store_unreachable",
		"the object store did not answer: a firewall or a network policy between the cluster and it may drop the traffic, or the backup settings give the wrong address"},
	{[]string{"no such host", "server misbehaving"}, "store_name_unresolved",
		"the object store's name does not resolve from the cluster: check the endpoint in the backup settings"},
	{[]string{"server gave HTTP response to HTTPS client", "does not look like a TLS handshake"}, "store_plain_http",
		"the object store answers in plain HTTP while the backup settings ask for TLS"},
	{[]string{"x509:"}, "store_certificate_untrusted",
		"the backup job does not trust the object store's TLS certificate"},
	{[]string{"signature we calculated does not match", "InvalidAccessKeyId", "Access Key Id you provided does not exist", "Access Denied", "AccessDenied"}, "store_keys_refused",
		"the object store refused the backup keys: check the access key and secret key in the backup settings"},
	{[]string{"bucket does not exist", "NoSuchBucket"}, "store_bucket_missing",
		"the bucket does not exist: create it on the object store, or correct its name in the backup settings"},
	{[]string{"wrong password or no key found"}, "repository_password_wrong",
		"the repository password does not open this server's backups: they were made with another one"},
}

func failureCause(line string) note.Note {
	for _, c := range failureCauses {
		for _, sign := range c.signs {
			if strings.Contains(line, sign) {
				return note.New(c.code, c.cause)
			}
		}
	}
	return note.Note{}
}
