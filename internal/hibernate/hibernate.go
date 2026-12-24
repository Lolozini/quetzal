// Package hibernate scales idle game servers to zero (no active player
// connections) and lets them be woken on demand. Idle detection is generic: it
// counts ESTABLISHED TCP connections on a server's game ports, read from the
// container's /proc/net/tcp. Probing is injected so the logic stays testable and
// fail-safe — if activity can't be measured, the server is treated as active and
// never hibernated.
package hibernate

import (
	"bufio"
	"context"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
)

// defaultIdleMinutes applies when a policy enables hibernation without a value.
const defaultIdleMinutes = 15

// ConnProbe returns the number of active (ESTABLISHED) connections on a server's
// game ports, or an error if it can't be measured. Its context is done after
// probeTimeout, and several probes run at once.
type ConnProbe func(ctx context.Context, srv *models.Server) (int, error)

const (
	// probesAtOnce is how many servers one pass probes at the same time.
	probesAtOnce = 8
	// probeTimeout bounds one probe, which reads two small files in the game's
	// container: well under a second on a cluster that is doing fine.
	probeTimeout = 5 * time.Second
	// slowProbe is how long a probe that fails may take without the server being
	// left alone for a while; maxRest is the longest it then is.
	slowProbe = time.Second
	maxRest   = 5 * time.Minute
)

// rest is how long a server is not probed after probes that failed slowly.
type rest struct {
	failures int
	until    time.Time
}

// Manager evaluates hibernation for all eligible servers each tick.
type Manager struct {
	Store *store.Store
	Probe ConnProbe
	Now   func() time.Time
	// Beat, if set, is called each time Tick finishes with a server, probe
	// included. A pass over many servers, each probe waiting on a cluster that does
	// not answer, is long and still making progress, which the controller's
	// liveness probe has to be told.
	Beat func()
	// Only, if set, limits Tick to the servers of the clusters it accepts: the
	// controller runs a Manager per cluster.
	Only func(clusterID uint) bool

	// resting holds the servers whose last probe failed slowly. The pass is
	// shared with every other server of the cluster, and what runs in a game's
	// container can make its own probe hang.
	resting map[uint]rest
}

func (m *Manager) beat() {
	if m.Beat != nil {
		m.Beat()
	}
}

// New returns a hibernation Manager.
func New(st *store.Store, probe ConnProbe) *Manager {
	return &Manager{Store: st, Probe: probe, Now: time.Now}
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// Tick hibernates idle servers. Only Running, hibernation-enabled servers that
// expose ports and aren't already hibernated are considered.
func (m *Manager) Tick(ctx context.Context) {
	servers, err := m.Store.ListServers()
	if err != nil {
		return
	}
	now := m.now()
	defer m.beat()
	var probed, proxied []*models.Server
	resting := map[uint]rest{}
	for i := range servers {
		srv := &servers[i]
		if m.Only != nil && !m.Only(srv.ClusterID) || !eligible(srv) {
			continue
		}
		// Proxy-mode servers don't get probed: the in-path proxy reports activity
		// by bumping LastActiveAt (the only way to measure UDP), so we rely on
		// that timestamp's freshness. Other servers are probed for TCP
		// connections and have their timer bumped here when active.
		if srv.Hibernation.Proxy {
			proxied = append(proxied, srv)
			continue
		}
		r, ok := m.resting[srv.ID]
		if ok {
			resting[srv.ID] = r
		}
		if !ok || !now.Before(r.until) {
			probed = append(probed, srv)
		}
	}
	m.resting = resting // without the servers that are gone, or probed no more

	for p := range m.probe(ctx, probed) {
		m.beat() // one more server is done, whichever way it ended
		srv := p.srv
		r, rested := m.resting[srv.ID]
		switch {
		case p.err != nil && p.took >= slowProbe:
			r.failures++
			pause := min(15*time.Second<<min(r.failures, 8), maxRest)
			r.until = now.Add(pause)
			m.resting[srv.ID] = r
			log.Printf("hibernate: the activity of %s could not be read in %s; trying again in %s: %v", srv.Slug, p.took.Round(time.Millisecond), pause, p.err)
		case p.err != nil:
			// fail-safe: can't measure -> assume active
		case p.conns > 0 || rested:
			// After a rest nobody knows who played meanwhile: the timer starts
			// again rather than counting it as idle.
			delete(m.resting, srv.ID)
			_ = m.Store.UpdateLastActive(srv.ID, now)
		default:
			m.idle(srv, now)
		}
	}
	for _, srv := range proxied {
		m.beat()
		m.idle(srv, now)
	}
}

// probeResult is what a probe of one server found.
type probeResult struct {
	srv   *models.Server
	conns int
	err   error
	took  time.Duration
}

// probe probes the servers, a few at a time, and gives the results as they come.
func (m *Manager) probe(ctx context.Context, servers []*models.Server) <-chan probeResult {
	todo, out := make(chan *models.Server, len(servers)), make(chan probeResult)
	for _, srv := range servers {
		todo <- srv
	}
	close(todo)
	var wg sync.WaitGroup
	for range min(probesAtOnce, len(servers)) {
		wg.Go(func() {
			for srv := range todo {
				start := time.Now()
				pctx, cancel := context.WithTimeout(ctx, probeTimeout)
				conns, err := m.Probe(pctx, srv)
				cancel()
				out <- probeResult{srv, conns, err, time.Since(start)}
			}
		})
	}
	go func() {
		wg.Wait()
		close(out)
	}()
	return out
}

// idle starts the timer of a server nobody plays on when it is first seen so,
// and hibernates it once the timer has run out.
func (m *Manager) idle(srv *models.Server, now time.Time) {
	if srv.LastActiveAt == nil {
		_ = m.Store.UpdateLastActive(srv.ID, now)
		return
	}
	if now.Sub(*srv.LastActiveAt) >= idleWindow(srv) {
		if hibernated, err := m.Store.HibernateIfUnchanged(srv); err == nil && hibernated {
			log.Printf("hibernate: scaling %s to zero (idle for %s)", srv.Slug, idleWindow(srv))
		}
	}
}

func eligible(srv *models.Server) bool {
	if !srv.Hibernation.Enabled || srv.DesiredState != models.StateRunning || srv.Hibernated {
		return false
	}
	// Proxy mode measures activity (incl. UDP) via the in-path proxy, so any
	// ported server qualifies; otherwise idle is read from TCP state only.
	if srv.Hibernation.Proxy {
		return len(srv.Ports) > 0
	}
	return measurablePorts(srv)
}

// measurablePorts reports whether idle can be reliably measured from TCP
// connection state. UDP is connectionless: it has no ESTABLISHED entry in
// /proc/net/tcp, so a UDP game port would always look idle even with active
// players — auto-sleeping it would kick everyone. We therefore only consider a
// server eligible when it exposes at least one port and *every* port is TCP.
// Generic UDP idle detection (and wake-on-connect) is deferred to the shared
// proxy work; until then, UDP servers simply never auto-hibernate (fail-safe).
func measurablePorts(srv *models.Server) bool {
	if len(srv.Ports) == 0 {
		return false
	}
	for _, p := range srv.Ports {
		if strings.EqualFold(p.Protocol, "UDP") {
			return false
		}
	}
	return true
}

func idleWindow(srv *models.Server) time.Duration {
	m := srv.Hibernation.IdleMinutes
	if m <= 0 {
		m = defaultIdleMinutes
	}
	return time.Duration(m) * time.Minute
}

// CountEstablished parses /proc/net/tcp(+tcp6) content and counts ESTABLISHED
// (state 01) connections whose local port is one of `ports`. It is a pure
// function so the probe can be unit-tested without a cluster.
func CountEstablished(procNetTCP string, ports map[int32]bool) int {
	const stateEstablished = "01"
	n := 0
	sc := bufio.NewScanner(strings.NewReader(procNetTCP))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		// Columns: sl local_address rem_address st ...
		if len(fields) < 4 || fields[0] == "sl" {
			continue
		}
		if fields[3] != stateEstablished {
			continue
		}
		local := fields[1] // e.g. "0100007F:63DD"
		colon := strings.LastIndex(local, ":")
		if colon < 0 {
			continue
		}
		port, err := strconv.ParseInt(local[colon+1:], 16, 32)
		if err != nil {
			continue
		}
		if ports[int32(port)] {
			n++
		}
	}
	return n
}
