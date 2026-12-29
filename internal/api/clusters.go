package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/cluster"
	"github.com/lolozini/quetzal/internal/egg"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
	"github.com/lolozini/quetzal/internal/store"
)

// handleListClusters returns the registered clusters. Any authenticated user may
// list them (to pick a target when creating a server); credentials are never
// included (KubeconfigEnc is json:"-").
func (s *Server) handleListClusters(w http.ResponseWriter, r *http.Request) {
	cs, err := s.Store.ListClusters()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Non-admins only need enough to pick a deploy target; don't leak probe
	// details (a status message can carry a cluster's internal address).
	if u := userFrom(r.Context()); !u.HasAdminPerm(models.AdminPermClusters) {
		for i := range cs {
			cs[i].Version = ""
			cs[i].NodeCount = 0
			cs[i].StatusMessage = ""
			cs[i].LastCheckedAt = nil
			cs[i].NetworkPolicies = ""
		}
	}
	writeJSON(w, http.StatusOK, cs)
}

type clusterRequest struct {
	Name       string `json:"name"`
	Kubeconfig string `json:"kubeconfig"` // optional on update
	// DefaultStorageClass: nil leaves it unchanged on update; non-nil sets it
	// (empty string = the cluster's own default storageClass).
	DefaultStorageClass *string `json:"defaultStorageClass"`
	// EndpointHost: nil leaves it unchanged on update; non-nil sets it (empty
	// string = fall back to the panel-wide endpoint hostname).
	EndpointHost *string `json:"endpointHost"`
}

// handleClusterSetupManifest returns what an operator has to run on a cluster
// before registering it: a manifest creating a service account with exactly the
// access Quetzal needs, and the script that turns it into a kubeconfig.
//
// Without this the path of least resistance is to paste an admin kubeconfig,
// which hands the control plane — and anyone who reaches it — the whole cluster.
// It is served next to the form that asks for the kubeconfig, because that is
// the moment the choice is made.
func (s *Server) handleClusterSetupManifest(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermClusters) {
		return
	}
	// The instance's own manifest: applied on a cluster another instance has
	// registered, it fails (see cluster.RemoteManifestFor).
	instance, err := s.Store.InstanceID()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not read the instance's identity")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"manifest":         cluster.RemoteManifestFor(instance),
		"kubeconfigScript": cluster.RemoteKubeconfigScript(),
		"namespace":        cluster.RemoteNamespace,
		"serviceAccount":   cluster.RemoteServiceAccount,
	})
}

func (s *Server) handleCreateCluster(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermClusters) {
		return
	}
	// A cluster is handed the secrets of every server placed on it, and the
	// panel's backup keys and repository password with its first backup: which
	// ones exist, and at what address, is the superadmin's to say.
	if !isSuperadmin(r) {
		writeCode(w, http.StatusForbidden, "cluster_superadmin_only", "only a superadmin can register a cluster or replace its kubeconfig")
		return
	}
	var req clusterRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || strings.TrimSpace(req.Kubeconfig) == "" {
		writeCode(w, http.StatusBadRequest, "cluster_fields_required", "name and kubeconfig are required")
		return
	}
	clients, err := cluster.Build(req.Kubeconfig)
	if err != nil {
		writeErr(w, http.StatusBadRequest, apierr.Detail("kubeconfig_invalid", "invalid kubeconfig", err))
		return
	}
	slug := egg.Slugify(req.Name)
	if slug == "" {
		writeCode(w, http.StatusBadRequest, "name_without_slug", "name produces an empty slug")
		return
	}
	if _, err := s.Store.GetClusterBySlug(slug); err == nil {
		writeCode(w, http.StatusConflict, "cluster_name_taken", "a cluster with this name already exists")
		return
	}
	c := &models.Cluster{Slug: slug, Name: req.Name}
	if req.DefaultStorageClass != nil {
		c.DefaultStorageClass = strings.TrimSpace(*req.DefaultStorageClass)
	}
	if req.EndpointHost != nil {
		c.EndpointHost = strings.TrimSpace(*req.EndpointHost)
		if err := checkEndpointHost(c.EndpointHost); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	if err := s.Store.CreateCluster(c, req.Kubeconfig); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Record an initial connectivity probe so the UI shows status immediately.
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	version, nodes, perr := cluster.Probe(ctx, clients)
	msg := ""
	if perr != nil {
		msg = perr.Error()
	}
	_ = s.Store.SetClusterStatus(c.ID, perr == nil, version, nodes, msg)
	c, _ = s.Store.GetCluster(c.ID)
	s.audit(r, 0, "cluster.create", c.Slug)
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) handleUpdateCluster(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermClusters) {
		return
	}
	c, ok := s.lookupCluster(w, r)
	if !ok {
		return
	}
	var req clusterRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = c.Name
	}
	if req.Kubeconfig != "" {
		// See handleCreateCluster.
		if !isSuperadmin(r) {
			writeCode(w, http.StatusForbidden, "cluster_superadmin_only", "only a superadmin can register a cluster or replace its kubeconfig")
			return
		}
		if c.InCluster {
			writeCode(w, http.StatusBadRequest, "cluster_local_no_kubeconfig", "the local cluster has no stored kubeconfig")
			return
		}
		if _, err := cluster.Build(req.Kubeconfig); err != nil {
			writeErr(w, http.StatusBadRequest, apierr.Detail("kubeconfig_invalid", "invalid kubeconfig", err))
			return
		}
	}
	if req.EndpointHost != nil {
		if err := checkEndpointHost(strings.TrimSpace(*req.EndpointHost)); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	if err := s.Store.UpdateCluster(c.ID, name, req.Kubeconfig, req.DefaultStorageClass, req.EndpointHost); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	detail := note.Text(c.Slug)
	if req.Kubeconfig != "" {
		detail = note.Newf("cluster_new_kubeconfig", note.Params{"cluster": c.Slug}, "%s (new kubeconfig)", c.Slug)
	}
	s.auditNote(r, 0, "cluster.update", detail)
	updated, _ := s.Store.GetCluster(c.ID)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteCluster(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermClusters) {
		return
	}
	c, ok := s.lookupCluster(w, r)
	if !ok {
		return
	}
	if c.InCluster {
		writeCode(w, http.StatusBadRequest, "cluster_local_undeletable", "cannot delete the local cluster")
		return
	}
	n, err := s.Store.CountServersByCluster(c.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if n > 0 {
		writeCode(w, http.StatusConflict, "cluster_has_servers", "cluster still has servers; delete or move them first")
		return
	}
	// A transfer references both its source and target clusters while running,
	// but one of them has no server rows mid-transfer (the server is counted on
	// the other). Deleting either would wedge the transfer (the manager could no
	// longer reach it to restore or clean up), so block that too.
	transferring, err := s.Store.ListServersWithTransfer()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range transferring {
		if t := transferring[i].Transfer; t != nil && (t.SourceCluster == c.ID || t.TargetCluster == c.ID) {
			writeCode(w, http.StatusConflict, "cluster_in_transfer", "cluster is involved in an in-progress server transfer")
			return
		}
	}
	if err := s.Store.DeleteCluster(c.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.audit(r, 0, "cluster.delete", c.Slug)
	w.WriteHeader(http.StatusNoContent)
}

// handleTestCluster probes a cluster's connectivity and records the result.
func (s *Server) handleTestCluster(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermClusters) {
		return
	}
	c, ok := s.lookupCluster(w, r)
	if !ok {
		return
	}
	clients, err := s.Registry.For(c.ID)
	if err != nil {
		_ = s.Store.SetClusterStatus(c.ID, false, "", 0, err.Error())
		updated, _ := s.Store.GetCluster(c.ID)
		writeJSON(w, http.StatusOK, updated)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	version, nodes, perr := cluster.Probe(ctx, clients)
	msg := ""
	if perr != nil {
		msg = perr.Error()
	}
	_ = s.Store.SetClusterStatus(c.ID, perr == nil, version, nodes, msg)
	updated, _ := s.Store.GetCluster(c.ID)
	writeJSON(w, http.StatusOK, updated)
}

type nodeInfo struct {
	Name     string `json:"name"`
	Ready    bool   `json:"ready"`
	Version  string `json:"version"`
	OS       string `json:"os"`
	CPU      string `json:"cpu"`
	Memory   string `json:"memory"`
	Internal string `json:"internalIP,omitempty"`
}

// handleClusterNodes lists a cluster's Kubernetes nodes (the "nodes" concept):
// capacity and readiness, read-only.
func (s *Server) handleClusterNodes(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermClusters) {
		return
	}
	c, ok := s.lookupCluster(w, r)
	if !ok {
		return
	}
	clients, err := s.Registry.For(c.ID)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, apierr.Detail("cluster_unavailable", "cluster unavailable", err))
		return
	}
	nl, err := clients.Clientset.CoreV1().Nodes().List(r.Context(), metav1.ListOptions{})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	out := make([]nodeInfo, 0, len(nl.Items))
	for i := range nl.Items {
		n := &nl.Items[i]
		info := nodeInfo{
			Name:    n.Name,
			Version: n.Status.NodeInfo.KubeletVersion,
			OS:      n.Status.NodeInfo.OSImage,
			CPU:     n.Status.Capacity.Cpu().String(),
			Memory:  n.Status.Capacity.Memory().String(),
		}
		for _, cond := range n.Status.Conditions {
			if cond.Type == corev1.NodeReady {
				info.Ready = cond.Status == corev1.ConditionTrue
			}
		}
		for _, a := range n.Status.Addresses {
			if a.Type == corev1.NodeInternalIP {
				info.Internal = a.Address
			}
		}
		out = append(out, info)
	}
	writeJSON(w, http.StatusOK, out)
}

type storageClassInfo struct {
	Name        string `json:"name"`
	Provisioner string `json:"provisioner"`
	IsDefault   bool   `json:"isDefault"`
}

// handleClusterStorageClasses lists a cluster's StorageClasses so an admin can
// pick the cluster's default from a dropdown of what actually exists.
func (s *Server) handleClusterStorageClasses(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermClusters) {
		return
	}
	c, ok := s.lookupCluster(w, r)
	if !ok {
		return
	}
	clients, err := s.Registry.For(c.ID)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, apierr.Detail("cluster_unavailable", "cluster unavailable", err))
		return
	}
	scl, err := clients.Clientset.StorageV1().StorageClasses().List(r.Context(), metav1.ListOptions{})
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	out := make([]storageClassInfo, 0, len(scl.Items))
	for i := range scl.Items {
		sc := &scl.Items[i]
		out = append(out, storageClassInfo{
			Name:        sc.Name,
			Provisioner: sc.Provisioner,
			IsDefault:   sc.Annotations["storageclass.kubernetes.io/is-default-class"] == "true",
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) lookupCluster(w http.ResponseWriter, r *http.Request) (*models.Cluster, bool) {
	id, ok := pathID(r, "cid")
	if !ok {
		writeCode(w, http.StatusBadRequest, "invalid_id", "invalid cluster id")
		return nil, false
	}
	c, err := s.Store.GetCluster(id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeCode(w, http.StatusNotFound, "cluster_not_found", "cluster not found")
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return nil, false
	}
	return c, true
}
