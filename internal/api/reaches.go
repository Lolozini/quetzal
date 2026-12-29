package api

import (
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
	"github.com/lolozini/quetzal/internal/store"
)

// maxReaches bounds the servers one server may reach: a proxy in front of a
// network of them needs a handful, not hundreds.
const maxReaches = 32

// checkReaches validates the servers srv is to reach (models.Server.Reaches)
// and returns their slugs, deduplicated, and among them those only held: linked
// already, to a server the caller may not change.
//
// A game server cannot reach another inside the cluster, so a proxy such as
// Velocity could only be joined to its servers through the internet, where the
// servers behind it, which trust it to have checked the players, could be
// joined directly. Letting one server reach another opens the second to code
// running in the first, so the caller must be able to change both, and they
// must share a cluster: a NetworkPolicy does not cross one.
//
// A link that is there is not theirs to open, so it asks nothing of them: a
// subuser could not save any change without cutting a proxy off from the servers
// they do not see. One to a server that is gone is let go.
func (s *Server) checkReaches(r *http.Request, srv *models.Server, want []string) (slugs, held []string, _ *httpErr) {
	u := userFrom(r.Context())
	seen := map[string]bool{}
	slugs = make([]string, 0, len(want))
	for _, slug := range want {
		slug = strings.TrimSpace(slug)
		if slug == "" || seen[slug] {
			continue
		}
		seen[slug] = true
		if slug == srv.Slug {
			return nil, nil, &httpErr{http.StatusBadRequest, apierr.New("server_reaches_itself", "a server does not need to reach itself")}
		}
		target, err := s.Store.GetServerBySlug(slug)
		if slices.Contains(srv.Reaches, slug) {
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, nil, &httpErr{http.StatusInternalServerError, err}
			}
			if !s.can(u, target, models.PermSettings) {
				slugs, held = append(slugs, slug), append(held, slug)
				continue
			}
		}
		if err != nil || !s.can(u, target, models.PermView) {
			return nil, nil, &httpErr{http.StatusBadRequest, apierr.Newf("reach_server_unknown", apierr.Params{"server": slug}, "no server %q", slug)}
		}
		if !s.can(u, target, models.PermSettings) {
			return nil, nil, &httpErr{http.StatusForbidden, apierr.Newf("reach_not_allowed", apierr.Params{"server": slug}, "you cannot change the settings of %q, so you cannot open it to another server", slug)}
		}
		if target.ClusterID != srv.ClusterID {
			return nil, nil, &httpErr{http.StatusBadRequest, apierr.Newf("reach_other_cluster", apierr.Params{"server": slug}, "%q runs on another cluster; servers reach each other only inside one", slug)}
		}
		slugs = append(slugs, slug)
	}
	if len(slugs) > maxReaches {
		return nil, nil, &httpErr{http.StatusBadRequest, apierr.Newf("reach_too_many", apierr.Params{"max": maxReaches}, "a server may reach at most %d others", maxReaches)}
	}
	return slugs, held, nil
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

// A link stands while the owner of the server that reaches may change the other
// one: their subusers do not count, whom they choose themselves. It is looked at
// again whenever an access that may have made it shrinks. Who made a link is not
// recorded, so one that an administrator or a subuser made for an owner who
// could not goes at that moment, and is theirs to make again.
func (s *Server) linkStands(srv, target *models.Server) bool {
	owner, err := s.Store.GetUser(srv.OwnerID)
	return err == nil && s.can(owner, target, models.PermSettings)
}

// closeLink ends the link from srv to target unless it stands.
func (s *Server) closeLink(r *http.Request, srv, target *models.Server) {
	if s.linkStands(srv, target) {
		return
	}
	if err := s.Store.StopReaching(srv.ID, target.Slug); err != nil {
		log.Printf("server %s: stop it from reaching %s, after an access ended: %v", srv.Slug, target.Slug, err)
		return
	}
	s.auditNote(r, srv.ID, "server.reaches", note.Newf("link_ended", note.Params{"server": target.Slug}, "no longer %s", target.Slug))
	s.auditNote(r, target.ID, "server.reaches", note.Newf("link_from_ended", note.Params{"server": srv.Slug}, "no longer reached by %s", srv.Slug))
}

// closeLinks looks again at the links to srv and from it, once an access to it
// has ended or lost its settings.
func (s *Server) closeLinks(r *http.Request, srv *models.Server) {
	to, err := s.Store.ServersReaching(srv.Slug)
	if err != nil {
		log.Printf("server %s: list the servers that reach it, after an access ended: %v", srv.Slug, err)
	}
	for i := range to {
		s.closeLink(r, &to[i], srv)
	}
	s.closeLinksFrom(r, srv)
}

func (s *Server) closeLinksFrom(r *http.Request, srv *models.Server) {
	for _, slug := range srv.Reaches {
		if target, err := s.Store.GetServerBySlug(slug); err == nil {
			s.closeLink(r, srv, target)
		}
	}
}

// closeLinksOf looks again at the links from the servers an account owns, once
// it is no longer an administrator of the others.
func (s *Server) closeLinksOf(r *http.Request, uid uint) {
	srvs, err := s.Store.SearchAccessibleServers(uid, "")
	if err != nil {
		log.Printf("user %d: list their servers, to look at their links again: %v", uid, err)
	}
	for i := range srvs {
		if srvs[i].OwnerID == uid {
			s.closeLinksFrom(r, &srvs[i])
		}
	}
}
