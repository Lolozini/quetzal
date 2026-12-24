package api

import (
	"errors"
	"net/http"
	"strings"

	"golang.org/x/crypto/ssh"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/reconciler"
	"github.com/lolozini/quetzal/internal/store"
)

func (s *Server) handleListSSHKeys(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	keys, err := s.Store.ListSSHKeysForUser(u.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list keys")
		return
	}
	writeJSON(w, http.StatusOK, keys)
}

// maxSSHKeyBytes bounds one public key as authorized_keys has it: a 16384-bit
// RSA key, the largest OpenSSH makes, takes 2.8 KiB.
const maxSSHKeyBytes = 4 << 10

func (s *Server) handleAddSSHKey(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	var req struct {
		Name      string `json:"name"`
		PublicKey string `json:"publicKey"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	pub, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(req.PublicKey))
	if err != nil {
		writeCode(w, http.StatusBadRequest, "ssh_key_invalid", "invalid SSH public key")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = comment
	}
	if name == "" {
		name = "key"
	}
	if name, err = cleanServerName(name); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	key := &models.SSHKey{
		UserID:      u.ID,
		Name:        name,
		PublicKey:   strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))),
		Fingerprint: ssh.FingerprintSHA256(pub),
	}
	if len(key.PublicKey) > maxSSHKeyBytes {
		writeErr(w, http.StatusBadRequest, apierr.Newf("ssh_key_too_large", apierr.Params{"max": maxSSHKeyBytes >> 10},
			"this SSH key is too long: at most %d KiB", maxSSHKeyBytes>>10))
		return
	}
	// Once per account: with two rows for one key, deleting either left the key
	// working through the other, so "revoke" revoked nothing.
	if old, err := s.Store.SSHKeyByFingerprint(u.ID, key.Fingerprint); err == nil {
		writeErrWith(w, http.StatusConflict, apierr.Newf("ssh_key_taken", apierr.Params{"name": old.Name},
			"this key is already on your account, as %q", old.Name), map[string]any{
			"existing": map[string]any{"id": old.ID, "name": old.Name},
		})
		return
	}
	if err := s.Store.AddSSHKeyFrom(sessionHash(r), key); err != nil {
		if errors.Is(err, store.ErrCredentialsChanged) {
			writeCredentialError(w, err)
			return
		}
		if errors.Is(err, store.ErrDuplicate) {
			writeCode(w, http.StatusConflict, "ssh_key_taken", "this key is already on your account")
			return
		}
		if errors.Is(err, store.ErrTooManySSHKeys) {
			writeErr(w, http.StatusConflict, apierr.Newf("ssh_key_limit_reached", apierr.Params{"max": models.MaxSSHKeysPerUser},
				"this account already has %d SSH keys, the most it can hold; delete one first", models.MaxSSHKeysPerUser))
			return
		}
		writeError(w, http.StatusInternalServerError, "could not store key")
		return
	}
	s.audit(r, 0, "sshkey.add", key.Fingerprint)
	writeJSON(w, http.StatusCreated, key)
}

func (s *Server) handleDeleteSSHKey(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	id, ok := pathID(r, "kid")
	if !ok {
		writeCode(w, http.StatusBadRequest, "invalid_id", "invalid id")
		return
	}
	key, err := s.Store.GetSSHKey(id)
	if err != nil || key.UserID != u.ID {
		writeCode(w, http.StatusNotFound, "key_not_found", "key not found")
		return
	}
	if err := s.Store.DeleteSSHKey(key.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "could not delete key")
		return
	}
	s.audit(r, 0, "sshkey.delete", key.Fingerprint)
	w.WriteHeader(http.StatusNoContent)
}

// handleServerSFTP returns a server's SFTP connection details (requires the
// files permission). The port is the assigned NodePort, read live from the
// Service; 0 until Kubernetes assigns it.
func (s *Server) handleServerSFTP(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermFiles)
	if !ok {
		return
	}
	resp := map[string]any{
		"enabled":  srv.SFTP.Enabled,
		"username": userFrom(r.Context()).Username,
		"port":     0,
		"host":     "",
	}
	if srv.SFTP.Enabled {
		cs, _, err := s.clientsFor(srv)
		if err != nil {
			writeCode(w, http.StatusServiceUnavailable, "cluster_unreachable", "could not reach the server's cluster")
			return
		}
		svc, err := cs.CoreV1().Services(srv.Namespace).Get(r.Context(), reconciler.SFTPServiceName, metav1.GetOptions{})
		if err == nil {
			for _, p := range svc.Spec.Ports {
				if p.NodePort > 0 {
					resp["port"] = p.NodePort
				}
			}
		} else if !apierrors.IsNotFound(err) {
			writeCode(w, http.StatusServiceUnavailable, "sftp_unreadable", "could not read SFTP service")
			return
		}
		// Advertise the configured DNS name (or the detected node address) so the
		// connection string matches the game endpoint instead of a placeholder.
		resp["host"] = s.endpointHost(r.Context(), cs, srv.ClusterID)
	}
	writeJSON(w, http.StatusOK, resp)
}
