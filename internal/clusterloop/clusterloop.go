// Package clusterloop runs the controller's work as one loop per cluster, so
// that a cluster which stops answering holds back its own servers and nobody
// else's. A cluster that does not answer is not worked on at all: each call to
// it would cost its timeout, for every server it has. It is asked again now and
// then, further and further apart, until it does.
package clusterloop

import (
	"context"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/lolozini/quetzal/internal/metrics"
	"github.com/lolozini/quetzal/internal/models"
)

// MaxRetry caps the time between two checks of a cluster that does not answer.
const MaxRetry = 2 * time.Minute

// Runner keeps a loop going for every registered cluster.
type Runner struct {
	Interval time.Duration
	// Loop is told of every sign of life.
	Loop *metrics.Loop
	// List returns the registered clusters, read again on every Interval.
	List func() ([]models.Cluster, error)
	// Check returns an error if the cluster does not answer.
	Check func(ctx context.Context, id uint) error
	// Start prepares a cluster's loop and returns its pass, which runs every
	// Interval and whenever kick is called. What the pass keeps from one time to
	// the next lives as long as the cluster stays registered.
	Start func(ctx context.Context, c models.Cluster, line *metrics.Line, kick func()) func(ctx context.Context, t *Turn)

	mu    sync.Mutex
	locks map[uint]*sync.Mutex
	down  map[uint]bool
}

// Turn is one pass over one cluster.
type Turn struct {
	// Kicked is a pass asked for between two regular ones.
	Kicked bool

	check func(ctx context.Context) error
	err   error
}

// Down reports whether the cluster stopped answering during this pass, asking
// it again if it had not. A pass calls it when something failed, and leaves the
// rest for later if it is true.
func (t *Turn) Down(ctx context.Context) bool {
	if t.err == nil {
		t.err = t.check(ctx)
	}
	return t.err != nil
}

// IsDown is Down without asking the cluster.
func (t *Turn) IsDown() bool { return t.err != nil }

// Run keeps the loops going until ctx ends, and returns once they have all
// stopped.
func (r *Runner) Run(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	loops := map[uint]context.CancelFunc{}
	defer func() {
		for _, cancel := range loops {
			cancel()
		}
	}()
	ticker := time.NewTicker(r.Interval)
	defer ticker.Stop()
	for {
		if clusters, err := r.List(); err != nil {
			log.Printf("list clusters: %v", err)
		} else {
			registered := map[uint]bool{}
			for _, c := range clusters {
				registered[c.ID] = true
				if loops[c.ID] != nil {
					continue
				}
				cctx, cancel := context.WithCancel(ctx)
				loops[c.ID] = cancel
				wg.Go(func() { r.loop(cctx, c) })
			}
			for id, cancel := range loops {
				if !registered[id] {
					cancel()
					delete(loops, id)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// loop works on one cluster until ctx ends.
func (r *Runner) loop(ctx context.Context, c models.Cluster) {
	line := r.Loop.NewLine("cluster " + c.Slug)
	defer line.Close()
	defer r.setDown(c.ID, false)
	kicks := make(chan struct{}, 1)
	pass := r.Start(ctx, c, line, func() {
		select {
		case kicks <- struct{}{}:
		default:
		}
	})
	ticker := time.NewTicker(r.Interval)
	defer ticker.Stop()
	failures := 0
	var retry time.Time
	kicked := false
	for {
		if ctx.Err() != nil {
			return
		}
		if began := time.Now(); !began.Before(retry) {
			err := r.turn(ctx, c.ID, line, pass, kicked)
			switch {
			case ctx.Err() != nil:
				return
			case err != nil:
				failures++
				wait := retryAfter(r.Interval, failures)
				// The loop wakes on its ticks: half of one early, so that the
				// tick that falls right on time is not taken for too soon.
				retry = began.Add(wait - r.Interval/2)
				if failures == 1 {
					log.Printf("cluster %s does not answer; its servers are left as they are until it does: %v", c.Slug, err)
				}
				r.setDown(c.ID, true)
				line.Skip()
			default:
				if failures > 0 {
					log.Printf("cluster %s answers again", c.Slug)
				}
				failures = 0
				r.setDown(c.ID, false)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			kicked = false
		case <-kicks:
			kicked = true
		}
	}
}

// turn checks the cluster and, if it answers, runs a pass on it. It returns why
// the cluster is considered down.
func (r *Runner) turn(ctx context.Context, id uint, line *metrics.Line, pass func(context.Context, *Turn), kicked bool) error {
	start := time.Now()
	line.Beat()
	t := &Turn{Kicked: kicked, check: func(ctx context.Context) error { return r.Check(ctx, id) }}
	if t.Down(ctx) {
		return t.err
	}
	unlock := r.Lock(id)
	defer unlock()
	line.Beat()
	pass(ctx, t)
	if t.err != nil {
		return t.err
	}
	if kicked {
		line.Wait()
	} else {
		line.TickDone(time.Since(start))
	}
	return nil
}

// retryAfter is how long to leave a cluster alone after n failures in a row:
// one interval, then twice as long each time, up to MaxRetry.
func retryAfter(interval time.Duration, n int) time.Duration {
	wait := interval
	for ; n > 1 && wait < MaxRetry; n-- {
		wait *= 2
	}
	return max(interval, min(wait, MaxRetry))
}

// Lock keeps the loops of these clusters off them until the returned function is
// called, waiting for a pass under way. Work on two clusters at once, a transfer,
// takes both.
func (r *Runner) Lock(ids ...uint) (unlock func()) {
	ids = slices.Clone(ids)
	slices.Sort(ids) // always in the same order, so two callers cannot block each other
	ids = slices.Compact(ids)
	r.mu.Lock()
	if r.locks == nil {
		r.locks = map[uint]*sync.Mutex{}
	}
	var held []*sync.Mutex
	for _, id := range ids {
		if r.locks[id] == nil {
			r.locks[id] = &sync.Mutex{}
		}
		held = append(held, r.locks[id])
	}
	r.mu.Unlock()
	for _, l := range held {
		l.Lock()
	}
	return func() {
		for _, l := range held {
			l.Unlock()
		}
	}
}

// Down reports whether the cluster was found not to answer.
func (r *Runner) Down(id uint) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.down[id]
}

func (r *Runner) setDown(id uint, down bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !down {
		delete(r.down, id)
		return
	}
	if r.down == nil {
		r.down = map[uint]bool{}
	}
	r.down[id] = true
}
