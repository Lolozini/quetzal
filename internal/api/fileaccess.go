package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/fileops"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
	"github.com/lolozini/quetzal/internal/store"
)

// fileContext decides whether a request may touch a server's files when the
// request arrives. A request lasts as long as its body takes to come, or its
// answer to be read: hours, for a world. What was true at its start is asked
// again before each command it runs in the server's pod, and while one runs, as
// the console and SFTP do for their open sessions.

// fileWatchInterval is how often a running file operation is checked. It is the
// cadence of the console and of SFTP. A variable for the tests.
var fileWatchInterval = 5 * time.Second

// fileWatchPatience is how long the database may leave the checks unanswered
// before the operation is stopped: its restart does not cut a download that has
// been running for an hour. Access is not taken back meanwhile either, since
// that is written there. A variable for the tests.
var fileWatchPatience = 2 * time.Minute

var errFileAccessChanged = apierr.New("file_access_changed", "stopped: you no longer have access to this server's files, or the server was suspended, restored or moved meanwhile")

var errFileAccessUnchecked = apierr.New("file_access_unchecked", "stopped: the panel's database has not answered for a while, so your access to this server's files could not be checked; try again later")

// fileAccessStands asks again what fileContext asked. The error is a database
// that did not answer.
func (s *Server) fileAccessStands(r *http.Request, srv *models.Server) (bool, error) {
	u, err := s.resolveCurrentUser(r, false)
	if err != nil {
		return false, unlessNotFound(err)
	}
	now, err := s.Store.GetServer(srv.ID)
	if err != nil {
		return false, unlessNotFound(err)
	}
	if s.twoFactorMissing(u) || !s.can(u, now, models.PermFiles) ||
		now.DesiredState == models.StateSuspended && !u.HasAdminPerm(models.AdminPermServers) ||
		now.ClusterID != srv.ClusterID || now.Transfer != nil {
		return false, nil
	}
	restoring, err := s.Store.HasActiveRestore(srv.ID)
	return err == nil && !restoring, err
}

func unlessNotFound(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	return err
}

// nothingDone is the failure of an operation that has not touched the server's
// files.
type nothingDone struct{ error }

func (e nothingDone) Unwrap() error { return e.error }

// auditFiles records an operation on a server's files that ended with err. One
// that failed is recorded too, unless it did nothing: it handles entries one by
// one, and those it had dealt with before the one that stopped it stay so.
func (s *Server) auditFiles(r *http.Request, srv *models.Server, action string, what note.Note, err error) {
	if errors.As(err, new(nothingDone)) {
		return
	}
	// A file can have a name that is not text, which PostgreSQL refuses with
	// the whole entry.
	clean := func(t string) string {
		return strings.ReplaceAll(strings.ToValidUTF8(t, "\uFFFD"), "\x00", "\uFFFD")
	}
	detail := clean(what.String())
	if detail == "" {
		detail = "/" // no path named: the server's folder itself
	}
	said := note.Newf(what.Code, note.List{what}.Map(clean)[0].Params, "%s", detail)
	if err != nil {
		failed := note.Newf("file_operation_failed", nil, "%s (failed, may be partly done)", detail)
		if said.Code != "" {
			failed.Cause = note.Of(said)
		} else {
			failed.Params = note.Params{"detail": detail}
		}
		said = failed
	}
	s.auditNote(r, srv.ID, action, said)
}

// checkFileAccess asks, before a command runs, whether r may still touch srv's
// files. A database that does not answer is waited for as fileExec waits for it
// while a command runs: an upload whose last byte comes during its restart is
// neither lost nor put in place unchecked.
func (s *Server) checkFileAccess(ctx context.Context, r *http.Request, srv *models.Server) error {
	asked := time.Now()
	for {
		ok, err := s.fileAccessStands(r, srv)
		switch {
		case err == nil && !ok:
			return nothingDone{errFileAccessChanged}
		case err == nil:
			return nil
		case time.Since(asked) >= fileWatchPatience:
			return nothingDone{errFileAccessUnchecked}
		}
		select {
		case <-ctx.Done():
			return nothingDone{err}
		case <-time.After(fileWatchInterval):
		}
	}
}

// fileJobExec is fileExec for a command that works in the pod without exchanging
// anything with the client: deleting, moving, copying, packing, unpacking, putting
// an upload in place. Such a command goes on when its exec is cut, so cutting it,
// with the client or with its access, would only lose sight of it: its place
// among the account's operations would be free, and what it did would not be
// recorded.
func (s *Server) fileJobExec(r *http.Request, srv *models.Server, cs kubernetes.Interface, cfg *rest.Config, pod string, timeout time.Duration, cmd []string, stdout io.Writer) error {
	if err := s.checkFileAccess(r.Context(), r, srv); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), timeout)
	defer cancel()
	return s.podExec(ctx, cs, cfg, srv.Namespace, pod, cmd, nil, stdout)
}

// fileExec runs a command of r's in the data manager of srv, for as long as r
// may touch its files. It returns errFileAccessChanged when that is over, and
// errFileAccessUnchecked when nothing could tell for fileWatchPatience.
func (s *Server) fileExec(ctx context.Context, r *http.Request, srv *models.Server, cs kubernetes.Interface, cfg *rest.Config, pod string, cmd []string, stdin io.Reader, stdout io.Writer) error {
	if err := s.checkFileAccess(ctx, r, srv); err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	// The exec waits for a write under way. Undone before cancel above, so that
	// the connection's next request does not inherit the interruption.
	if out, ok := stdout.(interface{ interrupt() }); ok {
		defer context.AfterFunc(ctx, out.interrupt)()
	}
	// Both are read here: the watch may outlive the request by a moment, and a
	// test that follows sets them.
	t, patience := time.NewTicker(fileWatchInterval), fileWatchPatience
	go func() {
		defer t.Stop()
		answered := time.Now()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			ok, err := s.fileAccessStands(r, srv)
			switch {
			case err == nil && !ok:
				cancel(errFileAccessChanged)
				return
			case err == nil:
				answered = time.Now()
			case time.Since(answered) >= patience:
				cancel(errFileAccessUnchecked)
				return
			}
		}
	}()
	err := s.podExec(ctx, cs, cfg, srv.Namespace, pod, cmd, stdin, stdout)
	if cause := context.Cause(ctx); err != nil && (errors.Is(cause, errFileAccessChanged) || errors.Is(cause, errFileAccessUnchecked)) {
		return cause
	}
	return err
}

// download hands the client what fileDownload takes out of its frames.
type download struct {
	fileops.Unframer
	out *countingWriter
}

func (d *download) interrupt() { d.out.interrupt() }

// fileDownload is fileExec for a command whose output is a file the client
// keeps: it fails when some of it did not come, which an exec does not say (see
// fileops.Framed).
func (s *Server) fileDownload(ctx context.Context, r *http.Request, srv *models.Server, cs kubernetes.Interface, cfg *rest.Config, pod string, cmd []string, out *countingWriter) error {
	held, release := io.Pipe()
	defer release.Close()
	defer context.AfterFunc(ctx, func() { _ = release.Close() })()
	d := &download{out: out, Unframer: fileops.Unframer{W: out, End: func() { _ = release.Close() }}}
	if err := s.fileExec(ctx, r, srv, cs, cfg, pod, append(cmd, fileops.Framed), held, d); err != nil {
		return err
	}
	return d.Err()
}

// bodyReader counts what a request's body delivered and keeps why it ended. The
// exec takes a body that broke off for one that ended.
type bodyReader struct {
	r io.Reader

	mu  sync.Mutex
	n   int64
	err error // nil until the body ends
}

func (b *bodyReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.n += int64(n)
	if err != nil {
		b.err = err
	}
	return n, err
}

var errBodyCutShort = apierr.New("body_unreadable", "could not read body")

// whole is how long the body was, once it has been read to its end.
func (b *bodyReader) whole() (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.err == nil || !errors.Is(b.err, io.EOF) {
		var tooLarge *http.MaxBytesError
		if errors.As(b.err, &tooLarge) {
			return 0, tooLarge
		}
		return 0, errBodyCutShort
	}
	return b.n, nil
}

// spoolBody gathers a body in a temporary file of the server's volume, as an
// upload in pieces does, then finishes it: puts it in place as the file dst, or
// unpacks it into the directory dst when format names an archive's. The helper
// reads a body that broke off, or whose request was stopped, like one that
// ended; finishing apart leaves such a body without effect.
func (s *Server) spoolBody(ctx context.Context, r *http.Request, srv *models.Server, cs kubernetes.Interface, cfg *rest.Config, pod, root, dst, format string, body io.Reader) (err error) {
	id, err := newUploadID()
	if err != nil {
		return err
	}
	tmp := dst + ".quetzal-part-" + id
	if format != "" {
		tmp = path.Join(dst, ".quetzal-upload-"+id)
		if err := s.fileExec(ctx, r, srv, cs, cfg, pod, fileCommand(root, "upload-check", dst, models.UploadArchive), nil, io.Discard); err != nil {
			return nothingDone{err}
		}
	}
	defer func() {
		if err != nil {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fileOpTimeout)
			defer cancel()
			_ = s.podExec(ctx, cs, cfg, srv.Namespace, pod, fileCommand(root, "upload-remove", tmp), nil, io.Discard)
		}
	}()
	in := &bodyReader{r: body}
	if err := s.fileExec(ctx, r, srv, cs, cfg, pod, fileCommand(root, "upload-append", tmp, "0"), in, io.Discard); err != nil {
		return nothingDone{err}
	}
	n, err := in.whole()
	if err != nil {
		return nothingDone{err}
	}
	size := strconv.FormatInt(n, 10)
	if format != "" {
		return s.fileJobExec(r, srv, cs, cfg, pod, fileStreamTimeout, fileCommand(root, "upload-finish-archive", tmp, dst, size, format), io.Discard)
	}
	return s.fileJobExec(r, srv, cs, cfg, pod, fileOpTimeout, fileCommand(root, "upload-finish-file", tmp, dst, size), io.Discard)
}
