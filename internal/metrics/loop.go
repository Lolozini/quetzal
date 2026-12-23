package metrics

import (
	"fmt"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// StallLimit is how long one of the controller's loops may go without a sign of life
// before its /healthz fails and Kubernetes restarts it. Every step and every
// server of a pass is a sign of life, so only a step stuck on one call (an exec
// with no deadline, a cluster that never answers) runs past it; a long pass that
// is making progress does not.
const StallLimit = 10 * time.Minute

// Loop is the controller's account of its own loops: what it exports as metrics
// and what its liveness probe reads. Before it, /healthz answered "ok" for as
// long as the process could serve HTTP, so a loop stuck on one call, with every
// game server left unattended, was neither seen nor restarted, and the only
// metric said how many servers there were.
//
// The controller runs several loops, one per cluster and one or two of its own;
// each is a Line. A replica that is not leading has none to watch: it is healthy
// by being ready to take over.
type Loop struct {
	mu      sync.Mutex
	now     func() time.Time
	running bool
	lines   map[*Line]bool
	ticks   uint64
	errors  map[string]uint64
}

// Line is one of the loops. One waiting for its next pass is healthy: between two
// passes it sits on its ticker and makes no progress by design, and with a
// `resync` of fifteen minutes that is longer than the stall limit.
type Line struct {
	l           *Loop
	name        string
	waiting     bool // between two passes, on the ticker
	lastBeat    time.Time
	lastTickEnd time.Time
	lastTick    time.Duration
	stepTime    map[string]time.Duration
}

// NewLoop returns a Loop that is not running yet.
func NewLoop() *Loop {
	return &Loop{now: time.Now, lines: map[*Line]bool{}, errors: map[string]uint64{}}
}

// Start marks the controller as running its loops, as a replica does when it
// takes the lead.
func (l *Loop) Start() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.running = true
}

// Stop marks it as not running (leadership lost, shutting down).
func (l *Loop) Stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.running = false
}

// NewLine adds a loop, which is working from now on. Its name says which it is
// when it stalls.
func (l *Loop) NewLine(name string) *Line {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := &Line{l: l, name: name, lastBeat: l.now(), stepTime: map[string]time.Duration{}}
	l.lines[n] = true
	return n
}

// Close removes a loop that ended.
func (n *Line) Close() {
	n.l.mu.Lock()
	defer n.l.mu.Unlock()
	delete(n.l.lines, n)
}

// Beat says the loop is alive: it has just finished something, and is working.
func (n *Line) Beat() {
	n.l.mu.Lock()
	defer n.l.mu.Unlock()
	n.waiting, n.lastBeat = false, n.l.now()
}

// Wait says the loop has nothing to do until its next pass: it is not stalled for
// as long as it waits. The next Beat, a step or a server, ends the wait.
func (n *Line) Wait() {
	n.l.mu.Lock()
	defer n.l.mu.Unlock()
	n.waiting = true
}

// Skip is Wait for a loop whose cluster does not answer: it makes no passes, and
// does not count as being late with them.
func (n *Line) Skip() {
	n.l.mu.Lock()
	defer n.l.mu.Unlock()
	n.waiting, n.lastTickEnd, n.lastTick = true, time.Time{}, 0
	clear(n.stepTime)
}

// Step records that a step of a pass took d and ended with err, and beats.
func (n *Line) Step(name string, d time.Duration, err error) {
	n.l.mu.Lock()
	defer n.l.mu.Unlock()
	n.stepTime[name] = d
	if err != nil {
		n.l.errors[name]++
	}
	n.waiting, n.lastBeat = false, n.l.now()
}

// Error counts a failure inside a step, one server's reconcile among a pass's.
func (n *Line) Error(step string) {
	n.l.mu.Lock()
	defer n.l.mu.Unlock()
	n.l.errors[step]++
}

// TickDone records a whole pass, which took d.
func (n *Line) TickDone(d time.Duration) {
	n.l.mu.Lock()
	defer n.l.mu.Unlock()
	n.l.ticks++
	n.lastTick = d
	n.lastTickEnd = n.l.now()
	n.lastBeat = n.lastTickEnd
	n.waiting = true // a pass is done: the loop waits for the next one
}

// Healthy is nil unless the controller is running and one of its loops is not
// waiting for its next pass and has not beaten for StallLimit.
func (l *Loop) Healthy() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.running {
		return nil
	}
	for n := range l.lines {
		if since := l.now().Sub(n.lastBeat); !n.waiting && since > StallLimit {
			return fmt.Errorf("the controller loop (%s) has not made progress for %s", n.name, since.Round(time.Second))
		}
	}
	return nil
}

var (
	descLeader    = prometheus.NewDesc("quetzal_controller_leader", "1 while this replica runs the controller loop, 0 while it stands by.", nil, nil)
	descTicks     = prometheus.NewDesc("quetzal_controller_ticks_total", "Resync passes the controller has completed, all clusters together.", nil, nil)
	descTickTime  = prometheus.NewDesc("quetzal_controller_last_tick_duration_seconds", "How long the last resync pass took, on the slowest cluster.", nil, nil)
	descTickEnd   = prometheus.NewDesc("quetzal_controller_last_tick_timestamp_seconds", "When the last resync pass ended, in Unix seconds, on the cluster furthest behind among those that answer (0 before the first).", nil, nil)
	descSinceBeat = prometheus.NewDesc("quetzal_controller_seconds_since_progress", "Seconds since the loop that is furthest behind last finished a step or a server; what the liveness probe watches (0 while waiting for the next pass, and when not leading).", nil, nil)
	descStepTime  = prometheus.NewDesc("quetzal_controller_step_duration_seconds", "How long each step of the last pass took, on the slowest cluster.", []string{"step"}, nil)
	descStepErrs  = prometheus.NewDesc("quetzal_controller_step_errors_total", "Failures by step: an error, a panic, or one server's reconcile failing.", []string{"step"}, nil)
)

// Describe and Collect make a Loop a prometheus.Collector.
func (l *Loop) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{descLeader, descTicks, descTickTime, descTickEnd, descSinceBeat, descStepTime, descStepErrs} {
		ch <- d
	}
}

func (l *Loop) Collect(ch chan<- prometheus.Metric) {
	l.mu.Lock()
	defer l.mu.Unlock()
	leader, since := 0.0, 0.0
	var end time.Time
	var tick time.Duration
	steps := map[string]time.Duration{}
	if l.running {
		leader = 1
	}
	for n := range l.lines {
		if l.running && !n.waiting {
			since = max(since, l.now().Sub(n.lastBeat).Seconds())
		}
		if !n.lastTickEnd.IsZero() && (end.IsZero() || n.lastTickEnd.Before(end)) {
			end = n.lastTickEnd
		}
		tick = max(tick, n.lastTick)
		for step, d := range n.stepTime {
			steps[step] = max(steps[step], d)
		}
	}
	endSeconds := 0.0
	if !end.IsZero() {
		endSeconds = float64(end.UnixNano()) / 1e9
	}
	ch <- prometheus.MustNewConstMetric(descLeader, prometheus.GaugeValue, leader)
	ch <- prometheus.MustNewConstMetric(descTicks, prometheus.CounterValue, float64(l.ticks))
	ch <- prometheus.MustNewConstMetric(descTickTime, prometheus.GaugeValue, tick.Seconds())
	ch <- prometheus.MustNewConstMetric(descTickEnd, prometheus.GaugeValue, endSeconds)
	ch <- prometheus.MustNewConstMetric(descSinceBeat, prometheus.GaugeValue, since)
	for step, d := range steps {
		ch <- prometheus.MustNewConstMetric(descStepTime, prometheus.GaugeValue, d.Seconds(), step)
	}
	for step, n := range l.errors {
		ch <- prometheus.MustNewConstMetric(descStepErrs, prometheus.CounterValue, float64(n), step)
	}
}
