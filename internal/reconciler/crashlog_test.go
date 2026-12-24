package reconciler

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/lolozini/quetzal/internal/models"
)

// Paper out of heap prints java.lang.OutOfMemoryError and exits 0: the recette
// of 0.10.0 read "Crashed — the game exited with code 0" (R-26), with nothing
// pointing at the memory. The message says the game ran out of memory, and the
// error the run's log ends with is kept apart from it, as console data.
func TestACrashSaysWhatItsLogEndsWith(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "server-1", Labels: map[string]string{serverLabel: "mc"}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{
			Name: workloadName, RestartCount: 3,
			State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
			LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, Reason: "Completed"}},
		}}},
	}
	var asked struct {
		pod      string
		previous bool
	}
	r := &Reconciler{
		Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(pod).Build(),
		LogTail: func(_ context.Context, _, p, _ string, previous bool, _ int64) (string, error) {
			asked.pod, asked.previous = p, previous
			return "[12:00:01 INFO]: Preparing spawn area: 84%\n" +
				"\x1b[31mException in thread \"Server thread\" java.lang.OutOfMemoryError: Java heap space\x1b[0m\n" +
				"[12:00:02 INFO]: Stopping server\n", nil
		},
	}
	h := r.inspectPods(context.Background(), "ns", "mc")
	if !h.crashloop || !strings.Contains(h.msg.String(), "out of memory") || !strings.Contains(h.msg.String(), "more memory") {
		t.Errorf("message %q, want it out of memory and what to do", h.msg.String())
	}
	if strings.Contains(h.msg.String(), "java.lang.OutOfMemoryError") {
		t.Errorf("message %q quotes the log, which is console data", h.msg.String())
	}
	if !strings.Contains(h.crashLog, "java.lang.OutOfMemoryError: Java heap space") {
		t.Errorf("log line %q, want the out-of-memory error", h.crashLog)
	}
	if strings.Contains(h.crashLog, "\x1b") {
		t.Errorf("log line %q keeps the log's colour codes", h.crashLog)
	}
	if asked.pod != "server-1" || !asked.previous {
		t.Errorf("read %+v, want the previous run of server-1", asked)
	}

	// No log to read: the message as it was.
	r.LogTail = nil
	if h := r.inspectPods(context.Background(), "ns", "mc"); h.msg.String() != "the game exited with code 0" || h.crashLog != "" {
		t.Errorf("without a log: %q, %q", h.msg.String(), h.crashLog)
	}
}

// A log can echo the server's secret variables, and the panel gives it only to
// whoever holds the console. The line a crashed run's log ends with goes to
// Status.CrashLog, which the API keeps for them, and not into the message or
// the server.crashed event, which everyone who may view the server reads.
func TestACrashKeepsItsLogLineOutOfTheMessageAndTheEvent(t *testing.T) {
	const secret = "token=made-up-for-this-test"
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "quetzal-srv-s1", Name: "p", Labels: map[string]string{serverLabel: "s1"}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{
			Name: workloadName, RestartCount: 2,
			State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
			LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error"}},
		}}},
	}
	r, s, tmpl := stuckFixture(t, p)
	r.LogTail = func(context.Context, string, string, string, bool, int64) (string, error) {
		return "[12:00:01 INFO]: Connecting\nERROR: failed to authenticate with " + secret + "\n", nil
	}
	got := statusOf(t, r, s, tmpl)
	if got.Phase != models.PhaseCrashed || got.Message != "the game exited with code 1" {
		t.Errorf("phase/message = %s/%q, want Crashed with how the run ended", got.Phase, got.Message)
	}
	if !strings.Contains(got.CrashLog, secret) {
		t.Errorf("log line = %q, want the error the log ends with", got.CrashLog)
	}
	es, err := r.Store.ListEventsForServer(s.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	var crashed int
	for _, e := range es {
		if strings.Contains(e.Message, secret) {
			t.Errorf("event %s quotes the log: %q", e.Type, e.Message)
		}
		if e.Type == models.EventServerCrashed {
			crashed++
		}
	}
	if crashed != 1 {
		t.Errorf("%d server.crashed events, want 1", crashed)
	}
}
