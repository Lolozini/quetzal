package sshd

import (
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

// What clients may hold of this server at once. It runs beside the file manager
// in a container of its own, whose memory limit (reconciler.sftpSidecar) is what
// these add up to: 256 KiB for a connection that has not signed in, the largest
// SSH packet; about 6 MiB for a session whose client stops reading, its window
// and the packets waiting behind it.
const (
	// defaultMaxPending bounds the connections that have not signed in. A new
	// one is never refused for it: it takes the place of an older one (see
	// pendingConns).
	defaultMaxPending = 64
	// maxPreAuthBytes bounds what a connection may send before it has signed
	// in: a few KiB of key exchange, and a key at a time.
	maxPreAuthBytes = 128 << 10
	// defaultMaxPerAccount bounds the connections of one account, and its
	// sessions. A client transferring files side by side opens one for each:
	// FileZilla goes up to ten, beside the one it browses with; WinSCP to ten
	// in all.
	defaultMaxPerAccount = 11
	// defaultMaxTotal bounds those of all accounts together.
	defaultMaxTotal = 16
	// maxOpenHandles bounds the files and directories one session has open.
	maxOpenHandles = 128
)

// pendingConns are the connections that have not signed in, oldest first. When
// they are too many the source that has the most of them loses its oldest: a
// handshake takes well under a second, so the ones that stay are those that are
// not going to finish. Among that source's, one that has stalled goes first:
// behind a node that forwards the connections, every client has the node's
// address, and one that is signing in must outlast those that are not. Refusing the newcomers instead let whoever came first,
// and said nothing, keep everybody out.
type pendingConns struct {
	// slots holds one token for each connection being served, those told to
	// leave included, until they have: it is what bounds the memory.
	slots chan struct{}

	mu   sync.Mutex
	open []pendingConn
}

type pendingConn struct {
	conn   *preAuthConn
	source string
	since  time.Time
}

// A client sends its key exchange at once, and signs in within a few round
// trips. One that has not after these is stalled.
const (
	stalledSilent = time.Second
	stalledBegun  = 5 * time.Second
)

func (c pendingConn) stalled(now time.Time) bool {
	age := now.Sub(c.since)
	return age > stalledBegun || age > stalledSilent && !c.conn.begun()
}

func newPendingConns(limit int) *pendingConns {
	return &pendingConns{slots: make(chan struct{}, limit)}
}

// admit makes room for c and counts it, or returns false when done is closed.
// The connection that leaves is one that holds a slot, never c itself: the slot
// c waits for is on its way.
func (p *pendingConns) admit(c *preAuthConn, done <-chan struct{}) bool {
	entry := pendingConn{c, sourceOf(c.RemoteAddr()), time.Now()}
	p.mu.Lock()
	var evicted *preAuthConn
	if len(p.open) >= cap(p.slots) {
		evicted = p.evict(entry)
	}
	p.open = append(p.open, entry)
	p.mu.Unlock()
	if evicted != nil {
		_ = evicted.Close()
	}
	select {
	case p.slots <- struct{}{}:
		return true
	case <-done:
		return false
	}
}

// evict takes out, for next to come in, a connection of the source that has the
// most, next counted: the oldest that has stalled, or the oldest. Which of those
// that have not stalled have begun is no reason to choose: a client that has
// just come in has not yet, and would go before others that only pretend to.
func (p *pendingConns) evict(next pendingConn) *preAuthConn {
	count := map[string]int{next.source: 1}
	for _, c := range p.open {
		count[c.source]++
	}
	most := 0
	for _, c := range p.open {
		most = max(most, count[c.source])
	}
	at := -1
	for i, c := range p.open { // oldest first
		if count[c.source] != most {
			continue
		}
		if c.stalled(next.since) {
			at = i
			break
		}
		if at < 0 {
			at = i
		}
	}
	c := p.open[at].conn
	p.open = append(p.open[:at], p.open[at+1:]...)
	return c
}

// done gives the place of c back.
func (p *pendingConns) done(c *preAuthConn) {
	p.mu.Lock()
	for i := range p.open {
		if p.open[i].conn == c {
			p.open = append(p.open[:i], p.open[i+1:]...)
			break
		}
	}
	p.mu.Unlock()
	<-p.slots
}

// sourceOf is who a connection counts for: its address, or the /64 a single
// host has the whole of in IPv6.
func sourceOf(a net.Addr) string {
	ap, err := netip.ParseAddrPort(a.String())
	if err != nil {
		return a.String()
	}
	ip := ap.Addr().Unmap()
	if ip.Is6() {
		if p, err := ip.Prefix(64); err == nil {
			return p.String()
		}
	}
	return ip.String()
}

var errPreAuthBytes = errors.New("sshd: too much data before signing in")

// preAuthConn bounds what is read from a connection until it has signed in.
type preAuthConn struct {
	net.Conn
	signedIn atomic.Bool
	read     atomic.Int64
}

// maxVersionLine is how long the line a client opens with may be (RFC 4253,
// 4.2); its key exchange follows.
const maxVersionLine = 255

func (c *preAuthConn) begun() bool { return c.read.Load() > maxVersionLine }

func (c *preAuthConn) Read(p []byte) (int, error) {
	if c.signedIn.Load() {
		return c.Conn.Read(p)
	}
	if c.read.Load() >= maxPreAuthBytes {
		return 0, errPreAuthBytes
	}
	n, err := c.Conn.Read(p)
	c.read.Add(int64(n))
	return n, err
}

// quota counts what each account holds.
type quota struct {
	perAccount, total int

	mu   sync.Mutex
	held map[string]int
	all  int
}

func newQuota(perAccount, total int) *quota {
	return &quota{perAccount: perAccount, total: total, held: map[string]int{}}
}

func (q *quota) take(account string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.held[account] >= q.perAccount || q.all >= q.total {
		return false
	}
	q.held[account]++
	q.all++
	return true
}

func (q *quota) give(account string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.all--
	if q.held[account]--; q.held[account] == 0 {
		delete(q.held, account)
	}
}
