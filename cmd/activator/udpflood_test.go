package main

import (
	"bytes"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// udpBackend is a game server that answers the datagrams answer accepts with
// themselves and ignores the rest.
func udpBackend(t *testing.T, answer func([]byte) bool) *net.UDPConn {
	t.Helper()
	be, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := be.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if answer(buf[:n]) {
				_, _ = be.WriteToUDP(buf[:n], addr)
			}
		}
	}()
	return be
}

func answerAll([]byte) bool { return true }

func udpFront(t *testing.T, p *proxy, be *net.UDPConn) *net.UDPAddr {
	t.Helper()
	front, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = front.Close() })
	go p.serveUDP(front, be.LocalAddr().String())
	return front.LocalAddr().(*net.UDPAddr)
}

func udpClient(t *testing.T, front *net.UDPAddr) *net.UDPConn {
	t.Helper()
	c, err := net.DialUDP("udp", nil, front)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// carried says whether a datagram from c comes back through the proxy.
func carried(c *net.UDPConn, msg string, timeout time.Duration) bool {
	if _, err := c.Write([]byte(msg)); err != nil {
		return false
	}
	_ = c.SetReadDeadline(time.Now().Add(timeout))
	buf := make([]byte, 256)
	n, err := c.Read(buf)
	return err == nil && string(buf[:n]) == msg
}

func floodProxy(limit int32) *proxy {
	return &proxy{
		waker:        &waker{cooldown: time.Hour, post: func(string) error { return nil }},
		activity:     &activity{},
		udpFlowLimit: limit,
	}
}

// F4: one datagram from each of as many sources as the table had places held
// them all for a minute, and from then on every player's datagrams were
// dropped. A spoofer pays nothing for sources. Flows the server never answers
// now give their place to newcomers.
func TestSpoofedJunkCannotKeepAPlayerOut(t *testing.T) {
	be := udpBackend(t, func(b []byte) bool { return bytes.HasPrefix(b, []byte("join")) })
	const limit = 8
	p := floodProxy(limit)
	front := udpFront(t, p, be)
	for range limit * 4 {
		if _, err := udpClient(t, front).Write([]byte("junk")); err != nil {
			t.Fatal(err)
		}
	}
	if !waitFor(func() bool { return p.udpFlows.Load() == limit }, 2*time.Second) {
		t.Fatalf("flows = %d, want the table full at %d", p.udpFlows.Load(), limit)
	}
	if !carried(udpClient(t, front), "join", 2*time.Second) {
		t.Fatal("a player was kept out by flows the server never answered")
	}
	if got := p.udpFlows.Load(); got > limit {
		t.Errorf("flows = %d, past the limit of %d", got, limit)
	}
}

// A flow the server has said nothing to for the live window carries no game:
// it gives its place to a newcomer. Before that it keeps it.
func TestFlowsTheServerStoppedAnsweringGiveWay(t *testing.T) {
	be := udpBackend(t, answerAll)
	const limit = 4
	p := floodProxy(limit)
	p.udpLive = 300 * time.Millisecond
	front := udpFront(t, p, be)
	for i := range limit {
		if !carried(udpClient(t, front), "hello", 2*time.Second) {
			t.Fatalf("flow %d was not carried", i)
		}
	}
	if carried(udpClient(t, front), "early", 200*time.Millisecond) {
		t.Fatal("a newcomer took the place of a flow the server had just answered")
	}
	time.Sleep(400 * time.Millisecond)
	if !carried(udpClient(t, front), "late", 2*time.Second) {
		t.Fatal("flows the server stopped answering still kept a newcomer out")
	}
}

// A server-list query gets an answer, but carries no game: flows that only
// query give their place, however often they are answered.
func TestServerListQueriesDoNotHoldPlaces(t *testing.T) {
	be := udpBackend(t, answerAll)
	const limit = 4
	p := floodProxy(limit)
	front := udpFront(t, p, be)
	query := "\xff\xff\xff\xffTSource Engine Query\x00"
	for i := range limit {
		if !carried(udpClient(t, front), query, 2*time.Second) {
			t.Fatalf("query %d was not carried", i)
		}
	}
	if !carried(udpClient(t, front), "join", 2*time.Second) {
		t.Fatal("answered server-list queries kept a player out")
	}
}

// Players the server is talking to are never taken, whatever arrives: a
// flood of newcomers is turned away and every player's game goes on.
func TestPlayersTheServerTalksToKeepTheirPlaceUnderAFlood(t *testing.T) {
	be := udpBackend(t, answerAll)
	const limit = 4
	p := floodProxy(limit)
	front := udpFront(t, p, be)
	players := make([]*net.UDPConn, limit)
	for i := range players {
		players[i] = udpClient(t, front)
		if !carried(players[i], "hello", 2*time.Second) {
			t.Fatalf("player %d was not carried", i)
		}
	}
	stop := make(chan struct{})
	var lost atomic.Int32
	var wg sync.WaitGroup
	for _, c := range players {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if !carried(c, "tick", time.Second) {
					lost.Add(1)
				}
				time.Sleep(20 * time.Millisecond)
			}
		}()
	}
	var let atomic.Int32
	for range 200 {
		c := udpClient(t, front)
		if carried(c, "x", 5*time.Millisecond) {
			let.Add(1)
		}
	}
	close(stop)
	wg.Wait()
	if n := lost.Load(); n != 0 {
		t.Errorf("players lost %d exchanges to a flood of newcomers", n)
	}
	if n := let.Load(); n != 0 {
		t.Errorf("%d newcomers took a player's place", n)
	}
	if got := p.udpFlows.Load(); got != limit {
		t.Errorf("flows = %d, want the %d players", got, limit)
	}
}

// A RakNet handshake is answered whoever sends it, forged sources included:
// flows that only shake hands carry no game, and give their place.
func TestRakNetHandshakesDoNotHoldPlaces(t *testing.T) {
	be := udpBackend(t, answerAll)
	const limit = 4
	p := floodProxy(limit)
	front := udpFront(t, p, be)
	ocr1 := string(append(append([]byte{raknetOpenRequest1}, raknetMagic...), make([]byte, 32)...))
	for i := range limit {
		if !carried(udpClient(t, front), ocr1, 2*time.Second) {
			t.Fatalf("handshake %d was not carried", i)
		}
	}
	if !carried(udpClient(t, front), "join", 2*time.Second) {
		t.Fatal("answered handshakes kept a player out")
	}
}

// A player waiting for a sleeping server to answer keeps their place longer
// than a flow that only queried the server list.
func TestQueriesGiveWayBeforeAWaitingPlayer(t *testing.T) {
	be := udpBackend(t, func(b []byte) bool { return string(b) == "join" })
	p := floodProxy(2)
	front := udpFront(t, p, be)
	waiting := udpClient(t, front)
	if carried(waiting, "hello", 100*time.Millisecond) {
		t.Fatal("the server answered a datagram it ignores")
	}
	if carried(udpClient(t, front), "\xff\xff\xff\xffTSource Engine Query\x00", 100*time.Millisecond) {
		t.Fatal("the server answered a query it ignores")
	}
	if !carried(udpClient(t, front), "join", 2*time.Second) {
		t.Fatal("a newcomer was kept out")
	}
	p.udp.mu.Lock()
	defer p.udp.mu.Unlock()
	kept := false
	for _, f := range p.udp.flows {
		if f.caddr.String() == waiting.LocalAddr().String() {
			kept = true
		}
	}
	if !kept {
		t.Error("the waiting player gave their place before the query did")
	}
}

// A forged source cannot pass a handshake's answer for a game's by sending a
// game datagram right behind the handshake, before the answer arrives.
func TestAHandshakeAnswerDoesNotCountForTheDatagramBehindIt(t *testing.T) {
	be, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := be.ReadFromUDP(buf)
			if err != nil {
				return
			}
			msg := append([]byte(nil), buf[:n]...)
			switch {
			case classifyUDP(msg) == packetJoin: // answered, a little late
				time.AfterFunc(50*time.Millisecond, func() { _, _ = be.WriteToUDP(msg, addr) })
			case string(msg) == "join":
				_, _ = be.WriteToUDP(msg, addr)
			}
		}
	}()
	const limit = 4
	p := floodProxy(limit)
	front := udpFront(t, p, be)
	ocr1 := append(append([]byte{raknetOpenRequest1}, raknetMagic...), make([]byte, 32)...)
	for range limit {
		c := udpClient(t, front)
		_, _ = c.Write(ocr1)
		_, _ = c.Write([]byte("junk"))
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Read(make([]byte, 256)); err != nil {
			t.Fatalf("the handshake's answer did not come back: %v", err)
		}
	}
	if !carried(udpClient(t, front), "join", 2*time.Second) {
		t.Fatal("handshakes answered behind a game datagram kept a player out")
	}
}

// An answer to a query that comes in several datagrams proves no game either,
// on a flow that has sent a player packet before.
func TestASeveralDatagramAnswerToAQueryProvesNoGame(t *testing.T) {
	query := "\xff\xff\xff\xffVrules"
	be := udpBackendFunc(t, func(be *net.UDPConn, msg []byte, addr *net.UDPAddr) {
		switch string(msg) {
		case query:
			_, _ = be.WriteToUDP([]byte("part1"), addr)
			_, _ = be.WriteToUDP([]byte("part2"), addr)
		case "join":
			_, _ = be.WriteToUDP(msg, addr)
		}
	})
	const limit = 4
	p := floodProxy(limit)
	front := udpFront(t, p, be)
	for range limit {
		c := udpClient(t, front)
		_, _ = c.Write([]byte("hello")) // a player packet, which the server ignores
		_, _ = c.Write([]byte(query))
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		for range 2 {
			if _, err := c.Read(make([]byte, 64)); err != nil {
				t.Fatalf("the query's answer did not come back: %v", err)
			}
		}
	}
	if !carried(udpClient(t, front), "join", 2*time.Second) {
		t.Fatal("a query answered in two datagrams kept a player out")
	}
}

// A reply larger than the small buffers still comes back whole.
func TestALargeReplyIsRelayedWhole(t *testing.T) {
	big := bytes.Repeat([]byte("q"), 20000)
	be := udpBackendFunc(t, func(be *net.UDPConn, msg []byte, addr *net.UDPAddr) {
		_, _ = be.WriteToUDP(big, addr)
	})
	front := udpFront(t, floodProxy(0), be)
	c := udpClient(t, front)
	_, _ = c.Write([]byte("hello"))
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 65536)
	n, err := c.Read(buf)
	if err != nil || !bytes.Equal(buf[:n], big) {
		t.Fatalf("a %d-byte reply came back as %d bytes: %v", len(big), n, err)
	}
	// And an empty one, as empty.
	be2 := udpBackendFunc(t, func(be *net.UDPConn, msg []byte, addr *net.UDPAddr) {
		_, _ = be.WriteToUDP(nil, addr)
	})
	c2 := udpClient(t, udpFront(t, floodProxy(0), be2))
	_, _ = c2.Write([]byte("hello"))
	_ = c2.SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, err := c2.Read(buf); err != nil || n != 0 {
		t.Fatalf("an empty reply came back as %d bytes: %v", n, err)
	}
}

// Large buffers are few: once they are all lent, the next waits for one back.
func TestLargeReplyBuffersAreBounded(t *testing.T) {
	if b := getDatagram(100); cap(b) != smallDatagram {
		t.Errorf("a 100-byte datagram got a %d-byte buffer", cap(b))
	} else {
		putDatagram(b)
	}
	lent := make([][]byte, largeLent)
	for i := range lent {
		lent[i] = getDatagram(smallDatagram + 1)
	}
	got := make(chan []byte)
	go func() { got <- getDatagram(largeDatagram) }()
	select {
	case <-got:
		t.Fatal("a large buffer was lent past the bound")
	case <-time.After(100 * time.Millisecond):
	}
	putDatagram(lent[0])
	select {
	case b := <-got:
		putDatagram(b)
	case <-time.After(2 * time.Second):
		t.Fatal("a large buffer given back was not lent again")
	}
	for _, b := range lent[1:] {
		putDatagram(b)
	}
}

// udpBackendFunc is a game server that answers as answer says.
func udpBackendFunc(t *testing.T, answer func(be *net.UDPConn, msg []byte, addr *net.UDPAddr)) *net.UDPConn {
	t.Helper()
	be, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Close() })
	go func() {
		buf := make([]byte, 65536)
		for {
			n, addr, err := be.ReadFromUDP(buf)
			if err != nil {
				return
			}
			answer(be, append([]byte(nil), buf[:n]...), addr)
		}
	}()
	return be
}

// A handshake answered in several datagrams proves no game, even when the
// client sends a game datagram between them.
func TestAHandshakeAnsweredInSeveralDatagramsProvesNoGame(t *testing.T) {
	be := udpBackendFunc(t, func(be *net.UDPConn, msg []byte, addr *net.UDPAddr) {
		switch {
		case classifyUDP(msg) == packetJoin:
			_, _ = be.WriteToUDP([]byte("first"), addr)
			time.AfterFunc(100*time.Millisecond, func() { _, _ = be.WriteToUDP([]byte("second"), addr) })
		case string(msg) == "join":
			_, _ = be.WriteToUDP(msg, addr)
		}
	})
	const limit = 4
	p := floodProxy(limit)
	front := udpFront(t, p, be)
	ocr1 := append(append([]byte{raknetOpenRequest1}, raknetMagic...), make([]byte, 32)...)
	buf := make([]byte, 64)
	for range limit {
		c := udpClient(t, front)
		_, _ = c.Write(ocr1)
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Read(buf); err != nil {
			t.Fatalf("the handshake's first answer did not come back: %v", err)
		}
		_, _ = c.Write([]byte("junk")) // between the two answers
		if _, err := c.Read(buf); err != nil {
			t.Fatalf("the handshake's second answer did not come back: %v", err)
		}
	}
	if !carried(udpClient(t, front), "join", 2*time.Second) {
		t.Fatal("a handshake answered in two datagrams kept a player out")
	}
}

// A handshake answered late, past the window, proves no game either: the
// server's first datagram after a handshake never counts.
func TestAHandshakeAnsweredLateProvesNoGame(t *testing.T) {
	be := udpBackendFunc(t, func(be *net.UDPConn, msg []byte, addr *net.UDPAddr) {
		switch {
		case classifyUDP(msg) == packetJoin:
			time.AfterFunc(udpNonGameQuiet+500*time.Millisecond, func() { _, _ = be.WriteToUDP([]byte("late"), addr) })
		case string(msg) == "join":
			_, _ = be.WriteToUDP(msg, addr)
		}
	})
	const limit = 4
	p := floodProxy(limit)
	front := udpFront(t, p, be)
	ocr1 := append(append([]byte{raknetOpenRequest1}, raknetMagic...), make([]byte, 32)...)
	clients := make([]*net.UDPConn, limit)
	for i := range clients {
		clients[i] = udpClient(t, front)
		_, _ = clients[i].Write(ocr1)
		_, _ = clients[i].Write([]byte("junk"))
	}
	for _, c := range clients {
		_ = c.SetReadDeadline(time.Now().Add(udpNonGameQuiet + 3*time.Second))
		if _, err := c.Read(make([]byte, 64)); err != nil {
			t.Fatalf("the late answer did not come back: %v", err)
		}
	}
	if !carried(udpClient(t, front), "join", 2*time.Second) {
		t.Fatal("handshakes answered late kept a player out")
	}
}

// The same as TestSpoofedJunkCannotKeepAPlayerOut, with the junk and the player
// behind one address, which by default may hold the whole table.
func TestUnansweredFlowsGiveWayToAPlayerOfTheirOwnAddress(t *testing.T) {
	for name, limits := range map[string]struct{ total, perIP int }{
		"the address holds the whole table": {8, 8},
		"the address is at its own limit":   {100, 8},
	} {
		t.Run(name, func(t *testing.T) {
			be := udpBackend(t, func(b []byte) bool { return bytes.HasPrefix(b, []byte("join")) })
			p := floodProxy(int32(limits.total))
			p.udpPerIPLimit = limits.perIP
			front := udpFront(t, p, be)
			for range limits.perIP * 2 {
				if _, err := udpClient(t, front).Write([]byte("junk")); err != nil {
					t.Fatal(err)
				}
			}
			full := int32(limits.perIP)
			if !waitFor(func() bool { return p.udpFlows.Load() == full }, 2*time.Second) {
				t.Fatalf("flows = %d, want %d", p.udpFlows.Load(), full)
			}
			if !carried(udpClient(t, front), "join", 2*time.Second) {
				t.Fatal("flows the server never answered kept out a player of the same address")
			}
			p.udpByIP.mu.Lock()
			defer p.udpByIP.mu.Unlock()
			if got, n := p.udpFlows.Load(), p.udpByIP.n["127.0.0.1"]; got != full || n != limits.perIP {
				t.Errorf("flows = %d, counted for the address = %d, want %d", got, n, full)
			}
		})
	}
}

// A wake callback that does not answer holds nothing up: the players the proxy
// carries, and the new ones, are relayed meanwhile.
func TestASlowWakeCallbackDoesNotStopTheTraffic(t *testing.T) {
	be := udpBackend(t, answerAll)
	p := floodProxy(100)
	answer := make(chan struct{})
	var calls atomic.Int32
	p.waker = &waker{cooldown: 15 * time.Second, post: func(string) error {
		calls.Add(1)
		<-answer
		return nil
	}}
	defer close(answer)
	front := udpFront(t, p, be)
	for i := range 3 {
		if !carried(udpClient(t, front), "hello", 2*time.Second) {
			t.Fatalf("player %d was not relayed while the panel did not answer", i+1)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("%d callbacks at once, want 1", n)
	}
}

// The source of a datagram is what its sender wrote: it is not named to the
// panel, which would count a player's wakes on the word of whoever forged it.
func TestAUDPWakeNamesNobody(t *testing.T) {
	var wakes, beats int32
	p := newTestProxy(&wakes, &beats)
	asked := make(chan string, 1)
	p.waker = &waker{cooldown: time.Hour, post: func(source string) error { asked <- source; return nil }}
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	go p.serveUDP(conn.(*net.UDPConn), "127.0.0.1:9")
	c, err := net.Dial("udp", conn.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, _ = c.Write([]byte("hello, game"))
	select {
	case got := <-asked:
		if got != "" {
			t.Errorf("woke for %q, want no source named", got)
		}
	case <-time.After(5 * time.Second):
		t.Error("the packet woke nothing")
	}
}
