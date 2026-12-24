package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/apimachinery/pkg/util/httpstream/spdy"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/lolozini/quetzal/internal/cluster"
	"github.com/lolozini/quetzal/internal/reconciler"
)

// execServer is an API server whose exec streams are given to run by type.
func execServer(t *testing.T, run func(streams map[string]httpstream.Stream)) cluster.Clients {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := httpstream.Handshake(r, w, []string{"v4.channel.k8s.io"}); err != nil {
			return
		}
		type opened struct {
			httpstream.Stream
			replied <-chan struct{}
		}
		got := make(chan opened, 3)
		conn := spdy.NewResponseUpgrader().UpgradeResponse(w, r, func(s httpstream.Stream, replied <-chan struct{}) error {
			got <- opened{s, replied}
			return nil
		})
		if conn == nil {
			return
		}
		defer conn.Close()
		streams := map[string]httpstream.Stream{}
		for range 3 { // error, stdout and stderr
			s := <-got
			streams[s.Headers().Get("streamType")] = s.Stream
			// As a kubelet does. The client reads no stream until all of them
			// are answered: what a command says before that fills its queue, the
			// answer to the last stream waits behind it, and both sides hang
			// until the deadline.
			<-s.replied
		}
		run(streams)
		for _, s := range streams {
			_ = s.Close()
		}
	}))
	t.Cleanup(srv.Close)
	return clientsOf(t, srv)
}

func clientsOf(t *testing.T, srv *httptest.Server) cluster.Clients {
	t.Helper()
	cfg := &rest.Config{Host: srv.URL}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return cluster.Clients{Clientset: cs, Config: cfg}
}

// What a command run in a game's container answers is kept up to a limit, and
// going past it ends the command at once.
func TestExecOutputIsBounded(t *testing.T) {
	c := execServer(t, func(s map[string]httpstream.Stream) {
		_, _ = io.WriteString(s["stderr"], "ignored")
		_, _ = io.WriteString(s["stdout"], "a small answer")
	})
	out, err := execCapture(context.Background(), c.Clientset, c.Config, "ns", "pod", "server", []string{"cat"})
	if err != nil || out != "a small answer" {
		t.Fatalf("answer %q, %v", out, err)
	}

	sent := make(chan int, 1)
	c = execServer(t, func(s map[string]httpstream.Stream) {
		chunk, n := make([]byte, 32<<10), 0
		for start := time.Now(); time.Since(start) < 3*time.Second && n < 64<<20; {
			m, err := s["stdout"].Write(chunk)
			if n += m; err != nil {
				break
			}
		}
		sent <- n
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err = execCapture(ctx, c.Clientset, c.Config, "ns", "pod", "server", []string{"cat"})
	if err == nil || !strings.Contains(err.Error(), "more than") || out != "" {
		t.Errorf("an endless answer gave %d bytes, %v", len(out), err)
	}
	if n := <-sent; n >= 64<<20 {
		t.Errorf("%d bytes were taken in before the command was ended", n)
	}
}

// A cluster that answers more of a log than it was asked for is not read past
// that.
func TestLogTailIsBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Repeat("x", 4*reconciler.LogTailBytes))
	}))
	t.Cleanup(srv.Close)
	out, err := logTailFor(clientsOf(t, srv))(context.Background(), "ns", "pod", "server", false, 50)
	if err != nil || len(out) != reconciler.LogTailBytes {
		t.Errorf("%d bytes read (%v), want %d", len(out), err, reconciler.LogTailBytes)
	}
}
