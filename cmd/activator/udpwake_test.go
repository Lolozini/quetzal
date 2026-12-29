package main

import (
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// A client that keeps writing gets the server woken once the panel answers again.
func TestAUDPPlayerIsWokenOnceThePanelAnswersAgain(t *testing.T) {
	be, err := net.ListenPacket("udp", "127.0.0.1:0") // asleep: never answers
	if err != nil {
		t.Fatal(err)
	}
	defer be.Close()
	var calls atomic.Int32
	p := &proxy{
		waker: &waker{cooldown: 15 * time.Second, post: func(string) error {
			if calls.Add(1) == 1 {
				return errFakePost // the panel is restarting
			}
			return nil
		}},
		activity: &activity{},
	}
	front, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer front.Close()
	go p.serveUDP(front, be.LocalAddr().String())
	c, err := net.DialUDP("udp", nil, front.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for i := 0; i < 30; i++ {
		_, _ = c.Write([]byte("join"))
		time.Sleep(100 * time.Millisecond)
	}
	if got := calls.Load(); got < 2 {
		t.Errorf("the panel refused the first wake and the player wrote 29 more datagrams: %d wake asked, want a second", got)
	}
}
