package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/cluster"
	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/store"
	"github.com/lolozini/quetzal/internal/testdb"
)

func kubeconfig(url string) string {
	return fmt.Sprintf(`apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: %q}}]
users: [{name: u, user: {token: t}}]
contexts: [{name: x, context: {cluster: c, user: u}}]
current-context: x
`, url)
}

// A cluster that accepts connections and never answers cost every call its
// timeout, fifteen a server, on the one loop that all the clusters shared.
func TestAMuteClusterDoesNotStopTheOthers(t *testing.T) {
	st, err := store.Open(store.Config{Driver: store.Driver(testdb.Driver()), DSN: testdb.DSN(t, "c.db"), Silent: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(); err != nil {
		t.Fatal(err)
	}

	// Takes connections, says nothing.
	mute, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer mute.Close()
	// Refuses whatever it is asked, which is an answer: its passes go on.
	var reconciled atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			fmt.Fprint(w, `{"gitVersion":"v1.37.0"}`)
			return
		}
		if r.URL.Path != "/api/v1/nodes" {
			reconciled.Add(1)
		}
		http.Error(w, "no", http.StatusForbidden)
	}))
	defer up.Close()

	tmpl, err := st.UpsertTemplate(&models.Template{Slug: "game", Name: "Game"})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]uint{}
	for slug, url := range map[string]string{"mute": "http://" + mute.Addr().String(), "up": up.URL} {
		c := &models.Cluster{Slug: slug, Name: slug}
		if err := st.CreateCluster(c, kubeconfig(url)); err != nil {
			t.Fatal(err)
		}
		ids[slug] = c.ID
		for i := range 3 {
			s := fmt.Sprintf("%s-%d", slug, i)
			if err := st.CreateServer(&models.Server{Slug: s, Namespace: "quetzal-srv-" + s, ClusterID: c.ID,
				TemplateID: tmpl.ID, TemplateVersion: tmpl.Version}); err != nil {
				t.Fatal(err)
			}
		}
	}

	reg := cluster.New(st, cluster.Clients{})
	reg.RequestTimeout = 30 * time.Second
	d := &deps{st: st, reg: reg, resync: 20 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.run(ctx); close(done) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the loops did not stop")
		}
	}()

	// Well under the ten seconds the mute cluster takes to be found so.
	var c *models.Cluster
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if c, err = st.GetCluster(ids["up"]); err == nil && c.Reachable && reconciled.Load() > 20 {
			return
		}
	}
	t.Errorf("the cluster that answers: reachable=%v, %d calls; the mute one held it back", c.Reachable, reconciled.Load())
}
