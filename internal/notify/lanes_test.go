package notify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// inbox is a receiver that notes the deliveries it gets, and holds each one
// until release is closed when there is one.
type inbox struct {
	mu      sync.Mutex
	ids     []string
	release chan struct{}
}

func (b *inbox) serve(t *testing.T) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		b.ids = append(b.ids, r.Header.Get("X-Quetzal-Delivery"))
		b.mu.Unlock()
		if b.release != nil {
			select {
			case <-b.release:
			case <-r.Context().Done():
				return
			}
		}
		w.WriteHeader(204)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (b *inbox) got() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.ids, " ")
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); !ok(); {
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// startRun runs d until the test ends, or until the returned function is called.
func startRun(t *testing.T, d *Dispatcher) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.Run(ctx); close(done) }()
	stop = func() { cancel(); <-done }
	t.Cleanup(stop)
	return stop
}

func (f *fakeStore) add(events ...models.Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, events...)
}

// laneRig has servers 7 and 8, both of account 5.
func laneRig(channels ...models.NotificationChannel) (*fakeStore, *Dispatcher) {
	for i := range channels {
		channels[i].Enabled, channels[i].Type = true, models.ChannelWebhook
	}
	st := &fakeStore{
		channels: channels,
		settings: map[string]string{CursorSetting: "0"},
		owners:   map[uint]uint{7: 5, 8: 5},
	}
	d := New(st)
	d.Client = &http.Client{Timeout: 10 * time.Second} // the receivers are on loopback
	d.Interval = time.Hour                             // passes come from nudges alone
	return st, d
}

func powerOn(id, server uint) models.Event {
	return models.Event{ID: id, Type: models.EventServerPower, ServerID: server, Message: "x"}
}

// A server's channels are served apart from everyone else's, those of its
// owner's other servers included: the others get their events, those that come in
// meanwhile too, while that server's receivers take their time. The server has
// one delivery under way, however many channels it has.
func TestASlowReceiverHoldsUpItsServersChannelsAlone(t *testing.T) {
	slow := &inbox{release: make(chan struct{})}
	defer close(slow.release)
	other, global := &inbox{}, &inbox{}
	slowURL := slow.serve(t)
	st, d := laneRig(
		models.NotificationChannel{ID: 1, ServerID: 7, ConfigEnc: slowURL},
		models.NotificationChannel{ID: 2, ServerID: 7, ConfigEnc: slowURL},
		models.NotificationChannel{ID: 3, ServerID: 7, ConfigEnc: slowURL},
		models.NotificationChannel{ID: 4, ServerID: 8, ConfigEnc: other.serve(t)},
		models.NotificationChannel{ID: 5, ConfigEnc: global.serve(t)},
	)
	st.add(powerOn(1, 7), powerOn(2, 7), powerOn(3, 8))
	stop := startRun(t, d)
	defer stop()

	eventually(t, "the other channels wait for the slow one", func() bool {
		return other.got() == "3" && global.got() == "1 2 3"
	})
	st.add(powerOn(4, 8))
	d.Notify()
	eventually(t, "a later event waits for the slow channel", func() bool {
		return other.got() == "3 4" && global.got() == "1 2 3 4"
	})
	if got := slow.got(); got != "1" {
		t.Errorf("the slow receiver has deliveries %q under way, want one", got)
	}
	if cur, _ := st.GetSetting(CursorSetting); cur != "0" {
		t.Errorf("cursor = %q, want 0: the slow channel still has event 1 to get", cur)
	}
}

// The cursor waits for the slowest channel, and a restart reads from there: the
// slow channel gets what it had not, and the others nothing twice.
func TestARestartDeliversOnlyWhatAChannelHadNotGot(t *testing.T) {
	slow, fast := &inbox{release: make(chan struct{})}, &inbox{}
	st, d := laneRig(
		models.NotificationChannel{ID: 1, ServerID: 7, ConfigEnc: slow.serve(t)},
		models.NotificationChannel{ID: 2, ConfigEnc: fast.serve(t)},
	)
	st.add(powerOn(1, 7), powerOn(2, 7))
	stop := startRun(t, d)
	eventually(t, "nothing delivered", func() bool { return fast.got() == "1 2" && slow.got() == "1" })
	stop()

	close(slow.release)
	st.add(powerOn(3, 7))
	d2 := New(st)
	d2.Client = d.Client
	d2.drain(context.Background())
	if got := slow.got(); got != "1 1 2 3" {
		t.Errorf("the slow channel got %q, want the event under way again, then the others", got)
	}
	if got := fast.got(); got != "1 2 3" {
		t.Errorf("the other channel got %q, want each event once", got)
	}
	if cur, _ := st.GetSetting(CursorSetting); cur != "3" {
		t.Errorf("cursor = %q, want 3", cur)
	}
}

// A lane that fell behind goes on from where it was, more than a batch at a
// time included.
func TestALaneCatchesUp(t *testing.T) {
	slow := &inbox{release: make(chan struct{})}
	st, d := laneRig(models.NotificationChannel{ID: 1, ServerID: 7, ConfigEnc: slow.serve(t)})
	d.Batch = 2
	st.add(powerOn(1, 7))
	startRun(t, d)
	eventually(t, "nothing delivered", func() bool { return slow.got() == "1" })
	st.add(powerOn(2, 7), powerOn(3, 7), powerOn(4, 8), powerOn(5, 7), powerOn(6, 7))
	d.Notify()
	close(slow.release)
	eventually(t, "the lane did not catch up", func() bool { return slow.got() == "1 2 3 5 6" })
	eventually(t, "the cursor did not follow", func() bool { cur, _ := st.GetSetting(CursorSetting); return cur == "6" })
}

// Events are kept until the cursor has passed them, so a server's lane may not
// stay behind for ever: it skips to the present, and says so on its channels.
func TestAServersLaneMayNotStayBehind(t *testing.T) {
	for _, tc := range []struct {
		name   string
		server uint
		want   string
	}{
		{"a server's", 7, "1 4"},
		{"a global channel's", 0, "1 2 3 4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slow := &inbox{release: make(chan struct{})}
			st, d := laneRig(models.NotificationChannel{ID: 1, ServerID: tc.server, ConfigEnc: slow.serve(t)})
			var mu sync.Mutex
			now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
			d.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
			d.LeaseTTL = 24 * time.Hour
			st.add(powerOn(1, 7))
			ctx := context.Background()
			d.pass(ctx)
			eventually(t, "nothing delivered", func() bool { return slow.got() == "1" })
			st.add(powerOn(2, 7), powerOn(3, 7))
			d.pass(ctx) // the lane is busy
			mu.Lock()
			now = now.Add(serverMaxLag + time.Minute)
			mu.Unlock()
			close(slow.release)
			d.running.Wait()
			d.drain(ctx)
			if cur, _ := st.GetSetting(CursorSetting); cur != "3" {
				t.Errorf("cursor = %q, want 3", cur)
			}
			st.add(powerOn(4, 7))
			d.drain(ctx)
			if got := slow.got(); got != tc.want {
				t.Errorf("got events %q, want %q", got, tc.want)
			}
			skipped := false
			for _, r := range st.results {
				skipped = skipped || strings.Contains(r.errMsg, "skipped")
			}
			if skipped != (tc.server != 0) {
				t.Errorf("skip said on the channel = %v: %+v", skipped, st.results)
			}
		})
	}
}

// A server's channel stops with the rights of whoever chose where it sends, and
// says why, so that the owner can take it over.
func TestAChannelNobodyVouchesForIsNotServed(t *testing.T) {
	gone, kept := &inbox{}, &inbox{}
	st, d := laneRig(
		models.NotificationChannel{ID: 1, ServerID: 7, ConfigEnc: gone.serve(t)},
		models.NotificationChannel{ID: 2, ServerID: 7, ConfigEnc: kept.serve(t)},
	)
	st.disowned = map[uint]bool{1: true}
	st.add(powerOn(1, 7), powerOn(2, 7))
	d.drain(context.Background())
	if gone.got() != "" || kept.got() != "1 2" {
		t.Errorf("delivered %q and %q, want nothing and both events", gone.got(), kept.got())
	}
	said := 0
	for _, r := range st.results {
		if r.channel == 1 && strings.Contains(r.errMsg, "save it again") {
			said++
		}
	}
	if said != 2 {
		t.Errorf("said %d times on the channel, want once an event: %+v", said, st.results)
	}
	st.disowned = nil
	st.add(powerOn(3, 7))
	d.drain(context.Background())
	if gone.got() != "3" {
		t.Errorf("taken over, the channel got %q, want what comes next", gone.got())
	}
}
