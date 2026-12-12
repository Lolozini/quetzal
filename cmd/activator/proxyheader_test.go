package main

import (
	"bytes"
	"encoding/hex"
	"io"
	"net"
	"testing"
	"time"
)

// F28: in proxy mode the game saw every player as the activator, so one
// client could set off Paper's connection throttle for everyone, and the
// game's IP bans stopped working. With proxyProtocol, the game is told each
// player's address in a PROXY protocol v2 header, before anything else.
func TestTheGameIsToldThePlayersAddress(t *testing.T) {
	for _, on := range []bool{true, false} {
		be, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { be.Close() })
		got := make(chan []byte, 1)
		go func() {
			c, err := be.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
			b, _ := io.ReadAll(io.LimitReader(c, 64))
			got <- b
		}()
		var wakes, beats int32
		p := newTestProxy(&wakes, &beats)
		p.proxyProtocol = on
		front := startFront(t, p, be.Addr().String())
		c := dialFrom(t, "127.0.0.7", front)
		_, _ = c.Write([]byte("hello"))
		_ = c.(*net.TCPConn).CloseWrite()
		b := <-got
		if !on {
			if !bytes.Equal(b, []byte("hello")) {
				t.Errorf("without proxyProtocol the game got %q, want the player's bytes alone", b)
			}
			continue
		}
		src := c.LocalAddr().(*net.TCPAddr)
		dst := c.RemoteAddr().(*net.TCPAddr)
		want := append(proxyV2Header(src, dst), "hello"...)
		if !bytes.Equal(b, want) {
			t.Fatalf("the game got %x, want %x", b, want)
		}
		if !bytes.Equal(b[16:20], net.ParseIP("127.0.0.7").To4()) {
			t.Errorf("the header's source address is %v, want the player's 127.0.0.7", net.IP(b[16:20]))
		}
	}
}

// The header as HAProxy's specification gives it, for both families.
func TestProxyV2HeaderBytes(t *testing.T) {
	v4 := proxyV2Header(&net.TCPAddr{IP: net.ParseIP("203.0.113.9"), Port: 51234}, &net.TCPAddr{IP: net.ParseIP("10.0.0.5"), Port: 25565})
	if got, want := hex.EncodeToString(v4), "0d0a0d0a000d0a515549540a"+"21"+"11"+"000c"+"cb007109"+"0a000005"+"c822"+"63dd"; got != want {
		t.Errorf("IPv4 header\n got %s\nwant %s", got, want)
	}
	v6 := proxyV2Header(&net.TCPAddr{IP: net.ParseIP("2001:db8::1"), Port: 443}, &net.TCPAddr{IP: net.ParseIP("10.0.0.5"), Port: 25565})
	if v6[13] != 0x21 || len(v6) != 16+36 {
		t.Errorf("a mixed IPv6/IPv4 pair: family %#x, %d bytes; want 0x21 and 52", v6[13], len(v6))
	}
	if !bytes.Equal(v6[16:32], net.ParseIP("2001:db8::1").To16()) || !bytes.Equal(v6[32:48], net.ParseIP("10.0.0.5").To16()) {
		t.Errorf("IPv6 addresses: %x", v6[16:48])
	}
}

// On a Minecraft server's game port the header comes before the handshake the
// activator replays: Paper reads it first.
func TestAMinecraftPlayersAddressComesBeforeTheHandshake(t *testing.T) {
	backend, got := mcBackend(t)
	ln, port := listen(t)
	w, _ := countingWaker()
	p := &proxy{waker: w, activity: &activity{}, gate: wakeGate{protocol: "minecraft", gamePort: port}, proxyProtocol: true}
	go p.serveTCP(ln, backend, port)
	login := append(mcHandshakeBytes(767, "x", 25565, mcStateLogin), mcLoginStart("Steve")...)
	c := dial(t, ln.Addr().String())
	_, _ = c.Write(login)
	_ = c.(*net.TCPConn).CloseWrite()
	want := append(proxyV2Header(c.LocalAddr().(*net.TCPAddr), c.RemoteAddr().(*net.TCPAddr)), login...)
	if b := <-got; !bytes.Equal(b, want) {
		t.Errorf("the server received %x, want the header then the login", b)
	}
	_ = c.Close()
}
