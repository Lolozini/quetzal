package console

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/lolozini/quetzal/internal/reconciler"
)

// The first `ends` attach sessions end at once, as when the container restarts.
func firstLineTyped(t *testing.T, ends int32) string {
	t.Helper()
	var attaches atomic.Int32
	attached, got := make(chan struct{}, 8), make(chan string, 8)
	up := websocket.Upgrader{Subprotocols: []string{"v5.channel.k8s.io"}}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/attach"):
			c, err := up.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer c.Close()
			if attaches.Add(1) <= ends {
				_ = c.WriteMessage(websocket.BinaryMessage, append([]byte{3}, `{"status":"Success"}`...))
				_ = c.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
				return
			}
			attached <- struct{}{}
			for {
				_, b, err := c.ReadMessage()
				if err != nil {
					return
				}
				if len(b) > 1 && b[0] == 0 {
					got <- string(b[1:])
				}
			}
		case strings.HasSuffix(r.URL.Path, "/log"):
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(corev1.PodList{
				TypeMeta: metav1.TypeMeta{Kind: "PodList", APIVersion: "v1"},
				Items: []corev1.Pod{{
					ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "ns"},
					Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
						Name: reconciler.WorkloadName, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}},
				}},
			})
		}
	}))
	cfg := &rest.Config{Host: api.URL}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		_ = Stream(ctx, c, cs, cfg, "ns", "s", func() bool { return true })
	}))
	t.Cleanup(func() { cancel(); api.CloseClientConnections(); panel.CloseClientConnections() })
	browser, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(panel.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	select {
	case <-attached:
	case <-time.After(15 * time.Second):
		t.Fatal("never attached")
	}
	time.Sleep(300 * time.Millisecond)
	for _, line := range []string{"first", "second", "third"} {
		if err := browser.WriteJSON(Message{Type: "stdin", Data: line}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	select {
	case s := <-got:
		return strings.TrimSpace(s)
	case <-time.After(5 * time.Second):
		return "(nothing)"
	}
}

func TestALineTypedAfterARestartArrives(t *testing.T) {
	for _, ends := range []int32{0, 1, 2} {
		if got := firstLineTyped(t, ends); got != "first" {
			t.Errorf("after %d restarts the game's first line is %q, want \"first\"", ends, got)
		}
	}
}
