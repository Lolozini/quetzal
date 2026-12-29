package api

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
	"github.com/lolozini/quetzal/internal/store"
)

// transferInProgress writes a 409 and returns true when the server is mid
// cross-cluster transfer (during which power/edit/reinstall are blocked to keep
// the migration consistent).
func transferInProgress(w http.ResponseWriter, srv *models.Server) bool {
	if srv.Transfer != nil {
		writeCode(w, http.StatusConflict, "transfer_active", "a cluster transfer is in progress for this server")
		return true
	}
	return false
}

// restoreActiveMessage answers what a waiting or running restore forbids.
const restoreActiveMessage = "a restore of this server's data is waiting or running; it has to finish, or be cancelled from the backups, first"

// restoreInProgress refuses, with a 409, what a restore waiting for the
// server's volume or writing it forbids: the data manager is down for it, and
// a transfer or an import would write the same volume.
func (s *Server) restoreInProgress(w http.ResponseWriter, srv *models.Server) bool {
	active, err := s.Store.HasActiveRestore(srv.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return true
	}
	if active {
		writeCode(w, http.StatusConflict, "restore_active", restoreActiveMessage)
		return true
	}
	return false
}

type transferRequest struct {
	// Cluster names the target by its slug, as creating a server does.
	Cluster string `json:"cluster"`
	// TargetCluster names it by its ID, the only form this endpoint took at
	// first. Still accepted.
	TargetCluster uint `json:"targetCluster"`
}

// transferTarget resolves the cluster a transfer request names. Creating a
// server on a cluster took its slug while moving one there took its ID, which a
// script had to look up first; either is accepted now, and both together if
// they agree.
func (s *Server) transferTarget(req transferRequest) (*models.Cluster, error) {
	slug := strings.TrimSpace(req.Cluster)
	switch {
	case slug != "":
		c, err := s.Store.GetClusterBySlug(slug)
		if err != nil {
			return nil, unlessFailed(err, apierr.Newf("cluster_unknown", apierr.Params{"cluster": slug}, "unknown cluster %q", slug))
		}
		if req.TargetCluster != 0 && req.TargetCluster != c.ID {
			return nil, apierr.Newf("transfer_target_ambiguous", apierr.Params{"cluster": slug, "targetCluster": req.TargetCluster}, "cluster %q and targetCluster %d are two different clusters", slug, req.TargetCluster)
		}
		return c, nil
	case req.TargetCluster != 0:
		c, err := s.Store.GetCluster(req.TargetCluster)
		if err != nil {
			return nil, unlessFailed(err, apierr.New("cluster_unknown_target", "unknown target cluster"))
		}
		return c, nil
	}
	return nil, apierr.New("transfer_target_required", `name the target cluster: "cluster", its slug`)
}

// handleTransferServer starts migrating a server to another cluster. It is an
// infrastructure action gated to server-admins: the server is stopped, its data
// is backed up on the source, then restored onto the target (see the transfer
// manager). Requires a configured backup target — that S3 repository is the data
// bridge between clusters.
// handleCancelTransfer marks an in-progress transfer for cancellation. The
// controller undoes it on its next tick — it is the side with cluster access,
// and keeping one implementation of "undo a transfer" beats a second one here
// that would have to delete namespaces of its own.
//
// This exists because a transfer that wedges — a restic Job stalled on an
// unreachable bucket, say — used to pin the server permanently: power, edits,
// suspension and backups all answer 409 while one is running, and the only way
// out was to delete the server.
func (s *Server) handleCancelTransfer(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermServers) {
		return
	}
	srv, ok := s.lookupServer(w, r)
	if !ok {
		return
	}
	if srv.Transfer == nil {
		writeCode(w, http.StatusConflict, "transfer_not_active", "no transfer is in progress")
		return
	}
	if srv.Transfer.Cancelled {
		writeJSON(w, http.StatusOK, srv.Transfer) // already asked; not an error
		return
	}
	current, err := s.Store.CancelServerTransfer(srv.ID, note.Of(note.New("transfer_cancelling", "cancelling")))
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, store.ErrTransferChanged) {
			code = http.StatusConflict
		}
		writeErr(w, code, err)
		return
	}
	s.auditNote(r, srv.ID, "server.transfer", note.New("transfer_cancel_requested", "cancel requested"))
	writeJSON(w, http.StatusAccepted, current.Transfer)
}

func (s *Server) handleTransferServer(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermServers) {
		return
	}
	srv, ok := s.lookupServer(w, r)
	if !ok {
		return
	}
	if srv.Transfer != nil {
		writeCode(w, http.StatusConflict, "transfer_active", "a transfer is already in progress")
		return
	}
	if s.restoreInProgress(w, srv) || s.databaseImportInProgress(w, srv) {
		return
	}
	var req transferRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	// The target must be a real, registered cluster.
	target, err := s.transferTarget(req)
	if err != nil {
		writeRequestError(w, err)
		return
	}
	if target.ID == srv.ClusterID {
		writeCode(w, http.StatusBadRequest, "transfer_same_cluster", "server is already on that cluster")
		return
	}
	// Data crosses clusters via the backup target, so it must be configured.
	cfg, err := s.Store.GetBackupConfig()
	if err != nil || strings.TrimSpace(cfg.Endpoint) == "" || strings.TrimSpace(cfg.Bucket) == "" {
		writeCode(w, http.StatusBadRequest, "transfer_needs_backup_target", "configure a backup target first (transfers move data through it)")
		return
	}

	// Freeze and capture the current power/cluster under the same lock as
	// starts and backup claims; a stale request cannot overwrite cancellation.
	t, err := s.Store.BeginServerTransfer(srv.ID, target.ID, time.Now())
	if errors.Is(err, store.ErrClusterGone) {
		writeErr(w, http.StatusBadRequest, apierr.New("cluster_unknown_target", "unknown target cluster"))
		return
	}
	if err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, store.ErrTransferActive) || errors.Is(err, store.ErrTransferOperationActive) || errors.Is(err, store.ErrTransferChanged) ||
			errors.Is(err, store.ErrSourceCopyLeft) {
			code = http.StatusConflict
		}
		writeErr(w, code, err)
		return
	}
	s.auditNote(r, srv.ID, "server.transfer", note.Newf("transfer_requested", note.Params{"cluster": target.Slug}, "to cluster %s", target.Slug))
	writeJSON(w, http.StatusAccepted, map[string]any{"result": "transfer started", "transfer": t})
}
