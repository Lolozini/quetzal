package notify

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// Deliveries run in lanes, side by side: one for each global channel, and one
// for the channels of each server. A lane delivers its channels' events one at a
// time and never waits for another, so a slow or silent receiver holds up its
// own lane alone, and a server has one delivery under way at a time however many
// channels it has. Whoever may set up one of a server's channels may change them
// all, so they share a lane; an owner's other servers may have other subusers,
// so they do not.
//
// The outbox still has a single cursor, which follows the slowest lane: a
// restart reads from there, and each channel skips what it is already done with
// (models.NotificationChannel.LastEventID).

// serverMaxLag is how long a server's lane may go without catching up with the
// outbox. Past it, the lane drops what it has not delivered and starts afresh
// with what comes next, and its channels say so: the cursor waits for it, and
// events are kept until the cursor has passed them. A global channel, which an
// administrator sets up, has no such limit.
const serverMaxLag = 30 * time.Minute

// lane is where the delivery to some channels has got to. Only the lanes that
// are behind the last event read have one.
type lane struct {
	pos     uint      // the last event this lane is done with
	since   time.Time // when it last was up to date
	running bool
}

// laneChannels are the channels of one lane.
type laneChannels struct {
	serverID uint // 0 for a global channel's
	channels []models.NotificationChannel
}

// pass reads the outbox and starts the lanes that have something to deliver. It
// does not wait for them: a lane still busy with an earlier pass finds what is
// new when it is done, and asks for a pass then.
func (d *Dispatcher) pass(ctx context.Context) {
	if !d.holds() {
		return
	}
	term := d.currentTerm()
	d.laneMu.Lock()
	defer d.laneMu.Unlock()
	if d.lanes == nil || d.readTerm != term {
		for _, l := range d.lanes {
			if l.running {
				return // left from an earlier term; it asks for a pass as it stops
			}
		}
		d.read, d.readTerm = d.cursor(), term
		d.lanes, d.saved = map[string]*lane{}, d.read
	}

	events, err := d.Store.EventsAfter(d.read, d.Batch)
	if err != nil {
		d.Logger.Printf("notify: load events: %v", err)
		return
	}
	now := d.clock()
	behind := false // a lane has older events to deliver, and nothing doing it
	for _, l := range d.lanes {
		behind = behind || !l.running
	}
	if len(events) == 0 && !behind && !d.flood.due(0, now) {
		return
	}
	channels, err := d.Store.EnabledChannels()
	if err != nil {
		d.Logger.Printf("notify: load channels: %v", err)
		return
	}
	d.flood.sweep(channels, now)

	from := d.read
	if len(events) > 0 {
		d.read = events[len(events)-1].ID
	}
	groups := groupLanes(channels, func(c *models.NotificationChannel) bool {
		return behind || d.flood.due(c.ID, now) || wants(c, events)
	})
	for key, l := range d.lanes {
		if groups[key] == nil && !l.running {
			delete(d.lanes, key) // its channels are gone
		}
	}
	for key, g := range groups {
		l := d.lanes[key]
		batch, pos := events, from
		if l != nil {
			if l.running {
				continue
			}
			if g.serverID != 0 && now.Sub(l.since) > serverMaxLag {
				for i := range g.channels {
					d.record(g.channels[i].ID, 0, "events were skipped: this server's notification channels answer too slowly to keep up with them")
				}
				delete(d.lanes, key)
				continue
			}
			pos = l.pos
			if batch, err = d.Store.EventsAfter(pos, d.Batch); err != nil {
				d.Logger.Printf("notify: load events: %v", err)
				continue
			}
			// What came in since the outbox was read is the next pass's.
			batch = slices.DeleteFunc(batch, func(e models.Event) bool { return e.ID > d.read })
		}
		if len(batch) > 0 {
			pos = batch[len(batch)-1].ID
		}
		if !slices.ContainsFunc(g.channels, func(c models.NotificationChannel) bool {
			return wants(&c, batch) || d.flood.due(c.ID, now)
		}) {
			if l != nil {
				d.settle(key, l, pos)
			}
			continue
		}
		if l == nil {
			l = &lane{pos: from, since: now}
			d.lanes[key] = l
		}
		l.running = true
		d.running.Add(1)
		go func() {
			defer d.running.Done()
			done := d.runLane(ctx, term, g.channels, batch)
			d.laneMu.Lock()
			defer d.laneMu.Unlock()
			l.running = false
			if d.readTerm != term || !d.holdsTerm(term) {
				d.Notify()
				return
			}
			if done {
				d.settle(key, l, pos)
				d.saveCursor()
			}
		}()
	}
	d.saveCursor()
	if len(events) >= d.Batch && len(events) > 0 {
		d.Notify() // there may be more
	}
}

// settle moves a lane to pos, and forgets it once it is up to date.
func (d *Dispatcher) settle(key string, l *lane, pos uint) {
	l.pos = pos
	if pos >= d.read {
		delete(d.lanes, key)
		return
	}
	d.Notify()
}

// saveCursor writes the cursor where the slowest lane is.
func (d *Dispatcher) saveCursor() {
	cur := d.read
	for _, l := range d.lanes {
		cur = min(cur, l.pos)
	}
	if cur == d.saved {
		return
	}
	if err := d.Store.SetSetting(CursorSetting, strconv.FormatUint(uint64(cur), 10)); err != nil {
		d.Logger.Printf("notify: save the cursor: %v", err)
		return
	}
	d.saved = cur
}

// wants reports whether c is to be sent any of events.
func wants(c *models.NotificationChannel, events []models.Event) bool {
	return slices.ContainsFunc(events, func(e models.Event) bool {
		return e.ID > c.LastEventID && c.Matches(e.Type, e.ServerID)
	})
}

// groupLanes sorts into lanes the channels that keep says have something to do.
func groupLanes(channels []models.NotificationChannel, keep func(*models.NotificationChannel) bool) map[string]*laneChannels {
	out := map[string]*laneChannels{}
	for i := range channels {
		c := &channels[i]
		if !keep(c) {
			continue
		}
		key := "channel:" + strconv.FormatUint(uint64(c.ID), 10)
		if c.ServerID != 0 {
			key = "server:" + strconv.FormatUint(uint64(c.ServerID), 10)
		}
		if out[key] == nil {
			out[key] = &laneChannels{serverID: c.ServerID}
		}
		out[key].channels = append(out[key].channels, *c)
	}
	return out
}

// runLane delivers events to the channels of one lane, one channel after the
// other. It reports false when it stopped before the end, because the lease went
// to another replica or the dispatcher is stopping.
func (d *Dispatcher) runLane(ctx context.Context, term uint64, channels []models.NotificationChannel, events []models.Event) bool {
	// The channels that were failing last: the others do not wait for them.
	slices.SortStableFunc(channels, func(a, b models.NotificationChannel) int { return a.FailureStreak - b.FailureStreak })
	servers := map[uint][2]string{} // name and slug, looked up once for all channels
	for i := range channels {
		if !d.serve(ctx, term, &channels[i], events, servers) {
			return false
		}
	}
	return true
}

// serve delivers to one channel the events it is to be sent, then its summary if
// one is due. It reports false when it stopped before the end, as runLane does.
func (d *Dispatcher) serve(ctx context.Context, term uint64, c *models.NotificationChannel, events []models.Event, servers map[uint][2]string) bool {
	if !wants(c, events) && !d.flood.due(c.ID, d.clock()) {
		return true
	}
	if ctx.Err() != nil || !d.holdsTerm(term) {
		return false
	}
	var cfg map[string]string
	refused := "could not read the channel's settings"
	fresh, err := d.Store.GetChannel(c.ID)
	if err == nil {
		if !fresh.Enabled {
			return true
		}
		var vouched bool
		if vouched, err = d.Store.ChannelStillVouchedFor(fresh); err == nil && !vouched {
			refused = "not sent: the account that set this channel up may no longer change this server's settings; check where it sends, and save it again to keep it"
			err = errors.New("set up by an account that lost the server's settings")
		}
		if err == nil {
			cfg, err = d.Store.ChannelConfig(fresh)
		}
	}
	if err != nil {
		// Deleted since the pass began, not readable, or not to be served;
		// recording says nothing in the first case.
		d.Logger.Printf("notify: channel %d config: %v", c.ID, err)
		for _, e := range events {
			if e.ID > c.LastEventID && c.Matches(e.Type, e.ServerID) {
				d.record(c.ID, e.ID, refused)
			}
		}
		return true
	}
	c = fresh

	// A channel that exhausts its attempts is not tried again in this pass: its
	// remaining events are recorded as missed straight away. Without that, one
	// that hangs until the timeout would cost each event its full retry sequence.
	// A refusal of what one event says is not the channel failing.
	tripped := ""
	for _, e := range events {
		if e.ID <= c.LastEventID || !c.Matches(e.Type, e.ServerID) {
			continue
		}
		// A lane can outlast the lease (slow endpoints, retries): renew it before
		// each event, and stop if another replica has taken it, which then
		// resumes from the cursor.
		if ctx.Err() != nil || !d.holdsTerm(term) {
			return false
		}
		if tripped != "" {
			d.record(c.ID, e.ID, "not attempted, the channel was failing: "+tripped)
			continue
		}
		var owner uint
		if floodLimited(c.Type) {
			// Recorded with the event; looked up for one recorded before that.
			if owner = e.OwnerID; owner == 0 {
				owner = d.serverOwner(e.ServerID)
			}
		}
		if !d.flood.admit(c, e, owner, d.clock()) {
			continue // counted for the channel's next summary
		}
		id, ok := servers[e.ServerID]
		if !ok {
			id[0], id[1] = d.serverIdentity(e.ServerID)
			servers[e.ServerID] = id
		}
		if err := d.deliverWithRetry(ctx, term, c, cfg, e, id[0], id[1]); err != nil {
			if errors.Is(err, errLeaseLost) || ctx.Err() != nil {
				// Not the channel's failure, and the event is left ahead of the
				// cursor: whoever reads it next delivers it.
				return false
			}
			msg := d.describe(c, err)
			if !refusesOneEvent(err) {
				tripped = msg
			}
			d.record(c.ID, e.ID, msg)
			continue
		}
		d.record(c.ID, e.ID, "")
	}
	return d.sendHeld(ctx, term, c, cfg)
}
