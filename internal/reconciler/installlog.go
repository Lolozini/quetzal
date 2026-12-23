package reconciler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
)

// installRun is an install step that has ended, as its pod reports it.
type installRun struct {
	pod      string
	end      corev1.ContainerStateTerminated
	previous bool // the kubelet has started, or waits to start, another attempt
}

// endedInstall is the last attempt at the install that a pod's statuses say has
// ended, nil when none has.
func endedInstall(pod string, statuses []corev1.ContainerStatus) *installRun {
	for _, cs := range statuses {
		if cs.Name != InstallContainer {
			continue
		}
		if t := cs.State.Terminated; t != nil {
			run := installRun{pod: pod, end: *t}
			if run.end.ContainerID == "" {
				run.end.ContainerID = cs.ContainerID
			}
			return &run
		}
		if t := cs.LastTerminationState.Terminated; t != nil {
			return &installRun{pod: pod, end: *t, previous: true}
		}
	}
	return nil
}

// keepInstallLog saves the output of an install that has ended, once, for when
// its pod is gone. The install step runs at every start and does nothing when
// the server is installed: that run is not an install, and must not take the
// place of the last one that was. One that failed always counts.
//
// It is best effort: a log that cannot be read is tried again at the next pass
// while its pod is there.
func (r *Reconciler) keepInstallLog(ctx context.Context, s *models.Server, run *installRun) {
	if run == nil || r.LogTail == nil || r.Store == nil || run.end.ContainerID == "" {
		return
	}
	if run.end.ExitCode == 0 && s.Status.InstalledGeneration >= s.InstallGeneration {
		return
	}
	kept, err := r.Store.InstallLogRun(s.ID)
	if err != nil || kept == run.end.ContainerID {
		return
	}
	text, err := r.installOutput(ctx, s.Namespace, run)
	if err != nil {
		log.Printf("server %s: read the install log: %v", s.Slug, err)
		return
	}
	state := "completed"
	if run.end.ExitCode != 0 {
		state = fmt.Sprintf("failed: %s (exit code %d)", run.end.Reason, run.end.ExitCode)
	}
	err = r.Store.SaveInstallLog(&models.InstallLog{
		ServerID: s.ID, RunID: run.end.ContainerID, Generation: s.InstallGeneration, Pod: run.pod,
		EndedAt: run.end.FinishedAt.Time, State: state, Message: strings.TrimSpace(run.end.Message), Log: text,
	})
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		log.Printf("server %s: keep the install log: %v", s.Slug, err)
	}
}

// LogTailBytes is the most LogTail returns.
const LogTailBytes = 64 << 10

// installOutput reads the end of an install's output. LogTail cuts what it
// returns at its far end, the part that says how an install failed: fewer lines
// are asked for until they fit.
func (r *Reconciler) installOutput(ctx context.Context, ns string, run *installRun) (string, error) {
	var text string
	for _, lines := range []int64{500, 100, 20} {
		var err error
		if text, err = r.LogTail(ctx, ns, run.pod, InstallContainer, run.previous, lines); err != nil {
			return "", err
		}
		if len(text) < LogTailBytes {
			break
		}
	}
	return text, nil
}
