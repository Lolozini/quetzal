// Package console proxies a server's live console over a WebSocket: stdout via
// the pod log stream, stdin via the Kubernetes attach subresource. No sidecar
// and no RCON server are required — this is the generic, game-agnostic console.
//
// The stream is resilient: it waits for the container to actually be running
// before attaching (a pod that is still Pending has no host and no container to
// attach to) and re-attaches across restarts, so a freshly-created or
// crash-looping server shows logs instead of a one-shot error.
package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"
	utilexec "k8s.io/client-go/util/exec"

	"github.com/lolozini/quetzal/internal/reconciler"
)

const (
	// pongWait is how long we wait for a pong before treating the connection as
	// dead; pingPeriod must be shorter so we ping in time.
	pongWait   = 60 * time.Second
	pingPeriod = (pongWait * 9) / 10
	// pollInterval is how often we re-check for a running container while waiting.
	pollInterval = 1500 * time.Millisecond
	// A container that has not come up after pollPatience, an image being
	// pulled or a server that cannot start, is looked for every slowPoll: all
	// the consoles of a cluster share one client.
	slowPoll     = 5 * time.Second
	pollPatience = time.Minute
	// Match the SFTP live-key check cadence. Input and reattachment also check.
	revokeInterval  = 5 * time.Second
	maxInputMessage = 16 * 1024
)

// Message is a console frame exchanged with the browser.
type Message struct {
	// Type is "stdout" (server->client), "stdin" (client->server),
	// "status", or "error".
	Type string `json:"type"`
	Data string `json:"data"`
	// Code and Params say which "error" it is, as in the API's answers.
	Code   string         `json:"code,omitempty"`
	Params map[string]any `json:"params,omitempty"`
}

// ErrNoPod is FindRunningPod's answer for a server that has no pod at all.
var ErrNoPod = errors.New("no pod found")

// FindRunningPod returns the name of a running pod for the given server slug,
// falling back to any non-terminating pod. Used by best-effort callers (graceful
// stop, stats); the interactive console uses runningContainerPod instead.
func FindRunningPod(ctx context.Context, cs kubernetes.Interface, ns, slug string) (string, error) {
	pods, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{
		LabelSelector: reconciler.ServerLabel + "=" + slug,
	})
	if err != nil {
		return "", err
	}
	var fallback string
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.DeletionTimestamp != nil {
			continue
		}
		if p.Status.Phase == corev1.PodRunning {
			return p.Name, nil
		}
		if fallback == "" {
			fallback = p.Name
		}
	}
	if fallback != "" {
		return fallback, nil
	}
	return "", fmt.Errorf("%w for server %q (is it running?)", ErrNoPod, slug)
}

// SetupContainers are the init containers, in the order Kubernetes runs them:
// the config render helpers and the template's install script. ContainerLog
// reads these when a server never gets past its setup.
var SetupContainers = []string{
	reconciler.InstallContainer,
	reconciler.RenderCopyContainer,
	reconciler.RenderConfigContainer,
}

// ContainerLog returns the last tail lines a container wrote. Unlike the console
// it does not follow, and it works on a container that has already exited —
// which is the whole point: an install script that failed is gone by the time
// anyone asks why.
func ContainerLog(ctx context.Context, cs kubernetes.Interface, ns, pod, container string, tail int64) (string, error) {
	limit := int64(maxLogBytes)
	opts := &corev1.PodLogOptions{Container: container, LimitBytes: &limit}
	if tail > 0 {
		opts.TailLines = &tail
	}
	stream, err := cs.CoreV1().Pods(ns).GetLogs(pod, opts).Stream(ctx)
	if err != nil {
		return "", err
	}
	defer stream.Close()
	return readLog(stream)
}

// maxLogBytes bounds the log ContainerLog returns: a line has no length limit of
// its own, so a number of lines bounds nothing.
const maxLogBytes = 1 << 20

// readLog reads a log up to maxLogBytes, whatever its sender makes of the limit
// it was given.
func readLog(r io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxLogBytes))
	if err != nil {
		return "", err
	}
	if len(data) == maxLogBytes {
		return strings.ToValidUTF8(string(data), "") + "\n[…]", nil
	}
	return string(data), nil
}

// RunningPod returns a pod whose main container is currently running, or false.
// Exposed for callers (e.g. file operations) that require a live container.
func RunningPod(ctx context.Context, cs kubernetes.Interface, ns, slug string) (string, bool) {
	return runningContainerPod(ctx, cs, ns, slug)
}

// runningContainerPod returns a pod whose main container is actually in the
// Running state (so it can be attached to / have its logs streamed), or false.
func runningContainerPod(ctx context.Context, cs kubernetes.Interface, ns, slug string) (string, bool) {
	pods, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{
		LabelSelector: reconciler.ServerLabel + "=" + slug,
	})
	if err != nil {
		return "", false
	}
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.DeletionTimestamp != nil {
			continue
		}
		for _, cs := range p.Status.ContainerStatuses {
			if cs.Name == reconciler.WorkloadName && cs.State.Running != nil {
				return p.Name, true
			}
		}
	}
	return "", false
}

// waitForRunningPod blocks until the server's main container is running,
// returning its pod name, or ctx.Err() if the context is cancelled first.
func waitForRunningPod(ctx context.Context, cs kubernetes.Interface, ns, slug string) (string, error) {
	started := time.Now()
	for {
		if pod, ok := runningContainerPod(ctx, cs, ns, slug); ok {
			return pod, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(pollDelay(time.Since(started))):
		}
	}
}

// pollDelay is how long to wait before looking for a container again, having
// looked for it for that long.
func pollDelay(waited time.Duration) time.Duration {
	if waited < pollPatience {
		return pollInterval
	}
	return slowPoll
}

// Stream wires a WebSocket to a server's console until the client disconnects.
// It streams logs (stdout) and an attach session (stdin) concurrently, each in
// a loop that waits for a running container and reconnects across restarts.
func Stream(ctx context.Context, ws *websocket.Conn, cs kubernetes.Interface, cfg *rest.Config, ns, slug string, authorize func() bool) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ws.SetReadLimit(maxInputMessage)
	var revokeOnce sync.Once
	allowed := func() bool {
		if ctx.Err() != nil {
			return false
		}
		if authorize != nil && authorize() {
			return true
		}
		revokeOnce.Do(func() {
			_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "console access revoked"), time.Now().Add(time.Second))
			cancel()
			_ = ws.Close()
		})
		return false
	}
	if !allowed() {
		return nil
	}
	go func() {
		t := time.NewTicker(revokeInterval)
		defer t.Stop()
		defer ws.Close()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if !allowed() {
					return
				}
			}
		}
	}()

	// Single writer goroutine: gorilla forbids concurrent writes.
	out := make(chan Message, 128)
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for {
			select {
			case <-ctx.Done():
				return
			case m, ok := <-out:
				if !ok {
					return
				}
				if err := ws.WriteJSON(m); err != nil {
					cancel()
					return
				}
			}
		}
	}()

	send(ctx, out, Message{Type: "status", Data: "connecting to " + slug + "…"})

	// stdout: follow logs, reconnecting when the container (re)starts.
	go func() {
		var last string
		for ctx.Err() == nil {
			pod, err := waitForRunningPod(ctx, cs, ns, slug)
			if err != nil {
				return
			}
			if !allowed() {
				return
			}
			if pod != last {
				send(ctx, out, Message{Type: "status", Data: "streaming logs from " + pod})
				last = pod
			}
			if err := streamLogs(ctx, cs, ns, pod, out); err != nil && ctx.Err() == nil {
				send(ctx, out, Message{Type: "status", Data: "log stream ended; waiting for the server…"})
			}
			sleep(ctx, time.Second)
		}
	}()

	// stdin: the lines the WS reader takes, which never blocks on it, for
	// whichever container is attached.
	stdin := make(chan string, 64)
	go func() {
		unsent := ""
		for ctx.Err() == nil {
			pod, err := waitForRunningPod(ctx, cs, ns, slug)
			if err != nil {
				return
			}
			if !allowed() {
				return
			}
			// Errors here are usually transient (container restarting); the loop
			// waits for the next running container and re-attaches.
			unsent = attachLines(ctx, stdin, unsent, allowed, func(r io.Reader) {
				_ = attachStdin(ctx, cs, cfg, ns, pod, r)
			})
			sleep(ctx, time.Second)
		}
	}()

	// Keepalive: drop dead/half-open connections instead of leaking goroutines.
	ws.SetReadDeadline(time.Now().Add(pongWait))
	ws.SetPongHandler(func(string) error {
		ws.SetReadDeadline(time.Now().Add(pongWait))
		return nil
	})
	go func() {
		t := time.NewTicker(pingPeriod)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				// WriteControl is safe to call concurrently with the writer goroutine.
				if err := ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second)); err != nil {
					cancel()
					return
				}
			}
		}
	}()

	// Reader loop: WS -> pod stdin (non-blocking; drop if the pump is backed up
	// because no container is currently attachable).
	for {
		_, data, err := ws.ReadMessage()
		if err != nil {
			break
		}
		ws.SetReadDeadline(time.Now().Add(pongWait))
		var m Message
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		if m.Type == "stdin" {
			if !allowed() {
				break
			}
			select {
			case stdin <- m.Data:
			default:
			}
		}
	}
	cancel()
	<-writerDone
	return nil
}

func streamLogs(ctx context.Context, cs kubernetes.Interface, ns, pod string, out chan<- Message) error {
	tail := int64(200)
	req := cs.CoreV1().Pods(ns).GetLogs(pod, &corev1.PodLogOptions{
		Container: reconciler.WorkloadName,
		Follow:    true,
		TailLines: &tail,
	})
	stream, err := req.Stream(ctx)
	if err != nil {
		return err
	}
	defer stream.Close()

	err = forwardText(stream, func(text string) { send(ctx, out, Message{Type: "stdout", Data: text}) })
	if err == nil || ctx.Err() != nil {
		return nil
	}
	return err
}

// forwardText reads r in blocks and hands each on as text, cut between
// characters only. A block ends wherever the read did, and a character of two
// to four bytes cut in two was invalid on both sides: the JSON encoder turned
// each half into U+FFFD, and accented chat, Cyrillic or CJK logs came out with
// holes in them. The start of an unfinished character waits for the next
// block. It returns nil at the end of r.
func forwardText(r io.Reader, emit func(string)) error {
	const block = 4096
	buf := make([]byte, block+utf8.UTFMax)
	held := 0 // the start of a character, carried from the last read
	for {
		n, err := r.Read(buf[held : held+block])
		n += held
		cut := n
		if err == nil {
			cut = wholeRunes(buf[:n])
		}
		if cut > 0 {
			emit(string(buf[:cut]))
		}
		held = copy(buf, buf[cut:n])
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

// wholeRunes is how much of b holds whole characters: all of it, or up to the
// start of a last character whose other bytes have not come yet. Bytes that are
// not UTF-8 count as whole, so nothing waits on them.
func wholeRunes(b []byte) int {
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return i
			}
			break
		}
	}
	return len(b)
}

// attachLines feeds one attach session the lines to type, unsent first, until
// it ends, and returns the line it had for it and could not give it. Each
// session has a pipe of its own: a session that ended leaves a reader waiting on
// its pipe, which on a shared one took the first line meant for the next
// container, and lost it.
func attachLines(ctx context.Context, lines <-chan string, unsent string, allowed func() bool, attach func(io.Reader)) string {
	pr, pw := io.Pipe()
	ended, fed := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(fed)
		defer pw.Close()
		for {
			if unsent == "" {
				select {
				case <-ctx.Done():
					return
				case <-ended:
					return
				case line := <-lines:
					unsent = line + "\n"
				}
			}
			if !allowed() {
				return
			}
			if _, err := io.WriteString(pw, unsent); err != nil {
				return
			}
			unsent = ""
		}
	}()
	attach(pr)
	close(ended)
	_ = pr.Close()
	<-fed
	return unsent
}

func attachStdin(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, ns, pod string, stdin io.Reader) error {
	req := cs.CoreV1().RESTClient().Post().
		Resource("pods").Name(pod).Namespace(ns).SubResource("attach").
		VersionedParams(&corev1.PodAttachOptions{
			Container: reconciler.WorkloadName,
			Stdin:     true,
			Stdout:    false,
			Stderr:    false,
			TTY:       false,
		}, scheme.ParameterCodec)

	exec, err := streamExecutor(cfg, req.URL())
	if err != nil {
		return err
	}
	return exec.StreamWithContext(ctx, remotecommand.StreamOptions{Stdin: stdin})
}

// SendStdin attaches to a pod and writes a single payload to its stdin, then
// returns. Used for graceful stop (sending a template's stop command). Pass a
// context with a timeout.
func SendStdin(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, ns, pod, data string) error {
	return attachStdin(ctx, cs, cfg, ns, pod, strings.NewReader(data))
}

// Exec runs a command in a server's main container via the pods/exec
// subresource. stdin is optional (nil for none); stdout is written to the
// provided writer (stream large outputs directly without buffering). A non-zero
// exit returns an error including captured stderr. Pass a context with a timeout.
func Exec(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, ns, pod string, command []string, stdin io.Reader, stdout io.Writer) error {
	req := cs.CoreV1().RESTClient().Post().
		Resource("pods").Name(pod).Namespace(ns).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{
			Container: reconciler.WorkloadName,
			Command:   command,
			Stdin:     stdin != nil,
			Stdout:    true,
			Stderr:    true,
			TTY:       false,
		}, scheme.ParameterCodec)

	executor, err := streamExecutor(cfg, req.URL())
	if err != nil {
		return err
	}
	return run(ctx, executor, stdin, stdout)
}

// run streams a command through executor. StreamWithContext returns as soon as
// ctx ends, while the goroutines copying the command's output may still have a
// block to deliver. The caller's writer is often an HTTP response, which must
// not be touched once its handler has returned: so nothing reaches stdout, nor
// the error text, after run has returned.
func run(ctx context.Context, executor remotecommand.Executor, stdin io.Reader, stdout io.Writer) error {
	out := &execWriter{w: stdout}
	var text headBuffer
	stderr := &execWriter{w: &text}
	err := executor.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdin:  stdin,
		Stdout: out,
		Stderr: stderr,
	})
	out.close()
	stderr.close()
	if err != nil {
		return &ExitError{Err: err, Stderr: strings.TrimSpace(text.String())}
	}
	return nil
}

// maxStderr is how much of what a command says on its way to failing is kept.
// It is a sentence or two; a name it quotes, out of an archive for one, can be
// megabytes long.
const maxStderr = 8 << 10

// headBuffer keeps the first maxStderr bytes written to it, as valid text.
type headBuffer struct{ b []byte }

func (h *headBuffer) Write(p []byte) (int, error) {
	if room := maxStderr - len(h.b); room > 0 {
		h.b = append(h.b, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (h *headBuffer) String() string {
	if len(h.b) < maxStderr {
		return string(h.b)
	}
	return strings.ToValidUTF8(string(h.b), "") + "…"
}

var errExecReturned = errors.New("the command's output is no longer read")

// execWriter passes writes on to w until it is closed. close waits for a
// write under way.
type execWriter struct {
	mu     sync.Mutex
	w      io.Writer
	closed bool
}

func (b *execWriter) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return 0, errExecReturned
	}
	return b.w.Write(p)
}

func (b *execWriter) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
}

// ExitError is a command that ran and failed. It keeps the exit code and stderr
// apart from the message so a caller can tell *why* it failed without parsing
// text -- a script refusing what it was asked is not the same as the exec
// itself going wrong, and the two deserve different answers.
type ExitError struct {
	Err    error
	Stderr string
}

func (e *ExitError) Error() string {
	if e.Stderr != "" {
		return e.Err.Error() + ": " + e.Stderr
	}
	return e.Err.Error()
}

func (e *ExitError) Unwrap() error { return e.Err }

// Code returns the command's exit status, or -1 when it did not run far enough
// to have one (a transport error, a timeout).
func (e *ExitError) Code() int {
	var ce utilexec.ExitError
	if errors.As(e.Err, &ce) {
		return ce.ExitStatus()
	}
	return -1
}

// streamExecutor builds a remote streaming executor (exec or attach) that
// prefers the WebSocket transport and falls back to SPDY when the apiserver
// doesn't support the websocket upgrade. WebSocket streams stdin far more
// reliably than SPDY, whose stdin channel can race and deliver nothing under
// load — an upload landing as an empty file despite a success response, or a
// graceful-stop command never reaching the game so the pod is SIGKILLed with
// its world unsaved. Both paths go through here so neither can regress alone.
func streamExecutor(cfg *rest.Config, u *url.URL) (remotecommand.Executor, error) {
	spdyExec, err := remotecommand.NewSPDYExecutor(cfg, "POST", u)
	if err != nil {
		return nil, err
	}
	wsExec, err := remotecommand.NewWebSocketExecutor(cfg, "GET", u.String())
	if err != nil {
		return nil, err
	}
	return remotecommand.NewFallbackExecutor(wsExec, spdyExec, httpstream.IsUpgradeFailure)
}

func send(ctx context.Context, out chan<- Message, m Message) {
	select {
	case out <- m:
	case <-ctx.Done():
	}
}

// sleep waits for d or until ctx is cancelled.
func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
