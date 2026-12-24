package api

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
	"github.com/lolozini/quetzal/internal/testdb"
)

// The stats of a server cost one command in its container at a time, whoever
// asks, and hold no more of what it prints than its answer takes.
func TestStatsReadingsAreShared(t *testing.T) {
	var runs, held atomic.Int64
	started, release := make(chan struct{}), make(chan struct{})
	st, err := store.Open(store.Config{Driver: store.Driver(testdb.Driver()), DSN: testdb.DSN(t, "stats.db"), Silent: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st}
	s.execHook = func(_ context.Context, _ kubernetes.Interface, _ *rest.Config, _, _ string, _ []string, _ io.Reader, out io.Writer) error {
		if runs.Add(1) == 1 {
			close(started)
		}
		<-release
		_, err := io.WriteString(out, "  eth0: 5 0 0 0 0 0 0 0 7 0\n@@DU@@\n4\t/data\n")
		return err
	}
	srv := &models.Server{ID: 1, Slug: "a"}
	// Whoever asked first leaves; the others still get the reading.
	first, leave := context.WithCancel(context.Background())
	go s.readIO(first, nil, nil, srv, "pod")
	<-started
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := s.readIO(context.Background(), nil, nil, srv, "pod"); !got.ok || got.rx != 5 || got.tx != 7 || got.disk != 4096 {
				t.Errorf("reading = %+v", got)
			}
		}()
	}
	leave()
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if n := runs.Load(); n != 1 {
		t.Errorf("%d commands ran for one reading", n)
	}

	flood := bytes.Repeat([]byte("x"), 32<<10)
	s.execHook = func(_ context.Context, _ kubernetes.Interface, _ *rest.Config, _, _ string, _ []string, _ io.Reader, out io.Writer) error {
		for range 1000 {
			n, err := out.Write(flood)
			held.Add(int64(n))
			if err != nil {
				return err
			}
		}
		return nil
	}
	if got := s.readIO(context.Background(), nil, nil, srv, "pod"); got.ok || held.Load() > maxIOStats {
		t.Errorf("a command that never stops: %+v, %d bytes held", got, held.Load())
	}
}

func TestCappedText(t *testing.T) {
	c := &cappedText{max: 4}
	if _, err := c.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("de")); err == nil || !strings.HasPrefix(c.String(), "abc") || len(c.String()) > 4 {
		t.Errorf("holds %q", c.String())
	}
}
