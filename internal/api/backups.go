package api

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/backup"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
	"github.com/lolozini/quetzal/internal/objectstore"
	"github.com/lolozini/quetzal/internal/store"
)

// ---- backup configuration (admin) ----

type backupConfigDTO struct {
	Endpoint       string `json:"endpoint"`
	Bucket         string `json:"bucket"`
	Prefix         string `json:"prefix"`
	Region         string `json:"region"`
	UseSSL         bool   `json:"useSSL"`
	KeepLast       int    `json:"keepLast"`
	RunnerImage    string `json:"runnerImage"`
	Configured     bool   `json:"configured"`
	HasCredentials bool   `json:"hasCredentials"`
	HasPassword    bool   `json:"hasPassword"`
	// Editable tells the caller whether it may change the target (the settings
	// admin permission). Everyone else gets only Configured and KeepLast.
	Editable bool `json:"editable"`
	// TargetEditable tells it whether it may change more than KeepLast (a
	// superadmin).
	TargetEditable bool `json:"targetEditable"`
}

// handleGetBackupConfig describes the backup target. Every signed-in user may
// ask whether backups are configured -- a server's Backups tab needs to know,
// and it used to be refused outright to anyone without the settings admin
// permission, which left "Backup now" greyed out for every server owner. Where
// the target is and how it is reached stays with the administrators.
func (s *Server) handleGetBackupConfig(w http.ResponseWriter, r *http.Request) {
	caller := userFrom(r.Context())
	editable := caller.HasAdminPerm(models.AdminPermSettings)
	cfg, err := s.Store.GetBackupConfig()
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusOK, backupConfigDTO{KeepLast: 7, Editable: editable, TargetEditable: caller.IsAdmin})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	configured := cfg.Endpoint != "" && cfg.Bucket != ""
	if !editable {
		writeJSON(w, http.StatusOK, backupConfigDTO{Configured: configured, KeepLast: cfg.KeepLast})
		return
	}
	writeJSON(w, http.StatusOK, backupConfigDTO{
		Endpoint: cfg.Endpoint, Bucket: cfg.Bucket, Prefix: cfg.Prefix, Region: cfg.Region,
		UseSSL: cfg.UseSSL, KeepLast: cfg.KeepLast, RunnerImage: cfg.RunnerImage,
		Configured:     configured,
		HasCredentials: cfg.AccessKeyEnc != "" && cfg.SecretKeyEnc != "",
		HasPassword:    cfg.RepoPasswordEnc != "",
		Editable:       true,
		TargetEditable: caller.IsAdmin,
	})
}

type backupConfigRequest struct {
	Endpoint     string `json:"endpoint"`
	Bucket       string `json:"bucket"`
	Prefix       string `json:"prefix"`
	Region       string `json:"region"`
	UseSSL       bool   `json:"useSSL"`
	KeepLast     int    `json:"keepLast"`
	RunnerImage  string `json:"runnerImage"`
	AccessKey    string `json:"accessKey"`    // optional on update
	SecretKey    string `json:"secretKey"`    // optional on update
	RepoPassword string `json:"repoPassword"` // optional on update
}

// changesBackupTarget reports whether req differs from the stored configuration
// (nil when there is none) by more than how many backups are kept and the
// runner image, which is checked on its own.
func changesBackupTarget(stored *models.BackupConfig, req backupConfigRequest) bool {
	return stored == nil ||
		req.Endpoint != stored.Endpoint || req.Bucket != stored.Bucket || req.Prefix != stored.Prefix ||
		req.Region != stored.Region || req.UseSSL != stored.UseSSL ||
		req.AccessKey != "" || req.SecretKey != "" || req.RepoPassword != ""
}

// describeBackupTarget says where a backup target points, which of its secrets
// a change replaced and the runner image it switched to, for the audit log.
func describeBackupTarget(cfg *models.BackupConfig, req backupConfigRequest, imageChanged bool) note.Note {
	d := strings.TrimSpace(cfg.Endpoint) + "/" + strings.TrimSpace(cfg.Bucket)
	if p := strings.Trim(strings.TrimSpace(cfg.Prefix), "/"); p != "" {
		d += "/" + p
	}
	target := note.Params{"target": d}
	var replaced []string
	if req.AccessKey != "" || req.SecretKey != "" {
		replaced = append(replaced, "new credentials")
		target["credentials"] = true
	}
	if req.RepoPassword != "" {
		replaced = append(replaced, "new repository password")
		target["password"] = true
	}
	if imageChanged {
		replaced = append(replaced, "runner image "+backup.Image(cfg))
		target["image"] = backup.Image(cfg)
	}
	if len(replaced) > 0 {
		d += " (" + strings.Join(replaced, ", ") + ")"
	}
	return note.Newf("backup_target_set", target, "%s", d)
}

func (s *Server) handleSetBackupConfig(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermSettings) {
		return
	}
	var req backupConfigRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	if strings.TrimSpace(req.Endpoint) == "" || strings.TrimSpace(req.Bucket) == "" {
		writeCode(w, http.StatusBadRequest, "backup_endpoint_required", "endpoint and bucket are required")
		return
	}
	existing, err := s.Store.GetBackupConfig()
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	firstTime := existing == nil
	// The runner image is what every backup, restore and purge Job runs, in
	// each server's namespace and in the control plane's: it is handed the
	// repository password, the object store keys and the server's database
	// passwords, and mounts the server's data (writable on a restore). Whoever
	// picks it reads all of that, which is more than the settings permission
	// hands out, so changing it is superadmin-only, like the email settings. A
	// scoped admin may still save the target with the image already stored.
	storedImage := ""
	if existing != nil {
		storedImage = existing.RunnerImage
	}
	imageChanged := req.RunnerImage != storedImage
	if imageChanged && !isSuperadmin(r) {
		writeCode(w, http.StatusForbidden, "backup_runner_superadmin_only", "only a superadmin can change the backup runner image")
		return
	}
	// So is where the backups go and what opens them: every server's files and
	// databases are in there. The settings permission keeps the retention.
	if changesBackupTarget(existing, req) && !isSuperadmin(r) {
		writeCode(w, http.StatusForbidden, "backup_target_superadmin_only", "only a superadmin can change where backups go, their keys and their password")
		return
	}
	// The retention is then all that can differ, and all that is written: the
	// row saved whole would put back a target a superadmin is replacing.
	if !isSuperadmin(r) {
		if req.KeepLast <= 0 {
			req.KeepLast = 7
		}
		if err := s.Store.SetBackupKeepLast(req.KeepLast); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.auditNote(r, 0, "backup.settings.update", note.Newf("backup_keep_last", note.Params{"count": req.KeepLast}, "keep last %d", req.KeepLast))
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// On first configuration the credentials + repo password are mandatory.
	if firstTime && (req.AccessKey == "" || req.SecretKey == "" || req.RepoPassword == "") {
		writeCode(w, http.StatusBadRequest, "backup_credentials_required", "accessKey, secretKey and repoPassword are required on first setup")
		return
	}
	if req.KeepLast <= 0 {
		req.KeepLast = 7
	}
	cfg := &models.BackupConfig{
		Endpoint: req.Endpoint, Bucket: req.Bucket, Prefix: req.Prefix, Region: req.Region,
		UseSSL: req.UseSSL, KeepLast: req.KeepLast, RunnerImage: req.RunnerImage,
	}
	warning, err := s.checkBackupTarget(r.Context(), cfg, existing, req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, apierr.Detail("backup_target_refused", "", err))
		return
	}
	// Backups made before targets were recorded went to the one being left:
	// say so on them, or they stay listed as restorable from the new one.
	if existing != nil && backup.TargetID(existing) != backup.TargetID(cfg) {
		if err := s.Store.StampBackupTargets(backup.TargetID(existing)); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if err := s.Store.SaveBackupConfig(cfg, req.AccessKey, req.SecretKey, req.RepoPassword); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Where every server's backups go, and with them its data, is recorded with
	// the place it points to (never the secrets).
	s.auditNote(r, 0, "backup.settings.update", describeBackupTarget(cfg, req, imageChanged))
	if warning != "" {
		writeJSON(w, http.StatusOK, map[string]string{"warning": warning})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// checkBackupTarget confirms the bucket is there and answers to the credentials,
// before they are stored.
//
// restic creates a bucket that does not exist, so a typo in the name never
// fails: it starts a second bucket and sends the backups there, and the mistake
// looks exactly like success until someone goes looking for the data. It also
// means a wrong key is only discovered by the first backup Job, hours later, in
// a log. Both are worth one request at the moment the target is configured.
//
// Being unable to reach the object store is not a rejection. The panel failing
// to connect does not mean the backup Jobs will, and refusing the configuration
// over a transient fault would leave the operator unable to set backups up at
// all — so an indeterminate result is allowed through, with a warning for the
// operator: it used to be written to the log alone, and a target no one could
// reach was saved without a word.
func (s *Server) checkBackupTarget(ctx context.Context, cfg *models.BackupConfig, existing *models.BackupConfig, req backupConfigRequest) (warning string, err error) {
	access, secret := req.AccessKey, req.SecretKey
	if (access == "" || secret == "") && existing != nil {
		// An update that leaves the credentials blank keeps the stored ones.
		a, sec, _, err := s.Store.BackupSecrets(existing)
		if err != nil {
			return "", nil // cannot check without credentials; the save itself still works
		}
		if access == "" {
			access = a
		}
		if secret == "" {
			secret = sec
		}
	}
	if access == "" || secret == "" {
		return "", nil
	}
	if s.CheckBucket == nil {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	err = s.CheckBucket(ctx, objectstore.Target{
		Endpoint: cfg.Endpoint, Region: cfg.Region, Bucket: cfg.Bucket,
		UseSSL: cfg.UseSSL, Access: access, Secret: secret,
	})
	if err == nil {
		return "", nil
	}
	if errors.Is(err, objectstore.ErrIndeterminate) {
		log.Printf("backup target %s/%s saved without being verified: %v", cfg.Endpoint, cfg.Bucket, err)
		return "saved, but the panel could not reach the object store to check the bucket and the keys (" + err.Error() +
			"); if the backup jobs cannot reach it either, the first backup will fail", nil
	}
	return "", err
}

// ---- per-server backups ----

func (s *Server) handleListBackups(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermView)
	if !ok {
		return
	}
	bs, err := s.Store.ListBackupsForServer(srv.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if cfg, err := s.Store.GetBackupConfig(); err == nil {
		for i := range bs {
			bs[i].OtherTarget = otherTarget(&bs[i], cfg)
		}
	}
	// What a message quotes, and the ignore file, take the permission their
	// source does.
	u := userFrom(r.Context())
	seesDatabases, seesFiles := s.can(u, srv, models.PermDatabases), s.can(u, srv, models.PermFiles)
	for i := range bs {
		if !seesFiles {
			bs[i].Ignored = ""
		}
		bs[i].Notes = backup.NotesFor(bs[i].Message, bs[i].Notes, seesDatabases, seesFiles)
		bs[i].Message = backup.MessageFor(bs[i].Message, seesDatabases, seesFiles)
	}
	writeJSON(w, http.StatusOK, bs)
}

// otherTarget reports whether b's snapshot went to a target other than cfg's.
func otherTarget(b *models.Backup, cfg *models.BackupConfig) bool {
	return b.Target != "" && b.Target != backup.TargetID(cfg)
}

func (s *Server) handleCreateBackup(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermBackups)
	if !ok {
		return
	}
	if _, err := s.Store.GetBackupConfig(); errors.Is(err, store.ErrNotFound) {
		writeCode(w, http.StatusBadRequest, "backups_not_configured", "backups are not configured")
		return
	}
	b := &models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: models.BackupPending}
	if err := s.Store.CreateBackup(b); err != nil {
		if errors.Is(err, store.ErrTooManyBackupsPending) {
			writeErr(w, http.StatusConflict, apierr.Newf("pending_backup_limit_reached", apierr.Params{"max": models.MaxPendingBackups},
				"%v; wait for one to start, or cancel one", err))
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, srv.ID, "backup.create", "")
	writeJSON(w, http.StatusAccepted, b)
}

func (s *Server) handleRestoreBackup(w http.ResponseWriter, r *http.Request) {
	src, ok := s.lookupBackup(w, r, models.PermBackups)
	if !ok {
		return
	}
	if src.Direction != models.DirBackup || src.Phase != models.BackupSucceeded {
		writeCode(w, http.StatusBadRequest, "backup_not_restorable", "can only restore from a succeeded backup")
		return
	}
	var req struct {
		// Databases loads the backup's databases back too, emptied first, as
		// the files are made the backup's. Without it the files alone are
		// restored, as before databases were backed up.
		Databases bool `json:"databases"`
	}
	// The body is optional; one that does not parse is refused rather than
	// read as a restore of the files alone.
	if err := decodeJSON(r, &req); err != nil && !errors.Is(err, io.EOF) {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	if cfg, err := s.Store.GetBackupConfig(); err == nil && otherTarget(src, cfg) {
		writeCode(w, http.StatusConflict, "backup_other_target", backup.OtherTargetMessage)
		return
	}
	srv, err := s.Store.GetServer(src.ServerID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// A transfer runs its own backup and restore on this volume, and moves it to
	// another cluster half way: a restore queued alongside would race it.
	if transferInProgress(w, srv) {
		return
	}
	// Writing over the databases is the databases permission's, as dropping
	// one is: the backups permission alone restores the files.
	if req.Databases && !s.can(userFrom(r.Context()), srv, models.PermDatabases) {
		writeCode(w, http.StatusForbidden, "restore_needs_databases_permission", "restoring the databases takes the databases permission")
		return
	}
	b := &models.Backup{
		ServerID:      src.ServerID,
		Direction:     models.DirRestore,
		Phase:         models.BackupPending,
		SourceID:      src.ID,
		WithDatabases: req.Databases && len(src.Databases) > 0,
		EvenSuspended: userFrom(r.Context()).HasAdminPerm(models.AdminPermServers),
	}
	// A restore overwrites the data volume in place. If the server is running, its
	// pod and the restore Job would mount the same volume read-write at the same
	// time (RWO allows this on a single node) and corrupt the data. Require a
	// stopped server first, mirroring Pterodactyl/Pelican; the store checks it
	// under the same lock as a start, which is refused while the restore waits.
	switch err := s.Store.CreateRestore(b); {
	case errors.Is(err, store.ErrServerSuspended), errors.Is(err, store.ErrTransferActive):
		writePowerError(w, err)
		return
	case errors.Is(err, store.ErrServerRunning):
		writeCode(w, http.StatusConflict, "server_running_restore", "stop the server before restoring (a live restore would corrupt the data volume)")
		return
	case errors.Is(err, store.ErrRestoreActive):
		writeCode(w, http.StatusConflict, "restore_already_active", "a restore is already waiting or running for this server; cancel it, or wait for it to finish")
		return
	case errors.Is(err, store.ErrDatabaseImportActive):
		writeCode(w, http.StatusConflict, "database_import_running", databaseImportActiveMessage)
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	detail, from := "from #"+strconv.FormatUint(uint64(src.ID), 10), note.Params{"backup": src.ID}
	if b.WithDatabases {
		detail += ", with its databases"
		from["databases"] = true
	}
	s.auditNote(r, src.ServerID, "backup.restore", note.Newf("restore_requested", from, "%s", detail))
	writeJSON(w, http.StatusAccepted, b)
}

// handleDeleteBackup removes a backup. A succeeded backup owns a restic snapshot,
// so it is not simply dropped from the database: it enters the Deleting phase and
// the controller forgets the snapshot from the repository first, otherwise the
// data would live on in the bucket after the user asked for it to be gone.
func (s *Server) handleDeleteBackup(w http.ResponseWriter, r *http.Request) {
	b, ok := s.lookupBackup(w, r, models.PermBackups)
	if !ok {
		return
	}
	// A cluster transfer needs its own backup and restore records until it
	// is done: the restore is made from that backup's snapshot, and the
	// transfer only finishes once it finds its restore succeeded. Dropping
	// either mid-way -- the restore once the transfer commits, when it can no
	// longer be cancelled -- would leave the server frozen for good. The
	// server is read after the backup on purpose: a record is linked to a
	// transfer from the moment it exists until that transfer is cleared, so a
	// later read cannot miss the link.
	srv, err := s.Store.GetServer(b.ServerID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if t := srv.Transfer; t != nil && (b.ID == t.BackupID || b.ID == t.RestoreID) {
		writeCode(w, http.StatusConflict, "backup_in_transfer", "this operation belongs to the cluster transfer in progress; it can be deleted once the transfer has finished")
		return
	}
	// A running operation owns a Job — and, for a restore, the exclusive write
	// mount on the data volume (the reconciler keeps the data manager scaled
	// down while a restore row is Pending/Running). Dropping the row would lift
	// that guard mid-restore and orphan the Job, so refuse. One still pending
	// has neither yet, and is called off: a restore queued by mistake used to
	// be bound to run, whenever the server next stopped.
	switch b.Phase {
	case models.BackupPending:
		cancelled, err := s.Store.CancelPendingBackup(b.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !cancelled {
			writeCode(w, http.StatusConflict, "backup_just_started", "this operation has just started; wait for it to finish before deleting it")
			return
		}
		s.auditNote(r, b.ServerID, "backup.delete", note.Newf("operation_cancelled", note.Params{"backup": b.ID}, "#%d (cancelled before it started)", b.ID))
		w.WriteHeader(http.StatusNoContent)
		return
	case models.BackupRunning:
		writeCode(w, http.StatusConflict, "backup_running", "this operation is still running; wait for it to finish before deleting it")
		return
	case models.BackupDeleting:
		// Already on its way out, unless its snapshot is in a target the panel
		// no longer uses: nothing can delete it there, and only the record can go.
		if cfg, err := s.Store.GetBackupConfig(); err != nil || !otherTarget(b, cfg) || b.JobName != "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	// Only a succeeded backup has a snapshot to forget; failed operations and
	// restore records are just history and can go straight away. So does a
	// backup made to a previous target: the panel cannot reach its snapshot,
	// and a forget run against the current target would fail for good.
	cfg, cfgErr := s.Store.GetBackupConfig()
	elsewhere := cfgErr == nil && otherTarget(b, cfg)
	if b.Direction == models.DirBackup && b.Phase == models.BackupSucceeded && !elsewhere {
		if err := s.Store.MarkBackupDeleting(b.ID); errors.Is(err, store.ErrRestoreActive) {
			writeCode(w, http.StatusConflict, "restore_active", restoreActiveMessage)
			return
		} else if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.audit(r, b.ServerID, "backup.delete", "#"+strconv.FormatUint(uint64(b.ID), 10))
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if err := s.Store.DeleteBackup(b.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, b.ServerID, "backup.delete", "#"+strconv.FormatUint(uint64(b.ID), 10))
	w.WriteHeader(http.StatusNoContent)
}

// lookupBackup resolves {bid}, checks `perm` on the parent server, and that the
// backup belongs to it.
func (s *Server) lookupBackup(w http.ResponseWriter, r *http.Request, perm string) (*models.Backup, bool) {
	srv, ok := s.requireServer(w, r, perm)
	if !ok {
		return nil, false
	}
	bid, ok := pathID(r, "bid")
	if !ok {
		writeCode(w, http.StatusBadRequest, "invalid_id", "invalid backup id")
		return nil, false
	}
	b, err := s.Store.GetBackup(bid)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeCode(w, http.StatusNotFound, "backup_not_found", "backup not found")
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return nil, false
	}
	// An import is one of the databases', under their permission.
	if b.ServerID != srv.ID || b.Direction == models.DirDatabaseImport {
		writeCode(w, http.StatusNotFound, "backup_not_found", "backup not found")
		return nil, false
	}
	return b, true
}
