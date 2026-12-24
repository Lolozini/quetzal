package main

import (
	"net"
	"testing"
	"time"
)

// silent opens connections from an address that never say a word, to a
// server that never speaks first.
func silent(t *testing.T, from, front string, n int) []net.Conn {
	t.Helper()
	out := make([]net.Conn, n)
	for i := range out {
		out[i] = dialFrom(t, from, front)
	}
	return out
}

func tcpProxy(limit int32) *proxy {
	var wakes, beats int32
	p := newTestProxy(&wakes, &beats)
	p.tcpConnLimit = limit
	return p
}

func waitTCPHeld(p *proxy, n int32) bool {
	return waitFor(func() bool { return p.tcpConns.Load() == n }, 2*time.Second)
}

// F3: one address could hold every TCP slot of the proxy with connections
// that say nothing, and every player after it was turned away while the
// server was being played. Connections the server never sent on give their
// place to newcomers now.
func TestSilentConnectionsGiveWayToAPlayer(t *testing.T) {
	const limit = 4
	p := tcpProxy(limit)
	front := startFront(t, p, startEcho(t).Addr().String())
	silent(t, "127.0.0.1", front, limit)
	if !waitTCPHeld(p, limit) {
		t.Fatalf("held = %d, want every slot taken", p.tcpConns.Load())
	}
	if !served(dialFrom(t, "127.0.0.2", front)) {
		t.Fatal("silent connections kept a player out")
	}
	if got := p.tcpConns.Load(); got > limit {
		t.Errorf("held = %d, past the limit of %d", got, limit)
	}
}

// A connection the server is talking to keeps its place; one it has said
// nothing on for the live window gives it up.
func TestConnectionsTheServerStoppedTalkingOnGiveWay(t *testing.T) {
	const limit = 3
	p := tcpProxy(limit)
	p.tcpLive = 300 * time.Millisecond
	front := startFront(t, p, startEcho(t).Addr().String())
	players := make([]net.Conn, limit)
	for i := range players {
		players[i] = dialFrom(t, "127.0.0.1", front)
		if !served(players[i]) {
			t.Fatalf("player %d was not carried", i)
		}
	}
	if served(dialFrom(t, "127.0.0.2", front)) {
		t.Fatal("a newcomer took the place of a connection the server had just sent on")
	}
	for _, c := range players {
		if !served(c) {
			t.Fatal("a player the server talks to lost the connection to a newcomer")
		}
	}
	time.Sleep(400 * time.Millisecond)
	if !served(dialFrom(t, "127.0.0.3", front)) {
		t.Fatal("connections the server stopped talking on still kept a newcomer out")
	}
}

// The source holding the most connections gives way first.
func TestTheBusiestSourceGivesWayFirst(t *testing.T) {
	p := tcpProxy(3)
	front := startFront(t, p, startEcho(t).Addr().String())
	lone := silent(t, "127.0.0.2", front, 1)[0]
	if !waitTCPHeld(p, 1) {
		t.Fatal("the first connection was not carried")
	}
	silent(t, "127.0.0.1", front, 2)
	if !waitTCPHeld(p, 3) {
		t.Fatalf("held = %d, want 3", p.tcpConns.Load())
	}
	if !served(dialFrom(t, "127.0.0.3", front)) {
		t.Fatal("a newcomer was kept out")
	}
	p.tcp.mu.Lock()
	defer p.tcp.mu.Unlock()
	kept := false
	for c := range p.tcp.conns {
		if c.client.RemoteAddr().String() == lone.LocalAddr().String() {
			kept = true
		}
	}
	if !kept {
		t.Error("the lone address's connection gave way before one of the busiest's")
	}
}

// A slot given to a newcomer is counted once: when everyone has gone, none
// is held.
func TestGivenSlotsAreCountedOnce(t *testing.T) {
	const limit = 2
	p := tcpProxy(limit)
	front := startFront(t, p, startEcho(t).Addr().String())
	var all []net.Conn
	for i := 0; i < 5; i++ {
		all = append(all, silent(t, "127.0.0.1", front, limit)...)
		if !waitTCPHeld(p, limit) {
			t.Fatalf("round %d: held = %d, want %d", i, p.tcpConns.Load(), limit)
		}
	}
	for _, c := range all {
		_ = c.Close()
	}
	if !waitTCPHeld(p, 0) {
		t.Errorf("held = %d once every connection closed, want 0", p.tcpConns.Load())
	}
	p.tcpByIP.mu.Lock()
	defer p.tcpByIP.mu.Unlock()
	if n := p.tcpByIP.n["127.0.0.1"]; n != 0 {
		t.Errorf("the address still counts %d connections", n)
	}
}

// Many addresses holding a connection each do not get to cut a player off:
// none holds more than its share, so the newcomer is turned away instead.
func TestManyAddressesDoNotCutALonePlayer(t *testing.T) {
	p := tcpProxy(3)
	front := startFront(t, p, startEcho(t).Addr().String())
	lone := silent(t, "127.0.0.9", front, 1)[0]
	if !waitTCPHeld(p, 1) {
		t.Fatal("the player's connection was not carried")
	}
	silent(t, "127.0.0.1", front, 1)
	silent(t, "127.0.0.2", front, 1)
	if !waitTCPHeld(p, 3) {
		t.Fatalf("held = %d, want 3", p.tcpConns.Load())
	}
	if served(dialFrom(t, "127.0.0.3", front)) {
		t.Fatal("a newcomer from yet another address took a place no source held more than its share of")
	}
	p.tcp.mu.Lock()
	defer p.tcp.mu.Unlock()
	for c := range p.tcp.conns {
		if c.client.RemoteAddr().String() == lone.LocalAddr().String() {
			return
		}
	}
	t.Error("the lone player's connection was cut")
}

// A connection that gives its place while it waits for a sleeping server
// stops waiting at once: its handler is not left running, unseen by the
// count, for the whole wake budget.
func TestAConnectionThatGivesWayStopsWaiting(t *testing.T) {
	var wakes, beats int32
	p := newTestProxy(&wakes, &beats)
	p.dialBudget = 10 * time.Second
	p.tcpConnLimit = 1
	// A backend that does not answer: the server sleeps.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	asleep := ln.Addr().String()
	_ = ln.Close()
	front := startFront(t, p, asleep)
	waiting := dialFrom(t, "127.0.0.1", front)
	_, _ = waiting.Write([]byte("hello")) // a first move: it waits for the server
	if !waitTCPHeld(p, 1) {
		t.Fatal("the first connection was not carried")
	}
	newcomer := dialFrom(t, "127.0.0.1", front)
	_, _ = newcomer.Write([]byte("hello"))
	held := func() int {
		p.tcpByIP.mu.Lock()
		defer p.tcpByIP.mu.Unlock()
		return p.tcpByIP.n["127.0.0.1"]
	}
	// The newcomer, from the same address, takes the waiting one's place: the
	// proxy closes it.
	_ = waiting.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := waiting.Read(make([]byte, 8)); err == nil {
		t.Fatal("the waiting connection got data instead of giving its place")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("the waiting connection did not give its place to a newcomer from its own address")
	}
	// Two while the first one's handler runs, one once it has stopped.
	if !waitFor(func() bool { return held() == 1 }, 2*time.Second) {
		t.Fatalf("the address still counts %d connections: the one that gave its place kept waiting for the server", held())
	}
}

// Players who share an address with silent connections (a load balancer, a
// filter, a NAT) get in as others do: by default that address may hold every
// slot, and once it did its newcomers were refused before any silent
// connection could give its place.
func TestSilentConnectionsGiveWayToAPlayerOfTheirOwnAddress(t *testing.T) {
	for name, limits := range map[string]struct{ total, perIP int32 }{
		"the address holds every slot":       {4, 4},
		"the address is at its own limit":    {100, 4},
		"the limit the proxy has by default": {maxTCPConns, 0},
	} {
		t.Run(name, func(t *testing.T) {
			p := tcpProxy(limits.total)
			p.tcpPerIPLimit = int(limits.perIP)
			front := startFront(t, p, startEcho(t).Addr().String())
			held := min(limits.total, limits.perIP)
			if held == 0 {
				held = limits.total
			}
			all := silent(t, "127.0.0.1", front, int(held))
			if !waitTCPHeld(p, held) {
				t.Fatalf("held = %d, want %d", p.tcpConns.Load(), held)
			}
			player := dialFrom(t, "127.0.0.1", front)
			if !served(player) {
				t.Fatal("silent connections kept out a player of the same address")
			}
			if got := p.tcpConns.Load(); got != held {
				t.Errorf("held = %d, want %d", got, held)
			}
			for _, c := range append(all, player) {
				_ = c.Close()
			}
			count := func() int {
				p.tcpByIP.mu.Lock()
				defer p.tcpByIP.mu.Unlock()
				return p.tcpByIP.n["127.0.0.1"]
			}
			if !waitTCPHeld(p, 0) || !waitFor(func() bool { return count() == 0 }, 2*time.Second) {
				t.Errorf("once all closed: %d slots and %d of the address still held", p.tcpConns.Load(), count())
			}
		})
	}
}

// An address at its limit makes room among its own connections only.
func TestAnAddressAtItsLimitTakesNoOtherPlace(t *testing.T) {
	p := tcpProxy(100)
	p.tcpPerIPLimit = 1
	front := startFront(t, p, startEcho(t).Addr().String())
	other := silent(t, "127.0.0.2", front, 1)[0]
	if !waitTCPHeld(p, 1) {
		t.Fatal("the other address's connection was not carried")
	}
	if !served(dialFrom(t, "127.0.0.1", front)) {
		t.Fatal("the first connection of the address was refused")
	}
	if served(dialFrom(t, "127.0.0.1", front)) {
		t.Fatal("an address went past its limit")
	}
	if !served(other) {
		t.Fatal("another address's connection was cut")
	}
}

// A connection that gives its place frees what it holds even when the server
// reads nothing of what its client sends: the copy to the server is blocked,
// and closing the client's side alone would leave it so.
func TestAConnectionThatGivesWayLetsGoOfABlockedServer(t *testing.T) {
	be, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = be.Close() })
	go func() {
		var kept []net.Conn // open, never read
		for {
			c, err := be.Accept()
			if err != nil {
				for _, k := range kept {
					_ = k.Close()
				}
				return
			}
			kept = append(kept, c)
		}
	}()
	p := tcpProxy(1)
	front := startFront(t, p, be.Addr().String())
	stuck := dialFrom(t, "127.0.0.1", front)
	chunk := make([]byte, 1<<20)
	for { // until every buffer on the way is full
		_ = stuck.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
		if _, err := stuck.Write(chunk); err != nil {
			break
		}
	}
	silent(t, "127.0.0.1", front, 1) // takes its place
	held := func() int {
		p.tcpByIP.mu.Lock()
		defer p.tcpByIP.mu.Unlock()
		return p.tcpByIP.n["127.0.0.1"]
	}
	if !waitFor(func() bool { return held() == 2 }, time.Second) && held() != 1 {
		t.Fatalf("the address counts %d connections", held())
	}
	if !waitFor(func() bool { return held() == 1 }, 2*time.Second) {
		t.Error("the connection that gave its place is still held")
	}
	p.tcp.mu.Lock()
	defer p.tcp.mu.Unlock()
	if len(p.tcp.conns) != 1 {
		t.Errorf("%d connections carried, want the newcomer's alone", len(p.tcp.conns))
	}
	for c := range p.tcp.conns {
		if c.client.RemoteAddr().String() == stuck.LocalAddr().String() {
			t.Error("the blocked connection kept its place")
		}
	}
}
