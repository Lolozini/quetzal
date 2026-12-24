package console

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/remotecommand"
)

// fakeExecutor is a remote command played by a function.
type fakeExecutor func(ctx context.Context, o remotecommand.StreamOptions) error

func (f fakeExecutor) Stream(o remotecommand.StreamOptions) error { return f(context.Background(), o) }
func (f fakeExecutor) StreamWithContext(ctx context.Context, o remotecommand.StreamOptions) error {
	return f(ctx, o)
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// The stream returns when its context ends, not when its copying goroutines
// have: a block delivered after that must not reach the caller's writer, which
// may be a response whose handler is over.
func TestNothingIsWrittenOnceTheExecHasReturned(t *testing.T) {
	var opts remotecommand.StreamOptions
	ctx, cancel := context.WithCancel(context.Background())
	exec := fakeExecutor(func(ctx context.Context, o remotecommand.StreamOptions) error {
		opts = o
		_, _ = io.WriteString(o.Stdout, "first")
		cancel()
		return ctx.Err()
	})
	var got strings.Builder
	err := run(ctx, exec, nil, &got)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want canceled", err)
	}
	if _, err := io.WriteString(opts.Stdout, "late"); err == nil {
		t.Error("a late write was accepted")
	}
	_, _ = io.WriteString(opts.Stderr, "late")
	if got.String() != "first" {
		t.Errorf("the caller's writer got %q, want what came before the return only", got.String())
	}
}

// A write under way when the stream returns ends before run does.
func TestTheExecWaitsForAWriteUnderWay(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var ended atomic.Bool
	slow := writerFunc(func(p []byte) (int, error) {
		close(started)
		<-release
		ended.Store(true)
		return len(p), nil
	})
	exec := fakeExecutor(func(_ context.Context, o remotecommand.StreamOptions) error {
		go func() { _, _ = o.Stdout.Write([]byte("x")) }()
		<-started
		go close(release)
		return errors.New("cut")
	})
	if err := run(context.Background(), exec, nil, slow); err == nil {
		t.Fatal("no error")
	}
	if !ended.Load() {
		t.Error("run returned while the caller's writer was in use")
	}
}

// What a failed command says is kept up to a limit, cut between characters.
func TestAFailedCommandsWordsAreBounded(t *testing.T) {
	said := func(text string) string {
		exec := fakeExecutor(func(_ context.Context, o remotecommand.StreamOptions) error {
			for part := range strings.SplitAfterSeq(text, " ") {
				if n, err := io.WriteString(o.Stderr, part); n != len(part) || err != nil {
					t.Errorf("write = %d, %v", n, err)
				}
			}
			return errors.New("exit 4")
		})
		var ex *ExitError
		if err := run(context.Background(), exec, nil, io.Discard); !errors.As(err, &ex) {
			t.Fatalf("err = %v", err)
		}
		return ex.Stderr
	}
	if got := said("no such file\n"); got != "no such file" {
		t.Errorf("a short text = %q", got)
	}
	got := said("bad name " + strings.Repeat("é", 1<<20))
	if len(got) > maxStderr+len("…") || !utf8.ValidString(got) || !strings.HasPrefix(got, "bad name éé") {
		t.Errorf("a long text is kept to %d bytes, valid: %v", len(got), utf8.ValidString(got))
	}
}

func TestAContainerThatDoesNotComeIsLookedForLessOften(t *testing.T) {
	if d := pollDelay(10 * time.Second); d != pollInterval {
		t.Errorf("at first = %s", d)
	}
	if d := pollDelay(2 * time.Minute); d != slowPoll {
		t.Errorf("after two minutes = %s", d)
	}
}

// A log is read up to a limit, asked of the cluster and kept to here.
func TestALogIsBoundedInBytes(t *testing.T) {
	cs := fake.NewSimpleClientset()
	if _, err := ContainerLog(context.Background(), cs, "ns", "pod", "install", 500); err != nil {
		t.Fatal(err)
	}
	asked := false
	for _, a := range cs.Actions() {
		if g, ok := a.(k8stesting.GenericAction); ok && a.GetSubresource() == "log" {
			o := g.GetValue().(*corev1.PodLogOptions)
			asked = o.LimitBytes != nil && *o.LimitBytes == maxLogBytes && *o.TailLines == 500
		}
	}
	if !asked {
		t.Error("the cluster was not given a limit in bytes")
	}
	got, err := readLog(strings.NewReader(strings.Repeat("é", maxLogBytes)))
	if err != nil || len(got) > maxLogBytes+16 || !strings.HasSuffix(got, "[…]") || !utf8.ValidString(got) {
		t.Errorf("a long log = %d bytes, %v", len(got), err)
	}
	if got, _ := readLog(strings.NewReader("done\n")); got != "done\n" {
		t.Errorf("a short log = %q", got)
	}
}
