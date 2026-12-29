package api

import (
	"net/http"

	"github.com/lolozini/quetzal/internal/models"
)

// transferCopy is what a finished transfer left on the cluster a server came
// from (models.SourceCleanup), with the cluster's name.
type transferCopy struct {
	models.SourceCleanup
	Cluster string `json:"cluster"`
	Late    bool   `json:"late"`
	Reason  string `json:"reason,omitempty"`
}

// handleListTransferCopies serves the old copies that are still to be deleted.
func (s *Server) handleListTransferCopies(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermServers) {
		return
	}
	left, err := s.Store.ListSourceCleanups()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	clusters, err := s.Store.ListClusters()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	names := make(map[uint]string, len(clusters))
	for _, c := range clusters {
		names[c.ID] = c.Name
		if c.Name == "" {
			names[c.ID] = c.Slug
		}
	}
	out := make([]transferCopy, 0, len(left))
	for _, c := range left {
		if name, ok := names[c.ClusterID]; ok {
			out = append(out, transferCopy{SourceCleanup: c, Cluster: name, Late: c.Announced, Reason: c.Waiting})
		}
	}
	writeJSON(w, http.StatusOK, out)
}
