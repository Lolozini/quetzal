// Command activator fronts a hibernated server so a client connection can wake
// it. It has two modes (QUETZAL_MODE):
//
//   - "drop" (default): a lightweight TCP listener that, on the first
//     connection, asks the control plane to wake the server and then drops the
//     connection (clients reconnect once it is up). It is out of the data path
//     when the server is awake, so it adds no latency and the server sees the
//     real client IP.
//   - "proxy": an always-in-path TCP+UDP proxy to the real workload (via the
//     server's internal Service). It wakes the server on a new flow, holds/
//     forwards traffic transparently (no reconnect), supports UDP, and reports
//     activity so UDP servers can also auto-hibernate. Trade-offs: a small extra
//     hop and the server sees the proxy's IP rather than the client's.
//
// The activator holds no cluster credentials; it only nudges the database (the
// source of truth) via authenticated callbacks.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

func main() {
	switch os.Getenv("QUETZAL_MODE") {
	case "proxy":
		runProxy()
	case policyCheckMode:
		runPolicyCheck()
	default:
		runDrop()
	}
}

// runDrop is the lightweight wake-and-drop mode.
func runDrop() {
	wakeURL := os.Getenv("QUETZAL_WAKE_URL")
	ports := splitPorts(os.Getenv("QUETZAL_TCP_PORTS"))
	if wakeURL == "" || len(ports) == 0 {
		log.Fatalf("activator: QUETZAL_WAKE_URL and QUETZAL_TCP_PORTS are required")
	}
	slug := os.Getenv("QUETZAL_WAKE_SLUG")
	token := os.Getenv("QUETZAL_WAKE_TOKEN")
	w := &waker{cooldown: 15 * time.Second, post: func(source string) error { return postCallback(wakeURL, slug, token, source) }}
	gate := gateFromEnv()
	for _, p := range ports {
		ln, err := net.Listen("tcp", ":"+p)
		if err != nil {
			log.Fatalf("activator: listen %s: %v", p, err)
		}
		go dropListen(ln, p, w, gate)
	}
	log.Printf("activator(drop): waiting for %s to wake %q on %v", gate, slug, ports)
	select {}
}

// wakeGate is what the activator knows of the game's protocol, set by the
// controller from the template: which connections are a player.
type wakeGate struct {
	protocol string // "minecraft", or empty for any connection
	gamePort string // the port the game's own protocol is spoken on
}

func gateFromEnv() wakeGate {
	return wakeGate{protocol: os.Getenv("QUETZAL_WAKE_PROTOCOL"), gamePort: os.Getenv("QUETZAL_GAME_PORT")}
}

// minecraft reports whether only a Minecraft login may wake the server.
func (g wakeGate) minecraft() bool { return g.protocol == "minecraft" && g.gamePort != "" }

func (g wakeGate) String() string {
	if g.minecraft() {
		return "a Minecraft login on :" + g.gamePort
	}
	return "a connection"
}

const (
	// mcTimeout bounds a conversation with a client that has not joined: a
	// player's client sends its handshake at once.
	mcTimeout = 5 * time.Second
	// maxPending bounds the connections being read at once on a port, so a
	// flood costs a bounded amount; past it, an older one is closed (pending).
	maxPending = 64
)

// acceptPause waits after an error that does not end a listener (no file
// descriptor or memory left for now), longer each time up to a second, and
// reports whether to go on: a closed listener is done. The caller resets n once
// an attempt succeeds.
func acceptPause(err error, n *int) bool {
	if errors.Is(err, net.ErrClosed) {
		return false
	}
	if *n == 0 {
		log.Printf("activator: %v; trying again", err)
	}
	time.Sleep(min(5*time.Millisecond<<min(*n, 8), time.Second))
	*n++
	return true
}

func dropListen(ln net.Listener, port string, w *waker, gate wakeGate) {
	var reading pending
	failed := 0
	for {
		conn, err := ln.Accept()
		if err != nil {
			if !acceptPause(err, &failed) {
				return
			}
			continue
		}
		failed = 0
		switch {
		case !gate.minecraft():
			// Each connection is looked at in the background: a port scan wakes
			// nothing (dropAny), and holding the accept loop meanwhile left every
			// other player's connection hanging behind it. trigger debounces.
			e := reading.admit(conn)
			go func() {
				defer reading.done(e)
				dropAny(conn, w)
			}()
		case port != gate.gamePort:
			// RCON, query and the like are not a player joining.
			_ = conn.Close()
		default:
			e := reading.admit(conn)
			go func() {
				defer reading.done(e)
				dropMinecraft(conn, w)
			}()
		}
	}
}

// pending holds the connections to a port that are still being read, at most
// maxPending of them. A full pool used to close every newcomer
// unread, and a connection that never sends a byte holds its place for a few
// seconds (mcTimeout, scanWindow) without waking anything: 64 silent
// connections, renewed in time, turned every player away and the server never
// woke. A
// newcomer is now always let in, and room is made by closing the oldest
// connection of the source holding the most, so a flood from other addresses
// closes its own connections first. One from the players' own address (a proxy,
// a NAT) has to open maxPending connections in the instant it takes to read a
// player's handshake, which the client sends at once. Below maxPending nothing
// changes.
type pending struct {
	mu    sync.Mutex
	conns []*pendingConn // oldest first
}

type pendingConn struct {
	conn   net.Conn
	source string // sourceIP
}

// admit adds conn to the pool, closing the connection evictable names first
// when the pool is full. A closed connection's read fails at once, so its
// handler is gone right after.
func (p *pending) admit(conn net.Conn) *pendingConn {
	e := &pendingConn{conn: conn, source: sourceIP(conn.RemoteAddr())}
	var out net.Conn
	p.mu.Lock()
	if len(p.conns) >= maxPending {
		i := p.evictable()
		out = p.conns[i].conn
		p.conns = slices.Delete(p.conns, i, i+1)
	}
	p.conns = append(p.conns, e)
	p.mu.Unlock()
	if out != nil {
		_ = out.Close()
	}
	return e
}

// evictable is the index of the oldest connection of the source that holds the
// most. p.mu must be held, with the pool not empty.
func (p *pending) evictable() int {
	held := make(map[string]int, len(p.conns))
	most := 0
	for _, c := range p.conns {
		held[c.source]++
		most = max(most, held[c.source])
	}
	for i, c := range p.conns {
		if held[c.source] == most {
			return i
		}
	}
	return 0
}

// done gives back e's place once its connection is handled, unless admit
// already took it.
func (p *pending) done(e *pendingConn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, c := range p.conns {
		if c == e {
			p.conns = slices.Delete(p.conns, i, i+1)
			return
		}
	}
}

// dropMinecraft reads a Minecraft client's handshake: a server-list ping gets
// the server shown as asleep, a player joining wakes it and is told to come
// back in a minute, and anything else is closed without waking anything.
func dropMinecraft(conn net.Conn, w *waker) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(mcTimeout))
	h, err := readMCHandshake(conn)
	if err != nil {
		return
	}
	if !h.joining() {
		_ = serveMCStatus(conn, h)
		return
	}
	name := readMCLoginName(conn)
	_ = mcDisconnect(conn, mcSleepingReason(w, sourceIP(conn.RemoteAddr())))
	_ = conn.Close()
	// The name is whatever the client sent: quoted, so it cannot break the line.
	log.Printf("activator: %q joining from %s wakes the server", name, conn.RemoteAddr())
	w.trigger(sourceIP(conn.RemoteAddr()))
}

// waker fires a callback, debounced to at most once per cooldown so a burst of
// connection attempts produces a single call.
type waker struct {
	cooldown time.Duration
	post     func(source string) error // source is whose TCP connection wakes (sourceIP), "" when nothing proves it
	now      func() time.Time
	mu       sync.Mutex
	last     time.Time
	// What the panel refuses is refused to one address (wakeLimited), and must
	// not cost the others anything: refused holds the addresses not to ask for
	// again before the time given, and missed those held back by a call under
	// way, which are asked for in turn when it was refused.
	refused map[string]time.Time
	posting bool
	missed  map[string]bool
}

// maxSources bounds what a waker keeps of refused and missed addresses.
const maxSources = 1024

// refusalMemory is how long a waker goes by the panel's refusal of an address
// before it asks again. The panel gives the time left of the address's hour,
// and whoever set the limit may raise or remove it meanwhile: the players it
// locked out, behind one address, stayed so for the rest of the hour. Asking
// again costs the address nothing: a refusal is not counted.
const refusalMemory = 5 * time.Minute

// wakeLimited is the panel's answer that the address has woken the server as
// often as it may for now (hibernation.wakesPerAddress).
type wakeLimited struct{ wait time.Duration }

func (e wakeLimited) Error() string {
	return fmt.Sprintf("the address has woken the server as often as it may; next in %s", e.wait)
}

// trigger asks for a wake on behalf of source, and reports whether it may have
// one: false when the panel said no more for now.
func (w *waker) trigger(source string) bool {
	now := time.Now
	if w.now != nil {
		now = w.now
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	t := now()
	if t.Before(w.refused[source]) {
		return false
	}
	if !w.last.IsZero() && t.Sub(w.last) < w.cooldown {
		if w.posting && len(w.missed) < maxSources {
			if w.missed == nil {
				w.missed = map[string]bool{}
			}
			w.missed[source] = true
		}
		return true
	}
	asked := source
	for {
		w.last, w.posting = now(), true
		w.mu.Unlock()
		err := w.post(source)
		w.mu.Lock()
		w.posting = false
		var limited wakeLimited
		if !errors.As(err, &limited) {
			clear(w.missed)
			if err != nil {
				log.Printf("activator: wake callback failed: %v", err)
				// Don't let a failed wake suppress retries for the whole cooldown: clear
				// the timestamp so the next connection tries again immediately.
				w.last = time.Time{}
			}
			break
		}
		log.Printf("activator: %s does not wake the server: %v", source, err)
		w.last = time.Time{}
		w.refuse(source, now(), limited.wait)
		delete(w.missed, source)
		var next bool
		for source, next = range w.missed {
			delete(w.missed, source)
			break
		}
		if !next {
			break
		}
	}
	return !now().Before(w.refused[asked])
}

// refuse keeps the panel's refusal of an address. w.mu must be held.
func (w *waker) refuse(source string, now time.Time, wait time.Duration) {
	if w.refused == nil {
		w.refused = map[string]time.Time{}
	}
	if len(w.refused) >= maxSources {
		maps.DeleteFunc(w.refused, func(_ string, until time.Time) bool { return !now.Before(until) })
	}
	if len(w.refused) >= maxSources {
		return // the panel says it again next time
	}
	w.refused[source] = now.Add(min(wait, refusalMemory))
}

// refusing reports whether the panel refused the address a moment ago, so
// that it can be told so, not that the server is waking.
func (w *waker) refusing(source string) bool {
	now := time.Now
	if w.now != nil {
		now = w.now
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return now().Before(w.refused[source])
}

// postCallback POSTs {slug, token} to a control-plane callback URL, and for a
// wake the source whose connection it is.
func postCallback(url, slug, token, source string) error {
	msg := map[string]string{"slug": slug, "token": token}
	if source != "" {
		msg["source"] = source
	}
	body, _ := json.Marshal(msg)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		var said struct {
			Code string `json:"code"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&said)
		if wait, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && wait > 0 && said.Code == "wake_limit_reached" {
			return wakeLimited{time.Duration(wait) * time.Second}
		}
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("the panel answered %s", resp.Status)
	}
	return nil
}

func splitPorts(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
