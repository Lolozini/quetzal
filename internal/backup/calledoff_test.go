package backup

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	"github.com/lolozini/quetzal/internal/models"
)

// An operation called off while its Job is being prepared leaves no credentials
// in the server's namespace.
func TestAnOperationCalledOffLeavesNoCredentials(t *testing.T) {
	m, st, srv, _, cs := dbFixture(t, true)
	b := &models.Backup{ServerID: srv.ID, Direction: models.DirBackup, Phase: models.BackupPending}
	if err := st.CreateBackup(b); err != nil {
		t.Fatal(err)
	}
	made := false
	cs.PrependReactor("create", "secrets", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.(k8stesting.CreateAction).GetObject().(*corev1.Secret).Name == CredsSecretName {
			made = true
			if ok, err := st.CancelPendingBackup(b.ID); err != nil || !ok {
				t.Errorf("cancel: %v, %v", ok, err)
			}
		}
		return false, nil, nil
	})
	m.Process(context.Background())
	if !made {
		t.Fatal("the credentials were never made: nothing was tested")
	}
	left, err := cs.CoreV1().Secrets(dbNS).List(context.Background(), metav1.ListOptions{})
	if err != nil || len(left.Items) != 0 {
		t.Errorf("Secrets left behind: %d, %v", len(left.Items), err)
	}
	jobs, err := cs.BatchV1().Jobs(dbNS).List(context.Background(), metav1.ListOptions{})
	if err != nil || len(jobs.Items) != 0 {
		t.Errorf("Jobs: %d, %v", len(jobs.Items), err)
	}
}
