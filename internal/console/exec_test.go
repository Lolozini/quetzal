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
