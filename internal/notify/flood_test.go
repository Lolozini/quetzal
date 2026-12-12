package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// discordSink counts the embeds a Discord channel receives and keeps their text.
type discordSink struct {
	mu    sync.Mutex
	texts []string
	fail  bool
}

func (s *discordSink) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var p struct {
			Embeds []struct {
				Title       string `json:"title"`
				Description string `json:"description"`
			} `json:"embeds"`
		}
		_ = json.Unmarshal(b, &p)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.fail {
			w.WriteHeader(400)
			return
		}
		for _, e := range p.Embeds {
			s.texts = append(s.texts, e.Title+"\n"+e.Description)
		}
		w.WriteHeader(204)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (s *discordSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.texts)
}

func (s *discordSink) last() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.texts) == 0 {
		return ""
	}
	return s.texts[len(s.texts)-1]
}

// floodRig is a dispatcher on a clock the test moves, and one channel.
type floodRig struct {
	st   *fakeStore
	d    *Dispatcher
	now  time.Time
	next uint
}

func newFloodRig(t *testing.T, c models.NotificationChannel, url string) *floodRig {
	c.Enabled = true
	c.ConfigEnc = url
	r := &floodRig{
		st: &fakeStore{
			channels: []models.NotificationChannel{c},
			settings: map[string]string{CursorSetting: "0"},
			servers:  map[uint][2]string{7: {"", "tenant-srv"}, 8: {"", "other-srv"}, 9: {"", "tenant-new"}},
			// Account 5 owns servers 7 and 9, account 9 owns server 8.
			owners: map[uint]uint{7: 5, 8: 9, 9: 5},
		},
		now: time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC),
	}
	r.d = New(r.st)
	r.d.Client = http.DefaultClient // the sink is on loopback
	r.d.now = func() time.Time { return r.now }
	r.d.sleep = func(context.Context, time.Duration) error { return nil }
	return r
}

// emit queues n events and delivers them.
func (r *floodRig) emit(n int, e models.Event) {
	for i := 0; i < n; i++ {
		r.next++
		e.ID = r.next
		r.st.events = append(r.st.events, e)
	}
	r.d.drain(context.Background())
}

// A tenant repeating an action on their own server sent an administrator's
// channel one message each, without end: through the panel's mail server, under
// the operator's name. One account's events now reach a channel people read 20
// times an hour; the rest is counted in a summary a quarter of an hour on.
func TestOneAccountCannotFloodAChannelPeopleRead(t *testing.T) {
	sink := &discordSink{}
	srv := sink.serve(t)
	r := newFloodRig(t, models.NotificationChannel{ID: 1, Type: models.ChannelDiscord}, srv.URL)

	power := models.Event{Type: "server.power", ServerID: 7, UserID: 5, Username: "tenant", Message: "tenant-srv: restart"}
	r.emit(500, power)
	if got := sink.count(); got != floodPerSource {
		t.Fatalf("500 power actions by one account reached the channel %d times, want %d", got, floodPerSource)
	}
	if cur := r.st.settings[CursorSetting]; cur != "500" {
		t.Errorf("cursor = %s, want 500: held events are past, not pending", cur)
	}

	// Not yet a quarter of an hour: no summary.
	r.now = r.now.Add(floodSummaryEvery - time.Second)
	r.d.drain(context.Background())
	if got := sink.count(); got != floodPerSource {
		t.Fatalf("a summary came after %s, want one after %s", floodSummaryEvery-time.Second, floodSummaryEvery)
	}

	r.now = r.now.Add(time.Second)
	r.d.drain(context.Background())
	if got := sink.count(); got != floodPerSource+1 {
		t.Fatalf("no summary after %s: %d deliveries", floodSummaryEvery, got)
	}
	sum := sink.last()
	for _, want := range []string{"Notifications held back", "480 events", "server.power on tenant-srv: 480"} {
		if !strings.Contains(sum, want) {
			t.Errorf("summary lacks %q:\n%s", want, sum)
		}
	}

	// One summary for what was held: the next pass sends nothing more.
	r.now = r.now.Add(floodSummaryEvery)
	r.d.drain(context.Background())
	if got := sink.count(); got != floodPerSource+1 {
		t.Errorf("%d deliveries after the summary, want none", got-floodPerSource-1)
	}

	// The account's allowance refills over the hour: 15 minutes past the
	// summary, half an hour after the flood, it has 10 again.
	r.emit(30, power)
	if got := sink.count() - floodPerSource - 1; got != floodPerSource/2 {
		t.Errorf("half an hour on, %d of 30 events reached the channel, want %d", got, floodPerSource/2)
	}
}

// The limit is the flooder's, not the channel's: another owner's server, and
// the controller's report of a failure on the flooded server itself, still
// arrive. A subuser's actions count against the server's owner, and so do the
// controller's routine events, which a power loop would otherwise multiply.
func TestAFlooderDoesNotHoldBackOthers(t *testing.T) {
	sink := &discordSink{}
	srv := sink.serve(t)
	r := newFloodRig(t, models.NotificationChannel{ID: 1, Type: models.ChannelDiscord}, srv.URL)

	r.emit(200, models.Event{Type: "files.write", ServerID: 7, UserID: 6, Message: "tenant-srv: x"})
	if got := sink.count(); got != floodPerSource {
		t.Fatalf("a subuser's 200 file writes reached the channel %d times, want %d", got, floodPerSource)
	}
	r.emit(1, models.Event{Type: "server.power", ServerID: 8, UserID: 9, Message: "other-srv: stop"})
	r.emit(1, models.Event{Type: models.EventServerCrashed, ServerID: 7, Message: "tenant-srv: crashed"})
	if got := sink.count(); got != floodPerSource+2 {
		t.Fatalf("%d deliveries, want the flooder's %d, another owner's event and the flooded server's crash", got, floodPerSource)
	}
	if !strings.Contains(sink.last(), "Server crashed") {
		t.Errorf("last delivery %q, want the crash", sink.last())
	}
	r.emit(100, models.Event{Type: models.EventServerRunning, ServerID: 7, Message: "tenant-srv: up"})
	if got := sink.count(); got != floodPerSource+2 {
		t.Errorf("%d of the controller's 100 routine events on the flooded server arrived, want none past the owner's allowance", got-floodPerSource-2)
	}
}

// Accounts a tenant invites to their server, and servers they create anew,
// count against them as the owner: they do not add up.
func TestInvitedAccountsAndNewServersDoNotAddUp(t *testing.T) {
	sink := &discordSink{}
	srv := sink.serve(t)
	r := newFloodRig(t, models.NotificationChannel{ID: 1, Type: models.ChannelDiscord}, srv.URL)
	for u := uint(10); u < 20; u++ {
		r.emit(floodPerSource, models.Event{Type: "server.power", ServerID: 7, UserID: u, Message: "tenant-srv: restart"})
	}
	r.emit(floodPerSource, models.Event{Type: "server.create", ServerID: 9, UserID: 5, Message: "tenant-new"})
	if got := sink.count(); got != floodPerSource {
		t.Errorf("10 accounts on one owner's server and a new server of theirs reached the channel %d times, want %d", got, floodPerSource)
	}
}

// Panel-wide events count against the account that caused them, and all
// accounts' together against the channel's own bound, which holds back no
// server's events.
func TestPanelWideEventsAreBoundedInAll(t *testing.T) {
	sink := &discordSink{}
	srv := sink.serve(t)
	r := newFloodRig(t, models.NotificationChannel{ID: 1, Type: models.ChannelDiscord}, srv.URL)
	for u := uint(10); u < 20; u++ {
		r.emit(floodPerSource, models.Event{Type: "apikey.create", UserID: u, Message: "k"})
	}
	if got := sink.count(); got != floodPerChannel {
		t.Fatalf("10 accounts' 200 panel-wide events reached the channel %d times, want %d", got, floodPerChannel)
	}
	r.emit(1, models.Event{Type: models.EventServerCrashed, ServerID: 8, Message: "other-srv: crashed"})
	r.emit(1, models.Event{Type: "server.power", ServerID: 8, UserID: 9, Message: "other-srv: start"})
	if got := sink.count(); got != floodPerChannel+2 {
		t.Errorf("server events held back behind panel-wide ones: %d deliveries, want %d", got, floodPerChannel+2)
	}
}

// The controller's failures on an owner's servers count against that owner
// apart: more servers do not add up.
func TestFailuresOfManyServersDoNotAddUp(t *testing.T) {
	sink := &discordSink{}
	srv := sink.serve(t)
	r := newFloodRig(t, models.NotificationChannel{ID: 1, Type: models.ChannelDiscord}, srv.URL)
	r.emit(floodPerSource, models.Event{Type: models.EventServerCrashed, ServerID: 7, Message: "tenant-srv: crashed"})
	r.emit(floodPerSource, models.Event{Type: models.EventBackupFailed, ServerID: 9, Message: "tenant-new: failed"})
	if got := sink.count(); got != floodPerSource {
		t.Errorf("40 failures on two servers of one owner reached the channel %d times, want %d", got, floodPerSource)
	}
}

// A server's events carry the owner it had when they were recorded: deleting
// the server before they are sent does not give them a fresh allowance.
func TestADeletedServersEventsCountAgainstItsOwner(t *testing.T) {
	sink := &discordSink{}
	srv := sink.serve(t)
	r := newFloodRig(t, models.NotificationChannel{ID: 1, Type: models.ChannelDiscord}, srv.URL)
	r.emit(floodPerSource, models.Event{Type: "server.power", ServerID: 7, UserID: 5, Message: "tenant-srv: restart"})
	// Server 70 is gone: the store no longer knows its owner, the event does.
	r.emit(50, models.Event{Type: "server.power", ServerID: 70, UserID: 5, OwnerID: 5, Message: "gone: restart"})
	if got := sink.count(); got != floodPerSource {
		t.Errorf("a deleted server's events reached the channel %d times past its owner's allowance", got-floodPerSource)
	}
}

// A server event whose owner is not known -- recorded before owners were --
// counts against the bound the channel shares, so such events cannot add up.
func TestEventsOfAnUnknownOwnerShareTheChannelsBound(t *testing.T) {
	sink := &discordSink{}
	srv := sink.serve(t)
	r := newFloodRig(t, models.NotificationChannel{ID: 1, Type: models.ChannelDiscord}, srv.URL)
	for s := uint(100); s < 110; s++ {
		r.emit(floodPerSource, models.Event{Type: models.EventServerRunning, ServerID: s, Message: "old: up"})
	}
	if got := sink.count(); got != floodPerChannel {
		t.Errorf("10 servers of unknown owner reached the channel %d times, want %d", got, floodPerChannel)
	}
}

// Webhooks are read by programs, which may need every event.
func TestWebhooksAreNotLimited(t *testing.T) {
	var mu sync.Mutex
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		mu.Unlock()
		w.WriteHeader(204)
	}))
	defer srv.Close()
	r := newFloodRig(t, models.NotificationChannel{ID: 1, Type: models.ChannelWebhook}, srv.URL)
	r.emit(60, models.Event{Type: "server.power", ServerID: 7, UserID: 5})
	mu.Lock()
	defer mu.Unlock()
	if n != 60 {
		t.Errorf("a webhook got %d of 60 events, want all", n)
	}
}

// Email is what the finding was about: an email channel is held to the same
// bound, whether it sends through its own server or the panel's.
func TestEmailChannelsAreLimited(t *testing.T) {
	g := newFloodGuard()
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	for _, c := range []models.NotificationChannel{
		{ID: 1, Type: models.ChannelEmail},              // the panel's mail server
		{ID: 2, Type: models.ChannelEmail, ServerID: 7}, // a server's own channel
	} {
		sent := 0
		for i := 0; i < 100; i++ {
			if g.admit(&c, models.Event{Type: "server.power", ServerID: 7, UserID: 5}, 5, now) {
				sent++
			}
		}
		if sent != floodPerSource {
			t.Errorf("email channel %d took %d of 100 events from one account, want %d", c.ID, sent, floodPerSource)
		}
	}
}

// A summary that cannot be sent is not lost: it is tried again later, with
// what was held since.
func TestAFailedSummaryIsSentLater(t *testing.T) {
	sink := &discordSink{}
	srv := sink.serve(t)
	r := newFloodRig(t, models.NotificationChannel{ID: 1, Type: models.ChannelDiscord}, srv.URL)
	r.emit(floodPerSource+5, models.Event{Type: "server.power", ServerID: 7, UserID: 5, Message: "tenant-srv: restart"})

	sink.mu.Lock()
	sink.fail = true
	sink.mu.Unlock()
	r.now = r.now.Add(floodSummaryEvery)
	r.d.drain(context.Background())

	sink.mu.Lock()
	sink.fail = false
	sink.mu.Unlock()
	r.emit(floodPerSource, models.Event{Type: "server.power", ServerID: 7, UserID: 5, Message: "tenant-srv: restart"})
	r.now = r.now.Add(floodSummaryEvery)
	r.d.drain(context.Background())
	sum := sink.last()
	// 5 held before the failure; 15 minutes refilled 5 of the 20 sent after it.
	if !strings.Contains(sum, "server.power on tenant-srv: 20") {
		t.Errorf("summary after a failed one:\n%s\nwant the 5 held before and the 15 held since", sum)
	}
}
