package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/console"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/note"
	"github.com/lolozini/quetzal/internal/reconciler"
)

// File operations invoke the descriptor-confined helper in the data-manager pod
// through exec. Client paths are arguments, never shell source.

const fileOpTimeout = 60 * time.Second

// fileStreamTimeout bounds the two operations that stream their output to the
// client instead of buffering it: reading a file and archiving a directory. The
// minute that is right for a mkdir is not right for a 4 GB world: it cuts the
// transfer in the middle, and because the response is already 200 with its
// headers gone, the caller keeps a truncated file and is told nothing.
//
// A client that goes away cancels the request context on its own, so this only
// has to be longer than any download somebody is genuinely still reading. It
// matches the backup Job's deadline for the same reason: it is the point past
// which something is wrong, not a budget anyone should approach.
const fileStreamTimeout = 6 * time.Hour

type fileEntry struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	// ModTime is the last modification, in Unix seconds (0 when unknown).
	ModTime int64 `json:"mtime,omitempty"`
	Dir     bool  `json:"dir"`
}

// dataRoot returns the server's data directory (the only writable, mounted path).
func (s *Server) dataRoot(srv *models.Server) string {
	if t, err := s.Store.GetTemplate(srv.TemplateID); err == nil && t.DataPath != "" {
		return t.DataPath
	}
	return "/data"
}

// jail resolves a client-supplied relative path strictly under root. Any "..":
// path.Clean against "/" first drops leading parent refs, so the join can never
// escape root.
//
// jail confines the path *as text*. A symlink inside the volume still points
// wherever it likes, and nothing stops one appearing there — an extracted
// archive or the game itself can create one. Confinement is therefore enforced
// again by the helper's root-relative filesystem descriptors when paths are used.
func jail(root, rel string) string {
	return path.Join(root, path.Clean("/"+rel))
}

// outsideRoot answers 400 when one of paths climbs above the data directory
// ("../x", "a/../../x") and reports whether it did. jail would confine such a
// path, but silently: a write to "../escape.txt" landed in the data directory
// as "escape.txt", and nothing told the caller that the path had been changed.
func outsideRoot(w http.ResponseWriter, paths ...string) bool {
	for _, p := range paths {
		if c := path.Clean(strings.TrimLeft(p, "/")); c == ".." || strings.HasPrefix(c, "../") {
			writeErr(w, http.StatusBadRequest, apierr.Newf("path_outside_data", apierr.Params{"path": p}, "path escapes the data directory: %s", p))
			return true
		}
	}
	return false
}

// defaultDataReadyTimeout bounds how long file access waits for the data-manager
// pod to become running (it may need scheduling and an image pull). Overridable
// via Server.DataReadyTimeout (e.g. in tests).
const defaultDataReadyTimeout = 2 * time.Minute

// fileContext loads the server (requiring the files permission), resolves its
// data root and target cluster, and finds the data-manager pod to operate in.
// The data-manager mounts the data volume permanently, so file operations work
// whether the game is running or stopped. It writes the error response itself and
// returns ok=false on any failure.
func (s *Server) fileContext(w http.ResponseWriter, r *http.Request) (srv *models.Server, root string, cs kubernetes.Interface, cfg *rest.Config, pod string, ok bool) {
	srv, ok = s.requireServer(w, r, models.PermFiles)
	if !ok {
		return
	}
	if q := r.URL.Query(); outsideRoot(w, q.Get("path"), q.Get("to")) {
		return nil, "", nil, nil, "", false
	}
	// Transfers freeze every writer before their snapshot; restores likewise
	// require exclusive access to the data volume.
	if transferInProgress(w, srv) || s.restoreInProgress(w, srv) {
		return nil, "", nil, nil, "", false
	}
	root = s.dataRoot(srv)
	cs, cfg, err := s.clientsFor(srv)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, kubeError("cluster_unavailable", "target cluster unavailable", err))
		return nil, "", nil, nil, "", false
	}
	pod, err = s.dataPodName(r.Context(), cs, srv.Namespace, srv.Slug)
	var unavailable errDataUnavailable
	switch {
	case errors.As(err, &unavailable):
		writeErr(w, http.StatusServiceUnavailable, apierr.Detail("files_unavailable", "file management is unavailable", unavailable))
		return nil, "", nil, nil, "", false
	case err != nil:
		writeCode(w, http.StatusConflict, "files_starting", "file management is temporarily unavailable (the data manager is starting, or a restore is in progress)")
		return nil, "", nil, nil, "", false
	}
	return srv, root, cs, cfg, pod, true
}

// errDataUnavailable is file access refused for a reason waiting will not fix,
// and worth saying. A node that stopped answering used to cost two minutes of
// waiting and end in "the data manager is starting, or a restore is in
// progress".
type errDataUnavailable struct{ msg string }

func (e errDataUnavailable) Error() string { return e.msg }

// unschedulableGrace is how long a data-manager pod may stay unschedulable
// before that counts as an answer: a new server's pod can be refused for a
// moment while its volume is provisioned.
const unschedulableGrace = 20 * time.Second

// dataPodTrouble says why none of pods can serve files when waiting will not
// change it: the node they are on is not responding, or no node can take them.
func dataPodTrouble(ctx context.Context, cs kubernetes.Interface, pods []corev1.Pod) string {
	for i := range pods {
		p := &pods[i]
		if p.DeletionTimestamp != nil {
			continue
		}
		if c := reconciler.PodCondition(p, corev1.PodScheduled); reconciler.Unschedulable(p) != "" && time.Since(c.LastTransitionTime.Time) > unschedulableGrace {
			return "no node can mount this server's files right now (" + reconciler.Unschedulable(p) + ")"
		}
		if p.Spec.NodeName == "" || !podNotReady(p) {
			continue
		}
		if n, err := cs.CoreV1().Nodes().Get(ctx, p.Spec.NodeName, metav1.GetOptions{}); err == nil && !reconciler.NodeReady(n) {
			return fmt.Sprintf("the node %s, which holds this server's files, is not responding", n.Name)
		}
	}
	return ""
}

// podNotReady reports whether a pod is known not to be ready. The node
// controller marks the pods of a node that stopped answering that way, while
// their containers still read "running", since the kubelet that would say
// otherwise is gone.
func podNotReady(p *corev1.Pod) bool {
	c := reconciler.PodCondition(p, corev1.PodReady)
	return c != nil && c.Status == corev1.ConditionFalse
}

// dataPodName returns the name of the server's running data-manager pod, waiting
// briefly if it is still starting. The data-manager is the permanent pod (created
// by the reconciler) that mounts the data volume; it is scaled to zero only
// during a restore, in which case this returns an error.
func (s *Server) dataPodName(ctx context.Context, cs kubernetes.Interface, ns, slug string) (string, error) {
	timeout := s.DataReadyTimeout
	if timeout <= 0 {
		timeout = defaultDataReadyTimeout
	}
	deadline := time.Now().Add(timeout)
	for {
		pods, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: reconciler.DataLabel + "=" + slug})
		if err == nil {
			for i := range pods.Items {
				p := &pods.Items[i]
				if p.DeletionTimestamp == nil && p.Status.Phase == corev1.PodRunning && containerRunning(p, reconciler.WorkloadName) && !podNotReady(p) {
					return p.Name, nil
				}
			}
			if why := dataPodTrouble(ctx, cs, pods.Items); why != "" {
				return "", errDataUnavailable{why}
			}
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return "", fmt.Errorf("data manager pod not ready")
		}
		select {
		case <-ctx.Done():
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// containerRunning reports whether the named container in the pod is running.
func containerRunning(p *corev1.Pod, name string) bool {
	for _, cs := range p.Status.ContainerStatuses {
		if cs.Name == name {
			return cs.State.Running != nil
		}
	}
	return false
}

// execFile is fileExec for a short operation, with its timeout.
func (s *Server) execFile(ctx context.Context, r *http.Request, srv *models.Server, cs kubernetes.Interface, cfg *rest.Config, pod string, cmd []string, stdin io.Reader, stdout io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, fileOpTimeout)
	defer cancel()
	return s.fileExec(ctx, r, srv, cs, cfg, pod, cmd, stdin, stdout)
}

// The helper's exit codes. A path that leaves the data directory is the caller's
// doing -- a mistake, or someone probing -- while an unreachable data directory
// is ours. Both used to come back as 502, which said the data manager was
// broken and made a traversal attempt look like an outage in the logs.
const (
	fileOpBadRequest = 4 // the caller asked for something the jail refuses
	fileOpNoDataRoot = 5 // the data directory itself is unreachable
	fileOpNotFound   = 6 // the path is not there
	fileOpTaken      = 8 // the file to create is there already
)

// writeFileOpError answers a failed file operation with the status that matches
// its cause: the caller's when the helper refused the path, ours otherwise.
func writeFileOpError(w http.ResponseWriter, what string, err error) {
	var tooLarge *http.MaxBytesError
	switch {
	case errors.Is(err, errFileAccessChanged):
		writeErr(w, http.StatusConflict, errFileAccessChanged)
		return
	case errors.Is(err, errFileAccessUnchecked):
		writeErr(w, http.StatusServiceUnavailable, errFileAccessUnchecked)
		return
	case errors.Is(err, errBodyCutShort):
		writeErr(w, http.StatusBadRequest, errBodyCutShort)
		return
	case errors.As(err, &tooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the body is larger than %d MiB", tooLarge.Limit>>20))
		return
	}
	var ex *console.ExitError
	if errors.As(err, &ex) {
		// The script's own words, without the exec plumbing around them.
		switch ex.Code() {
		case fileOpBadRequest:
			writeError(w, http.StatusBadRequest, ex.Stderr)
			return
		case fileOpNotFound:
			writeError(w, http.StatusNotFound, ex.Stderr)
			return
		case fileOpTaken:
			writeCode(w, http.StatusConflict, "file_exists", "a file or a folder with this name already exists")
			return
		}
		if ex.Code() > 0 && ex.Stderr != "" {
			writeError(w, http.StatusBadGateway, what+": "+ex.Stderr)
			return
		}
	}
	// The helper did not get to say anything: what is left is about the way to
	// it, and names the cluster's or the node's address.
	log.Printf("files: %s: %v", what, err)
	writeErr(w, http.StatusBadGateway, apierr.Newf("files_unreachable", nil,
		"%s: this server's files could not be reached; try again, and tell an administrator if it goes on", what))
}

// kubeNotice is what a user is told of err, an answer of Kubernetes about one of
// their server's objects. That the object is not there, or not ready for the
// request, is theirs to know. Any other error names addresses of the cluster, and
// is left to the log.
func kubeNotice(what string, err error) string {
	if apierrors.IsBadRequest(err) || apierrors.IsNotFound(err) {
		return what + ": " + err.Error()
	}
	log.Printf("%s: %v", what, err)
	return what + "; the panel's log says why"
}

// countingWriter tracks how many bytes have reached the client, which is what
// decides whether a failure can still be reported or has to abort a response
// that is already in flight.
type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// interrupt makes a write that is blocked, on a client that has stopped
// reading, fail (see fileExec).
func (c *countingWriter) interrupt() {
	if w, ok := c.w.(http.ResponseWriter); ok {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now())
	}
}

// streamFailed ends a download that failed.
//
// Before the first byte, that is an ordinary error response. After it, the
// status line said 200 and the headers are long gone: writing a JSON error there
// appends it to the bytes already sent, so the caller stores a truncated file
// carrying "{"error":...}" at the end and a success code in front of it -- which
// is how a half-downloaded world passes for a whole one. There is no way to
// retract a status, so the response is aborted instead. That breaks the
// transfer, which is the one failure every HTTP client already checks for.
func streamFailed(w http.ResponseWriter, what string, sent int64, err error) {
	if sent == 0 {
		// Nothing was written, so the download headers set in advance still
		// describe an attachment that will not be sent.
		w.Header().Del("Content-Disposition")
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		writeFileOpError(w, what, err)
		return
	}
	log.Printf("files: %s after %d bytes streamed: %v", what, sent, err)
	panic(http.ErrAbortHandler)
}

// fileCommand invokes the descriptor-confined file helper in the data manager.
func fileCommand(root, op string, args ...string) []string {
	return append([]string{"/quetzal-bin/sftp", "fileop", root, op}, args...)
}

// parseListing reads NUL-delimited records emitted by the file helper.
func parseListing(out string) []fileEntry {
	entries := []fileEntry{}
	for _, rec := range strings.Split(out, "\x00") {
		if e, ok := listingEntry(rec); ok {
			entries = append(entries, e)
		}
	}
	return entries
}

// listingEntry reads one record of the helper's listing. ok is false for a
// record that is not whole, which the listing leaves out.
func listingEntry(rec string) (e fileEntry, ok bool) {
	parts := strings.SplitN(rec, "\t", 4)
	if len(parts) != 4 || parts[3] == "" {
		return fileEntry{}, false
	}
	size, _ := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
	// find gives the time with its fraction ("1727800000.1234567890").
	secs, _, _ := strings.Cut(strings.TrimSpace(parts[2]), ".")
	mtime, _ := strconv.ParseInt(secs, 10, 64)
	dir := parts[0] == "d"
	if dir {
		size = 0 // find gives a directory's own size, the loop none
	}
	return fileEntry{Name: parts[3], Size: size, ModTime: mtime, Dir: dir}, true
}

// listingCommitBytes is how much of a listing's JSON is held back before the
// response is committed. A listing that fits is answered exactly as one built
// whole was, a failure included; past it, entries go out as they are parsed,
// and a failure can only abort the response (see streamFailed).
const listingCommitBytes = 32 << 10

// maxListingRecord bounds one record of the helper's listing: a type, a size, a
// time and one file name, which Linux caps at 255 bytes.
const maxListingRecord = 4 << 10

var (
	errListingRecordTooLong = errors.New("the file helper printed a listing record longer than any file name")
	errListingClosed        = errors.New("the listing was already answered")
)

// listingWriter encodes the helper's listing, as the exec delivers it, into the
// JSON array writeJSON made of it. The listing used to be collected, parsed and
// encoded whole before its first byte went out: memory in proportion to a
// directory that holds as many names as its tenant cares to put there, in a
// heap every tenant shares, and kept for as long as a client took to read it.
// What this holds is the start of one record and, until the response is
// committed, about listingCommitBytes of JSON, however large the directory.
//
// The exec calls Write from its own goroutine and may still do so after it has
// returned, so everything is behind mu, and finish closes the writer.
type listingWriter struct {
	w      http.ResponseWriter
	cancel context.CancelCauseFunc

	mu      sync.Mutex
	partial []byte       // the start of a record whose NUL has not come yet
	held    bytes.Buffer // JSON not yet handed to the client
	count   int          // entries encoded
	sent    int64        // bytes handed to the client; 0 until it is committed
	err     error        // why the listing stopped early
	closed  bool
}

func newListingWriter(w http.ResponseWriter, cancel context.CancelCauseFunc) *listingWriter {
	l := &listingWriter{w: w, cancel: cancel}
	l.held.WriteByte('[')
	return l
}

func (l *listingWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.closed:
		return 0, errListingClosed
	case l.err != nil:
		return 0, l.err
	}
	n := len(p)
	for len(p) > 0 {
		end := bytes.IndexByte(p, 0)
		if end < 0 {
			end = len(p)
		}
		if len(l.partial)+end > maxListingRecord {
			return 0, l.stop(errListingRecordTooLong)
		}
		if end == len(p) {
			l.partial = append(l.partial, p...)
			break
		}
		l.partial = append(l.partial, p[:end]...)
		l.add(l.partial)
		l.partial = l.partial[:0]
		p = p[end+1:]
		if l.sent > 0 || l.held.Len() >= listingCommitBytes {
			if err := l.flush(); err != nil {
				return 0, l.stop(err)
			}
		}
	}
	return n, nil
}

// add encodes one record into held.
func (l *listingWriter) add(rec []byte) {
	e, ok := listingEntry(string(rec))
	if !ok {
		return
	}
	b, _ := json.Marshal(e) // a fileEntry always encodes
	if l.count > 0 {
		l.held.WriteByte(',')
	}
	l.count++
	l.held.Write(b)
}

// flush hands what is held to the client, committing the response the first
// time.
func (l *listingWriter) flush() error {
	if l.sent == 0 {
		// The client decides how fast it reads, and the panel's server sets no
		// WriteTimeout: without a deadline, one that stops reading keeps this
		// listing, and the exec behind it, for as long as it likes.
		_ = http.NewResponseController(l.w).SetWriteDeadline(time.Now().Add(fileOpTimeout))
		l.w.Header().Set("Content-Type", "application/json")
		l.w.WriteHeader(http.StatusOK)
	}
	l.sent += int64(l.held.Len())
	_, err := l.w.Write(l.held.Bytes())
	l.held.Reset()
	return err
}

// stop records why the listing ends early and stops the exec, which would
// otherwise run on to its timeout with nobody reading it.
func (l *listingWriter) stop(err error) error {
	l.err = err
	l.cancel(err)
	return err
}

// finish closes the writer once the exec has returned, with execErr its
// outcome. It sends the rest of the listing, or returns why it failed along
// with how many bytes the client was already handed.
func (l *listingWriter) finish(execErr error) (sent int64, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	// The writer giving up is the failure even when the exec reports success:
	// the helper can exit before the cancellation reaches it, and what it
	// printed then is not the whole listing.
	if l.err != nil {
		return l.sent, l.err
	}
	if execErr != nil {
		return l.sent, execErr
	}
	// parseListing reads what follows the last NUL as one more record.
	l.add(l.partial)
	l.held.WriteString("]\n")
	// A client gone by now is not told, as writeJSON did not tell it either.
	_ = l.flush()
	// The deadline was set for this response. Cleared here, it is not carried
	// into the next request the connection serves.
	_ = http.NewResponseController(l.w).SetWriteDeadline(time.Time{})
	return l.sent, nil
}

func (s *Server) handleListFiles(w http.ResponseWriter, r *http.Request) {
	srv, root, cs, cfg, pod, ok := s.fileContext(w, r)
	if !ok {
		return
	}
	dir := jail(root, r.URL.Query().Get("path"))
	ctx, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
	out := newListingWriter(w, cancel)
	execErr := s.execFile(ctx, r, srv, cs, cfg, pod, fileCommand(root, "list", dir), nil, out)
	if sent, err := out.finish(execErr); err != nil {
		streamFailed(w, "list failed", sent, err)
	}
}

func (s *Server) handleReadFile(w http.ResponseWriter, r *http.Request) {
	srv, root, cs, cfg, pod, ok := s.fileContext(w, r)
	if !ok {
		return
	}
	full := jail(root, r.URL.Query().Get("path"))
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", `attachment; filename="`+sanitizeFilename(path.Base(full))+`"`)
	} else {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	// Stream the helper's stdout without buffering large files.
	cmd := fileCommand(root, "read", full)
	ctx, cancel := context.WithTimeout(r.Context(), fileStreamTimeout)
	defer cancel()
	out := &countingWriter{w: w}
	if err := s.fileDownload(ctx, r, srv, cs, cfg, pod, cmd, out); err != nil {
		streamFailed(w, "read failed", out.n, err)
		return
	}
}

// handleArchiveFile streams a gzip tarball of a file or directory, so whole
// folders can be downloaded (not just single files).
func (s *Server) handleArchiveFile(w http.ResponseWriter, r *http.Request) {
	srv, root, cs, cfg, pod, ok := s.fileContext(w, r)
	if !ok {
		return
	}
	full := jail(root, r.URL.Query().Get("path"))
	name := path.Base(full)
	if name == "/" || name == "." || name == "" {
		name = "files"
	}
	done, ok := s.fileJob(w, r, srv)
	if !ok {
		return
	}
	defer done()
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+sanitizeFilename(name)+`.tar.gz"`)
	cmd := fileCommand(root, "archive", full)
	ctx, cancel := context.WithTimeout(r.Context(), fileStreamTimeout)
	defer cancel()
	out := &countingWriter{w: w}
	if err := s.fileDownload(ctx, r, srv, cs, cfg, pod, cmd, out); err != nil {
		streamFailed(w, "archive failed", out.n, err)
	}
}

// extractTimeout bounds an archive upload+extraction (modpacks can be large).
const extractTimeout = 15 * time.Minute

// handleExtractArchive uploads an archive and unpacks it into a directory of the
// server's data volume — for importing a world, a modpack, or a Pterodactyl
// backup. The archive streams through exec into the confined helper.
func (s *Server) handleExtractArchive(w http.ResponseWriter, r *http.Request) {
	srv, root, cs, cfg, pod, ok := s.fileContext(w, r)
	if !ok {
		return
	}
	dir := jail(root, r.URL.Query().Get("path"))
	format := "tar"
	if strings.EqualFold(r.URL.Query().Get("format"), "zip") {
		format = "zip"
	}
	done, ok := s.fileJob(w, r, srv)
	if !ok {
		return
	}
	defer done()
	body := http.MaxBytesReader(w, r.Body, 2<<30) // 2 GiB cap
	ctx, cancel := context.WithTimeout(r.Context(), extractTimeout)
	defer cancel()
	err := s.spoolBody(ctx, r, srv, cs, cfg, pod, root, dir, format, body)
	s.auditFiles(r, srv, "files.extract", note.Text(relParam(r)+" ("+format+")"), err)
	if err != nil {
		writeFileOpError(w, "extract failed", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// maxRetriableWrite bounds how much of an upload is held in memory so a failed
// write can be retried. Editor saves and config files sit far below it; a larger
// body still streams straight through, but gets a single attempt. All of them
// together stay under writeBufferTotal.
const maxRetriableWrite = 8 << 20 // 8 MiB

func (s *Server) handleWriteFile(w http.ResponseWriter, r *http.Request) {
	srv, root, cs, cfg, pod, ok := s.fileContext(w, r)
	if !ok {
		return
	}
	full := jail(root, r.URL.Query().Get("path"))
	op := "write"
	if r.URL.Query().Get("create") == "1" {
		op = "create"
		if r.ContentLength < 0 {
			writeCode(w, http.StatusLengthRequired, "file_length_required", "creating a file needs its Content-Length")
			return
		}
	}
	body := http.MaxBytesReader(w, r.Body, 256<<20) // 256 MiB cap

	// Hold a small payload so a lost write can be retried: the first exec into a
	// freshly-started container occasionally delivers no stdin at all, and a
	// second attempt on a warm channel goes through.
	var retry []byte
	var src io.Reader = body
	expected := ""
	if r.ContentLength >= 0 {
		expected = strconv.FormatInt(r.ContentLength, 10)
		if done, ok := s.holdWrite(r, r.ContentLength); ok {
			defer done()
			// A client that stops sending does not keep the memory.
			rc := http.NewResponseController(w)
			_ = rc.SetReadDeadline(time.Now().Add(uploadChunkTimeout))
			buf, err := io.ReadAll(body)
			_ = rc.SetReadDeadline(time.Time{})
			if err != nil {
				writeCode(w, http.StatusBadRequest, "body_unreadable", "could not read body")
				return
			}
			retry, src = buf, bytes.NewReader(buf)
		}
	}

	// The body streams through the exec as the client sends it, so the write
	// lasts as long as the upload: the minute a mkdir gets cut every upload that
	// took longer -- a 150 MB modpack jar on a home uplink -- and the file was
	// refused after the whole transfer. The request context still ends it as soon
	// as the client goes away.
	write := func(in io.Reader) error {
		ctx, cancel := context.WithTimeout(r.Context(), fileJobTimeout)
		defer cancel()
		if expected == "" {
			// Of unknown length, so the helper cannot tell a body that broke
			// off from a whole one.
			return s.spoolBody(ctx, r, srv, cs, cfg, pod, root, full, "", in)
		}
		return s.fileExec(ctx, r, srv, cs, cfg, pod,
			fileCommand(root, op, full, expected), in, io.Discard)
	}
	err := write(src)
	again := retry != nil && !errors.Is(err, errFileAccessChanged)
	if op == "create" {
		// Unless the helper said that it left nothing, the first attempt may have
		// created the file, and the second would find it in the way.
		var ex *console.ExitError
		again = again && errors.As(err, &ex) && ex.Code() > 0 && ex.Code() != fileOpTaken
		if ex != nil && ex.Code() == fileOpTaken {
			err = nothingDone{err}
		}
	}
	if err != nil && again {
		// A second attempt that did not start says nothing of the first, which
		// may have written the file.
		if again := write(bytes.NewReader(retry)); !errors.As(again, new(nothingDone)) {
			err = again
		}
	}
	s.auditFiles(r, srv, "files.write", note.Text(relParam(r)), err)
	if err != nil {
		writeFileOpError(w, "write failed", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleMkdir(w http.ResponseWriter, r *http.Request) {
	srv, root, cs, cfg, pod, ok := s.fileContext(w, r)
	if !ok {
		return
	}
	full := jail(root, r.URL.Query().Get("path"))
	err := s.fileJobExec(r, srv, cs, cfg, pod, fileOpTimeout, fileCommand(root, "mkdir", full), io.Discard)
	s.auditFiles(r, srv, "files.mkdir", note.Text(relParam(r)), err)
	if err != nil {
		writeFileOpError(w, "mkdir failed", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteFile(w http.ResponseWriter, r *http.Request) {
	srv, root, cs, cfg, pod, ok := s.fileContext(w, r)
	if !ok {
		return
	}
	rel := r.URL.Query().Get("path")
	if path.Clean("/"+rel) == "/" {
		writeCode(w, http.StatusBadRequest, "data_root_undeletable", "refusing to delete the data root")
		return
	}
	full := jail(root, rel)
	err := s.fileJobExec(r, srv, cs, cfg, pod, fileStreamTimeout, fileCommand(root, "delete", full), io.Discard)
	s.auditFiles(r, srv, "files.delete", note.Text(rel), err)
	if err != nil {
		writeFileOpError(w, "delete failed", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRenameFile(w http.ResponseWriter, r *http.Request) {
	srv, root, cs, cfg, pod, ok := s.fileContext(w, r)
	if !ok {
		return
	}
	from := jail(root, r.URL.Query().Get("path"))
	toRel := r.URL.Query().Get("to")
	if strings.TrimSpace(toRel) == "" {
		writeCode(w, http.StatusBadRequest, "destination_required", "missing 'to'")
		return
	}
	to := jail(root, toRel)
	err := s.fileJobExec(r, srv, cs, cfg, pod, fileOpTimeout, fileCommand(root, "rename", from, to), io.Discard)
	s.auditFiles(r, srv, "files.rename", note.Text(relParam(r)+" -> "+toRel), err)
	if err != nil {
		writeFileOpError(w, "rename failed", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func relParam(r *http.Request) string { return r.URL.Query().Get("path") }

// sanitizeFilename strips characters unsafe for a Content-Disposition filename.
func sanitizeFilename(name string) string {
	return strings.NewReplacer(`"`, "", "\\", "", "\n", "", "\r", "").Replace(name)
}
