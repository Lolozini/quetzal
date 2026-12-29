// Package sshd implements a minimal, key-only SFTP server that serves a single
// directory tree (a server's data volume), confined to that root. It is run as a
// sidecar in the game image (so files are owned by the server's user) and
// authenticates SSH public keys against an authorized_keys file that the control
// plane keeps in sync with the users who hold file access.
package sshd

import (
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/lolozini/quetzal/internal/authkeys"
	"github.com/lolozini/quetzal/internal/fileops"
)

// defaultRevokeInterval is how often live sessions are re-checked against the
// authorized keys so a revoked key is cut off, not just blocked at next connect.
//
// The keys reach the pod through a mounted ConfigMap, which the kubelet
// refreshes on its own clock, a minute or so after the change: new connections
// are refused from then on. Checking the open sessions every 30 seconds on top
// of that kept a revoked key's session alive up to two minutes after the click.
// Reading a file of a few keys every few seconds costs nothing, and closes it
// within seconds of when new connections are refused.
const defaultRevokeInterval = 5 * time.Second

// defaultHandshakeTimeout bounds a connection that has not authenticated yet.
// Without one, a client that opens a socket and then says nothing holds a
// goroutine and a file descriptor for as long as it likes -- and this server is
// a sidecar in the server's data-manager pod, sharing its memory limit,
// published on a NodePort. Enough silent connections and the kubelet OOM-kills
// the pod: the file manager and SFTP go down, from the internet, with no
// credentials at all. A real SSH handshake finishes in well under a second.
const defaultHandshakeTimeout = 15 * time.Second

// pubkeyExt carries the authenticated public key (base64 of its wire form) from
// the auth callback to the connection handler, so we can re-check it later.
const pubkeyExt = "quetzal-pubkey"

// userExt carries the account the session signed in as, for the log: the name
// the key was written for, not the one the client typed.
const userExt = "quetzal-user"

// Config configures the server.
type Config struct {
	Addr    string // listen address, e.g. ":2022"
	Root    string // directory served as "/"
	HostKey []byte // PEM-encoded host private key
	// AuthorizedKeys returns the currently-authorized public keys, each with the
	// accounts it belongs to. It is called on every authentication attempt so
	// changes apply without a restart.
	AuthorizedKeys func() []authkeys.Key
	// LogOp, when set, is told of every change a session makes -- a write, a
	// removal, a rename, a new folder -- and who made it. Nothing said what
	// was done over SFTP, nor by whom.
	LogOp func(user, op, path string)
	// RevokeCheckInterval is how often open sessions are re-checked against
	// AuthorizedKeys; a session whose key is no longer authorized is closed.
	// Defaults to defaultRevokeInterval.
	RevokeCheckInterval time.Duration
	// HandshakeTimeout is how long a connection may take to authenticate before
	// it is dropped. Defaults to defaultHandshakeTimeout.
	HandshakeTimeout time.Duration
	// MaxPendingHandshakes caps concurrent unauthenticated connections; one
	// more takes the place of an older one. Defaults to defaultMaxPending.
	MaxPendingHandshakes int
	// MaxPerAccount caps the connections of one account, and its sessions;
	// MaxTotal those of all accounts. Default to defaultMaxPerAccount and
	// defaultMaxTotal.
	MaxPerAccount, MaxTotal int
}

// Server is a key-only SFTP server.
type Server struct {
	cfg      Config
	sshConf  *ssh.ServerConfig
	listener net.Listener

	done  chan struct{}
	ready chan struct{} // closed once Serve has bound (or failed to bind)
	// pending are the connections that have not finished authenticating.
	pending *pendingConns
	// connections and sessions count what the authenticated ones hold.
	connections, sessions *quota
	mu                    sync.Mutex
	// conns maps each live connection to what it authenticated with, so the
	// revoke loop can drop the ones that could not sign in any more.
	conns map[*ssh.ServerConn]identity
}

// identity is the key, in wire form, and the account a connection signed in
// with.
type identity struct{ key, account string }

// New validates the config and prepares the SSH server config.
func New(cfg Config) (*Server, error) {
	if cfg.Root == "" {
		return nil, errors.New("sshd: root is required")
	}
	if cfg.AuthorizedKeys == nil {
		return nil, errors.New("sshd: AuthorizedKeys is required")
	}
	signer, err := ssh.ParsePrivateKey(cfg.HostKey)
	if err != nil {
		return nil, fmt.Errorf("sshd: host key: %w", err)
	}
	sc := &ssh.ServerConfig{
		// The name a session signs in as has to be one of the key's accounts:
		// any name went with any key, and the name a session showed said
		// nothing about whose key it was.
		PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			want := key.Marshal()
			for _, ak := range cfg.AuthorizedKeys() {
				if subtle.ConstantTimeCompare(want, ak.Key.Marshal()) != 1 {
					continue
				}
				account, ok := ak.Account(conn.User())
				if !ok {
					return nil, fmt.Errorf("sshd: key not authorized for %q", conn.User())
				}
				return &ssh.Permissions{Extensions: map[string]string{
					pubkeyExt: base64.StdEncoding.EncodeToString(want),
					userExt:   account,
				}}, nil
			}
			return nil, fmt.Errorf("sshd: unauthorized key")
		},
	}
	sc.AddHostKey(signer)
	for _, limit := range []struct {
		value *int
		def   int
	}{
		{&cfg.MaxPendingHandshakes, defaultMaxPending},
		{&cfg.MaxPerAccount, defaultMaxPerAccount},
		{&cfg.MaxTotal, defaultMaxTotal},
	} {
		if *limit.value <= 0 {
			*limit.value = limit.def
		}
	}
	return &Server{
		cfg:     cfg,
		sshConf: sc,
		done:    make(chan struct{}),
		ready:   make(chan struct{}),
		conns:   make(map[*ssh.ServerConn]identity),
		pending: newPendingConns(cfg.MaxPendingHandshakes),

		connections: newQuota(cfg.MaxPerAccount, cfg.MaxTotal),
		sessions:    newQuota(cfg.MaxPerAccount, cfg.MaxTotal),
	}, nil
}

// Serve listens and serves until the listener is closed. It accepts connections
// in a loop; per-connection errors are returned via the logger, not fatal.
func (s *Server) Serve() error {
	ln, err := net.Listen("tcp", s.cfg.Addr)
	if err != nil {
		close(s.ready) // unblock Addr() even on bind failure
		return err
	}
	s.mu.Lock()
	s.listener = ln
	s.mu.Unlock()
	close(s.ready)
	go s.revokeLoop()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err // listener closed
		}
		c := &preAuthConn{Conn: conn}
		if !s.pending.admit(c, s.done) {
			_ = c.Close()
			continue // closing: Accept fails next
		}
		go s.handleConn(c)
	}
}

// Addr returns the bound address (useful when Addr was ":0" in tests). It blocks
// until the listener is bound.
func (s *Server) Addr() net.Addr {
	<-s.ready
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return nil
	}
	return s.listener.Addr()
}

// Close stops accepting connections and the revoke loop.
func (s *Server) Close() error {
	select {
	case <-s.done:
	default:
		close(s.done)
	}
	s.mu.Lock()
	ln := s.listener
	s.mu.Unlock()
	if ln != nil {
		return ln.Close()
	}
	return nil
}

// revokeLoop periodically drops live sessions whose key is no longer authorized.
func (s *Server) revokeLoop() {
	interval := s.cfg.RevokeCheckInterval
	if interval <= 0 {
		interval = defaultRevokeInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
			s.dropRevoked()
		}
	}
}

// dropRevoked closes any open connection whose key AuthorizedKeys no longer
// returns for its account: a revoked key, or a subuser who lost file access. The
// key may still be another account's; a session going on under the name of the
// one that lost it would have its changes recorded as that one's.
func (s *Server) dropRevoked() {
	authorized := make(map[string]authkeys.Key)
	for _, ak := range s.cfg.AuthorizedKeys() {
		authorized[string(ak.Key.Marshal())] = ak
	}
	s.mu.Lock()
	var revoked []*ssh.ServerConn
	for c, id := range s.conns {
		ak, ok := authorized[id.key]
		if ok {
			var account string
			account, ok = ak.Account(id.account)
			ok = ok && account == id.account
		}
		if !ok {
			revoked = append(revoked, c)
		}
	}
	s.mu.Unlock()
	for _, c := range revoked {
		_ = c.Close()
	}
}

func (s *Server) handleConn(c *preAuthConn) {
	defer c.Close()
	// The slot is held only for the handshake; an authenticated connection gives
	// it back once it is counted for its account instead.
	freed := false
	free := func() {
		if !freed {
			freed = true
			s.pending.done(c)
		}
	}
	defer free()

	_ = c.SetDeadline(time.Now().Add(s.handshakeTimeout()))
	sconn, chans, reqs, err := ssh.NewServerConn(c, s.sshConf)
	if err != nil {
		return // failed handshake/auth
	}
	c.signedIn.Store(true)
	defer sconn.Close()
	account := ""
	if sconn.Permissions != nil {
		account = sconn.Permissions.Extensions[userExt]
	}
	if !s.connections.take(account) {
		// Said on the first session it asks for: SSH has no earlier place
		// a client would show.
		go ssh.DiscardRequests(reqs)
		if nc, ok := <-chans; ok {
			_ = nc.Reject(ssh.ResourceShortage, s.tooMany("connections"))
		}
		return
	}
	defer s.connections.give(account)
	// Authenticated: an SFTP session is long-lived and legitimately idle between
	// operations, so the deadline that made sense for an anonymous connection
	// would now disconnect a working client mid-transfer.
	_ = c.SetDeadline(time.Time{})
	free()

	// Track the connection by the key it authenticated with so the revoke loop
	// can cut it off if that key is later removed.
	var blob string
	if sconn.Permissions != nil {
		if raw, err := base64.StdEncoding.DecodeString(sconn.Permissions.Extensions[pubkeyExt]); err == nil {
			blob = string(raw)
		}
	}
	s.mu.Lock()
	s.conns[sconn] = identity{blob, account}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.conns, sconn)
		s.mu.Unlock()
	}()

	go ssh.DiscardRequests(reqs)

	for nc := range chans {
		if nc.ChannelType() != "session" {
			_ = nc.Reject(ssh.UnknownChannelType, "only session channels")
			continue
		}
		if !s.sessions.take(account) {
			_ = nc.Reject(ssh.ResourceShortage, s.tooMany("sessions"))
			continue
		}
		ch, chReqs, err := nc.Accept()
		if err != nil {
			s.sessions.give(account)
			continue
		}
		go func() {
			defer s.sessions.give(account)
			s.serveSession(ch, chReqs, account)
		}()
	}
}

// tooMany says which limit a client went over.
func (s *Server) tooMany(what string) string {
	return fmt.Sprintf("too many SFTP %s open on this server: at most %d for an account and %d in all; close some and try again", what, s.cfg.MaxPerAccount, s.cfg.MaxTotal)
}

// handshakeTimeout returns the configured pre-auth deadline, or the default.
func (s *Server) handshakeTimeout() time.Duration {
	if s.cfg.HandshakeTimeout > 0 {
		return s.cfg.HandshakeTimeout
	}
	return defaultHandshakeTimeout
}

func (s *Server) serveSession(ch ssh.Channel, reqs <-chan *ssh.Request, user string) {
	// Accept only the "sftp" subsystem request.
	go func() {
		for r := range reqs {
			ok := r.Type == "subsystem" && len(r.Payload) >= 4 && string(r.Payload[4:]) == "sftp"
			if r.WantReply {
				_ = r.Reply(ok, nil)
			}
		}
	}()
	h := rootedHandlers(s.cfg.Root)
	defer h.FileGet.(*root).Close()
	if h.FileGet.(*root).err != nil {
		_ = ch.Close()
		return
	}
	if s.cfg.LogOp != nil {
		h = loggedHandlers(h, func(op, p string) { s.cfg.LogOp(user, op, p) })
	}
	srv := sftp.NewRequestServer(ch, h)
	defer srv.Close()
	_ = srv.Serve()
}

// ---- rooted (chroot-like) handlers ----

// Each session holds the volume open. Path checks alone cannot protect against
// a game process replacing a checked parent or leaf before the operation.
type root struct {
	base string
	dir  *os.Root
	err  error
	open atomic.Int32 // files and directories the session holds open
}

// hold counts a file the session keeps open until its client closes it. The
// request server keeps req as long: the packet it came in, up to 256 KiB, is let
// go of, its attributes having been read.
func (r *root) hold(req *sftp.Request, f *os.File, err error) (*heldFile, error) {
	if err != nil {
		return nil, err
	}
	req.Attrs, req.Filepath = nil, strings.Clone(req.Filepath)
	if r.open.Add(1) > maxOpenHandles {
		r.open.Add(-1)
		_ = f.Close()
		return nil, fmt.Errorf("too many files open in this session: at most %d", maxOpenHandles)
	}
	return &heldFile{File: f, root: r}, nil
}

type heldFile struct {
	*os.File
	root   *root
	closed atomic.Bool
}

func (h *heldFile) Close() error {
	if !h.closed.Swap(true) {
		h.root.open.Add(-1)
	}
	return h.File.Close()
}

func rootedHandlers(base string) sftp.Handlers {
	dir, err := os.OpenRoot(base)
	r := &root{base: filepath.Clean(base), dir: dir, err: err}
	return sftp.Handlers{FileGet: r, FilePut: r, FileCmd: r, FileList: r}
}

func (r *root) Close() error {
	if r.dir != nil {
		return r.dir.Close()
	}
	return nil
}

func (r *root) resolve(p string) string {
	return strings.TrimPrefix(path.Clean("/"+p), "/")
}

func (r *root) safe(p string, deref bool) (string, error) {
	if r.err != nil {
		return "", r.err
	}
	return fileops.Resolve(r.dir, r.resolve(p), deref)
}

// openRegular opens a file and nothing else. The game can leave a named pipe in
// its data, and opening one waits for its other end for as long as it takes:
// nothing, the client leaving included, ends that wait.
func (r *root) openRegular(p string, flags int) (*os.File, error) {
	f, err := r.dir.OpenFile(p, flags|syscall.O_NONBLOCK, 0o644)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err == nil && !fi.Mode().IsRegular() {
		err = errors.New("not a regular file")
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func (r *root) Fileread(req *sftp.Request) (io.ReaderAt, error) {
	p, err := r.safe(req.Filepath, true)
	if err != nil {
		return nil, err
	}
	opened, err := r.openRegular(p, os.O_RDONLY)
	f, err := r.hold(req, opened, err)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (r *root) Filewrite(req *sftp.Request) (io.WriterAt, error) {
	p, err := r.safe(req.Filepath, true)
	if err != nil {
		return nil, err
	}
	flags := os.O_RDWR | os.O_CREATE
	pf := req.Pflags()
	if pf.Trunc {
		flags |= os.O_TRUNC
	}
	if pf.Excl {
		flags |= os.O_EXCL
	}
	// Deliberately not honoring pf.Append: the request server writes via
	// WriteAt at explicit offsets, which is invalid on a file opened O_APPEND.
	opened, err := r.openRegular(p, flags)
	f, err := r.hold(req, opened, err)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (r *root) Filecmd(req *sftp.Request) error {
	if req.Method == "Symlink" {
		return r.symlink(req.Filepath, req.Target)
	}
	// Rename and removal operate on the entry itself, not its target.
	deref := req.Method != "Rename" && req.Method != "Rmdir" && req.Method != "Remove"
	p, err := r.safe(req.Filepath, deref)
	if err != nil {
		return err
	}
	switch req.Method {
	case "Setstat":
		_, err = r.setstat(p, req)
		return err
	case "Rename":
		to, err := r.safe(req.Target, false)
		if err != nil {
			return err
		}
		// As in the protocol, and in OpenSSH, a plain rename replaces nothing.
		return fileops.RenameNew(r.dir, p, to)
	case "Rmdir", "Remove":
		return r.dir.Remove(p)
	case "Mkdir":
		return r.dir.MkdirAll(p, 0o755)
	default:
		return sftp.ErrSSHFxOpUnsupported
	}
}

// PosixRename is posix-rename@openssh.com, which a client asks for to replace the
// file already there, if any.
func (r *root) PosixRename(req *sftp.Request) error {
	from, err := r.safe(req.Filepath, false)
	if err != nil {
		return err
	}
	to, err := r.safe(req.Target, false)
	if err != nil {
		return err
	}
	return r.dir.Rename(from, to)
}

// symlink creates link pointing at target, both as the client wrote them.
//
// OpenSSH sends a symlink's target before the link, the reverse of the draft it
// implements, and pkg/sftp hands them over in that order: Filepath is what the
// link points at, Target is the link. Read the other way round, `symlink /etc
// qa/sftplink` made a link named etc at the root, pointing at qa/sftplink.
//
// The link must be created inside the root, and what it points at is kept
// there too: an absolute target is taken from the root the client sees, a
// relative one from the link's directory, and ".." stops at the root either way.
func (r *root) symlink(target, link string) error {
	at, err := r.safe(link, false)
	if err != nil {
		return err
	}
	if !path.IsAbs(target) {
		target = path.Join(path.Dir(path.Clean("/"+link)), target)
	}
	to := r.resolve(target)
	if to == "" {
		to = "."
	}
	relative, err := filepath.Rel(filepath.Dir(at), to)
	if err != nil {
		return err
	}
	return r.dir.Symlink(relative, at)
}

// setstat sets the size and the mode a request carries, not its times or
// owners, and names what it changed as the log does: "truncate" for the size,
// "chmod" for the mode. A change already made when a later one fails is named
// with the error, so that the log misses no change.
func (r *root) setstat(p string, req *sftp.Request) ([]string, error) {
	return r.setAttrs(p, req.AttrFlags(), req.Attributes())
}

// setAttrs is setstat for the attributes and flags a request was parsed into.
func (r *root) setAttrs(p string, flags sftp.FileAttrFlags, attr *sftp.FileStat) ([]string, error) {
	if !flags.Size {
		if flags.Permissions {
			// Chmod must also work on a file the owner cannot read. Root.Chmod
			// uses a pinned parent and AT_SYMLINK_NOFOLLOW on Linux: a swap
			// can affect the link itself, never a target outside the root.
			if err := r.dir.Chmod(p, attr.FileMode()); err != nil {
				return nil, err
			}
			return []string{"chmod"}, nil
		}
		return nil, nil
	}
	f, err := r.openRegular(p, os.O_WRONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := f.Truncate(int64(attr.Size)); err != nil {
		return nil, err
	}
	if flags.Permissions {
		if err := f.Chmod(attr.FileMode()); err != nil {
			// The file is truncated all the same.
			return []string{"truncate"}, err
		}
		return []string{"truncate", "chmod"}, nil
	}
	return []string{"truncate"}, nil
}

// setstatOps is Filecmd for a Setstat, naming the changes it made.
func (r *root) setstatOps(req *sftp.Request) ([]string, error) {
	p, err := r.safe(req.Filepath, true)
	if err != nil {
		return nil, err
	}
	return r.setstat(p, req)
}

func (r *root) Filelist(req *sftp.Request) (sftp.ListerAt, error) {
	// Directory and file metadata are obtained through the held root.
	p, err := r.safe(req.Filepath, true)
	if err != nil {
		return nil, err
	}
	switch req.Method {
	case "List":
		opened, err := r.dir.OpenFile(p, os.O_RDONLY|syscall.O_DIRECTORY, 0)
		f, err := r.hold(req, opened, err)
		if err != nil {
			return nil, err
		}
		return &dirLister{f: f}, nil
	case "Stat":
		fi, err := r.dir.Stat(p)
		if err != nil {
			return nil, err
		}
		return listerat{fi}, nil
	default:
		return nil, sftp.ErrSSHFxOpUnsupported
	}
}

func (r *root) Lstat(req *sftp.Request) (sftp.ListerAt, error) {
	p, err := r.safe(req.Filepath, false)
	if err != nil {
		return nil, err
	}
	fi, err := r.dir.Lstat(p)
	if err != nil {
		return nil, err
	}
	return listerat{fi}, nil
}

func (r *root) Readlink(name string) (string, error) {
	p, err := r.safe(name, false)
	if err != nil {
		return "", err
	}
	target, err := r.dir.Readlink(p)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(target) {
		rel, err := filepath.Rel(r.base, target)
		if err == nil && filepath.IsLocal(rel) {
			return "/" + filepath.ToSlash(rel), nil
		}
	}
	return target, nil
}

// dirLister reads a directory as its client asks for it, so that what a session
// holds does not grow with the directory. The request server asks for one batch
// after the other, and closes it with the handle.
type dirLister struct {
	f    *heldFile
	next int64
}

func (d *dirLister) ListAt(dst []os.FileInfo, off int64) (int, error) {
	if off != d.next {
		return 0, fmt.Errorf("sshd: directory read at %d, expected %d", off, d.next)
	}
	infos, err := d.f.Readdir(len(dst)) // io.EOF at the end, with no entry
	d.next += int64(len(infos))
	return copy(dst, infos), err
}

func (d *dirLister) Close() error { return d.f.Close() }

// listerat adapts a slice of FileInfo to sftp.ListerAt.
type listerat []os.FileInfo

func (l listerat) ListAt(dst []os.FileInfo, off int64) (int, error) {
	if off >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(dst, l[off:])
	if n < len(dst) {
		return n, io.EOF
	}
	return n, nil
}

// ---- the log of what sessions change ----

// loggedHandlers tells logOp of each change a session makes, then makes it.
func loggedHandlers(h sftp.Handlers, logOp func(op, path string)) sftp.Handlers {
	return sftp.Handlers{
		FileGet:  h.FileGet,
		FileList: h.FileList,
		FilePut:  loggedPut{h.FilePut, logOp},
		FileCmd:  loggedCmd{h.FileCmd, logOp},
	}
}

type loggedPut struct {
	sftp.FileWriter
	logOp func(op, path string)
}

func (l loggedPut) Filewrite(req *sftp.Request) (io.WriterAt, error) {
	w, err := l.FileWriter.Filewrite(req)
	if err == nil {
		l.logOp("write", req.Filepath)
	}
	return w, err
}

// fromTo writes the two paths of a change so that they can be told apart: a name
// that holds the arrow between them, or starts as a quoted one, is quoted.
func fromTo(from, to string) string {
	name := func(p string) string {
		if strings.Contains(p, "->") || strings.HasPrefix(p, `"`) {
			return strconv.Quote(p)
		}
		return p
	}
	return name(from) + " -> " + name(to)
}

type loggedCmd struct {
	sftp.FileCmder
	logOp func(op, path string)
}

// setstatter makes a Setstat and names the changes it made, those made before
// a later one failed included, as root does.
type setstatter interface {
	setstatOps(req *sftp.Request) ([]string, error)
}

func (l loggedCmd) Filecmd(req *sftp.Request) error {
	if s, ok := l.FileCmder.(setstatter); ok && req.Method == "Setstat" {
		// A line for each change made -- a truncation or a chmod, which
		// the controller records -- and none for a setstat that changed
		// neither, as clients send to set times after each upload: lines
		// nobody records would crowd the changes out of what is read.
		ops, err := s.setstatOps(req)
		for _, op := range ops {
			l.logOp(op, req.Filepath)
		}
		return err
	}
	err := l.FileCmder.Filecmd(req)
	if err == nil {
		switch req.Method {
		case "Rename":
			l.logOp("rename", fromTo(req.Filepath, req.Target))
		case "Symlink":
			// pkg/sftp hands OpenSSH's order over: Filepath is the target.
			l.logOp("symlink", fromTo(req.Target, req.Filepath))
		default:
			l.logOp(strings.ToLower(req.Method), req.Filepath)
		}
	}
	return err
}

// PosixRename logs the rename that replaces as the other one.
func (l loggedCmd) PosixRename(req *sftp.Request) error {
	c, ok := l.FileCmder.(sftp.PosixRenameFileCmder)
	if !ok {
		return sftp.ErrSSHFxOpUnsupported
	}
	err := c.PosixRename(req)
	if err == nil {
		l.logOp("rename", fromTo(req.Filepath, req.Target))
	}
	return err
}
