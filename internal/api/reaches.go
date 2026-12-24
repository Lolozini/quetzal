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

// mayReach reports whether u may change every one of the servers named.
func (s *Server) mayReach(u *models.User, slugs []string) bool {
	for _, slug := range slugs {
		if target, err := s.Store.GetServerBySlug(slug); err == nil && !s.can(u, target, models.PermSettings) {
			return false
		}
	}
	return true
}

// closeReaches ends the links to target that nobody could make any more, once
// an access that may have made one is gone: a link stands as long as the owner
// of the server that reaches, or someone given its settings, may change target
// too. Who made one is not recorded, so a link an administrator made between
// two servers with no one in common goes at that moment as well, and is theirs
// to make again.
func (s *Server) closeReaches(r *http.Request, target *models.Server) {
	from, err := s.Store.ServersReaching(target.Slug)
	if err != nil {
		log.Printf("server %s: list the servers that reach it, after an access ended: %v", target.Slug, err)
		return
	}
	for i := range from {
		srv := &from[i]
		if s.linkStands(srv, target) {
			continue
		}
		if err := s.Store.StopReaching(srv.ID, target.Slug); err != nil {
			log.Printf("server %s: stop it from reaching %s, after an access ended: %v", srv.Slug, target.Slug, err)
			continue
		}
		s.audit(r, srv.ID, "server.reaches", "no longer "+target.Slug)
		s.audit(r, target.ID, "server.reaches", "no longer reached by "+srv.Slug)
	}
}

// linkStands reports whether someone who may change srv may change target.
func (s *Server) linkStands(srv, target *models.Server) bool {
	who := []uint{srv.OwnerID}
	subusers, err := s.Store.ListAccessForServer(srv.ID)
	if err != nil {
		log.Printf("server %s: list its subusers: %v", srv.Slug, err)
	}
	for i := range subusers {
		if subusers[i].Has(models.PermSettings) {
			who = append(who, subusers[i].UserID)
		}
	}
	for _, id := range who {
		if u, err := s.Store.GetUser(id); err == nil && s.can(u, target, models.PermSettings) {
			return true
		}
	}
	return false
}

// linksOf notes the servers that a link user uid may have made leads to, and
// returns what looks at those links again once the account has changed: it is
// deleted, or no longer an administrator.
func (s *Server) linksOf(uid uint) func(*http.Request) {
	srvs, err := s.Store.SearchAccessibleServers(uid, "")
	if err != nil {
		log.Printf("user %d: list their servers: %v", uid, err)
	}
	slugs := map[string]bool{}
	for i := range srvs {
		slugs[srvs[i].Slug] = true
		for _, slug := range srvs[i].Reaches {
			slugs[slug] = true
		}
	}
	return func(r *http.Request) {
		for slug := range slugs {
			if target, err := s.Store.GetServerBySlug(slug); err == nil {
				s.closeReaches(r, target)
			}
		}
	}
}
