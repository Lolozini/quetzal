package api

import (
	"log"
	"net/http"
	"strings"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/models"
)

// maxReaches bounds the servers one server may reach: a proxy in front of a
// network of them needs a handful, not hundreds.
const maxReaches = 32

// checkReaches validates the servers srv is to reach (models.Server.Reaches)
// and returns their slugs, deduplicated.
//
// A game server cannot reach another inside the cluster, so a proxy such as
// Velocity could only be joined to its servers through the internet, where the
// servers behind it, which trust it to have checked the players, could be
// joined directly. Letting one server reach another opens the second to code
// running in the first, so the caller must be able to change both, and they
// must share a cluster: a NetworkPolicy does not cross one.
func (s *Server) checkReaches(r *http.Request, srv *models.Server, want []string) ([]string, *httpErr) {
	u := userFrom(r.Context())
	seen := map[string]bool{}
	slugs := make([]string, 0, len(want))
	for _, slug := range want {
		slug = strings.TrimSpace(slug)
		if slug == "" || seen[slug] {
			continue
		}
		seen[slug] = true
		if slug == srv.Slug {
			return nil, &httpErr{http.StatusBadRequest, apierr.New("server_reaches_itself", "a server does not need to reach itself")}
		}
		target, err := s.Store.GetServerBySlug(slug)
		if err != nil || !s.can(u, target, models.PermView) {
			return nil, &httpErr{http.StatusBadRequest, apierr.Newf("reach_server_unknown", apierr.Params{"server": slug}, "no server %q", slug)}
		}
		if !s.can(u, target, models.PermSettings) {
			return nil, &httpErr{http.StatusForbidden, apierr.Newf("reach_not_allowed", apierr.Params{"server": slug}, "you cannot change the settings of %q, so you cannot open it to another server", slug)}
		}
		if target.ClusterID != srv.ClusterID {
			return nil, &httpErr{http.StatusBadRequest, apierr.Newf("reach_other_cluster", apierr.Params{"server": slug}, "%q runs on another cluster; servers reach each other only inside one", slug)}
		}
		slugs = append(slugs, slug)
	}
	if len(slugs) > maxReaches {
		return nil, &httpErr{http.StatusBadRequest, apierr.Newf("reach_too_many", apierr.Params{"max": maxReaches}, "a server may reach at most %d others", maxReaches)}
	}
	return slugs, nil
}

// closeReaches ends the links to target that user uid's access to it allowed,
// once that access is gone or no longer covers its settings: from the servers
// uid owns, or may change the settings of, unless their owner may change
// target's too. Who made a link is not recorded, so one an administrator made
// between the same two servers goes with it, and is theirs to make again.
func (s *Server) closeReaches(r *http.Request, target *models.Server, uid uint) {
	may := func(id uint) bool {
		u, err := s.Store.GetUser(id)
		return err == nil && s.can(u, target, models.PermSettings)
	}
	if may(uid) {
		return
	}
	from, err := s.Store.ServersReaching(target.Slug)
	if err != nil {
		log.Printf("server %s: list the servers that reach it, after an access to it ended: %v", target.Slug, err)
		return
	}
	for i := range from {
		srv := &from[i]
		if srv.OwnerID != uid {
			acc, err := s.Store.GetServerAccess(srv.ID, uid)
			if err != nil || !acc.Has(models.PermSettings) || may(srv.OwnerID) {
				continue
			}
		}
		if err := s.Store.StopReaching(srv.ID, target.Slug); err != nil {
			log.Printf("server %s: stop it from reaching %s, after an access to that one ended: %v", srv.Slug, target.Slug, err)
			continue
		}
		s.audit(r, srv.ID, "server.reaches", "no longer "+target.Slug)
		s.audit(r, target.ID, "server.reaches", "no longer reached by "+srv.Slug)
	}
}
