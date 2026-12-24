package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// flood keeps connections of every unhelpful kind open on front, from several
// addresses and from the player's own, until stop is closed: silent ones, the
// first bytes of a handshake and no more, a server-list handshake nobody reads
// the answer of, the ping of a client from before 1.7, noise.
func flood(t *testing.T, front string, stop <-chan struct{}) *sync.WaitGroup {
	t.Helper()
	status := mcHandshakeBytes(767, "play.example.org", 25565, mcStateStatus)
	kinds := [][]byte{
		nil,
		status[:2],
		append(append([]byte{}, status...), 0x01, 0x00),
		{0xFE, 0x01, 0xFA},
		bytes.Repeat([]byte{0xFF}, 512),
	}
	var wg sync.WaitGroup
	for g := range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			from := fmt.Sprintf("127.0.0.%d", 1+g%8) // 127.0.0.1 is the player's too
			var held []net.Conn
			defer func() {
				for _, c := range held {
					_ = c.Close()
				}
			}()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(from)}, Timeout: time.Second}
				c, err := d.Dial("tcp", front)
				if err != nil {
					time.Sleep(2 * time.Millisecond)
					continue
				}
				if k := kinds[(g+i)%len(kinds)]; k != nil {
					_, _ = c.Write(k)
				}
				held = append(held, c)
				if len(held) > 40 { // 24 x 40: several times any table
					_ = held[0].Close()
					held = held[1:]
				}
				time.Sleep(time.Millisecond)
			}
		}()
	}
	return &wg
}

// joinAsAClient does what a 1.21.1 client does when its player picks the
// server: the handshake and the login start, one after the other, then it reads
// what the server answers. It returns the text it would show.
func joinAsAClient(front string) (string, error) {
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("127.0.0.1")}, Timeout: 2 * time.Second}
	c, err := d.Dial("tcp", front)
	if err != nil {
		return "", err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(8 * time.Second))
	if _, err := c.Write(append(mcHandshakeBytes(767, "play.example.org", 30004, mcStateLogin), mcLoginStart("Steve")...)); err != nil {
		return "", err
	}
	id, body, _, err := readPacket(c, 1<<16)
	if err != nil {
		return "", err
	}
	if id != 0 {
		return "", fmt.Errorf("packet %d", id)
	}
	js, _ := readString(bytes.NewReader(body), 1<<16)
	var reason struct{ Text string }
	_ = json.Unmarshal([]byte(js), &reason)
	return reason.Text, nil
}

// A player who joins a sleeping Minecraft server while its port is flooded
// wakes it, and is told to come back, in both of the activator's modes.
func TestAPlayerWakesASleepingServerDuringAFlood(t *testing.T) {
	modes := map[string]func(ln net.Listener, port string, w *waker){
		"proxy": func(ln net.Listener, port string, w *waker) {
			p := &proxy{waker: w, activity: &activity{}, gate: wakeGate{protocol: "minecraft", gamePort: port}}
			go p.serveTCP(ln, closedAddr(t), port)
		},
		"wake only": func(ln net.Listener, port string, w *waker) {
			go dropListen(ln, port, w, wakeGate{protocol: "minecraft", gamePort: port})
		},
	}
	for name, serve := range modes {
		t.Run(name, func(t *testing.T) {
			ln, port := listen(t)
			var wakes atomic.Int32
			// The panel takes its time, as it does when it is busy.
			w := &waker{cooldown: time.Hour, post: func(string) error { time.Sleep(300 * time.Millisecond); wakes.Add(1); return nil }}
			serve(ln, port, w)
			stop := make(chan struct{})
			wg := flood(t, ln.Addr().String(), stop)
			time.Sleep(time.Second) // the flood is in place

			told, tries := 0, 10
			var last error
			for i := range tries {
				reason, err := joinAsAClient(ln.Addr().String())
				switch {
				case err != nil:
					last = err
				case reason != mcWakingReason:
					t.Errorf("try %d: the client was told %q", i, reason)
				default:
					told++
				}
				if i == 0 && !waitFor(func() bool { return wakes.Load() >= 1 }, 3*time.Second) {
					t.Errorf("the first player to join did not wake the server (%v)", err)
				}
				time.Sleep(100 * time.Millisecond)
			}
			close(stop)
			wg.Wait()
			t.Logf("%s: %d of %d tries were told to come back (last error: %v); %d wake", name, told, tries, last, wakes.Load())
			if told < tries {
				t.Errorf("%d of %d tries were told to come back (last error: %v)", told, tries, last)
			}
		})
	}
}
