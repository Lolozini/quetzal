package clusterloop

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/metrics"
	"github.com/lolozini/quetzal/internal/models"
)

const tick = 5 * time.Millisecond

var errMute = errors.New("i/o timeout")

// clusters is a set of registered clusters whose answers the test decides.
type clusters struct {
	mu     sync.Mutex
	ids    []uint
	mute   map[uint]bool
	checks map[uint]int
	passes map[uint]int
}

func (c *clusters) list() ([]models.Cluster, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []models.Cluster
	for _, id := range c.ids {
		out = append(out, models.Cluster{ID: id, Slug: "c"})
	}
	return out, nil
}

func (c *clusters) check(_ context.Context, id uint) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.checks[id]++
	if c.mute[id] {
		return errMute
	}
	return nil
}

func (c *clusters) set(f func()) { c.mu.Lock(); defer c.mu.Unlock(); f() }

func (c *clusters) passed(id uint) int { c.mu.Lock(); defer c.mu.Unlock(); return c.passes[id] }

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

func start(t *testing.T, c *clusters, pass func(ctx context.Context, id uint, turn *Turn)) *Runner {
	t.Helper()
	c.checks, c.passes = map[uint]int{}, map[uint]int{}
	if c.mute == nil {
		c.mute = map[uint]bool{}
	}
	r := &Runner{Interval: tick, Loop: metrics.NewLoop(), List: c.list, Check: c.check,
		Start: func(_ context.Context, cl models.Cluster, _ *metrics.Line, _ func()) func(context.Context, *Turn) {
			return func(ctx context.Context, turn *Turn) {
				if pass != nil {
					pass(ctx, cl.ID, turn)
				}
				c.set(func() { c.passes[cl.ID]++ })
			}
		}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the loops did not stop")
		}
	})
	return r
}

// One loop went over every cluster in turn, so a call to one that hung kept the
// servers of all the others waiting.
func TestAClusterThatHangsDoesNotHoldBackTheOthers(t *testing.T) {
	c := &clusters{ids: []uint{1, 2}}
	entered := make(chan struct{})
	var once sync.Once
	start(t, c, func(ctx context.Context, id uint, _ *Turn) {
		if id == 1 {
			once.Do(func() { close(entered) })
			<-ctx.Done()
		}
	})
	<-entered
	was := c.passed(2)
	eventually(t, "three more passes on the other cluster", func() bool { return c.passed(2) >= was+3 })
	if n := c.passed(1); n != 0 {
		t.Errorf("the hung pass ended %d times", n)
	}
}

func TestAClusterThatDoesNotAnswerIsLeftAloneUntilItDoes(t *testing.T) {
	c := &clusters{ids: []uint{1}, mute: map[uint]bool{1: true}}
	r := start(t, c, nil)
	eventually(t, "found down", func() bool { return r.Down(1) })
	eventually(t, "asked again", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.checks[1] >= 3 })
	if n := c.passed(1); n != 0 {
		t.Errorf("%d passes on a cluster that does not answer", n)
	}
	c.set(func() { c.mute[1] = false })
	eventually(t, "worked on once it answers", func() bool { return c.passed(1) > 0 && !r.Down(1) })
}

func TestAPassEndsWhenItsClusterStopsAnswering(t *testing.T) {
	c := &clusters{ids: []uint{1}}
	var tried atomic.Int32
	r := start(t, c, func(ctx context.Context, _ uint, turn *Turn) {
		for range 100 { // servers, each of which fails
			tried.Add(1)
			c.set(func() { c.mute[1] = true })
			if turn.Down(ctx) {
				return
			}
		}
	})
	eventually(t, "found down", func() bool { return r.Down(1) })
	if n := tried.Load(); n != 1 {
		t.Errorf("%d servers were tried on a cluster that had gone, want 1", n)
	}
}

func TestChecksOfADownClusterSpreadOut(t *testing.T) {
	for _, tc := range []struct {
		interval time.Duration
		n        int
		want     time.Duration
	}{
		{15 * time.Second, 1, 15 * time.Second},
		{15 * time.Second, 2, 30 * time.Second},
		{15 * time.Second, 4, MaxRetry},
		{15 * time.Second, 1000, MaxRetry},
		{15 * time.Minute, 5, 15 * time.Minute}, // never more often than the resync
	} {
		if got := retryAfter(tc.interval, tc.n); got != tc.want {
			t.Errorf("resync %s, failure %d: %s, want %s", tc.interval, tc.n, got, tc.want)
		}
	}
}

// The wait counted from the end of a check and the loop wakes on its ticks, so
// each check came a resync later than said: after two, then three.
func TestADownClusterIsAskedAgainOnTheRightTick(t *testing.T) {
	const interval = 100 * time.Millisecond
	asked := make(chan time.Time, 10)
	r := &Runner{Interval: interval, Loop: metrics.NewLoop(),
		List: func() ([]models.Cluster, error) { return []models.Cluster{{ID: 1, Slug: "c"}}, nil },
		Check: func(context.Context, uint) error {
			asked <- time.Now()
			time.Sleep(interval / 5) // its timeout
			return errMute
		},
		Start: func(context.Context, models.Cluster, *metrics.Line, func()) func(context.Context, *Turn) {
			return func(context.Context, *Turn) {}
		}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	last := <-asked
	for i, want := range []int{1, 2, 4} {
		at := <-asked
		if got := int((at.Sub(last) + interval/2) / interval); got != want {
			t.Errorf("check %d came after %s, %d resyncs, want %d", i+2, at.Sub(last), got, want)
		}
		last = at
	}
}

func TestLoopsFollowTheRegisteredClusters(t *testing.T) {
	c := &clusters{ids: []uint{1}}
	start(t, c, nil)
	eventually(t, "a pass on the first", func() bool { return c.passed(1) > 0 })
	c.set(func() { c.ids = []uint{2} })
	eventually(t, "a pass on the one added", func() bool { return c.passed(2) > 0 })
	eventually(t, "the removed one left alone", func() bool {
		was := c.passed(1)
		time.Sleep(10 * tick)
		return c.passed(1) == was
	})
}

func TestLockKeepsPassesOffBothClusters(t *testing.T) {
	c := &clusters{ids: []uint{1, 2, 3}}
	r := start(t, c, nil)
	eventually(t, "passes", func() bool { return c.passed(1) > 0 && c.passed(2) > 0 })
	unlock := r.Lock(2, 1, 2)
	one, two, three := c.passed(1), c.passed(2), c.passed(3)
	eventually(t, "the third goes on", func() bool { return c.passed(3) >= three+3 })
	if c.passed(1) != one || c.passed(2) != two {
		t.Error("a locked cluster was worked on")
	}
	unlock()
	eventually(t, "both resume", func() bool { return c.passed(1) > one && c.passed(2) > two })
}
