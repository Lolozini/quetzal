package api

import (
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/notify"
)

// channelDTO is the API view of a channel: secret config values are never
// echoed back, only whether each is set.
type channelDTO struct {
	ID        uint               `json:"id"`
	CreatedAt time.Time          `json:"createdAt"`
	UpdatedAt time.Time          `json:"updatedAt"`
	Name      string             `json:"name"`
	Type      models.ChannelType `json:"type"`
	Enabled   bool               `json:"enabled"`
	ServerID  uint               `json:"serverId"`
	Events    []string           `json:"events"`
	// Config holds the non-secret settings (e.g. email host/port/from/to/tls).
	Config map[string]string `json:"config"`
	// Secrets reports which secret keys are configured, without their values.
	Secrets map[string]bool `json:"secrets"`
	// Delivery health: events missed in a row since the last success, and why.
	FailureStreak  int        `json:"failureStreak"`
	LastError      string     `json:"lastError,omitempty"`
	LastErrorAt    *time.Time `json:"lastErrorAt,omitempty"`
	LastDeliveryAt *time.Time `json:"lastDeliveryAt,omitempty"`
}

func (s *Server) maskChannel(c *models.NotificationChannel) channelDTO {
	cfg, _ := s.Store.ChannelConfig(c)
	secretKeys := map[string]bool{}
	for _, k := range models.SecretConfigKeys[c.Type] {
		secretKeys[k] = true
	}
	pub := map[string]string{}
	set := map[string]bool{}
	for k, v := range cfg {
		if secretKeys[k] {
			set[k] = v != ""
			continue
		}
		pub[k] = v
	}
	return channelDTO{
		ID: c.ID, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
		Name: c.Name, Type: c.Type, Enabled: c.Enabled, ServerID: c.ServerID,
		Events: c.Events, Config: pub, Secrets: set,
		FailureStreak: c.FailureStreak, LastError: c.LastError,
		LastErrorAt: c.LastErrorAt, LastDeliveryAt: c.LastDeliveryAt,
	}
}

// channelRequest is the create/update payload.
type channelRequest struct {
	Name     string             `json:"name"`
	Type     models.ChannelType `json:"type"`
	Enabled  bool               `json:"enabled"`
	ServerID uint               `json:"serverId"`
	Events   []string           `json:"events"`
	// Config carries both public and secret settings. On update, omitting a
	// secret key (or sending it empty) keeps the stored value, unless the same
	// update changes where the channel sends (see endpointConfigKeys).
	Config map[string]string `json:"config"`
}

// endpointConfigKeys lists, per type, the settings that decide where a
// channel's stored secrets are sent. Discord's only secret is its URL.
var endpointConfigKeys = map[models.ChannelType][]string{
	models.ChannelEmail:   {"host", "port", "tls"},
	models.ChannelWebhook: {"url"},
}

// channelPatch is the update body: every field optional, so a PATCH that touches
// one setting leaves the others as stored. Decoding into channelRequest instead
// made an omitted "enabled" false, silently muting the channel.
type channelPatch struct {
	Name    *string           `json:"name"`
	Enabled *bool             `json:"enabled"`
	Events  *[]string         `json:"events"`
	Config  map[string]string `json:"config"`
	// Accepted and ignored: the scope and type of an existing channel are
	// immutable, but clients round-tripping a full object still send them.
	Type     *models.ChannelType `json:"type"`
	ServerID *uint               `json:"serverId"`
}

// authorizeChannelScope gates access by the channel's scope: global channels are
// admin-only; server-scoped ones require PermSettings on that server.
func (s *Server) authorizeChannelScope(w http.ResponseWriter, r *http.Request, serverID uint) bool {
	if serverID == 0 {
		return s.requireAdminPerm(w, r, models.AdminPermNotifications)
	}
	srv, err := s.Store.GetServer(serverID)
	if err != nil {
		writeError(w, http.StatusNotFound, "server not found")
		return false
	}
	if u := userFrom(r.Context()); s.can(u, srv, models.PermSettings) {
		return !refuseSuspended(w, u, srv)
	}
	writeError(w, http.StatusForbidden, "insufficient permissions")
	return false
}

func validChannelType(t models.ChannelType) bool {
	switch t {
	case models.ChannelDiscord, models.ChannelWebhook, models.ChannelEmail:
		return true
	}
	return false
}

// validateChannelConfig checks the minimum required keys are present for a type.
func (s *Server) validateChannelConfig(t models.ChannelType, cfg map[string]string) string {
	switch t {
	case models.ChannelDiscord, models.ChannelWebhook:
		raw := strings.TrimSpace(cfg["url"])
		if raw == "" {
			return "url is required"
		}
		// gopher:// and file:// were taken here, and refused only when the
		// first event was sent.
		if u, err := url.Parse(raw); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "url must be an http:// or https:// address"
		}
	case models.ChannelEmail:
		if strings.TrimSpace(cfg["to"]) == "" {
			return "to is required"
		}
		// A channel may send through the panel's own SMTP server, the one its
		// password resets go through: it needed one typed in again.
		if strings.TrimSpace(cfg["host"]) == "" {
			if panel, _ := s.Store.GetSMTPConfig(); strings.TrimSpace(panel["host"]) == "" {
				return "host and from are required: the panel's email settings have no SMTP server for this channel to use"
			}
		} else if strings.TrimSpace(cfg["from"]) == "" {
			return "from is required with a host of the channel's own"
		}
		if from := strings.TrimSpace(cfg["from"]); from != "" {
			if _, err := notify.ParseFrom(from); err != nil {
				return err.Error()
			}
		}
	}
	return ""
}

func (s *Server) handleCreateChannel(w http.ResponseWriter, r *http.Request) {
	var req channelRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	if !validChannelType(req.Type) {
		writeError(w, http.StatusBadRequest, "unknown channel type")
		return
	}
	if !s.authorizeChannelScope(w, r, req.ServerID) {
		return
	}
	if req.Config == nil {
		req.Config = map[string]string{}
	}
	if msg := s.validateChannelConfig(req.Type, req.Config); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if msg := checkEvents(cleanEvents(req.Events)); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	c := &models.NotificationChannel{
		Name: strings.TrimSpace(req.Name), Type: req.Type, Enabled: req.Enabled,
		ServerID: req.ServerID, Events: cleanEvents(req.Events),
	}
	if err := s.Store.CreateChannel(c, req.Config); err != nil {
		writeError(w, http.StatusInternalServerError, "could not create channel")
		return
	}
	s.audit(r, req.ServerID, "notification.create", c.Name+" ("+string(c.Type)+")")
	writeJSON(w, http.StatusCreated, s.maskChannel(c))
}

func (s *Server) handleListChannels(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermNotifications) {
		return
	}
	cs, err := s.Store.ListChannels()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list channels")
		return
	}
	out := make([]channelDTO, 0, len(cs))
	for i := range cs {
		out = append(out, s.maskChannel(&cs[i]))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleListServerChannels(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermSettings)
	if !ok {
		return
	}
	cs, err := s.Store.ListChannelsForServer(srv.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list channels")
		return
	}
	out := make([]channelDTO, 0, len(cs))
	for i := range cs {
		out = append(out, s.maskChannel(&cs[i]))
	}
	writeJSON(w, http.StatusOK, out)
}

// lookupChannel loads the channel in the path and authorizes by its scope.
func (s *Server) lookupChannel(w http.ResponseWriter, r *http.Request) (*models.NotificationChannel, bool) {
	id, ok := pathID(r, "nid")
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid id")
		return nil, false
	}
	c, err := s.Store.GetChannel(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "channel not found")
		return nil, false
	}
	if !s.authorizeChannelScope(w, r, c.ServerID) {
		return nil, false
	}
	return c, true
}

func (s *Server) handleGetChannel(w http.ResponseWriter, r *http.Request) {
	c, ok := s.lookupChannel(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.maskChannel(c))
}

func (s *Server) handleUpdateChannel(w http.ResponseWriter, r *http.Request) {
	c, ok := s.lookupChannel(w, r)
	if !ok {
		return
	}
	var patch channelPatch
	if err := decodeJSON(r, &patch); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	// Scope (serverId) and type are immutable; recreate to change them. Only the
	// fields the caller sent are applied — an omitted "enabled" must not read as
	// false and silently mute the channel.
	req := channelRequest{Config: patch.Config}
	if patch.Name != nil {
		c.Name = strings.TrimSpace(*patch.Name)
	}
	if patch.Enabled != nil {
		c.Enabled = *patch.Enabled
	}
	if patch.Events != nil {
		c.Events = cleanEvents(*patch.Events)
		if msg := checkEvents(c.Events); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
	}

	// Merge config: keep stored secrets unless a new non-empty value is supplied;
	// non-secret keys are taken from the request when provided.
	var merged map[string]string
	if req.Config != nil {
		existing, err := s.Store.ChannelConfig(c)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not read channel")
			return
		}
		secretKeys := map[string]bool{}
		for _, k := range models.SecretConfigKeys[c.Type] {
			secretKeys[k] = true
		}
		merged = map[string]string{}
		for k, v := range existing {
			merged[k] = v
		}
		for k, v := range req.Config {
			if secretKeys[k] && strings.TrimSpace(v) == "" {
				continue // blank secret => keep existing
			}
			merged[k] = v
		}
		// A stored secret belongs to the endpoint it was entered for. Kept
		// across a change of SMTP host, port or TLS mode (or of webhook URL),
		// it went to whatever server the caller named next -- the SMTP
		// password in an AUTH the API otherwise never reveals. So it is not
		// carried over: only a value sent in this same request is kept.
		for _, k := range endpointConfigKeys[c.Type] {
			if strings.TrimSpace(merged[k]) != strings.TrimSpace(existing[k]) {
				for sk := range secretKeys {
					if strings.TrimSpace(req.Config[sk]) == "" {
						delete(merged, sk)
					}
				}
				break
			}
		}
		if msg := s.validateChannelConfig(c.Type, merged); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
	}
	if err := s.Store.UpdateChannel(c, merged); err != nil {
		writeError(w, http.StatusInternalServerError, "could not update channel")
		return
	}
	s.audit(r, c.ServerID, "notification.update", c.Name)
	// Re-read so the response reflects what was actually stored. A failure here
	// means the write landed but the row can't be read back; answer with the
	// in-memory copy rather than dereferencing a nil channel.
	if updated, err := s.Store.GetChannel(c.ID); err == nil {
		c = updated
	}
	writeJSON(w, http.StatusOK, s.maskChannel(c))
}

func (s *Server) handleDeleteChannel(w http.ResponseWriter, r *http.Request) {
	c, ok := s.lookupChannel(w, r)
	if !ok {
		return
	}
	if err := s.Store.DeleteChannel(c.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "could not delete channel")
		return
	}
	s.audit(r, c.ServerID, "notification.delete", c.Name)
	w.WriteHeader(http.StatusNoContent)
}

// handleTestChannel delivers a synthetic event to a single channel so operators
// can verify configuration. It uses the live (decrypted) config, not the request.
func (s *Server) handleTestChannel(w http.ResponseWriter, r *http.Request) {
	c, ok := s.lookupChannel(w, r)
	if !ok {
		return
	}
	if s.Dispatch == nil {
		writeError(w, http.StatusServiceUnavailable, "notifications are not enabled")
		return
	}
	cfg, err := s.Store.ChannelConfig(c)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not read channel")
		return
	}
	ev := models.Event{
		Type: "test", ServerID: c.ServerID, Message: "Quetzal test notification",
		CreatedAt: time.Now(),
	}
	if err := s.Dispatch.DeliverTo(r.Context(), c, cfg, ev); err != nil {
		// Not recorded against the channel: a test is not an event it missed.
		writeError(w, http.StatusBadGateway, "delivery failed: "+err.Error())
		return
	}
	// A test that gets through proves the channel works again -- typically just
	// after its URL was fixed -- so the failure it was showing is cleared now
	// rather than at the next real event, which may be days away.
	if err := s.Store.RecordChannelResult(c.ID, time.Now(), ""); err != nil {
		log.Printf("notify: channel %d: record test delivery: %v", c.ID, err)
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- Events feed ----

func (s *Server) handleServerEvents(w http.ResponseWriter, r *http.Request) {
	srv, ok := s.requireServer(w, r, models.PermView)
	if !ok {
		return
	}
	before, limit := listWindow(r)
	es, err := s.Store.ListEventsForServer(srv.ID, before, eventPageSize(limit))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list events")
		return
	}
	writeJSON(w, http.StatusOK, es)
}

func (s *Server) handleGlobalEvents(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermNotifications) {
		return
	}
	before, limit := listWindow(r)
	es, err := s.Store.ListEvents(before, eventPageSize(limit))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list events")
		return
	}
	writeJSON(w, http.StatusOK, es)
}

// eventPageSize clamps a requested page size to something one request can hold.
func eventPageSize(limit int) int {
	switch {
	case limit <= 0:
		return 100
	case limit > 500:
		return 500
	}
	return limit
}

// checkEvents refuses a filter naming an event the panel never records: the
// channel would receive nothing, and nothing said so.
func checkEvents(events []string) string {
	for _, e := range events {
		if !models.KnownEventType(e) {
			return fmt.Sprintf("unknown event type %q: GET /api/notifications/event-types lists them", e)
		}
	}
	return ""
}

// handleEventTypes lists the event types a channel can filter on.
func (s *Server) handleEventTypes(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, models.EventTypes)
}

// cleanEvents trims and drops empty event-type filters.
func cleanEvents(in []string) []string {
	var out []string
	for _, e := range in {
		if e = strings.TrimSpace(e); e != "" {
			out = append(out, e)
		}
	}
	return out
}
