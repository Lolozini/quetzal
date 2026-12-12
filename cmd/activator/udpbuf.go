package main

import "sync"

// Replies are read into lent buffers, only for as long as one is relayed. Most
// game datagrams fit a small one; a larger one, rare, takes one of a few large
// buffers, and waits for one when they are all lent: 2048 flows whose readers
// are all held up relaying (a client's socket full) then hold 4 MiB of small
// buffers and 2 MiB of large ones, not 2048 times 64 KiB.
const (
	smallDatagram = 2048
	largeDatagram = 64 * 1024
	largeLent     = 32
)

var (
	smallDatagrams = sync.Pool{New: func() any { b := make([]byte, smallDatagram); return &b }}
	largeDatagrams = sync.Pool{New: func() any { b := make([]byte, largeDatagram); return &b }}
	largeTokens    = make(chan struct{}, largeLent)
)

// getDatagram lends a buffer for a datagram of n bytes; putDatagram gives it back.
func getDatagram(n int) []byte {
	if n <= smallDatagram {
		return (*smallDatagrams.Get().(*[]byte))[:smallDatagram]
	}
	largeTokens <- struct{}{}
	return (*largeDatagrams.Get().(*[]byte))[:largeDatagram]
}

func putDatagram(b []byte) {
	switch cap(b) {
	case smallDatagram:
		b = b[:smallDatagram]
		smallDatagrams.Put(&b)
	case largeDatagram:
		b = b[:largeDatagram]
		largeDatagrams.Put(&b)
		<-largeTokens
	}
}
