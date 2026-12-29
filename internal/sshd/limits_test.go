package sshd

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/lolozini/quetzal/internal/authkeys"
	"github.com/lolozini/quetzal/internal/crypto"
)

// startLimited starts a server that alice and bob have a key for, and returns
// how to sign in to it.
func startLimited(t *testing.T, cfg Config) (*Server, func(user string) (*ssh.Client, error)) {
	t.Helper()
	hostKey, err := crypto.GenerateSSHHostKey()
	if err != nil {
		t.Fatal(err)
	}
	signer, pub := newKeyPair(t)
	cfg.Addr, cfg.HostKey = "127.0.0.1:0", hostKey
	if cfg.Root == "" {
		cfg.Root = t.TempDir()
	}
	cfg.AuthorizedKeys = func() []authkeys.Key { return []authkeys.Key{{Key: pub, Users: []string{"alice", "bob"}}} }
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve() }()
	t.Cleanup(func() { _ = srv.Close() })
	return srv, func(user string) (*ssh.Client, error) {
		c, err := ssh.Dial("tcp", srv.Addr().String(), &ssh.ClientConfig{
			User: user, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
			HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 5 * time.Second,
		})
		if err == nil {
			t.Cleanup(func() { _ = c.Close() })
		}
		return c, err
	}
}

func eventually(t *testing.T, what string, f func() error) {
	t.Helper()
	var err error
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if err = f(); err == nil {
			return
		}
	}
	t.Fatalf("%s: %v", what, err)
}

// Connections that say nothing do not keep a client out, however many they are.
func TestSilentConnectionsLeaveRoomForAClient(t *testing.T) {
	srv, dial := startLimited(t, Config{MaxPendingHandshakes: 4, HandshakeTimeout: time.Minute})
	for range 12 {
		c, err := net.Dial("tcp", srv.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	c, err := dial("alice")
	if err != nil {
		t.Fatalf("sign in beside silent connections: %v", err)
	}
	if _, err := sftp.NewClient(c); err != nil {
		t.Fatal(err)
	}
}

// Behind a node that forwards the connections all clients have one address: the
// ones that have stalled go first, one that is signing in stays.
func TestAClientSigningInOutlastsStalledConnections(t *testing.T) {
	now := time.Now()
	conn := func(age time.Duration, sent int64) pendingConn {
		c := &preAuthConn{Conn: &fakeConn{from: "192.0.2.1:1"}}
		c.read.Store(sent)
		return pendingConn{c, "192.0.2.1", now.Add(-age)}
	}
	signingIn, silent := conn(1500*time.Millisecond, 1500), conn(1200*time.Millisecond, 20)
	pretending, fresh := conn(6*time.Second, 1500), conn(50*time.Millisecond, 0)
	for _, c := range []struct {
		name string
		open []pendingConn
		want pendingConn
	}{
		{"silent", []pendingConn{signingIn, silent, fresh}, silent},
		{"begun long ago", []pendingConn{pretending, signingIn, fresh}, pretending},
		{"none stalled", []pendingConn{signingIn, fresh}, signingIn},
	} {
		p := newPendingConns(len(c.open))
		p.open = append(p.open, c.open...)
		if got := p.evict(conn(0, 0)); got != c.want.conn {
			t.Errorf("%s: the wrong connection was cut", c.name)
		}
		if len(p.open) != len(c.open)-1 {
			t.Errorf("%s: %d connections kept", c.name, len(p.open))
		}
	}
}

// Connections that begin their key exchange and stop there leave room as well:
// the one that comes in is never the one that is cut.
func TestConnectionsThatStallHalfwayLeaveRoomForAClient(t *testing.T) {
	srv, dial := startLimited(t, Config{MaxPendingHandshakes: 4, HandshakeTimeout: time.Minute})
	for range 4 {
		c, err := net.Dial("tcp", srv.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		// A version line, then the start of a packet that announces more.
		if _, err := c.Write(append([]byte("SSH-2.0-x\r\n\x00\x00\x40\x00\x04"), make([]byte, 1000)...)); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "all four have begun", func() error {
		srv.pending.mu.Lock()
		defer srv.pending.mu.Unlock()
		n := 0
		for _, c := range srv.pending.open {
			if c.conn.begun() {
				n++
			}
		}
		if n != 4 {
			return fmt.Errorf("%d have", n)
		}
		return nil
	})
	for i := range 3 {
		if _, err := dial("alice"); err != nil {
			t.Fatalf("client %d: %v", i, err)
		}
	}
}

// What the request server keeps of an open file is not the packet that opened
// it.
func TestAnOpenFileDoesNotKeepItsPacket(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "f"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	h := rootedHandlers(base)
	defer h.FileGet.(*root).Close()
	for name, open := range map[string]func(*sftp.Request) error{
		"read":  func(r *sftp.Request) error { _, err := h.FileGet.Fileread(r); return err },
		"write": func(r *sftp.Request) error { _, err := h.FilePut.Filewrite(r); return err },
	} {
		packet := strings.Repeat("/", 200<<10) + "f"
		req := &sftp.Request{Method: "Get", Filepath: packet[200<<10-1:], Attrs: make([]byte, 200<<10)}
		if err := open(req); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if req.Attrs != nil || req.Filepath != "/f" || unsafe.StringData(req.Filepath) == unsafe.StringData(packet[200<<10-1:]) {
			t.Errorf("%s: the request still holds its packet", name)
		}
	}
}

type fakeConn struct {
	net.Conn
	from   string
	closed bool
}

func (c *fakeConn) RemoteAddr() net.Addr {
	a, _ := net.ResolveTCPAddr("tcp", c.from)
	return a
}
func (c *fakeConn) Close() error { c.closed = true; return nil }

// The source with the most connections loses its oldest, so one host cannot
// push the others out; the whole /64 of an IPv6 host is one source.
func TestTheBusiestSourceMakesRoom(t *testing.T) {
	for name, from := range map[string][2]string{
		"IPv4": {"192.0.2.1:1", "192.0.2.1:2"}, "IPv6": {"[2001:db8::1]:1", "[2001:db8::2]:2"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPendingConns(3)
			other := &fakeConn{from: "198.51.100.7:1"}
			first, second := &fakeConn{from: from[0]}, &fakeConn{from: from[1]}
			for _, c := range []*fakeConn{other, first, second} {
				if !p.admit(&preAuthConn{Conn: c}, nil) {
					t.Fatal("not admitted")
				}
			}
			<-p.slots // as the goroutine of the one told to leave does
			p.admit(&preAuthConn{Conn: &fakeConn{from: "203.0.113.9:1"}}, nil)
			if other.closed || !first.closed || second.closed {
				t.Errorf("closed: other %v, first %v, second %v; want the first alone", other.closed, first.closed, second.closed)
			}
		})
	}
}

func TestReadsAreBoundedBeforeSigningIn(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	go func() {
		for buf := make([]byte, 32<<10); ; {
			if _, err := b.Write(buf); err != nil {
				return
			}
		}
	}()
	c := &preAuthConn{Conn: a}
	buf, total := make([]byte, 32<<10), 0
	for {
		n, err := c.Read(buf)
		total += n
		if errors.Is(err, errPreAuthBytes) {
			break
		}
		if err != nil || total > 2*maxPreAuthBytes {
			t.Fatalf("read %d bytes, %v; want to be stopped at %d", total, err, maxPreAuthBytes)
		}
	}
	c.signedIn.Store(true)
	if _, err := c.Read(buf); err != nil {
		t.Errorf("signed in: %v", err)
	}
}

func TestSessionsAreBounded(t *testing.T) {
	_, dial := startLimited(t, Config{MaxPerAccount: 2, MaxTotal: 3})
	alice, err := dial("alice")
	if err != nil {
		t.Fatal(err)
	}
	var open []*ssh.Session
	for range 2 {
		s, err := alice.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		open = append(open, s)
	}
	if _, err := alice.NewSession(); err == nil || !strings.Contains(err.Error(), "too many SFTP sessions") || !strings.Contains(err.Error(), "at most 2") {
		t.Fatalf("third session: %v, want a refusal that names the limit", err)
	}
	// Another account has its own share, within the total.
	bob, err := dial("bob")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bob.NewSession(); err != nil {
		t.Fatalf("bob's first session: %v", err)
	}
	if _, err := bob.NewSession(); err == nil {
		t.Fatal("a session past the total was opened")
	}
	// A session that ends gives its place back.
	_ = open[0].Close()
	eventually(t, "a session after another ended", func() error { _, err := alice.NewSession(); return err })
}

func TestConnectionsAreBounded(t *testing.T) {
	_, dial := startLimited(t, Config{MaxPerAccount: 2})
	var first *ssh.Client
	for range 2 {
		c, err := dial("alice")
		if err != nil {
			t.Fatal(err)
		}
		// Signed in is not counted yet: a session is.
		if _, err := c.NewSession(); err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first = c
		}
	}
	third, err := dial("alice")
	if err != nil {
		t.Fatalf("the third signs in, to be told: %v", err)
	}
	if _, err := third.NewSession(); err == nil || !strings.Contains(err.Error(), "too many SFTP connections") {
		t.Fatalf("third connection: %v, want a refusal that says why", err)
	}
	_ = first.Close()
	eventually(t, "a connection after another ended", func() error {
		c, err := dial("alice")
		if err != nil {
			return err
		}
		defer c.Close()
		s, err := c.NewSession()
		if err == nil {
			_ = s.Close()
		}
		return err
	})
}

// A directory is read as it is asked for, and whole.
func TestALargeDirectoryIsListedInBatches(t *testing.T) {
	base := t.TempDir()
	for i := range 350 {
		if err := os.WriteFile(filepath.Join(base, fmt.Sprintf("f%03d", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := rootedHandlers(base)
	r := h.FileList.(*root)
	defer r.Close()
	l, err := h.FileList.Filelist(&sftp.Request{Method: "List", Filepath: "/"})
	if err != nil {
		t.Fatal(err)
	}
	if n := r.open.Load(); n != 1 {
		t.Errorf("%d open handles while listing, want 1", n)
	}
	buf := make([]os.FileInfo, 100)
	if n, err := l.ListAt(buf, 0); n != 100 || err != nil {
		t.Errorf("first batch = %d, %v", n, err)
	}
	if err := l.(*dirLister).Close(); err != nil || r.open.Load() != 0 {
		t.Errorf("close: %v, %d still open", err, r.open.Load())
	}

	_, dial := startLimited(t, Config{Root: base})
	c, err := dial("alice")
	if err != nil {
		t.Fatal(err)
	}
	sc, err := sftp.NewClient(c)
	if err != nil {
		t.Fatal(err)
	}
	if infos, err := sc.ReadDir("/"); err != nil || len(infos) != 350 {
		t.Errorf("listed %d entries, %v; want 350", len(infos), err)
	}
}

func TestOpenFilesAreBounded(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, dial := startLimited(t, Config{Root: root})
	c, err := dial("alice")
	if err != nil {
		t.Fatal(err)
	}
	sc, err := sftp.NewClient(c)
	if err != nil {
		t.Fatal(err)
	}
	var first *sftp.File
	for i := range maxOpenHandles {
		f, err := sc.Open("/f")
		if err != nil {
			t.Fatalf("file %d: %v", i, err)
		}
		if first == nil {
			first = f
		}
	}
	if _, err := sc.Open("/f"); err == nil || !strings.Contains(err.Error(), "too many files open") {
		t.Fatalf("one more: %v, want a refusal that says why", err)
	}
	_ = first.Close()
	if _, err := sc.Open("/f"); err != nil {
		t.Errorf("after closing one: %v", err)
	}
}

// FileZilla set to its most transfers side by side, ten, keeps the connection it
// browses with beside them: eleven connections of one account, a session on
// each. WinSCP's most is ten in all. The default limits let both in.
func TestAClientAtItsMostTransfersIsLetIn(t *testing.T) {
	_, dial := startLimited(t, Config{})
	const fileZilla = 1 + 10
	for i := range fileZilla {
		c, err := dial("alice")
		if err != nil {
			t.Fatalf("connection %d: %v", i+1, err)
		}
		s, err := sftp.NewClient(c)
		if err != nil {
			t.Fatalf("connection %d is refused its session: %v", i+1, err)
		}
		t.Cleanup(func() { _ = s.Close() })
		if _, err := s.ReadDir("."); err != nil {
			t.Fatalf("connection %d: list: %v", i+1, err)
		}
	}
	// One more is told why it is refused.
	over, err := dial("alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := over.NewSession(); err == nil || !strings.Contains(err.Error(), "too many SFTP connections") {
		t.Fatalf("connection %d: %v, want a refusal that says why", fileZilla+1, err)
	}
}
