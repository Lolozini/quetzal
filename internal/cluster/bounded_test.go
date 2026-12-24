package cluster

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func remote(t *testing.T, h http.HandlerFunc) Clients {
	t.Helper()
	ts := httptest.NewTLSServer(h)
	t.Cleanup(ts.Close)
	c, err := Build(boundaryKubeconfig(t, ts.URL, map[string]any{"token": "the-token"}, map[string]any{"insecure-skip-tls-verify": true}))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// An answer without end is read up to the limit, compressed or not.
func TestAClustersAnswerIsBounded(t *testing.T) {
	c := remote(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		z, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
		chunk := []byte(strings.Repeat(" ", 1<<20))
		for range MaxResponse>>20 + 8 {
			if _, err := z.Write(chunk); err != nil {
				return
			}
		}
		fmt.Fprint(z, `{"gitVersion":"v1","kind":"PodList","apiVersion":"v1","items":[]}`)
		z.Close()
	})
	if _, err := c.Clientset.CoreV1().Pods("x").List(context.Background(), metav1.ListOptions{}); !errors.Is(err, ErrResponseTooLarge) {
		t.Errorf("list = %v, want ErrResponseTooLarge", err)
	}
	if _, _, err := Probe(context.Background(), c); err == nil || errors.Is(err, ErrResponseTooLarge) {
		t.Errorf("probe = %v, want it stopped at its own, smaller limit", err)
	}
	// A console is read for as long as it lasts.
	s, err := c.Clientset.CoreV1().Pods("x").GetLogs("p", &corev1.PodLogOptions{Follow: true}).Stream(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if n, err := io.Copy(io.Discard, s); err != nil || n <= MaxResponse {
		t.Errorf("followed %d bytes (%v), want all of them", n, err)
	}
}

func TestAnAnswerOfTheVeryLimitIsWhole(t *testing.T) {
	for size, want := range map[int]error{10: nil, 11: ErrResponseTooLarge} {
		b, err := io.ReadAll(&boundedBody{ReadCloser: io.NopCloser(strings.NewReader(strings.Repeat("x", size))), left: 10})
		if !errors.Is(err, want) || len(b) != 10 {
			t.Errorf("%d bytes: read %d (%v)", size, len(b), err)
		}
	}
}

// A redirect is not followed: the cluster's token would go along.
func TestAClusterDoesNotSendThePanelElsewhere(t *testing.T) {
	var reached atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Store(true) }))
	defer elsewhere.Close()
	c := remote(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, elsewhere.URL, http.StatusFound) })
	if _, _, err := Probe(context.Background(), c); !errors.Is(err, ErrRedirected) {
		t.Errorf("probe = %v, want ErrRedirected", err)
	}
	if reached.Load() {
		t.Error("the redirect was followed")
	}
}

func TestNodesAreCountedWithoutReadingThemAll(t *testing.T) {
	c := remote(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/version" {
			fmt.Fprint(w, `{"gitVersion":"v1.37.0"}`)
			return
		}
		if r.URL.Query().Get("limit") != "100" {
			t.Errorf("asked %s", r.URL)
		}
		fmt.Fprint(w, `{"metadata":{"continue":"x","remainingItemCount":7},"items":[{"metadata":{"name":"a"}},{},{}]}`)
	})
	if v, n, err := Probe(context.Background(), c); v != "v1.37.0" || n != 10 || err != nil {
		t.Errorf("probe = %q, %d nodes, %v", v, n, err)
	}
}
