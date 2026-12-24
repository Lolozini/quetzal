package backup

import (
	"context"
	"strings"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/client-go/kubernetes"

	"github.com/lolozini/quetzal/internal/note"
)

// What an operation's pod may use of its node, which it shares with games. A
// server's users decide what it reads -- a volume, a database, an SQL file --
// so nothing else bounds it. The limits are well past what a game's server
// asks for; the requests stay small, so that a Job still lands on a full node:
// it has to run beside the server's data manager.
const (
	// restic keeps its index and the folders it walks in memory: about a
	// gigabyte for a few million files. Its Go runtime is told of a limit a
	// little lower, and collects harder before it reaches it.
	resticMemory   = "4Gi"
	resticGoMemory = "3584MiB"
	resticCPUs     = "4"
	// The MariaDB client streams rows, and the import's sed holds one line.
	databaseMemory = "2Gi"
	databaseCPUs   = "2"
	// dumpsSize is the room the dumps of a server's databases have together,
	// on the node's disk.
	dumpsSize = "50Gi"
	// resticProgress is how often restic says how far it is, a second: once
	// every ten seconds rather than sixty times each.
	resticProgress = "0.1"

	// What is read of a container's log: its end holds the backup's summary,
	// or the error.
	logTailLines int64 = 50
	logMaxBytes  int64 = 1 << 20
	// maxMessage bounds the message an operation ends with, in bytes.
	maxMessage = 2000
)

func jobResources(memory, cpus string) corev1.ResourceRequirements {
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("50m"),
			corev1.ResourceMemory: resource.MustParse("64Mi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse(cpus),
			corev1.ResourceMemory: resource.MustParse(memory),
		},
	}
}

// resticEnv holds restic to the resources its container has: it would
// otherwise count the node's.
func resticEnv() []corev1.EnvVar {
	return []corev1.EnvVar{
		{Name: "GOMAXPROCS", Value: resticCPUs},
		{Name: "GOMEMLIMIT", Value: resticGoMemory},
		{Name: "RESTIC_PROGRESS_FPS", Value: resticProgress},
	}
}

// containerLog reads the end of a container's log; name "" is the pod's only
// container.
func containerLog(ctx context.Context, cs kubernetes.Interface, ns, pod, name string) (string, error) {
	lines, size := logTailLines, logMaxBytes
	data, err := cs.CoreV1().Pods(ns).GetLogs(pod, &corev1.PodLogOptions{
		Container: name, TailLines: &lines, LimitBytes: &size,
	}).DoRaw(ctx)
	return string(data), err
}

// overLimit says which limit ended an operation's pod, nothing when none did.
func overLimit(pod *corev1.Pod) note.Note {
	if pod.Status.Reason == "Evicted" {
		if strings.Contains(pod.Status.Message, `"`+dumpsVolume+`"`) {
			return note.Newf("dumps_limit", note.Params{"limit": dumpsSize}, "the dumps of the server's databases take more than %s, the most a backup or a restore may use", dumpsSize)
		}
		why := strings.TrimSpace(pod.Status.Message)
		return note.Newf("operation_evicted", note.Params{"detail": why}, "%s", strings.TrimSpace("the node stopped it: "+why))
	}
	for _, list := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for _, st := range list {
			if t := st.State.Terminated; t != nil && t.Reason == "OOMKilled" {
				limit := resticMemory
				if isDatabaseContainer(st.Name) {
					limit = databaseMemory
				}
				return note.Newf("operation_memory_limit", note.Params{"limit": limit}, "it needed more than %s of memory, the most it may use", limit)
			}
		}
	}
	return note.Note{}
}

// plainText is a message as the database stores one: text, of a bounded length.
// A message quotes what a Job printed, a database client's words on the bytes
// of a file included, and one PostgreSQL refused would leave its operation
// running for good.
func plainText(msg string) string {
	msg = strings.ReplaceAll(strings.ToValidUTF8(msg, "\uFFFD"), "\x00", "")
	if len(msg) <= maxMessage {
		return msg
	}
	cut := maxMessage
	for !utf8.RuneStart(msg[cut]) {
		cut--
	}
	return msg[:cut] + "…"
}

// plainNotes is what an operation ends with, as the database stores it: the
// message, and its notes with their values cleaned the same way.
func plainNotes(said note.List) (string, note.List) {
	return plainText(said.String()), said.Map(plainText).Coded()
}
