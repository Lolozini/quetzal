package reconciler

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
	"github.com/lolozini/quetzal/internal/testdb"
)

// The output of an install outlives its pod: the last one that did something,
// or failed. The step's run at an ordinary start, which finds the server
// installed, does not replace it.
func TestInstallLogIsKept(t *testing.T) {
	st, err := store.Open(store.Config{Driver: store.Driver(testdb.Driver()), DSN: testdb.DSN(t, "i.db"), Silent: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}
	srv := &models.Server{Slug: "mc", Namespace: "ns", DesiredState: models.StateRunning, InstallGeneration: 1}
	if err := st.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)

	reads := 0
	// pass has the reconciler look at the server while its pod's install step
	// is as given.
	pass := func(cs corev1.ContainerStatus, logs func(previous bool, lines int64) (string, error)) {
		t.Helper()
		cs.Name = InstallContainer
		pod := &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "server-1", Namespace: "ns", Labels: map[string]string{serverLabel: "mc"}},
			Status:     corev1.PodStatus{Phase: corev1.PodPending, InitContainerStatuses: []corev1.ContainerStatus{cs}},
		}
		r := &Reconciler{Store: st, Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(pod).Build(),
			LogTail: func(_ context.Context, _, _, container string, previous bool, lines int64) (string, error) {
				reads++
				if container != InstallContainer {
					t.Errorf("read the log of %q", container)
				}
				return logs(previous, lines)
			}}
		if err := r.updateStatus(context.Background(), srv, &models.Template{}); err != nil {
			t.Fatal(err)
		}
		if srv, err = st.GetServer(srv.ID); err != nil {
			t.Fatal(err)
		}
	}
	says := func(text string) func(bool, int64) (string, error) {
		return func(bool, int64) (string, error) { return text, nil }
	}
	ended := func(id string, code int32) *corev1.ContainerStateTerminated {
		return &corev1.ContainerStateTerminated{ContainerID: id, ExitCode: code, Reason: "Error", FinishedAt: metav1.NewTime(time.Now())}
	}
	want := func(state, text string) {
		t.Helper()
		l, err := st.GetInstallLog(srv.ID)
		if err != nil {
			t.Fatalf("no log was kept: %v", err)
		}
		if l.State != state || l.Log != text {
			t.Errorf("kept %q %q, want %q %q", l.State, l.Log, state, text)
		}
	}

	running := corev1.ContainerStatus{State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}
	pass(running, says("half"))
	if _, err := st.GetInstallLog(srv.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an install under way was kept: %v", err)
	}

	// A failed attempt, read from the previous run while the next one runs. A
	// log that does not answer is asked again at the next pass.
	retrying := corev1.ContainerStatus{RestartCount: 1, State: running.State,
		LastTerminationState: corev1.ContainerState{Terminated: ended("c1", 7)}}
	pass(retrying, func(bool, int64) (string, error) { return "", errors.New("kubelet away") })
	pass(retrying, func(previous bool, _ int64) (string, error) {
		if !previous {
			return "the new attempt", nil
		}
		return "no such modpack", nil
	})
	want("failed: Error (exit code 7)", "no such modpack")
	before := reads
	pass(retrying, says("again"))
	if reads != before {
		t.Error("the log of a run already kept was read again")
	}

	// The attempt that works. Its output is long: its end is what is kept.
	pass(corev1.ContainerStatus{State: corev1.ContainerState{Terminated: ended("c2", 0)}}, func(_ bool, lines int64) (string, error) {
		if lines > 100 {
			return strings.Repeat("x", LogTailBytes), nil
		}
		return "installed", nil
	})
	want("completed", "installed")

	// Up, then started again: the step finds the server installed.
	status := srv.Status
	status.InstalledGeneration = srv.InstallGeneration
	if err := st.UpdateServerStatus(srv.ID, status); err != nil {
		t.Fatal(err)
	}
	srv, _ = st.GetServer(srv.ID)
	pass(corev1.ContainerStatus{State: corev1.ContainerState{Terminated: ended("c3", 0)}}, says("already installed"))
	want("completed", "installed")
	pass(corev1.ContainerStatus{State: corev1.ContainerState{Terminated: ended("c4", 1)}}, says("disk full"))
	want("failed: Error (exit code 1)", "disk full")

	if err := st.DeleteServer(srv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetInstallLog(srv.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the log outlived its server: %v", err)
	}
}
