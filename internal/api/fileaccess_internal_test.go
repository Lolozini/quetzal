package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"gorm.io/gorm"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"

	"github.com/lolozini/quetzal/internal/models"
)

// watchOften makes running file operations be checked at once, for one test.
func watchOften(t *testing.T) {
	was := fileWatchInterval
	fileWatchInterval = 20 * time.Millisecond
	t.Cleanup(func() { fileWatchInterval = was })
}

// podLookups signals each time a request has passed its checks and looks for
// the pod to work in.
func (h *uploadHarness) podLookups() <-chan struct{} {
	seen := make(chan struct{}, 16)
	h.s.Clientset.(*fake.Clientset).PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		select {
		case seen <- struct{}{}:
		default:
		}
		return false, nil, nil
	})
	return seen
}

// onPodLookup runs f the first time a request that passed its checks looks for
// the pod to work in.
func (h *uploadHarness) onPodLookup(f func()) {
	var once sync.Once
	h.s.Clientset.(*fake.Clientset).PrependReactor("list", "pods", func(k8stesting.Action) (bool, runtime.Object, error) {
		once.Do(f)
		return false, nil, nil
	})
}

func (h *uploadHarness) files(path string) string {
	return strings.TrimSuffix(h.url, "/uploads") + "/files" + path
}

// sendHeld sends a request whose last body byte waits for between to have run,
// which starts once the request has passed its first checks.
func sendHeld(t *testing.T, c *http.Client, seen <-chan struct{}, method, url string, body []byte, length int64, between func()) (int, map[string]any) {
	t.Helper()
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write(body[:len(body)-1])
		select {
		case <-seen:
		case <-time.After(10 * time.Second):
			_ = pw.CloseWithError(fmt.Errorf("the request never looked for its pod"))
			return
		}
		between()
		_, _ = pw.Write(body[len(body)-1:])
		_ = pw.Close()
	}()
	req, _ := http.NewRequest(method, url, pr)
	req.ContentLength = length
	r, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer r.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(r.Body).Decode(&out)
	return r.StatusCode, out
}

// A request whose body arrives after its sender lost the files, or after the
// server was suspended, does nothing: what let it in is asked again.
func TestAHeldFileRequestIsCheckedAgain(t *testing.T) {
	archive := makeTarGz(t, "planted.txt", "x")
	for _, op := range []struct {
		name, method, path, body string
	}{
		{"write", http.MethodPut, "/content?path=keep.txt", "changed"},
		{"delete", http.MethodPost, "/delete", `{"root":"","files":["keep.txt"]}`},
		{"move", http.MethodPost, "/move", `{"root":"","files":["keep.txt"],"destination":"plugins"}`},
		{"copy", http.MethodPost, "/copy", `{"path":"keep.txt"}`},
		{"compress", http.MethodPost, "/compress", `{"root":"","files":["keep.txt"]}`},
		{"decompress", http.MethodPost, "/decompress", `{"path":"a.tar.gz"}`},
	} {
		for _, end := range []string{"revoked", "suspended"} {
			t.Run(op.name+" "+end, func(t *testing.T) {
				h, _ := newUploadHarness(t)
				bob := uploadUser(t, h.st, "bob")
				if err := h.st.GrantAccess(h.srv.ID, bob.ID, []string{models.PermView, models.PermFiles}); err != nil {
					t.Fatal(err)
				}
				c := uploadLogin(t, h.ts.URL, "bob")
				mkfile(t, filepath.Join(h.data, "keep.txt"), "kept")
				mkfile(t, filepath.Join(h.data, "a.tar.gz"), string(archive))

				change := func() {
					var err error
					if end == "revoked" {
						err = h.st.RevokeAccess(h.srv.ID, bob.ID)
					} else {
						err = h.st.SetDesiredState(h.srv.ID, models.StateSuspended)
					}
					if err != nil {
						t.Error(err)
					}
				}
				var code int
				var out map[string]any
				if op.name == "write" {
					code, out = sendHeld(t, c, h.podLookups(), op.method, h.files(op.path), []byte(op.body), int64(len(op.body)), change)
				} else {
					// These wait for their body before they check anything: what is
					// left is the time it takes to find the pod.
					h.onPodLookup(change)
					code, out = send(t, c, op.method, h.files(op.path), []byte(op.body), "application/json")
				}
				if code != http.StatusConflict || out["code"] != "file_access_changed" {
					t.Errorf("answer = %d %v, want 409 file_access_changed", code, out)
				}
				if b, _ := os.ReadFile(filepath.Join(h.data, "keep.txt")); string(b) != "kept" {
					t.Errorf("keep.txt = %q, want it untouched", b)
				}
				if left, _ := os.ReadDir(h.data); len(left) != 3 { // plugins, keep.txt, a.tar.gz
					t.Errorf("the volume holds %v", left)
				}
			})
		}
	}
}

// A body that streams into the pod is stopped while it does, and what arrived
// of it has no effect.
func TestAStreamedBodyStopsWithTheAccess(t *testing.T) {
	watchOften(t)
	archive := makeTarGz(t, "planted.txt", "x")
	for name, path := range map[string]string{
		"archive": "/extract?path=&format=tar", "file of unknown length": "/content?path=planted.txt",
	} {
		t.Run(name, func(t *testing.T) {
			h, c := newUploadHarness(t)
			method := http.MethodPost
			if strings.HasPrefix(path, "/content") {
				method = http.MethodPut
			}
			code, out := sendHeld(t, c, h.podLookups(), method, h.files(path), archive, -1, func() {
				if err := h.st.SetDesiredState(h.srv.ID, models.StateSuspended); err != nil {
					t.Error(err)
				}
				time.Sleep(300 * time.Millisecond)
			})
			if code != http.StatusConflict || out["code"] != "file_access_changed" {
				t.Errorf("answer = %d %v, want 409 file_access_changed", code, out)
			}
			if left, _ := os.ReadDir(h.data); len(left) != 1 { // plugins
				t.Errorf("the volume holds %v", left)
			}
		})
	}
}

// The exec sees a body that breaks off as one that ends: the panel does not.
func TestABrokenOffBodyHasNoEffect(t *testing.T) {
	h, c := newUploadHarness(t)
	archive := makeTarGz(t, "planted.txt", "x")
	for name, req := range map[string][2]string{
		"archive": {http.MethodPost, "/extract?path=&format=tar"}, "file": {http.MethodPut, "/content?path=planted.txt"},
	} {
		pr, pw := io.Pipe()
		go func() {
			_, _ = pw.Write(archive)
			_ = pw.CloseWithError(io.ErrUnexpectedEOF)
		}()
		r, _ := http.NewRequest(req[0], h.files(req[1]), pr)
		if resp, err := c.Do(r); err == nil {
			resp.Body.Close()
			t.Errorf("%s: answered %d", name, resp.StatusCode)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		left, _ := os.ReadDir(h.data)
		if len(left) == 1 { // plugins
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the volume holds %v", left)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// And a whole one, of unknown length too, still lands.
	pr, pw := io.Pipe()
	go func() { _, _ = pw.Write([]byte("whole")); _ = pw.Close() }()
	r, _ := http.NewRequest(http.MethodPut, h.files("/content?path=f.txt"), pr)
	resp, err := c.Do(r)
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("whole body: %v %v", resp, err)
	}
	resp.Body.Close()
	if b, _ := os.ReadFile(filepath.Join(h.data, "f.txt")); string(b) != "whole" {
		t.Errorf("f.txt = %q", b)
	}
	if code, out := send(t, c, http.MethodPost, h.files("/extract?path=world&format=tar"), archive, ""); code != http.StatusNoContent {
		t.Fatalf("whole archive: %d %v", code, out)
	}
	if b, _ := os.ReadFile(filepath.Join(h.data, "world", "planted.txt")); string(b) != "x" {
		t.Errorf("world/planted.txt = %q", b)
	}
	if left, _ := os.ReadDir(filepath.Join(h.data, "world")); len(left) != 1 {
		t.Errorf("world holds %v", left)
	}
}

// So it is when the body ends badly and the request goes on.
func TestABodyThatFailsHasNoEffect(t *testing.T) {
	h, c := newUploadHarness(t)
	archive := makeTarGz(t, "planted.txt", "x")
	at, _ := url.Parse(h.ts.URL)
	for path, method := range map[string]string{
		"/extract?path=&format=tar": http.MethodPost, "/content?path=planted.txt": http.MethodPut,
	} {
		r := httptest.NewRequest(method, h.files(path), io.MultiReader(bytes.NewReader(archive), iotest.ErrReader(io.ErrUnexpectedEOF)))
		for _, k := range c.Jar.Cookies(at) {
			r.AddCookie(k)
		}
		rec := httptest.NewRecorder()
		h.ts.Config.Handler.ServeHTTP(rec, r)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: answered %d %s, want 400", path, rec.Code, rec.Body)
		}
		if left, _ := os.ReadDir(h.data); len(left) != 1 { // plugins
			t.Errorf("%s: the volume holds %v", path, left)
		}
	}
}

// A download stops with the access too, a reader that has stopped reading
// included: its blocked write would otherwise hold the request.
func TestADownloadStopsWithTheAccess(t *testing.T) {
	watchOften(t)
	h, c := newUploadHarness(t)
	ended := make(chan struct{})
	h.s.execHook = func(ctx context.Context, _ kubernetes.Interface, _ *rest.Config, _, _ string, _ []string, _ io.Reader, out io.Writer) error {
		block := append([]byte{0, 1, 0, 0}, bytes.Repeat([]byte("x"), 64<<10)...) // a frame
		for ctx.Err() == nil {
			if _, err := out.Write(block); err != nil {
				return err
			}
		}
		return ctx.Err()
	}
	inner := h.ts.Config.Handler
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/files/content") {
			defer close(ended)
		}
		inner.ServeHTTP(w, r)
	}))
	defer ts.Close()
	r, err := c.Get(strings.Replace(h.files("/content?path=big"), h.ts.URL, ts.URL, 1))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	time.Sleep(200 * time.Millisecond) // the socket's buffers fill; nobody reads
	select {
	case <-ended:
		t.Fatal("the download ended before the suspension")
	default:
	}
	if err := h.st.SetDesiredState(h.srv.ID, models.StateSuspended); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the download goes on after the suspension")
	}
}

// A database that stops answering for the time of a restart cuts nothing; one
// that stays silent ends the operation, without saying that the access is gone.
func TestAStreamedBodyOutlivesASilentDatabase(t *testing.T) {
	for name, tc := range map[string]struct {
		patience time.Duration
		status   int
		code     string
	}{
		"back in time": {time.Minute, http.StatusNoContent, ""},
		"silent":       {100 * time.Millisecond, http.StatusServiceUnavailable, "file_access_unchecked"},
	} {
		t.Run(name, func(t *testing.T) {
			watchOften(t)
			was := fileWatchPatience
			fileWatchPatience = tc.patience
			t.Cleanup(func() { fileWatchPatience = was })
			h, c := newUploadHarness(t)
			var silent atomic.Bool
			var unanswered atomic.Int32
			if err := h.st.DB().Callback().Query().Before("gorm:query").Register("test:silent", func(tx *gorm.DB) {
				if silent.Load() {
					unanswered.Add(1)
					_ = tx.AddError(errors.New("connection refused"))
				}
			}); err != nil {
				t.Fatal(err)
			}
			streaming := make(chan struct{}, 1)
			exec := h.s.execHook
			h.s.execHook = func(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, ns, pod string, cmd []string, in io.Reader, out io.Writer) error {
				if in != nil {
					select {
					case streaming <- struct{}{}:
					default:
					}
				}
				return exec(ctx, cs, cfg, ns, pod, cmd, in, out)
			}
			code, out := sendHeld(t, c, streaming, http.MethodPut, h.files("/content?path=f.txt"), []byte("whole"), -1, func() {
				silent.Store(true)
				time.Sleep(400 * time.Millisecond)
				silent.Store(false)
			})
			if n := unanswered.Load(); n < 4 {
				t.Fatalf("%d checks went unanswered, want several", n)
			}
			got, _ := out["code"].(string)
			if code != tc.status || got != tc.code {
				t.Errorf("answer = %d %v, want %d %q", code, out, tc.status, tc.code)
			}
			if b, _ := os.ReadFile(filepath.Join(h.data, "f.txt")); tc.status == http.StatusNoContent && string(b) != "whole" {
				t.Errorf("f.txt = %q", b)
			}
		})
	}
}

// An exec that loses the end of a file says nothing of it: the download fails
// all the same, instead of passing for the whole file.
func TestADownloadCutShortFails(t *testing.T) {
	h, c := newUploadHarness(t)
	whole := strings.Repeat("0123456789", 50_000)
	mkfile(t, filepath.Join(h.data, "f"), whole)
	for _, route := range []string{"/content?path=f", "/archive?path=f"} {
		for _, lost := range []int{0, 1, 4, 1000} {
			h.s.execHook = func(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, ns, pod string, cmd []string, in io.Reader, out io.Writer) error {
				var sent bytes.Buffer
				if err := h.run(ctx, cs, cfg, ns, pod, cmd, strings.NewReader(""), &sent); err != nil {
					return err
				}
				_, err := out.Write(sent.Bytes()[:sent.Len()-lost])
				return err
			}
			r, err := c.Get(h.files(route))
			if err != nil {
				if lost == 0 {
					t.Errorf("%s: %v", route, err)
				}
				continue // broken off before anything was sent
			}
			got, err := io.ReadAll(r.Body)
			r.Body.Close()
			if lost == 0 && (err != nil || route == "/content?path=f" && string(got) != whole) {
				t.Errorf("%s: %d bytes, %v", route, len(got), err)
			}
			if lost > 0 && err == nil && r.StatusCode == http.StatusOK {
				t.Errorf("%s with %d bytes lost passes for whole", route, lost)
			}
		}
	}
}

// The command stays until the client has everything: closing the connection
// takes with it what is still on its way.
func TestADownloadHoldsItsCommandToTheEnd(t *testing.T) {
	h, c := newUploadHarness(t)
	mkfile(t, filepath.Join(h.data, "f"), "whole")
	var early atomic.Bool
	h.s.execHook = func(ctx context.Context, cs kubernetes.Interface, cfg *rest.Config, ns, pod string, cmd []string, in io.Reader, out io.Writer) error {
		var sent bytes.Buffer
		if err := h.run(ctx, cs, cfg, ns, pod, cmd, strings.NewReader(""), &sent); err != nil {
			return err
		}
		let := make(chan struct{})
		go func() { _, _ = io.Copy(io.Discard, in); close(let) }()
		_, _ = out.Write(sent.Bytes()[:sent.Len()-1])
		select {
		case <-let:
			early.Store(true)
		case <-time.After(100 * time.Millisecond):
		}
		_, err := out.Write(sent.Bytes()[sent.Len()-1:])
		<-let
		return err
	}
	r, err := c.Get(h.files("/content?path=f"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if b, err := io.ReadAll(r.Body); err != nil || string(b) != "whole" {
		t.Errorf("%q, %v", b, err)
	}
	if early.Load() {
		t.Error("the command was let go before the end of its output")
	}
}
