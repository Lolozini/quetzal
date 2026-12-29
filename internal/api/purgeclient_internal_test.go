package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/lolozini/quetzal/internal/backup"
)

// Whoever deletes a server may close the page at once. The purge of its backups
// is started all the same, as nothing would start it later, and the credentials
// it is given belong to its Job.
func TestABackupPurgeStartsWithoutItsClient(t *testing.T) {
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	var mu sync.Mutex
	var jobs, owned int
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var obj map[string]any
		_ = json.NewDecoder(r.Body).Decode(&obj)
		meta, _ := obj["metadata"].(map[string]any)
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/secrets"):
			leave()
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/jobs"):
			jobs++
			meta["uid"] = "job-uid"
		case r.Method == http.MethodPut && meta["ownerReferences"] != nil:
			owned++
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(obj)
	}))
	defer ts.Close()
	cs, err := kubernetes.NewForConfig(&rest.Config{Host: ts.URL, ContentConfig: rest.ContentConfig{ContentType: "application/json"}})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Clientset: cs}
	s.runBackupPurge(ctx, "gone", backup.Params{Image: "restic", Namespace: "quetzal", Slug: "gone", Purge: true, Repository: "s3:x/gone"})
	mu.Lock()
	defer mu.Unlock()
	if jobs != 1 || owned != 1 {
		t.Errorf("%d purge job(s), %d secret(s) tied to one; want 1 and 1", jobs, owned)
	}
}
