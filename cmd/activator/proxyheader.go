package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
)

// proxyV2Signature opens every PROXY protocol v2 header.
var proxyV2Signature = []byte{0x0D, 0x0A, 0x0D, 0x0A, 0x00, 0x0D, 0x0A, 0x51, 0x55, 0x49, 0x54, 0x0A}

// proxyV2Header is the PROXY protocol v2 header for a TCP connection from src
// to dst, as HAProxy's specification gives it: the signature, version 2 and
// the PROXY command, the address family, the length, then the source and
// destination addresses and ports. An IPv4 address on one side and IPv6 on the
// other are both given as IPv6.
func proxyV2Header(src, dst *net.TCPAddr) []byte {
	s4, d4 := src.IP.To4(), dst.IP.To4()
	h := append([]byte(nil), proxyV2Signature...)
	h = append(h, 0x21) // version 2, PROXY
	if s4 != nil && d4 != nil {
		h = append(h, 0x11) // TCP over IPv4
		h = binary.BigEndian.AppendUint16(h, 12)
		h = append(h, s4...)
		h = append(h, d4...)
	} else {
		h = append(h, 0x21) // TCP over IPv6
		h = binary.BigEndian.AppendUint16(h, 36)
		h = append(h, src.IP.To16()...)
		h = append(h, dst.IP.To16()...)
	}
	h = binary.BigEndian.AppendUint16(h, uint16(src.Port))
	return binary.BigEndian.AppendUint16(h, uint16(dst.Port))
}

// sendProxyHeader starts the connection to the game with the player's address,
// when the server asks for it, reporting whether the connection can go on.
// Without the header the game sees every player as the proxy: its IP bans and
// per-address limits then apply to all of them at once.
func (p *proxy) sendProxyHeader(be, client net.Conn) bool {
	if !p.proxyProtocol {
		return true
	}
	src, ok1 := client.RemoteAddr().(*net.TCPAddr)
	dst, ok2 := client.LocalAddr().(*net.TCPAddr)
	if !ok1 || !ok2 {
		return false // not a TCP client: there is no address to pass
	}
	_, err := be.Write(proxyV2Header(src, dst))
	return err == nil
}

// proxyV1Prefix opens every PROXY protocol v1 header.
var proxyV1Prefix = []byte("PROXY ")

// errProxyHeader ends a connection whose client wrote a PROXY header.
var errProxyHeader = errors.New("the client sent a PROXY protocol header of its own")

// withoutProxyHeader is a client whose connection is passed on without a PROXY
// header: a port that is not the game's. The activator is the one address the
// game may take a header from, so it does not pass on one the client wrote. What
// starts like a header is held until it is one, which ends the connection, or
// is not.
type withoutProxyHeader struct {
	net.Conn
	held   []byte
	passed bool // the start of the stream is known to be no header
}

func (c *withoutProxyHeader) Read(b []byte) (int, error) {
	for !c.passed {
		buf := make([]byte, len(proxyV2Signature)-len(c.held))
		n, err := c.Conn.Read(buf)
		c.held = append(c.held, buf[:n]...)
		if bytes.HasPrefix(c.held, proxyV1Prefix) || bytes.Equal(c.held, proxyV2Signature) {
			return 0, errProxyHeader
		}
		c.passed = err != nil || !(bytes.HasPrefix(proxyV1Prefix, c.held) || bytes.HasPrefix(proxyV2Signature, c.held))
	}
	if len(c.held) > 0 {
		n := copy(b, c.held)
		c.held = c.held[n:]
		return n, nil
	}
	return c.Conn.Read(b)
}
