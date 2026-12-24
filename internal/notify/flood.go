package notify

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// A person reads an email or Discord channel, and anyone allowed a server
// decides how many events it makes: each power action, file write, schedule
// or backup they start is one, and the controller adds its own (the server
// came up, went down). Sent one by one, a tenant repeating an action on their
// own server filled an administrator's mailbox without end, through the
// panel's mail server and under the operator's name, and held every other
// channel up behind the deliveries.
//
// So a channel takes at most floodPerSource events an hour from each source:
//
//   - a server's events, whoever caused them, count against the server's
//     owner, recorded on the event (models.Event.OwnerID): recreating or
//     deleting servers, or acting through accounts invited to them, does not
//     renew it;
//   - the failures the controller sees on an owner's servers (a crash, a
//     failed backup) count against that owner apart, so nobody's actions hold
//     them back and more servers do not add up;
//   - a panel-wide event counts against the account that caused it.
//
// Those of the last kind -- and the rare server event whose owner is not
// known, an event recorded before owners were -- also count against a bound
// the whole channel shares, floodPerChannel, so that accounts cannot add up
// past it; it holds back no owner's events.
//
// What goes past is not lost: the channel gets a summary that counts it by
// server and type, at most every floodSummaryEvery, and every event stays in
// the panel's activity log. The controller's panel-wide events are not
// limited. Webhooks are read by programs, which may need each event, and are
// not limited either.
const (
	floodPerSource    = 20
	floodPerChannel   = 100
	floodWindow       = time.Hour
	floodSummaryEvery = 15 * time.Minute
	// floodSummaryLines bounds the summary's list; the rest is counted in one line.
	floodSummaryLines = 20
)

// heldSummaryType is the type of the summary a channel receives for the events
// it was not sent one by one. It is sent to the channel directly and never
// recorded, so no filter names it and EventTypes does not list it.
const heldSummaryType = "notification.held"

// floodLimited reports whether a channel of type t is bounded: the ones people read.
func floodLimited(t models.ChannelType) bool {
	return t == models.ChannelEmail || t == models.ChannelDiscord
}

// bucket refills capacity tokens over floodWindow, continuously.
type bucket struct {
	tokens float64
	at     time.Time
}

func (b *bucket) level(capacity int, now time.Time) float64 {
	if b.at.IsZero() {
		return float64(capacity)
	}
	t := b.tokens + now.Sub(b.at).Seconds()*float64(capacity)/floodWindow.Seconds()
	if t > float64(capacity) {
		t = float64(capacity)
	}
	return t
}

func (b *bucket) take(capacity int, now time.Time) {
	b.tokens = b.level(capacity, now) - 1
	b.at = now
}

type floodKey struct {
	channel uint
	source  string
}

type heldKey struct {
	server uint
	typ    string
}

// held is what a channel was not sent since its last summary.
type held struct {
	since  time.Time
	counts map[heldKey]int
	total  int
}

// floodGuard holds the dispatcher's buckets and held counts. They live in
// memory: a restart, or the lease moving to another replica, starts them
// afresh, which an account cannot cause.
type floodGuard struct {
	mu       sync.Mutex
	sources  map[floodKey]*bucket
	channels map[uint]*bucket
	held     map[uint]*held
}

func newFloodGuard() *floodGuard {
	return &floodGuard{sources: map[floodKey]*bucket{}, channels: map[uint]*bucket{}, held: map[uint]*held{}}
}

// floodFailures are the controller's events about something gone wrong on a
// server: they count against the server alone.
var floodFailures = map[string]bool{
	models.EventServerCrashed:        true,
	models.EventServerOOMKilled:      true,
	models.EventServerInstallFailed:  true,
	models.EventBackupFailed:         true,
	models.EventRestoreFailed:        true,
	models.EventDatabaseImportFailed: true,
}

// floodSource names what an event counts against, owner being its server's
// owner (0 when unknown), and whether it also counts against the bound the
// channel shares. An empty source is not limited.
func floodSource(e models.Event, owner uint) (source string, shared bool) {
	id := func(n uint) string { return strconv.FormatUint(uint64(n), 10) }
	failure := e.ServerID != 0 && e.UserID == 0 && floodFailures[e.Type]
	switch {
	case failure && owner != 0:
		return "failures:" + id(owner), false
	case e.ServerID != 0 && owner != 0:
		return "owner:" + id(owner), false
	case failure:
		return "failures-of-server:" + id(e.ServerID), true
	case e.UserID != 0:
		return "user:" + id(e.UserID), true
	case e.ServerID != 0:
		return "server:" + id(e.ServerID), true
	}
	return "", false
}

// admit reports whether channel c may be sent e now, and counts e for the
// channel's next summary when it may not. owner is the owner of e's server.
func (g *floodGuard) admit(c *models.NotificationChannel, e models.Event, owner uint, now time.Time) bool {
	if g == nil || !floodLimited(c.Type) {
		return true
	}
	src, shared := floodSource(e, owner)
	if src == "" {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	k := floodKey{c.ID, src}
	sb := g.sources[k]
	if sb == nil {
		sb = &bucket{}
		g.sources[k] = sb
	}
	var cb *bucket
	if shared {
		if cb = g.channels[c.ID]; cb == nil {
			cb = &bucket{}
			g.channels[c.ID] = cb
		}
	}
	if sb.level(floodPerSource, now) >= 1 && (cb == nil || cb.level(floodPerChannel, now) >= 1) {
		sb.take(floodPerSource, now)
		if cb != nil {
			cb.take(floodPerChannel, now)
		}
		return true
	}
	h := g.held[c.ID]
	if h == nil {
		h = &held{since: now, counts: map[heldKey]int{}}
		g.held[c.ID] = h
	}
	h.counts[heldKey{e.ServerID, e.Type}]++
	h.total++
	return false
}

// sweep forgets what is held for channels no longer enabled, and the buckets
// that have refilled: those say nothing a fresh one would not.
func (g *floodGuard) sweep(channels []models.NotificationChannel, now time.Time) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	enabled := map[uint]bool{}
	for _, c := range channels {
		enabled[c.ID] = true
	}
	for id := range g.held {
		if !enabled[id] {
			delete(g.held, id)
		}
	}
	for k, b := range g.sources {
		if b.level(floodPerSource, now) >= floodPerSource {
			delete(g.sources, k)
		}
	}
	for id, b := range g.channels {
		if b.level(floodPerChannel, now) >= floodPerChannel {
			delete(g.channels, id)
		}
	}
}

// due reports whether a channel's summary is due, any channel's for id 0.
func (g *floodGuard) due(id uint, now time.Time) bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for held, h := range g.held {
		if (id == 0 || id == held) && now.Sub(h.since) >= floodSummaryEvery {
			return true
		}
	}
	return false
}

// take hands over the held counts of a channel whose summary is due, nil when
// it is not. The caller sends the summary and, when that fails, hands the
// counts back with restore.
func (g *floodGuard) take(id uint, now time.Time) *held {
	if !g.due(id, now) {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	h := g.held[id]
	delete(g.held, id)
	return h
}

// restore puts back the counts of a summary that could not be sent, to be
// tried again a floodSummaryEvery later, with what was held since.
func (g *floodGuard) restore(id uint, h *held, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if cur := g.held[id]; cur != nil {
		for k, n := range cur.counts {
			h.counts[k] += n
		}
		h.total += cur.total
	}
	h.since = now
	g.held[id] = h
}

// summary renders a channel's held counts as one event.
func (d *Dispatcher) summary(h *held, now time.Time) models.Event {
	type line struct {
		label string
		typ   string
		n     int
	}
	labels := map[uint]string{}
	lines := make([]line, 0, len(h.counts))
	for k, n := range h.counts {
		label, ok := labels[k.server]
		if !ok {
			name, slug := d.serverIdentity(k.server)
			label = serverLabel(name, slug)
			if label == "" && k.server != 0 {
				label = "server " + strconv.FormatUint(uint64(k.server), 10)
			}
			labels[k.server] = label
		}
		lines = append(lines, line{label, k.typ, n})
	}
	sort.Slice(lines, func(i, j int) bool {
		if lines[i].n != lines[j].n {
			return lines[i].n > lines[j].n
		}
		if lines[i].label != lines[j].label {
			return lines[i].label < lines[j].label
		}
		return lines[i].typ < lines[j].typ
	})
	var b strings.Builder
	fmt.Fprintf(&b, "%d events since %s were not sent one by one: this channel takes at most %d an hour of one owner's servers, of the failures on them and of one account's panel-wide events, and %d panel-wide events in all. The panel's activity log has each of them.\n",
		h.total, h.since.UTC().Format(time.RFC3339), floodPerSource, floodPerChannel)
	rest := 0
	for i, l := range lines {
		if i >= floodSummaryLines {
			rest += l.n
			continue
		}
		where := ""
		if l.label != "" {
			where = " on " + l.label
		}
		fmt.Fprintf(&b, "\n- %s%s: %d", l.typ, where, l.n)
	}
	if rest > 0 {
		fmt.Fprintf(&b, "\n- %d more, of %d other kinds", rest, len(lines)-floodSummaryLines)
	}
	return models.Event{CreatedAt: now, Type: heldSummaryType, Message: b.String()}
}

// sendHeld delivers a channel's summary if it is due. It reports false when the
// lease went to another replica or the dispatcher is stopping.
func (d *Dispatcher) sendHeld(ctx context.Context, term uint64, c *models.NotificationChannel, cfg map[string]string) bool {
	now := d.clock()
	h := d.flood.take(c.ID, now)
	if h == nil {
		return true
	}
	err := d.deliverWithRetry(ctx, term, c, cfg, d.summary(h, now), "", "")
	if err == nil {
		d.record(c.ID, 0, "")
		return true
	}
	d.flood.restore(c.ID, h, now)
	if errors.Is(err, errLeaseLost) || ctx.Err() != nil {
		return false
	}
	d.record(c.ID, 0, d.describe(c, err))
	return true
}
