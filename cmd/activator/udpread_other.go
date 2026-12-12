//go:build !linux

package main

import "net"

// readDatagram reads the next datagram on c into a lent buffer, which the
// caller gives back with putDatagram. Off Linux, where the activator does not
// run, a large buffer is held while it waits.
func readDatagram(c *net.UDPConn) ([]byte, error) {
	b := getDatagram(largeDatagram)
	n, err := c.Read(b)
	if err != nil {
		putDatagram(b)
		return nil, err
	}
	return b[:n], nil
}
