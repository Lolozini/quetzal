package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// mcHandshakeBytes is what a Minecraft client sends first.
func mcHandshakeBytes(protocol int32, addr string, port uint16, next int32) []byte {
	body := appendVarInt(nil, protocol)
	body = appendString(body, addr)
	body = binary.BigEndian.AppendUint16(body, port)
	body = appendVarInt(body, next)
	var b bytes.Buffer
	_ = writePacket(&b, 0, body)
	return b.Bytes()
}

func mcLoginStart(name string) []byte {
	var b bytes.Buffer
	body := appendString(nil, name)
	body = append(body, make([]byte, 16)...) // the player's UUID
	_ = writePacket(&b, 0, body)
	return b.Bytes()
}

func TestReadMCHandshake(t *testing.T) {
	status := mcHandshakeBytes(767, "play.example.com", 25565, mcStateStatus)
	h, err := readMCHandshake(bytes.NewReader(status))
	if err != nil {
		t.Fatalf("status handshake: %v", err)
	}
	if h.protocol != 767 || h.address != "play.example.com" || h.port != 25565 || h.joining() {
		t.Errorf("parsed %s, joining=%v", h, h.joining())
	}
	if !bytes.Equal(h.raw, status) {
		t.Error("the raw packet must be kept whole, to replay to the server")
	}
	for _, next := range []int32{mcStateLogin, mcStateTransfer} {
		h, err := readMCHandshake(bytes.NewReader(mcHandshakeBytes(767, "x", 25565, next)))
		if err != nil || !h.joining() {
			t.Errorf("state %d: %v, joining=%v; want a player joining", next, err, h != nil && h.joining())
		}
	}

	// What scanners and stray clients send is not a handshake.
	oversized := appendVarInt(nil, mcMaxHandshake+1)
	trailing := append([]byte(nil), status...)
	trailing[0]++ // one more byte than the fields use
	trailing = append(trailing, 0)
	for name, in := range map[string][]byte{
		"nothing":       {},
		"an HTTP probe": []byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n"),
		"a TLS hello":   {0x16, 0x03, 0x01, 0x00, 0xa5, 0x01, 0x00},
		"a legacy ping": {0xfe, 0x01, 0xfa},
		"a huge length": oversized,
		"another state": mcHandshakeBytes(767, "x", 25565, 4),
		"extra bytes":   trailing,
	} {
		if _, err := readMCHandshake(bytes.NewReader(in)); err == nil {
			t.Errorf("%s was taken for a handshake", name)
		}
	}
}

// countingWaker counts wakes.
func countingWaker() (*waker, *atomic.Int32) {
	var n atomic.Int32
	return &waker{post: func(string) error { n.Add(1); return nil }}, &n
}

func listen(t *testing.T) (net.Listener, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	return ln, port
}

func dial(t *testing.T, addr string) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	return c
}

// pingStatus runs a server-list ping and returns the MOTD and whether the pong
// came back.
func pingStatus(t *testing.T, c net.Conn) (motd string, pong bool) {
	t.Helper()
	_, _ = c.Write(mcHandshakeBytes(767, "x", 25565, mcStateStatus))
	var req bytes.Buffer
	_ = writePacket(&req, 0, nil)
	_, _ = c.Write(req.Bytes())
	id, body, _, err := readPacket(c, 1<<16)
	if err != nil || id != 0 {
		t.Fatalf("status response: id %d, %v", id, err)
	}
	js, err := readString(bytes.NewReader(body), 1<<16)
	if err != nil {
		t.Fatalf("status JSON: %v", err)
	}
	var st struct {
		Version     struct{ Protocol int32 }
		Description struct{ Text string }
	}
	if err := json.Unmarshal([]byte(js), &st); err != nil {
		t.Fatalf("status JSON %q: %v", js, err)
	}
	if st.Version.Protocol != 767 {
		t.Errorf("the status names protocol %d, want the client's own", st.Version.Protocol)
	}
	var ping bytes.Buffer
	_ = writePacket(&ping, 1, []byte{1, 2, 3, 4, 5, 6, 7, 8})
	_, _ = c.Write(ping.Bytes())
	id, body, _, err = readPacket(c, 64)
	return st.Description.Text, err == nil && id == 1 && bytes.Equal(body, []byte{1, 2, 3, 4, 5, 6, 7, 8})
}

// joinAndReadReason logs in and returns the disconnect message.
func joinAndReadReason(t *testing.T, c net.Conn) string {
	t.Helper()
	_, _ = c.Write(mcHandshakeBytes(767, "x", 25565, mcStateLogin))
	_, _ = c.Write(mcLoginStart("Steve"))
	id, body, _, err := readPacket(c, 1<<16)
	if err != nil || id != 0 {
		t.Fatalf("login disconnect: id %d, %v", id, err)
	}
	js, _ := readString(bytes.NewReader(body), 1<<16)
	var reason struct{ Text string }
	_ = json.Unmarshal([]byte(js), &reason)
	return reason.Text
}

func eventually(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met in time")
}

// A sleeping Minecraft server used to be woken by any TCP connection, so every
// scanner on the internet kept it cycling awake. Only a player joining wakes it
// now; the server list shows it asleep.
func TestDropWakesOnlyOnAMinecraftLogin(t *testing.T) {
	ln, port := listen(t)
	w, wakes := countingWaker()
	go dropListen(ln, port, w, wakeGate{protocol: "minecraft", gamePort: port})
	addr := ln.Addr().String()

	// A bare connect, an HTTP probe and a legacy ping wake nothing.
	c := dial(t, addr)
	_ = c.Close()
	c = dial(t, addr)
	_, _ = io.WriteString(c, "GET / HTTP/1.1\r\n\r\n")
	_, _ = io.ReadAll(c) // closed by the activator
	_ = c.Close()
	c = dial(t, addr)
	_, _ = c.Write([]byte{0xfe, 0x01, 0xfa})
	_, _ = io.ReadAll(c)
	_ = c.Close()

	// A server-list ping is answered, and wakes nothing.
	c = dial(t, addr)
	motd, pong := pingStatus(t, c)
	_ = c.Close()
	if motd != mcAsleepMOTD || !pong {
		t.Errorf("status: motd %q, pong %v", motd, pong)
	}
	time.Sleep(50 * time.Millisecond)
	if n := wakes.Load(); n != 0 {
		t.Fatalf("%d wakes before any player joined", n)
	}

	// A player joining wakes it, and is told to come back.
	c = dial(t, addr)
	if reason := joinAndReadReason(t, c); reason != mcWakingReason {
		t.Errorf("disconnect reason %q", reason)
	}
	_ = c.Close()
	eventually(t, func() bool { return wakes.Load() == 1 })
}

// The player's name is whatever the client sent: a line break in it must not
// forge a log entry, nor an escape sequence reach an operator's terminal.
func TestDropLogsTheLoginNameQuoted(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	name := "x\n2026/12/07 03:14:15 forged\x1b[2J"
	client, server := net.Pipe()
	w, wakes := countingWaker()
	done := make(chan struct{})
	go func() { dropMinecraft(server, w); close(done) }()
	_ = client.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = client.Write(mcHandshakeBytes(767, "x", 25565, mcStateLogin))
	_, _ = client.Write(mcLoginStart(name))
	_, _ = io.ReadAll(client) // the disconnect, then closed by the activator
	_ = client.Close()
	<-done
	log.SetOutput(os.Stderr) // nothing more is written to logged after this
	out := logged.String()

	if wakes.Load() != 1 {
		t.Errorf("%d wakes, want 1", wakes.Load())
	}
	if !strings.Contains(out, strconv.Quote(name)+" joining from") {
		t.Errorf("the name is not logged quoted: %q", out)
	}
	if strings.Contains(out, "\n2026/12/07 03:14:15 forged") || strings.ContainsRune(out, '\x1b') {
		t.Errorf("the name was logged raw: %q", out)
	}
}

// On a Minecraft server, the other ports (RCON, query) are not a player.
func TestDropIgnoresTheOtherPortsOfAMinecraftServer(t *testing.T) {
	ln, port := listen(t)
	w, wakes := countingWaker()
	go dropListen(ln, port, w, wakeGate{protocol: "minecraft", gamePort: "25565"})
	c := dial(t, ln.Addr().String())
	_, _ = c.Write(mcHandshakeBytes(767, "x", 25565, mcStateLogin))
	_, _ = io.ReadAll(c)
	_ = c.Close()
	time.Sleep(50 * time.Millisecond)
	if n := wakes.Load(); n != 0 {
		t.Errorf("%d wakes from the RCON port", n)
	}
}

// A full pool closed every newcomer unread, and a silent connection holds its
// place for mcTimeout without waking anything: maxPending of them, renewed
// every few seconds, kept every player from waking the server. A newcomer now
// takes the place of an older connection.
func TestDropSilentConnectionsCannotKeepAPlayerOut(t *testing.T) {
	ln, port := listen(t)
	w, wakes := countingWaker()
	go dropListen(ln, port, w, wakeGate{protocol: "minecraft", gamePort: port})
	addr := ln.Addr().String()

	for i := 0; i < maxPending; i++ {
		c := dial(t, addr)
		t.Cleanup(func() { _ = c.Close() })
	}
	c := dial(t, addr)
	defer c.Close()
	if reason := joinAndReadReason(t, c); reason != mcWakingReason {
		t.Errorf("disconnect reason %q", reason)
	}
	eventually(t, func() bool { return wakes.Load() == 1 })
}

// fakeConn is a connection from a given address that records being closed.
type fakeConn struct {
	net.Conn
	from   net.Addr
	closed bool
}

func (c *fakeConn) RemoteAddr() net.Addr { return c.from }
func (c *fakeConn) Close() error         { c.closed = true; return nil }

func connFrom(ip string) *fakeConn {
	return &fakeConn{from: &net.TCPAddr{IP: net.ParseIP(ip), Port: 40000}}
}

func TestPendingMakesRoomFromTheBusiestSource(t *testing.T) {
	// Players behind one proxy or NAT keep the whole pool while nobody else
	// competes for it.
	var p pending
	var proxied []*pendingConn
	for i := 0; i < maxPending; i++ {
		proxied = append(proxied, p.admit(connFrom("192.0.2.1")))
	}
	for _, e := range proxied {
		if e.conn.(*fakeConn).closed {
			t.Fatal("a connection was closed while the pool had room")
		}
		p.done(e)
	}
	if len(p.conns) != 0 {
		t.Fatalf("%d connections still held after they were all done", len(p.conns))
	}

	// A flood from another address that fills the pool and keeps coming closes
	// its own connections, oldest first, and never the player's.
	player := connFrom("192.0.2.10")
	p.admit(player)
	var flood []*pendingConn
	for i := 0; i < 3*maxPending; i++ {
		flood = append(flood, p.admit(connFrom("198.51.100.7")))
	}
	if player.closed {
		t.Fatal("a flood from another address closed the player's connection")
	}
	for i, e := range flood {
		if want := i < len(flood)-(maxPending-1); e.conn.(*fakeConn).closed != want {
			t.Fatalf("flood connection %d: closed %v, want %v", i, !want, want)
		}
	}
	p.done(flood[0]) // closed to make room: its place is already gone
	if len(p.conns) != maxPending {
		t.Fatalf("the pool holds %d, want %d", len(p.conns), maxPending)
	}

	// When everyone shares one address, the oldest connection makes room for
	// the newcomer.
	var q pending
	var shared []*fakeConn
	for i := 0; i <= maxPending; i++ {
		c := connFrom("203.0.113.5")
		shared = append(shared, c)
		q.admit(c)
	}
	if !shared[0].closed || shared[maxPending].closed {
		t.Fatalf("one address: oldest closed %v, newcomer closed %v", shared[0].closed, shared[maxPending].closed)
	}
}

// Other games wake on any connection but a port scan: see
// TestDropIgnoresPortScans.
func TestDropWakesOnAnyConnectionForOtherGames(t *testing.T) {
	ln, port := listen(t)
	w, wakes := countingWaker()
	go dropListen(ln, port, w, wakeGate{})
	c := dial(t, ln.Addr().String())
	_, _ = c.Write([]byte("hello"))
	eventually(t, func() bool { return wakes.Load() == 1 })
	_ = c.Close()
}

// mcBackend is a stand-in game server that records what reaches it.
func mcBackend(t *testing.T) (addr string, got chan []byte) {
	t.Helper()
	ln, _ := listen(t)
	got = make(chan []byte, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(2 * time.Second))
				var buf bytes.Buffer
				_, err := io.Copy(&buf, c)
				var ne net.Error
				if err == nil || errors.As(err, &ne) {
					got <- buf.Bytes()
				}
			}()
		}
	}()
	return ln.Addr().String(), got
}

// closedAddr is an address nothing listens on: a sleeping server.
func closedAddr(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func TestProxyWhileTheServerSleeps(t *testing.T) {
	ln, port := listen(t)
	w, wakes := countingWaker()
	act := &activity{}
	p := &proxy{waker: w, activity: act, gate: wakeGate{protocol: "minecraft", gamePort: port}}
	go p.serveTCP(ln, closedAddr(t), port)

	c := dial(t, ln.Addr().String())
	motd, _ := pingStatus(t, c)
	_ = c.Close()
	if motd != mcAsleepMOTD {
		t.Errorf("a sleeping server's status: %q", motd)
	}
	if wakes.Load() != 0 {
		t.Fatal("a server-list ping woke the server")
	}

	c = dial(t, ln.Addr().String())
	if reason := joinAndReadReason(t, c); reason != mcWakingReason {
		t.Errorf("disconnect reason %q", reason)
	}
	_ = c.Close()
	eventually(t, func() bool { return wakes.Load() == 1 }) // the player's one
}

func TestProxyWhileTheServerIsUp(t *testing.T) {
	backend, got := mcBackend(t)
	ln, port := listen(t)
	w, wakes := countingWaker()
	act := &activity{}
	p := &proxy{waker: w, activity: act, gate: wakeGate{protocol: "minecraft", gamePort: port}}
	go p.serveTCP(ln, backend, port)

	// A server-list ping reaches the server whole, but is not activity: a
	// scanner polling the list must not keep the server awake.
	status := mcHandshakeBytes(767, "x", 25565, mcStateStatus)
	c := dial(t, ln.Addr().String())
	_, _ = c.Write(append(status, 0x01, 0x00))
	_ = c.(*net.TCPConn).CloseWrite()
	if b := <-got; !bytes.Equal(b, append(status, 0x01, 0x00)) {
		t.Errorf("the server received %x, want the ping as sent", b)
	}
	_ = c.Close()
	if act.seen.Load() || wakes.Load() != 0 {
		t.Errorf("a server-list ping counted: activity %v, wakes %d", act.seen.Load(), wakes.Load())
	}

	// A player's traffic reaches it and is activity.
	login := append(mcHandshakeBytes(767, "x", 25565, mcStateLogin), mcLoginStart("Steve")...)
	c = dial(t, ln.Addr().String())
	_, _ = c.Write(login)
	_ = c.(*net.TCPConn).CloseWrite()
	if b := <-got; !bytes.Equal(b, login) {
		t.Errorf("the server received %x, want the login as sent", b)
	}
	_ = c.Close()
	if !act.seen.Load() {
		t.Error("a player's traffic did not count as activity")
	}
}

// The status must be valid JSON whatever the MOTD holds.
func TestStatusIsJSON(t *testing.T) {
	var out bytes.Buffer
	in := bytes.NewReader([]byte{0x01, 0x00})
	h := &mcHandshake{protocol: 5}
	_ = serveMCStatus(struct {
		io.Reader
		io.Writer
	}{in, &out}, h)
	_, body, _, err := readPacket(&out, 1<<16)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	js, _ := readString(bytes.NewReader(body), 1<<16)
	if !json.Valid([]byte(js)) || !strings.Contains(js, `"protocol":5`) {
		t.Errorf("status %q", js)
	}
}

// Answers to a server list, or on a port that is not the game's, prove no game:
// those connections give their place in a full table, while a player's keeps it.
func TestAnsweredListsDoNotHoldPlaces(t *testing.T) {
	be := startEcho(t).Addr().String()
	for _, other := range []bool{false, true} {
		w, _ := countingWaker()
		p := &proxy{waker: w, activity: &activity{}, dialBudget: time.Second,
			gate: wakeGate{protocol: "minecraft", gamePort: "25565"}, tcpConnLimit: 3}
		game, _ := listen(t)
		go p.serveTCP(game, be, "25565")
		rcon, _ := listen(t)
		go p.serveTCP(rcon, be, "25575")
		addr, rconAddr := game.Addr().String(), rcon.Addr().String()
		open := func(from, to string, b []byte) (net.Conn, bool) {
			c := dialFrom(t, from, to)
			_, _ = c.Write(b)
			_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
			n, err := c.Read(make([]byte, 512))
			return c, err == nil && n > 0
		}
		player, ok := open("127.0.0.1", addr, mcHandshakeBytes(767, "x", 25565, 2))
		if !ok {
			t.Fatal("the player was not carried")
		}
		for range 2 {
			to, b := addr, mcHandshakeBytes(767, "x", 25565, 1)
			if other {
				to, b = rconAddr, []byte("auth")
			}
			if _, ok := open("127.0.0.1", to, b); !ok {
				t.Fatal("a connection under the limit was not carried")
			}
		}
		if _, ok := open("127.0.0.2", addr, mcHandshakeBytes(767, "x", 25565, 2)); !ok {
			t.Errorf("other port %v: answered connections that are no player's kept one out", other)
		}
		if !served(player) {
			t.Errorf("other port %v: the player's connection was cut", other)
		}
	}
}

// A player whose address has woken the server as often as it may is told so,
// in both modes: "waking up, reconnect in a minute" sent them round in circles.
func TestAPlayerOfARefusedAddressIsToldSo(t *testing.T) {
	refused := func() *waker {
		return &waker{cooldown: 15 * time.Second, post: func(string) error { return wakeLimited{time.Hour} }}
	}
	join := func(t *testing.T, addr string, w *waker) {
		t.Helper()
		// The first is the one the panel refuses: nothing may be known of it
		// yet, and it reads one or the other.
		c := dial(t, addr)
		_ = joinAndReadReason(t, c)
		_ = c.Close()
		eventually(t, func() bool { return w.refusing("127.0.0.1") })
		c = dial(t, addr)
		if reason := joinAndReadReason(t, c); reason != mcLimitedReason {
			t.Errorf("once it has: %q, want %q", reason, mcLimitedReason)
		}
		_ = c.Close()
	}
	t.Run("drop", func(t *testing.T) {
		ln, port := listen(t)
		w := refused()
		go dropListen(ln, port, w, wakeGate{protocol: "minecraft", gamePort: port})
		join(t, ln.Addr().String(), w)
	})
	t.Run("proxy", func(t *testing.T) {
		ln, port := listen(t)
		p := &proxy{waker: refused(), activity: &activity{}, gate: wakeGate{protocol: "minecraft", gamePort: port}}
		go p.serveTCP(ln, closedAddr(t), port)
		join(t, ln.Addr().String(), p.waker)
	})
}
