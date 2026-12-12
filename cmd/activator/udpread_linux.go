//go:build linux

package main

import (
	"net"
	"syscall"
)

// readDatagram reads the next datagram waiting on c into a lent buffer, which
// the caller gives back with putDatagram.
//
// A flow used to hold a 64 KiB buffer for as long as it lived, blocked in Read
// until the server spoke: 128 flows were 8 MiB of the 64 MiB pod, which is why
// there were no more of them. A peek now waits for a datagram and tells its
// length without reading it; only then is a buffer of the right size lent.
func readDatagram(c *net.UDPConn) ([]byte, error) {
	rc, err := c.SyscallConn()
	if err != nil {
		return nil, err
	}
	size, rerr := -1, error(nil)
	err = rc.Read(func(fd uintptr) bool {
		var peek [1]byte
		for {
			// MSG_TRUNC: the datagram's whole length, not what fits in peek.
			n, _, e := syscall.Recvfrom(int(fd), peek[:], syscall.MSG_PEEK|syscall.MSG_TRUNC)
			switch e {
			case syscall.EINTR:
				continue
			case syscall.EAGAIN:
				return false // nothing yet: wait for the socket to be readable
			case nil:
				size = n
			default:
				rerr = e
			}
			return true
		}
	})
	if err == nil && rerr == nil {
		b := getDatagram(size)
		var out []byte
		err = rc.Read(func(fd uintptr) bool {
			for {
				n, _, e := syscall.Recvfrom(int(fd), b, 0)
				switch e {
				case syscall.EINTR:
					continue
				case syscall.EAGAIN:
					return false
				case nil:
					out = b[:n]
				default:
					rerr = e
				}
				return true
			}
		})
		if err == nil && rerr == nil {
			return out, nil
		}
		putDatagram(b)
	}
	if err != nil {
		return nil, err
	}
	return nil, &net.OpError{Op: "read", Net: "udp", Source: c.LocalAddr(), Addr: c.RemoteAddr(), Err: rerr}
}
