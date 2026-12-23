package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/reconciler"
)

// The setup log answers without a pod, from the install that was kept, and
// shows it beside a pod whose own install step is another run.
func TestInstallLogAnswersWithoutAPod(t *testing.T) {
	type answer struct {
		Pod   string
		Steps []struct{ Step string }
		Last  *models.InstallLog
	}
	ask := func(t *testing.T, keep bool, objs ...runtime.Object) (int, answer) {
		t.Helper()
		s, srv := offlineTestServer(t, objs...)
		if err := s.Store.CreateServer(srv); err != nil {
			t.Fatal(err)
		}
		if keep {
			if err := s.Store.SaveInstallLog(&models.InstallLog{ServerID: srv.ID, RunID: "c1", EndedAt: time.Now(),
				State: "failed: Error (exit code 7)", Log: "TOKEN=hunter2: refused"}); err != nil {
				t.Fatal(err)
			}
			var stored models.InstallLog
			if err := s.Store.DB().First(&stored).Error; err != nil || strings.Contains(stored.LogEnc, "hunter2") {
				t.Errorf("the log is stored in the clear: %q %v", stored.LogEnc, err)
			}
		}
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.SetPathValue("id", strconv.Itoa(int(srv.ID)))
		req = req.WithContext(context.WithValue(req.Context(), userCtxKey, &models.User{ID: 1, IsAdmin: true}))
		w := httptest.NewRecorder()
		s.handleInstallLog(w, req)
		var a answer
		_ = json.Unmarshal(w.Body.Bytes(), &a)
		return w.Code, a
	}
	pod := func(run string) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "server-1", Namespace: "quetzal-srv-s1", Labels: map[string]string{reconciler.ServerLabel: "s1"}},
			Spec:       corev1.PodSpec{InitContainers: []corev1.Container{{Name: reconciler.InstallContainer}}},
			Status: corev1.PodStatus{Phase: corev1.PodRunning, InitContainerStatuses: []corev1.ContainerStatus{{
				Name: reconciler.InstallContainer, ContainerID: run,
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ContainerID: run}},
			}}},
		}
	}

	if code, _ := ask(t, false); code != http.StatusConflict {
		t.Errorf("no pod and nothing kept = %d, want 409", code)
	}
	if code, a := ask(t, true); code != http.StatusOK || a.Last == nil || a.Last.Log != "TOKEN=hunter2: refused" || len(a.Steps) != 0 {
		t.Errorf("no pod = %d %+v, want the kept install", code, a)
	}
	if code, a := ask(t, true, pod("c2")); code != http.StatusOK || len(a.Steps) != 1 || a.Last == nil {
		t.Errorf("a pod with another run = %d %+v, want its step and the kept install", code, a)
	}
	if code, a := ask(t, true, pod("c1")); code != http.StatusOK || len(a.Steps) != 1 || a.Last != nil {
		t.Errorf("the kept run's own pod = %d %+v, want its step alone", code, a)
	}
}
