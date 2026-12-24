package api

import (
	"cmp"
	"errors"
	"log"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/notify"
	"github.com/lolozini/quetzal/internal/store"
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
// admin-only; server-scoped ones require PermSettings on that server. A server
// the caller may not see is answered like one that does not exist, with notFound.
func (s *Server) authorizeChannelScope(w http.ResponseWriter, r *http.Request, serverID uint, notFound func()) bool {
	if serverID == 0 {
		return s.requireAdminPerm(w, r, models.AdminPermNotifications)
	}
	u := userFrom(r.Context())
	srv, err := s.Store.GetServer(serverID)
	switch {
	case err != nil:
		notFound()
	case s.can(u, srv, models.PermSettings):
		return !refuseSuspended(w, u, srv)
	case s.can(u, srv, models.PermView):
		writeCode(w, http.StatusForbidden, "permission_denied", "insufficient permissions")
	default:
		notFound()
	}
	return false
}

func validChannelType(t models.ChannelType) bool {
	switch t {
	case models.ChannelDiscord, models.ChannelWebhook, models.ChannelEmail:
		return true
	}
	return false
}

// checkChannelName checks a channel's name as sent: one line, of a length a
// table and a mail can show.
func checkChannelName(name string) error {
	if utf8.RuneCountInString(name) > models.MaxChannelNameLength {
		return apierr.Newf("name_too_long", apierr.Params{"max": models.MaxChannelNameLength}, "name is longer than %d characters", models.MaxChannelNameLength)
	}
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return apierr.New("name_multiline", "name must be a single line of text")
	}
	return nil
}

// checkChannelSettings refuses, among the settings sent, one the channel's type
// does not have, and one too long to be what it is named. One sent as it is
// stored may be from before the limit: the panel sends back every setting it
// shows, and the channel must still be saved, if only to disable it.
func checkChannelSettings(t models.ChannelType, cfg, stored map[string]string) error {
	for _, k := range slices.Sorted(maps.Keys(cfg)) {
		if !slices.Contains(models.ChannelConfigKeys[t], k) {
			if len(k) > 40 {
				k = k[:40] + "…"
			}
			return apierr.Newf("channel_setting_unknown", apierr.Params{"setting": k, "type": t},
				"%q is not a setting of a channel of type %s: those are %s", k, t, strings.Join(models.ChannelConfigKeys[t], ", "))
		}
		if kept, ok := stored[k]; ok && kept == cfg[k] {
			continue
		}
		if len(cfg[k]) > models.MaxChannelSettingLength {
			return apierr.Newf("channel_setting_too_long", apierr.Params{"setting": k, "max": models.MaxChannelSettingLength},
				"%s is longer than %d characters", k, models.MaxChannelSettingLength)
		}
	}
	return nil
}

// validateChannelConfig checks a channel's settings: the keys its type needs,
// and, for an email channel on the panel's SMTP server, who it may write to and
// as whom. serverID is the channel's scope (0 = global), prev its stored
// settings (nil at creation). Nil when they are fine.
//
// Mail through the panel's server leaves from the operator's domain, signed as
// theirs. So a server's channel, which the server's owner or a subuser allowed
// its settings sets up, writes only to the server's owner and subusers, from
// the panel's own address; and only a superadministrator picks another sender
// for a global channel. With an SMTP server of its own, a channel is free of
// both: it sends as whoever that server lets it.
func (s *Server) validateChannelConfig(u *models.User, serverID uint, t models.ChannelType, cfg, prev map[string]string) *httpErr {
	bad := func(err error) *httpErr { return &httpErr{http.StatusBadRequest, err} }
	switch t {
	case models.ChannelDiscord, models.ChannelWebhook:
		raw := strings.TrimSpace(cfg["url"])
		if raw == "" {
			return bad(apierr.New("url_required", "url is required"))
		}
		// gopher:// and file:// were taken here, and refused only when the
		// first event was sent.
		if u, err := url.Parse(raw); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return bad(apierr.New("channel_url_invalid", "url must be an http:// or https:// address"))
		}
	case models.ChannelEmail:
		if strings.TrimSpace(cfg["to"]) == "" {
			return bad(apierr.New("recipient_required", "to is required"))
		}
		from := strings.TrimSpace(cfg["from"])
		if strings.TrimSpace(cfg["host"]) != "" {
			if from == "" {
				return bad(apierr.New("channel_sender_required", "from is required with a host of the channel's own"))
			}
		} else {
			// A channel may send through the panel's own SMTP server, the one
			// its password resets go through: it needed one typed in again.
			if panel, _ := s.Store.GetSMTPConfig(); strings.TrimSpace(panel["host"]) == "" {
				return bad(apierr.New("channel_smtp_required", "host and from are required: the panel's email settings have no SMTP server for this channel to use"))
			}
			// A sender is new unless it is the one this channel already sent
			// as through the panel's server: one kept while the channel moves
			// onto it, off a server of its own, is new there too.
			newFrom := from != "" && (strings.TrimSpace(prev["host"]) != "" || from != strings.TrimSpace(prev["from"]))
			if serverID != 0 {
				if newFrom {
					return bad(apierr.New("channel_sender_fixed", "through the panel's mail server, a server's channel sends from the panel's address: leave from empty, or give the channel an SMTP server of its own"))
				}
				if err := s.checkMemberRecipients(serverID, cfg["to"]); err != nil {
					return bad(err)
				}
			} else if newFrom && (u == nil || !u.IsAdmin) {
				return &httpErr{http.StatusForbidden, apierr.New("channel_sender_superadmin_only", "only a superadministrator can choose the sender of mail sent through the panel's mail server")}
			}
		}
		if from != "" {
			if _, err := notify.ParseFrom(from); err != nil {
				return bad(apierr.Detail("sender_invalid", "", err))
			}
		}
	}
	return nil
}

// checkMemberRecipients says which address of to is not the server's owner's
// or a subuser's, if one is not.
func (s *Server) checkMemberRecipients(serverID uint, to string) error {
	members, err := s.Store.ServerMemberEmails(serverID)
	if err != nil {
		return errors.New("could not read the server's members")
	}
	for _, addr := range notify.Recipients(to) {
		if !slices.Contains(members, strings.ToLower(addr)) {
			return apierr.Newf("channel_recipient_not_member", apierr.Params{"address": addr},
				"through the panel's mail server, a server's channel writes only to the addresses of the server's owner and subusers, and %s is not one: give the channel an SMTP server of its own to write to it", addr)
		}
	}
	return nil
}

// admitRecipients counts the addresses new to a server's channel on the panel's
// mail server, and answers 429 past the limit. Whether one is refused says
// whether a member of the server has it, and who may set up a channel need not
// know the members' addresses: counted, they cannot be tried one after another.
// The caller's own is not, nor those the channel already has, and an
// administrator of the accounts sees them all anyway.
func (s *Server) admitRecipients(w http.ResponseWriter, u *models.User, serverID uint, t models.ChannelType, cfg, prev map[string]string) bool {
	if !panelRelayServerChannel(serverID, t, cfg) || u.HasAdminPerm(models.AdminPermUsers) {
		return true
	}
	known := []string{strings.ToLower(u.Email)}
	if prev != nil && panelRelayServerChannel(serverID, t, prev) {
		known = append(known, notify.Recipients(strings.ToLower(prev["to"]))...)
	}
	key := strconv.FormatUint(uint64(u.ID), 10)
	for _, addr := range notify.Recipients(strings.ToLower(cfg["to"])) {
		if slices.Contains(known, addr) {
			continue
		}
		known = append(known, addr)
		if !s.ChannelRecipientLimiter.Allow(key) {
			tooManyRequests(w, s.ChannelRecipientLimiter.RetryAfter(key))
			return false
		}
	}
	return true
}

// panelRelayServerChannel says whether a channel is a server's, sending
// through the panel's SMTP server, which then ignores any "from" it holds.
func panelRelayServerChannel(serverID uint, t models.ChannelType, cfg map[string]string) bool {
	return serverID != 0 && t == models.ChannelEmail && strings.TrimSpace(cfg["host"]) == ""
}

func (s *Server) handleCreateChannel(w http.ResponseWriter, r *http.Request) {
	var req channelRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	if !validChannelType(req.Type) {
		writeCode(w, http.StatusBadRequest, "channel_type_unknown", "unknown channel type")
		return
	}
	if !s.authorizeChannelScope(w, r, req.ServerID, func() {
		writeCode(w, http.StatusNotFound, "server_not_found", "server not found")
	}) {
		return
	}
	if err := cmp.Or(checkChannelName(strings.TrimSpace(req.Name)), checkChannelSettings(req.Type, req.Config, nil)); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if req.Config == nil {
		req.Config = map[string]string{}
	}
	if !s.admitRecipients(w, userFrom(r.Context()), req.ServerID, req.Type, req.Config, nil) {
		return
	}
	if bad := s.validateChannelConfig(userFrom(r.Context()), req.ServerID, req.Type, req.Config, nil); bad != nil {
		writeErr(w, bad.code, bad.err)
		return
	}
	if err := checkEvents(cleanEvents(req.Events)); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	c := &models.NotificationChannel{
		Name: strings.TrimSpace(req.Name), Type: req.Type, Enabled: req.Enabled,
		ServerID: req.ServerID, Events: cleanEvents(req.Events),
		SetByID: userFrom(r.Context()).ID,
	}
	if err := s.Store.CreateChannel(c, req.Config); err != nil {
		if errors.Is(err, store.ErrTooManyChannels) {
			max := store.ChannelLimit(req.ServerID)
			msg := "this server already has %d notification channels, the most it can have; delete one first"
			if req.ServerID == 0 {
				msg = "there are already %d global notification channels, the most there can be; delete one first"
			}
			writeErr(w, http.StatusConflict, apierr.Newf("channel_limit_reached", apierr.Params{"max": max}, msg, max))
			return
		}
		writeError(w, http.StatusInternalServerError, "could not create channel")
		return
	}
	s.audit(r, req.ServerID, "notification.create", c.Name+" ("+string(c.Type)+")")
	writeJSON(w, http.StatusCreated, s.maskChannel(c))
}

// handleListChannels lists the global channels. The servers' own come with them
// for an administrator of the servers, who may read each one by its id; managing
// the global channels does not give that.
func (s *Server) handleListChannels(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermNotifications) {
		return
	}
	cs, err := s.Store.ListChannels()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list channels")
		return
	}
	servers := userFrom(r.Context()).HasAdminPerm(models.AdminPermServers)
	out := make([]channelDTO, 0, len(cs))
	for i := range cs {
		if cs[i].ServerID != 0 && !servers {
			continue
		}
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
		writeCode(w, http.StatusBadRequest, "invalid_id", "invalid id")
		return nil, false
	}
	notFound := func() { writeCode(w, http.StatusNotFound, "channel_not_found", "channel not found") }
	c, err := s.Store.GetChannel(id)
	// An account that administers nothing learns nothing of global channels.
	if err != nil || (c.ServerID == 0 && !userFrom(r.Context()).IsAnyAdmin()) {
		notFound()
		return nil, false
	}
	if !s.authorizeChannelScope(w, r, c.ServerID, notFound) {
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
	// The body first: the channel, and the caller's rights on it, are as they are
	// once it is all there.
	var patch channelPatch
	if err := decodeJSON(r, &patch); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	c, ok := s.lookupChannel(w, r)
	if !ok {
		return
	}
	// Scope (serverId) and type are immutable; recreate to change them. Only the
	// fields the caller sent are applied — an omitted "enabled" must not read as
	// false and silently mute the channel.
	req := channelRequest{Config: patch.Config}
	if patch.Name != nil {
		// One kept as it is may be from before the check.
		if name := strings.TrimSpace(*patch.Name); name != c.Name {
			if err := checkChannelName(name); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			c.Name = name
		}
	}
	if patch.Enabled != nil {
		c.Enabled = *patch.Enabled
	}
	if patch.Events != nil {
		c.Events = cleanEvents(*patch.Events)
		if err := checkEvents(c.Events); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}

	// Merge config: keep stored secrets unless a new non-empty value is supplied;
	// non-secret keys are taken from the request when provided.
	var merged map[string]string
	moved := false // the channel sends elsewhere
	if req.Config != nil {
		existing, err := s.Store.ChannelConfig(c)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not read channel")
			return
		}
		if err := checkChannelSettings(c.Type, req.Config, existing); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		secretKeys := map[string]bool{}
		for _, k := range models.SecretConfigKeys[c.Type] {
			secretKeys[k] = true
		}
		merged = map[string]string{}
		for k, v := range existing {
			// One the type does not have was accepted once, and never used.
			if slices.Contains(models.ChannelConfigKeys[c.Type], k) {
				merged[k] = v
			}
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
		if !s.admitRecipients(w, userFrom(r.Context()), c.ServerID, c.Type, merged, existing) {
			return
		}
		if bad := s.validateChannelConfig(userFrom(r.Context()), c.ServerID, c.Type, merged, existing); bad != nil {
			writeErr(w, bad.code, bad.err)
			return
		}
		if panelRelayServerChannel(c.ServerID, c.Type, merged) {
			delete(merged, "from") // set before the rule above, and unused since
		}
		for _, k := range models.ChannelDestinationKeys[c.Type] {
			moved = moved || strings.TrimSpace(merged[k]) != strings.TrimSpace(existing[k])
		}
		if maps.Equal(merged, existing) {
			merged = nil // nothing to write over what another request may be saving
		}
	}
	// Whoever changes where the channel sends answers for it, not who saves it as
	// it is: the address may be masked. So does whoever saves as enabled one that
	// nobody answers for any longer, which is how it is taken over.
	vouched, err := s.Store.ChannelStillVouchedFor(c)
	c.SetByID = 0 // left as it is
	if moved || (err == nil && !vouched && patch.Enabled != nil && *patch.Enabled) {
		c.SetByID = userFrom(r.Context()).ID
	}
	if err := s.Store.UpdateChannel(c, merged); err != nil {
		if errors.Is(err, store.ErrChannelChanged) {
			writeCode(w, http.StatusConflict, "channel_changed", "the channel was changed meanwhile: look at it again before saving")
			return
		}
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
	// Each press is a delivery the panel makes: through its own SMTP server,
	// mail from the operator's domain. It was free to repeat without end.
	key := strconv.FormatUint(uint64(userFrom(r.Context()).ID), 10)
	if !s.ChannelTestLimiter.Allow(key) {
		tooManyRequests(w, s.ChannelTestLimiter.RetryAfter(key))
		return
	}
	if s.Dispatch == nil {
		writeCode(w, http.StatusServiceUnavailable, "notifications_disabled", "notifications are not enabled")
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
		writeErr(w, http.StatusBadGateway, apierr.Detail("notification_delivery_failed", "delivery failed", err))
		return
	}
	// A test that gets through proves the channel works again -- typically just
	// after its URL was fixed -- so the failure it was showing is cleared now
	// rather than at the next real event, which may be days away.
	if err := s.Store.RecordChannelResult(c.ID, 0, time.Now(), ""); err != nil {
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
	for i := range es {
		es[i].Message, es[i].Notes = maskInvited(es[i].Type, es[i].Message), maskInvitedNotes(es[i].Type, es[i].Notes)
	}
	writeJSON(w, http.StatusOK, es)
}

// handleGlobalEvents is the feed the global channels deliver from. It holds what
// the activity log does, so it takes that permission too.
func (s *Server) handleGlobalEvents(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdminPerm(w, r, models.AdminPermNotifications) || !s.requireAdminPerm(w, r, models.AdminPermAudit) {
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
func checkEvents(events []string) error {
	for _, e := range events {
		if !models.KnownEventType(e) {
			return apierr.Newf("event_type_unknown", apierr.Params{"type": e}, "unknown event type %q: GET /api/notifications/event-types lists them", e)
		}
	}
	return nil
}

// handleEventTypes lists the event types a channel can filter on.
func (s *Server) handleEventTypes(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, models.EventTypes)
}

// cleanEvents trims event-type filters, and drops the empty and the repeated.
func cleanEvents(in []string) []string {
	var out []string
	for _, e := range in {
		if e = strings.TrimSpace(e); e != "" && !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	return out
}
