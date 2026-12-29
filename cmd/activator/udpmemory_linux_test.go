//go:build linux

package main

import (
	"net"
	"runtime"
	"testing"
	"time"
)

// A flow held a 64 KiB buffer for as long as it lived, which is why the table
// had 128 places in the 64 MiB pod and why a spoofer could fill them with two
// datagrams a second. The table holds 2048 flows now, each holding no buffer
// while it waits for the server.
func TestUDPFlowsHoldNoBufferWhileTheyWait(t *testing.T) {
	be := udpBackend(t, func([]byte) bool { return false }) // a server that says nothing
	p := floodProxy(0)                                      // the production limit
	front := udpFront(t, p, be)

	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	clients := make([]*net.UDPConn, maxUDPFlows)
	for i := range clients {
		c, err := net.DialUDP("udp", nil, front)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		clients[i] = c
	}
	// Datagrams sent all at once overflow the listener's socket and are lost
	// on the way in, the same clients' each time: they go a few at a time, and
	// again until every client has its flow.
	deadline := time.Now().Add(20 * time.Second)
	for p.udpFlows.Load() < maxUDPFlows && time.Now().Before(deadline) {
		for i, c := range clients {
			_, _ = c.Write([]byte("x"))
			if i%32 == 31 {
				time.Sleep(time.Millisecond)
			}
		}
		waitFor(func() bool { return p.udpFlows.Load() == maxUDPFlows }, 500*time.Millisecond)
	}
	if got := p.udpFlows.Load(); got != maxUDPFlows {
		t.Fatalf("flows = %d, want %d carried at once", got, maxUDPFlows)
	}
	time.Sleep(300 * time.Millisecond) // every reader waiting on its socket
	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	grew := int64(after.HeapInuse+after.StackInuse) - int64(before.HeapInuse+before.StackInuse)
	per := grew / maxUDPFlows
	t.Logf("%d flows: %d KiB, %d bytes each (the test's own client sockets included)", maxUDPFlows, grew>>10, per)
	if per > 16<<10 {
		t.Errorf("each waiting flow holds %d bytes, want well under the 64 KiB buffer it used to", per)
	}
}
