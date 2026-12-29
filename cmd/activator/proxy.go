package main

import (
	"container/list"
	"context"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// activity beats a control-plane callback while traffic is flowing, so the
// server's idle timer (LastActiveAt) stays fresh — the only way to measure UDP
// activity, which /proc/net/tcp can't see.
//
// What counts is traffic, not open sockets. It used to be the number of live
// flows, and a TCP flow lives as long as nobody closes it: one silent
// connection -- a scanner that never hangs up, a client that vanished without a
// FIN -- beat the timer every interval and the server never hibernated again,
// for as long as the game itself tolerated the socket. (Minecraft does not: it
// drops a silent client after thirty seconds, and that close propagates through
// the pipe. Games without such a timeout had no way out.) UDP flows already
// expired after a minute of silence; TCP had no equivalent.
//
// Nothing is closed for being quiet. A player in a game without keepalives who
// stops typing keeps the connection; the server only sleeps under them once
// nobody at all has sent a byte for the whole hibernation window.
type activity struct {
	beat     func()
	interval time.Duration
	mu       sync.Mutex
	n        int // live flows, for accounting; no longer what drives the beat
	seen     atomic.Bool
}

// touch records that bytes moved on some flow since the last beat.
func (a *activity) touch() { a.seen.Store(true) }

func (a *activity) inc() { a.mu.Lock(); a.n++; a.mu.Unlock() }
func (a *activity) dec() {
	a.mu.Lock()
	if a.n > 0 {
		a.n--
	}
	a.mu.Unlock()
}
func (a *activity) count() int { a.mu.Lock(); defer a.mu.Unlock(); return a.n }

func (a *activity) run() {
	if a.beat == nil || a.interval <= 0 {
		return
	}
	t := time.NewTicker(a.interval)
	defer t.Stop()
	for range t.C {
		if a.seen.Swap(false) {
			a.beat()
		}
	}
}

// proxy forwards TCP and UDP traffic to a server's real workload (via its
// internal Service), waking it on a new flow and reporting activity.
type proxy struct {
	waker      *waker
	activity   *activity
	dialBudget time.Duration // how long to keep retrying the backend while it starts
	// Shared across UDP listeners. Zero uses the production limit; tests may
	// lower it before serving. udpFlows counts the flows in the table.
	udpFlowLimit int32
	udpFlows     atomic.Int32
	// udpLive is how recently the server must have answered a player's flow
	// for it to keep its place in a full table; zero uses udpLiveWindow.
	udpLive time.Duration
	udp     udpTable
	// Limits on who may hold how many connections. Zero uses the production
	// value; tests lower them before serving. The pod has 64 MiB: a TCP flow
	// costs about 64 KiB of copy buffers and a UDP flow 64 KiB of reply buffer,
	// so without a ceiling a few thousand silent connections, from one address or
	// many, take the activator down and every player of the server with it.
	tcpConnLimit  int32
	tcpPerIPLimit int
	udpPerIPLimit int
	tcpConns      atomic.Int32
	tcpByIP       sourceCount
	udpByIP       sourceCount
	// tcp holds the TCP connections the proxy carries, to find room in when
	// they are all taken; tcpLive is how recently the server must have sent
	// on one for it to keep its place then (zero uses tcpLiveWindow).
	tcp           tcpTable
	tcpLive       time.Duration
	refusedLogged atomic.Int64 // when a refusal was last logged (Unix seconds)
	evictedLogged atomic.Int64 // when a flow giving way was last logged
	// gate says which flows are a player. For a Minecraft server only a login
	// on the game port wakes the server or counts as activity: a scanner's
	// server-list ping, a query packet or an RCON probe does neither.
	gate wakeGate
	// bedrock answers a Bedrock server list while the server sleeps.
	bedrock bedrockPong
	pongs   pongBudget
	// proxyProtocol starts each player connection to the game with a PROXY
	// protocol v2 header carrying the player's address (proxyheader.go).
	proxyProtocol bool
}

// perAddressLimit reads the per-address limit a server asks for, 0 (the default)
// when it is unset or not a positive number.
func perAddressLimit(v string) int {
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0
	}
	return n
}

func runProxy() {
	backend := os.Getenv("QUETZAL_BACKEND")
	wakeURL := os.Getenv("QUETZAL_WAKE_URL")
	activeURL := os.Getenv("QUETZAL_ACTIVE_URL")
	slug := os.Getenv("QUETZAL_WAKE_SLUG")
	token := os.Getenv("QUETZAL_WAKE_TOKEN")
	tcp := splitPorts(os.Getenv("QUETZAL_TCP_PORTS"))
	udp := splitPorts(os.Getenv("QUETZAL_UDP_PORTS"))
	if backend == "" || (len(tcp) == 0 && len(udp) == 0) {
		log.Fatalf("activator(proxy): QUETZAL_BACKEND and a TCP/UDP port are required")
	}
	act := &activity{interval: 30 * time.Second}
	if activeURL != "" {
		act.beat = func() { _ = postCallback(activeURL, slug, token, "") }
	}
	go act.run()
	p := &proxy{
		waker:      &waker{cooldown: 15 * time.Second, post: func(source string) error { return postCallback(wakeURL, slug, token, source) }},
		activity:   act,
		dialBudget: 90 * time.Second,
		gate:       gateFromEnv(),
	}
	if os.Getenv("QUETZAL_PROXY_PROTOCOL") == "1" {
		p.proxyProtocol = true
		log.Printf("activator(proxy): passing players' addresses to the game (PROXY protocol v2)")
	}
	if n := perAddressLimit(os.Getenv("QUETZAL_MAX_PER_ADDRESS")); n > 0 {
		p.tcpPerIPLimit, p.udpPerIPLimit = n, n
		log.Printf("activator(proxy): at most %d connections per source address", n)
	}
	for _, port := range tcp {
		ln, err := net.Listen("tcp", ":"+port)
		if err != nil {
			log.Fatalf("activator: tcp listen %s: %v", port, err)
		}
		go p.serveTCP(ln, net.JoinHostPort(backend, port), port)
	}
	for _, port := range udp {
		laddr, _ := net.ResolveUDPAddr("udp", ":"+port)
		pc, err := net.ListenUDP("udp", laddr)
		if err != nil {
			log.Fatalf("activator: udp listen %s: %v", port, err)
		}
		go p.serveUDP(pc, net.JoinHostPort(backend, port))
	}
	log.Printf("activator(proxy): fronting %q -> %s (tcp %v, udp %v), woken by %s", slug, backend, tcp, udp, p.gate)
	select {}
}

// ---- TCP ----

func (p *proxy) serveTCP(ln net.Listener, backendAddr, port string) {
	failed := 0
	for {
		c, err := ln.Accept()
		if err != nil {
			if !acceptPause(err, &failed) {
				return
			}
			continue
		}
		failed = 0
		ip := sourceIP(c.RemoteAddr())
		tc := p.admitTCP(c, ip, time.Now())
		if tc == nil {
			p.refused("tcp", ip)
			_ = c.Close()
			continue
		}
		var handle func()
		switch {
		case !p.gate.minecraft():
			handle = func() { p.handleTCP(tc, backendAddr) }
		case port == p.gate.gamePort:
			handle = func() { p.handleMinecraft(tc, backendAddr) }
		default:
			handle = func() { p.forwardIfUp(tc, backendAddr) }
		}
		go func() {
			defer p.releaseConn(tc)
			handle()
		}()
	}
}

// backendDial is how long a flow that must not wake the server waits for it.
const backendDial = 2 * time.Second

// handleMinecraft forwards a Minecraft client, but lets only a player joining
// wake the server or count as activity. While the server sleeps, a server-list
// ping is answered here and a player joining is told to reconnect in a minute:
// Minecraft's client gives up long before a server has started.
func (p *proxy) handleMinecraft(tc *tcpConn, backendAddr string) {
	client := tc.client
	defer client.Close()
	_ = client.SetReadDeadline(time.Now().Add(mcTimeout))
	h, err := readMCHandshake(client)
	if err != nil {
		return
	}
	_ = client.SetReadDeadline(time.Time{})
	if h.joining() {
		// Aside, as for UDP: the callback may take seconds to answer, and the
		// player waiting for it held a place a newcomer could take when the
		// table is full -- the server woke, and the player was cut off instead
		// of being told to come back. The waker's cooldown lets one through at
		// a time.
		go p.waker.trigger(tc.ip)
	}
	be, err := dialBackend(tc.ctx, backendAddr, backendDial)
	if err != nil {
		_ = client.SetDeadline(time.Now().Add(mcTimeout))
		if h.joining() {
			_ = mcDisconnect(client, mcSleepingReason(p.waker, tc.ip))
		} else {
			_ = serveMCStatus(client, h)
		}
		return
	}
	defer be.Close()
	if !p.sendProxyHeader(be, client) {
		return
	}
	if _, err := be.Write(h.raw); err != nil {
		return
	}
	if !h.joining() {
		pipe(client, be, nil, tc) // a server list's answer is no game
		return
	}
	p.activity.inc()
	defer p.activity.dec()
	pipe(client, be, p.activity, tc)
}

// forwardIfUp forwards a flow that is not a player -- RCON, a query port --
// when the server is up, and neither wakes it nor counts as activity.
func (p *proxy) forwardIfUp(tc *tcpConn, backendAddr string) {
	client := tc.client
	defer client.Close()
	be, err := dialBackend(tc.ctx, backendAddr, backendDial)
	if err != nil {
		return
	}
	defer be.Close()
	if p.proxyProtocol {
		client = &withoutProxyHeader{Conn: client}
	}
	pipe(client, be, nil, tc)
}

func (p *proxy) handleTCP(tc *tcpConn, backendAddr string) {
	client := tc.client
	defer client.Close()
	var first []byte
	be, err := dialBackend(tc.ctx, backendAddr, backendDial)
	if err == nil {
		// Awake: straight through, as it always went. The nudge does nothing
		// unless the server is on its way to sleep, which it then stops.
		p.waker.trigger(tc.ip)
	} else {
		// Asleep: a port scan wakes nothing (firstMove).
		var ok bool
		if ok, first = firstMove(client); !ok {
			return
		}
		if !p.waker.trigger(tc.ip) {
			return // it wakes nothing for now: no wait for a server that stays asleep
		}
		if be = p.dialTCP(tc.ctx, backendAddr); be == nil {
			return // server never came up within the budget; client retries
		}
	}
	defer be.Close()
	if !p.sendProxyHeader(be, client) {
		return
	}
	p.activity.inc()
	defer p.activity.dec()
	if len(first) > 0 {
		if _, err := be.Write(first); err != nil {
			return
		}
		p.activity.touch()
	}
	pipe(client, be, p.activity, tc)
}

// dialTCP dials the backend, retrying within the budget while the woken server
// starts up. Returns nil if it never becomes reachable.
func (p *proxy) dialTCP(ctx context.Context, addr string) net.Conn {
	deadline := time.Now().Add(p.dialBudget)
	for {
		c, err := dialBackend(ctx, addr, 3*time.Second)
		if err == nil {
			return c
		}
		if ctx.Err() != nil {
			return nil // the connection gave its place, or closed
		}
		if time.Now().After(deadline) {
			log.Printf("activator: backend %s unreachable within budget: %v", addr, err)
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// dialBackend dials the server within timeout, giving up as soon as ctx is
// done: a connection that gave its place must not keep waiting for a server
// to wake, unseen by the proxy's count.
func dialBackend(ctx context.Context, addr string, timeout time.Duration) (net.Conn, error) {
	d := net.Dialer{Timeout: timeout}
	return d.DialContext(ctx, "tcp", addr)
}

// pipe copies between a client and the server until either side closes,
// then closes both, reporting every chunk that moves in either direction as
// activity, and on tc when the server last sent. With no act the connection is
// not a player's: what the server answers it does not keep its place in a full
// table.
func pipe(client, server net.Conn, act *activity, tc *tcpConn) {
	served := tc
	if act == nil {
		served = nil
	}
	// A connection that gives its place ends on both sides: a copy blocked
	// on a server that reads nothing would outlive the client's side.
	stop := context.AfterFunc(tc.ctx, func() {
		_ = client.Close()
		_ = server.Close()
	})
	defer stop()
	a, b := client, server
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn, served *tcpConn) {
		_, _ = io.Copy(dst, touchReader{r: src, act: act, served: served})
		done <- struct{}{}
	}
	go cp(a, b, served)
	go cp(b, a, nil)
	<-done
	_ = a.Close()
	_ = b.Close()
}

// touchReader reports every read that returned bytes as activity, and as the
// server sending on served when it reads the server's side.
type touchReader struct {
	r      io.Reader
	act    *activity
	served *tcpConn
}

func (t touchReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if n > 0 {
		if t.act != nil {
			t.act.touch()
		}
		if t.served != nil {
			t.served.lastServer.Store(time.Now().UnixNano())
		}
	}
	return n, err
}

// tcpConn is one client's TCP connection through the proxy.
type tcpConn struct {
	client net.Conn
	ip     string
	opened time.Time
	// ctx is done once the connection gave its place or closed, so a handler
	// waiting for the server stops at once.
	ctx    context.Context
	cancel context.CancelFunc
	// lastServer is when the server last sent a player something on it (Unix
	// nanoseconds), 0 until it has.
	lastServer atomic.Int64
	// gaveWay is set when it gave its place to a newcomer, which took its slot;
	// gaveCount when the newcomer took its address's count as well.
	gaveWay   bool
	gaveCount bool
}

// tcpTable is the TCP connections the proxy carries.
type tcpTable struct {
	mu    sync.Mutex
	conns map[*tcpConn]struct{}
}

// tcpLiveWindow is how recently the server must have sent on a connection
// for it to keep its place when every slot is taken. Game servers that keep
// a session send at least that often (Minecraft's keepalive is every 15 s).
const tcpLiveWindow = 30 * time.Second

func (p *proxy) tcpLiveFor() time.Duration {
	if p.tcpLive > 0 {
		return p.tcpLive
	}
	return tcpLiveWindow
}

// admitTCP carries a new connection from ip, or returns nil when it is turned
// away.
//
// Once every slot was taken, every newcomer was turned away, and one source
// could take them all -- by default one address may, so players behind a
// NAT, a Velocity proxy or a DDoS filter are never refused -- and hold them
// with connections that say nothing. A newcomer now takes the place of a
// connection the server is not talking to: one it has never sent on, else
// one it has said nothing on for the live window, from the source holding
// the most connections first. A connection the server is talking to is never
// taken, and nothing changes while there is room.
//
// An address at its own limit is held to the same rule: the newcomer takes
// the place of that address's own silent connection. By default an address may
// hold every slot, so refusing it first left players who share one (a load
// balancer, a filter, a NAT) out while silent connections kept theirs.
func (p *proxy) admitTCP(c net.Conn, ip string, now time.Time) *tcpConn {
	perIP := p.tcpPerIPLimit
	if perIP <= 0 {
		perIP = maxTCPPerIP
	}
	t := &p.tcp
	t.mu.Lock()
	defer t.mu.Unlock()
	counted := p.tcpByIP.acquire(ip, perIP)
	if !counted || !p.takeTCPSlot() {
		victim := p.tcpVictimLocked(now, ip, !counted)
		if victim == nil {
			if counted {
				p.tcpByIP.release(ip)
			}
			return nil
		}
		// The newcomer takes the victim's slot, and its address's count when
		// the address has none left: the victim's own release gives back
		// only what the newcomer did not take.
		delete(t.conns, victim)
		victim.gaveWay, victim.gaveCount = true, !counted
		victim.cancel()
		_ = victim.client.Close()
		p.gaveWayTCP(victim.ip)
	}
	tc := &tcpConn{client: c, ip: ip, opened: now}
	tc.ctx, tc.cancel = context.WithCancel(context.Background())
	if t.conns == nil {
		t.conns = map[*tcpConn]struct{}{}
	}
	t.conns[tc] = struct{}{}
	return tc
}

func (p *proxy) takeTCPSlot() bool {
	limit := p.tcpConnLimit
	if limit <= 0 {
		limit = maxTCPConns
	}
	for {
		n := p.tcpConns.Load()
		if n >= limit {
			return false
		}
		if p.tcpConns.CompareAndSwap(n, n+1) {
			return true
		}
	}
}

// tcpVictimLocked picks the connection a newcomer from ip takes the place
// of, nil when there is none it may take. Called with the table locked.
//
// Only the newcomer's own source, or one holding more than its fair share --
// every slot divided among the sources, the newcomer's counted, and at least
// one -- gives way: one address that takes the proxy loses connections to a
// newcomer, while many addresses holding a connection each turn it away
// rather than cut a player off. Within those, the source holding the most
// gives way first. With own set, only the newcomer's source gives way: it is
// at its own limit, and another's connection would not make room for it.
func (p *proxy) tcpVictimLocked(now time.Time, ip string, own bool) *tcpConn {
	held := map[string]int{}
	for c := range p.tcp.conns {
		held[c.ip]++
	}
	sources := len(held)
	if _, ok := held[ip]; !ok {
		sources++
	}
	limit := int(p.tcpConnLimit)
	if limit <= 0 {
		limit = maxTCPConns
	}
	fair := max(1, limit/sources)
	window := p.tcpLiveFor().Nanoseconds()
	var victim *tcpConn
	for c := range p.tcp.conns {
		if c.ip != ip && (own || held[c.ip] <= fair) {
			continue
		}
		last := c.lastServer.Load()
		if last != 0 && now.UnixNano()-last <= window {
			continue // the server is talking to it
		}
		if victim == nil || held[c.ip] > held[victim.ip] ||
			(held[c.ip] == held[victim.ip] && staler(c, victim)) {
			victim = c
		}
	}
	return victim
}

// staler reports whether a has waited longer than b for the server: never
// sent on before sent on, then the older.
func staler(a, b *tcpConn) bool {
	la, lb := a.lastServer.Load(), b.lastServer.Load()
	switch {
	case la == 0 && lb != 0:
		return true
	case la != 0 && lb == 0:
		return false
	case la == 0:
		return a.opened.Before(b.opened)
	}
	return la < lb
}

// releaseConn gives back what tc holds once its handler is done: its
// address's count and its slot, unless it gave them to a newcomer.
func (p *proxy) releaseConn(tc *tcpConn) {
	tc.cancel()
	p.tcp.mu.Lock()
	delete(p.tcp.conns, tc)
	gave, gaveCount := tc.gaveWay, tc.gaveCount
	p.tcp.mu.Unlock()
	if !gaveCount {
		p.tcpByIP.release(tc.ip)
	}
	if !gave {
		p.tcpConns.Add(-1)
	}
}

// gaveWayTCP logs, at most once every 30 seconds, that a full proxy made a
// connection give its place.
func (p *proxy) gaveWayTCP(ip string) {
	now := time.Now().Unix()
	last := p.evictedLogged.Load()
	if now-last >= 30 && p.evictedLogged.CompareAndSwap(last, now) {
		log.Printf("activator: the TCP connections are all taken, or all those of an address; connections the server is not talking to give their place to new ones (the latest from %s)", ip)
	}
}

// ---- UDP ----

// udpFlow is one client's flow through one listener, and the socket that
// carries it to the server.
type udpFlow struct {
	pc      *net.UDPConn // the listener the client writes to
	caddr   *net.UDPAddr
	ip      string // what the flow counts against (sourceIP)
	backend *net.UDPConn
	// lastSeen is when either side last sent on the flow.
	lastSeen time.Time
	// player is set by the flow's first player packet (wakeGate.playerPacket):
	// until then it is a query, which neither wakes the server nor keeps it up.
	player bool
	// asked is when the flow last asked for the server to be woken.
	asked time.Time
	// lastKind is the kind of the client's last datagram, lastNonGame when it
	// last sent a query, a ping or a handshake, and nonGame whether it has since
	// the server's last datagram.
	lastKind    packetKind
	lastNonGame time.Time
	nonGame     bool
	// lastReply is when the server last answered on this flow; lastLive is when
	// it last sent a player something while the client's last datagram was a
	// game's (packetOther), it had sent nothing else for udpNonGameQuiet, and
	// the server had answered since it last did. An answer to a query, a ping or
	// a handshake -- which a forged source gets as well, even with a game
	// datagram sent behind it -- is the server's first datagram after it, and
	// any more of it come within the window: they prove no game.
	lastReply time.Time
	lastLive  time.Time
	elem      *list.Element
	in        *list.List // which of udpTable's lists holds elem
	gone      bool       // out of the table: its slot is free and its socket closed
}

type udpKey struct {
	pc   *net.UDPConn
	addr string
}

// udpTable is every UDP flow the proxy carries, on all its listeners: they
// share one budget, so room is found in one place.
type udpTable struct {
	mu    sync.Mutex
	flows map[udpKey]*udpFlow
	// queries holds the flows that have sent no player packet yet, and pending
	// those that have but that the server has not answered as a game: both
	// with the one whose client wrote longest ago first. live holds the
	// others, the one the server answered longest ago first.
	queries list.List
	pending list.List
	live    list.List
}

const (
	udpIdle = 60 * time.Second
	// udpLiveWindow is how recently the server must have answered a player's
	// flow for it to keep its place when the table is full. A game server sends
	// a connected client something every second or few (state, keepalives): a
	// flow it has said nothing to for this long carries no game.
	udpLiveWindow = 10 * time.Second
	// maxUDPFlows is how many flows the proxy carries in all. A flow holds a
	// socket and the goroutine waiting on it, and no buffer while it waits
	// (readDatagram): 2048 fit the 64 MiB pod beside the TCP connections.
	maxUDPFlows = 2048
	// udpNonGameQuiet is how long after a client's query, ping or handshake
	// the server's datagrams on that flow still count as answers to it.
	udpNonGameQuiet = 2 * time.Second
	// udpResolveEvery is how long a listener reuses its backend's address
	// before looking it up again; a lookup per new flow put the DNS server
	// behind every datagram from a new source.
	udpResolveEvery = 30 * time.Second
)

const (
	// maxTCPConns is how many TCP connections the proxy holds at once, whoever
	// opens them: 256 of them are about 16 MiB of the pod's 64.
	maxTCPConns = 256
	// maxTCPPerIP and maxUDPPerIP are how many one source address may hold by
	// default: the proxy's whole budget. Players behind a Velocity or BungeeCord
	// proxy, a NAT or a DDoS filter all arrive from one address, so a lower default
	// turns the thirty-third of them away. A server that wants an address held to
	// less sets QUETZAL_MAX_PER_ADDRESS (its "connections per address" setting).
	maxTCPPerIP = maxTCPConns
	maxUDPPerIP = maxUDPFlows
)

// sourceCount counts what each source address holds. The zero value is ready.
type sourceCount struct {
	mu sync.Mutex
	n  map[string]int
}

// acquire takes a slot for ip, or reports that it already holds limit of them.
func (c *sourceCount) acquire(ip string, limit int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n == nil {
		c.n = map[string]int{}
	}
	if c.n[ip] >= limit {
		return false
	}
	c.n[ip]++
	return true
}

func (c *sourceCount) release(ip string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n[ip] <= 1 {
		delete(c.n, ip)
		return
	}
	c.n[ip]--
}

// sourceIP names the source of a peer for counting: its address without the port,
// and for IPv6 the /64 it is in. An IPv6 subscriber is given a /64 and can take
// 2^64 addresses from it, so counting by whole address would let one of them fill
// the proxy as easily as no limit at all.
func sourceIP(a net.Addr) string {
	ip := sourceAddr(a)
	if v6 := net.ParseIP(ip); v6 != nil && v6.To4() == nil {
		return v6.Mask(net.CIDRMask(64, 128)).String() + "/64"
	}
	return ip
}

// sourceAddr is the address of a peer without its port (IPv6 included).
func sourceAddr(a net.Addr) string {
	switch v := a.(type) {
	case nil:
		return ""
	case *net.TCPAddr:
		if v == nil {
			return ""
		}
		return v.IP.String()
	case *net.UDPAddr:
		if v == nil {
			return ""
		}
		return v.IP.String()
	}
	host, _, err := net.SplitHostPort(a.String())
	if err != nil {
		return a.String()
	}
	return host
}

// refused logs that a limit turned a connection away, at most once every 30
// seconds: under the flood the limit is there for, a line each would be the flood.
func (p *proxy) refused(kind, ip string) {
	now := time.Now().Unix()
	last := p.refusedLogged.Load()
	if now-last >= 30 && p.refusedLogged.CompareAndSwap(last, now) {
		log.Printf("activator: refusing %s connections (limit reached); the latest from %s", kind, ip)
	}
}

func (p *proxy) udpLimit() int {
	limit := int(p.udpFlowLimit)
	if limit <= 0 || limit > maxUDPFlows {
		limit = maxUDPFlows
	}
	return limit
}

func (p *proxy) liveWindow() time.Duration {
	if p.udpLive > 0 {
		return p.udpLive
	}
	return udpLiveWindow
}

// room reports whether a new flow fits the table, and the flow that has to
// give it its place when the table is full. Called with the table locked.
//
// A full table used to turn every newcomer away, and anyone could keep it
// full: one datagram a minute held a place, and source addresses cost a
// spoofer nothing. A newcomer now takes the place of a flow that carries no
// game: one that only queried, else one the server has not answered as a
// game (each the one whose client wrote longest ago first: a player waiting
// for the server to wake keeps writing), else one the server has said nothing
// to for liveWindow. A flow the server is talking to is never taken, and
// nothing changes while there is room. To keep newcomers out, a spoofer has
// to make the server itself answer a game datagram on each of the table's
// flows every liveWindow.
//
// atLimit says that the newcomer's address, ip, holds all it may: the flow
// that gives its place is then one of its own, chosen the same way.
func (p *proxy) room(now time.Time, ip string, atLimit bool) (ok bool, victim *udpFlow) {
	t := &p.udp
	if !atLimit && len(t.flows) < p.udpLimit() {
		return true, nil
	}
	for _, l := range []*list.List{&t.queries, &t.pending, &t.live} {
		for e := l.Front(); e != nil; e = e.Next() {
			f := e.Value.(*udpFlow)
			if l == &t.live && now.Sub(f.lastLive) <= p.liveWindow() {
				break // and so are those after it: the server is talking to them
			}
			if !atLimit || f.ip == ip {
				return true, f
			}
		}
	}
	return false, nil
}

// openFlowLocked adds a flow for the client at key, or returns nil when it
// is turned away. Called with the table locked.
func (p *proxy) openFlowLocked(key udpKey, caddr *net.UDPAddr, raddr *net.UDPAddr, now time.Time) *udpFlow {
	t := &p.udp
	if t.flows == nil {
		t.flows = map[udpKey]*udpFlow{}
	}
	ip := sourceIP(caddr)
	perIP := p.udpPerIPLimit
	if perIP <= 0 {
		perIP = maxUDPPerIP
	}
	counted := p.udpByIP.acquire(ip, perIP)
	uncount := func() {
		if counted {
			p.udpByIP.release(ip)
		}
	}
	ok, victim := p.room(now, ip, !counted)
	if !ok {
		uncount()
		p.refused("udp", ip)
		return nil
	}
	be, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		uncount()
		return nil
	}
	if victim != nil {
		p.dropLocked(victim)
		p.gaveWay(victim.ip)
	}
	if !counted {
		p.udpByIP.acquire(ip, perIP) // the place the victim, of the same address, just gave
	}
	f := &udpFlow{pc: key.pc, caddr: caddr, ip: ip, backend: be, lastSeen: now, in: &t.queries}
	f.elem = t.queries.PushBack(f)
	t.flows[key] = f
	p.udpFlows.Add(1)
	p.activity.inc()
	go p.udpBackToClient(f)
	return f
}

// dropLocked takes f out of the table, once, freeing its slot and closing its
// socket (its reader then returns). Called with the table locked.
func (p *proxy) dropLocked(f *udpFlow) {
	if f.gone {
		return
	}
	f.gone = true
	t := &p.udp
	if cur := t.flows[udpKey{f.pc, f.caddr.String()}]; cur == f {
		delete(t.flows, udpKey{f.pc, f.caddr.String()})
	}
	f.in.Remove(f.elem)
	_ = f.backend.Close()
	p.udpByIP.release(f.ip)
	p.udpFlows.Add(-1)
	p.activity.dec()
}

func (p *proxy) dropFlow(f *udpFlow) {
	p.udp.mu.Lock()
	defer p.udp.mu.Unlock()
	p.dropLocked(f)
}

// gaveWay logs, at most once every 30 seconds, that a full table made a flow
// give its place to a newcomer.
func (p *proxy) gaveWay(ip string) {
	now := time.Now().Unix()
	last := p.evictedLogged.Load()
	if now-last >= 30 && p.evictedLogged.CompareAndSwap(last, now) {
		log.Printf("activator: the UDP flows are all taken, or all those of an address; flows the server is not answering give their place to new ones (the latest from %s)", ip)
	}
}

// pongWait is how long a RakNet ping waits for the server's own pong before the
// activator answers that it sleeps.
const pongWait = 500 * time.Millisecond

// udpAskAgain is how long a player's flow waits before it asks again for a
// server that has not answered it. The waker's cooldown holds back those that
// follow a callback the panel took.
const udpAskAgain = 2 * time.Second

func (p *proxy) serveUDP(pc *net.UDPConn, backendAddr string) {
	defer pc.Close()
	done := make(chan struct{})
	defer func() {
		close(done)
		p.udp.mu.Lock()
		defer p.udp.mu.Unlock()
		for k, f := range p.udp.flows {
			if k.pc == pc {
				p.dropLocked(f)
			}
		}
	}()
	go p.sweepUDP(pc, done)

	var raddr *net.UDPAddr
	var resolved time.Time
	buf := make([]byte, 64*1024)
	failed := 0
	for {
		n, caddr, err := pc.ReadFromUDP(buf)
		if err != nil {
			if !acceptPause(err, &failed) {
				return
			}
			continue
		}
		failed = 0
		key := udpKey{pc, caddr.String()}
		kind := classifyUDP(buf[:n])
		now := time.Now()
		p.udp.mu.Lock()
		f := p.udp.flows[key]
		if f == nil {
			if raddr == nil || now.Sub(resolved) > udpResolveEvery {
				// Looked up outside the lock, and again whenever it fails, so a
				// backend Service not resolvable yet at startup kills nothing.
				p.udp.mu.Unlock()
				a, rerr := net.ResolveUDPAddr("udp", backendAddr)
				if rerr == nil {
					raddr, resolved = a, now
				} else if raddr == nil {
					continue
				}
				p.udp.mu.Lock()
			}
			if f = p.openFlowLocked(key, caddr, raddr, now); f == nil {
				p.udp.mu.Unlock()
				continue
			}
		}
		f.lastSeen = now
		f.lastKind = kind
		if kind != packetOther {
			f.lastNonGame = now
			f.nonGame = true
		}
		// A query neither wakes the server nor keeps it up; the first player
		// packet of a flow wakes it, whether the flow opened with one or with
		// a query (a client refreshing the server list before joining).
		// One whose server has not answered yet asks again as it writes: the first
		// callback may have failed.
		if first := !f.player; p.gate.playerPacket(kind) && (first || f.lastReply.IsZero() && now.Sub(f.asked) >= udpAskAgain) {
			f.player, f.asked = true, now
			// Aside: the callback may take seconds to answer, and the table is
			// locked. The waker's cooldown lets one through at a time.
			//
			// For no source: a datagram's is whatever its sender wrote there. Counted,
			// forged ones would use up the wakes of a player, and lock them out.
			go p.waker.trigger("")
			if first {
				p.udp.queries.Remove(f.elem)
				f.elem, f.in = p.udp.pending.PushBack(f), &p.udp.pending
			}
		}
		if f.in != &p.udp.live {
			f.in.MoveToBack(f.elem)
		}
		if f.player {
			p.activity.touch()
		}
		be := f.backend
		data := append([]byte(nil), buf[:n]...) // copy: buf is reused
		p.udp.mu.Unlock()
		sent := time.Now()
		_, _ = be.Write(data)
		if kind == packetPing && p.pongs.take(f.ip, now) {
			if pong := p.bedrock.asleep(data); pong != nil {
				time.AfterFunc(pongWait, func() {
					p.udp.mu.Lock()
					answered := f.lastReply.After(sent)
					p.udp.mu.Unlock()
					if !answered {
						_, _ = pc.WriteToUDP(pong, caddr)
					}
				})
			}
		}
	}
}

// udpBackToClient relays the server's datagrams on one flow back to its client,
// and takes the flow out of the table when its socket closes or goes quiet.
func (p *proxy) udpBackToClient(f *udpFlow) {
	defer p.dropFlow(f)
	for {
		_ = f.backend.SetReadDeadline(time.Now().Add(udpIdle + 10*time.Second))
		b, err := readDatagram(f.backend)
		if err != nil {
			return
		}
		// The flow's state first: once the client has the answer it may write
		// again, or a newcomer arrive, and both must find the flow live.
		now := time.Now()
		p.udp.mu.Lock()
		player := false
		if !f.gone {
			f.lastSeen, f.lastReply = now, now
			player = f.player
			game := f.player && f.lastKind == packetOther && !f.nonGame && now.Sub(f.lastNonGame) > udpNonGameQuiet
			f.nonGame = false
			if game {
				f.lastLive = now
				if f.in == &p.udp.live {
					p.udp.live.MoveToBack(f.elem)
				} else {
					f.in.Remove(f.elem)
					f.elem, f.in = p.udp.live.PushBack(f), &p.udp.live
				}
			}
		}
		p.udp.mu.Unlock()
		_, _ = f.pc.WriteToUDP(b, f.caddr)
		p.bedrock.remember(b)
		putDatagram(b)
		if player {
			p.activity.touch()
		}
	}
}

// sweepUDP expires a listener's idle flows.
func (p *proxy) sweepUDP(pc *net.UDPConn, done <-chan struct{}) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
		}
		p.udp.mu.Lock()
		for k, f := range p.udp.flows {
			if k.pc == pc && time.Since(f.lastSeen) > udpIdle {
				p.dropLocked(f)
			}
		}
		p.udp.mu.Unlock()
	}
}
