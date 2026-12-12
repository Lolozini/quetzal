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
