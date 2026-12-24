package backup

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8stesting "k8s.io/client-go/testing"

	"github.com/lolozini/quetzal/internal/models"
)

// Every container of every operation has a memory and a CPU limit, with a small
// request beside them: Kubernetes would otherwise request the limit, and a Job
// would not land on a full node. The dumps have a size limit.
func TestEveryJobIsHeldToALimit(t *testing.T) {
	db := []DatabaseParams{{Name: "a"}, {Name: "b"}}
	for name, p := range map[string]Params{
		"backup":                 {Direction: models.DirBackup},
		"backup with databases":  {Direction: models.DirBackup, Databases: db},
		"restore":                {Direction: models.DirRestore},
		"restore with databases": {Direction: models.DirRestore, Databases: db},
		"import":                 {Direction: models.DirDatabaseImport, Databases: db[:1]},
		"forget":                 {Direction: models.DirBackup, Forget: true},
		"purge":                  {Purge: true},
	} {
		spec := BuildJob(p).Spec.Template.Spec
		for _, c := range append(append([]corev1.Container{}, spec.InitContainers...), spec.Containers...) {
			for _, r := range []corev1.ResourceName{corev1.ResourceMemory, corev1.ResourceCPU} {
				limit, request := c.Resources.Limits[r], c.Resources.Requests[r]
				if limit.IsZero() || request.IsZero() || request.Cmp(limit) >= 0 {
					t.Errorf("%s, container %s: %s limit %s, request %s", name, c.Name, r, limit.String(), request.String())
				}
			}
			if c.Name == "restic" && (envOf(c)["GOMEMLIMIT"].Value == "" || envOf(c)["GOMAXPROCS"].Value != resticCPUs) {
				t.Errorf("%s: restic is not told of its limits: %v", name, c.Env)
			}
		}
		for _, v := range spec.Volumes {
			if v.EmptyDir != nil && (v.EmptyDir.SizeLimit == nil || v.EmptyDir.SizeLimit.String() != dumpsSize) {
				t.Errorf("%s: volume %s has no size limit", name, v.Name)
			}
		}
	}
}

// The end of a log is read, whatever its length: of a backup that ended well,
// for its size, and of a step that failed, for its error.
func TestTheEndOfALogIsRead(t *testing.T) {
	for name, failed := range map[string]string{"succeeded": "", "failed": "restic"} {
		t.Run(name, func(t *testing.T) {
			m, st, srv, _, cs := dbFixture(t, true)
			b := &models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: models.BackupPending}
			if err := st.CreateBackup(b); err != nil {
				t.Fatal(err)
			}
			m.Process(context.Background())
			b, _ = st.GetBackup(b.ID)
			finishJob(t, cs, b.JobName, failed, false)
			if failed == "" {
				if _, err := cs.CoreV1().Pods(dbNS).Create(context.Background(), &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
					Name: "p", Labels: map[string]string{"job-name": b.JobName}}}, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			cs.ClearActions()
			m.Process(context.Background())
			reads := 0
			for _, a := range cs.Actions() {
				g, ok := a.(k8stesting.GenericAction)
				if !ok || a.GetSubresource() != "log" {
					continue
				}
				reads++
				o := g.GetValue().(*corev1.PodLogOptions)
				if o.TailLines == nil || *o.TailLines != logTailLines || o.LimitBytes == nil || *o.LimitBytes != logMaxBytes {
					t.Errorf("a log was read whole: %+v", o)
				}
			}
			if reads == 0 {
				t.Error("no log was read")
			}
		})
	}
}

// An operation a limit ended says which.
func TestAnOperationSaysWhichLimitEndedIt(t *testing.T) {
	oom := func(name string) corev1.PodStatus {
		return corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: name,
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 137, Reason: "OOMKilled"}}}}}
	}
	for name, c := range map[string]struct {
		status corev1.PodStatus
		want   string
	}{
		"restic's memory": {oom("restic"), resticMemory},
		"an import's":     {oom(importContainerName), databaseMemory},
		"the dumps": {corev1.PodStatus{Reason: "Evicted",
			Message: `Usage of EmptyDir volume "dumps" exceeds the limit "50Gi". `}, dumpsSize},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, _, _, cs := dbFixture(t, true)
			if _, err := cs.CoreV1().Pods(dbNS).Create(context.Background(), &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
				Name: "p", Labels: map[string]string{"job-name": "j"}}, Status: c.status}, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			if _, _, got := failedStep(context.Background(), cs, dbNS, "j"); !strings.Contains(got.String(), c.want) {
				t.Errorf("said %q, want %s named", got, c.want)
			}
		})
	}
}

func TestAMessageHasABoundedLength(t *testing.T) {
	got := plainText(strings.Repeat("é", maxMessage))
	if len(got) > maxMessage+len("…") || !utf8.ValidString(got) || !strings.HasSuffix(got, "é…") {
		t.Errorf("kept %d bytes, ending in %q", len(got), got[len(got)-8:])
	}
	if got := plainText("short"); got != "short" {
		t.Errorf("a short message became %q", got)
	}
}
