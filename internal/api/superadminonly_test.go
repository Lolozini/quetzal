package api_test

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/objectstore"
	"github.com/lolozini/quetzal/internal/reconciler"
)

// scopedAdmin signs in a new account whose admin role holds perms alone.
func scopedAdmin(t *testing.T, admin *http.Client, ts, username string, perms ...string) *http.Client {
	t.Helper()
	role := createRole(t, admin, ts, username+"-role", perms)
	createUser(t, admin, ts, map[string]any{"username": username, "password": "password123"})
	r := setUserRole(t, admin, ts, userID(t, admin, ts, username), &role)
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("assign role = %d", r.StatusCode)
	}
	return loginAs(t, ts, username, "password123")
}

// refused checks that a request is answered 403 with code.
func refused(t *testing.T, what string, r *http.Response, code string) {
	t.Helper()
	defer r.Body.Close()
	var got struct{ Code string }
	_ = json.NewDecoder(r.Body).Decode(&got)
	if r.StatusCode != http.StatusForbidden || got.Code != code {
		t.Errorf("%s = %d %s, want 403 %s", what, r.StatusCode, got.Code, code)
	}
}

// accepted checks that a request is answered status.
func accepted(t *testing.T, what string, r *http.Response, status int) {
	t.Helper()
	r.Body.Close()
	if r.StatusCode != status {
		t.Errorf("%s = %d, want %d", what, r.StatusCode, status)
	}
}

// The backup target holds every server's files and databases, so the settings
// permission keeps the retention and leaves the target to superadmins.
func TestTheBackupTargetIsTheSuperadmins(t *testing.T) {
	srv, admin, st, apiSrv, _ := newTestServerFull(t)
	post(t, admin, srv.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	var checks atomic.Int32
	apiSrv.CheckBucket = func(context.Context, objectstore.Target) error {
		checks.Add(1)
		return nil
	}
	url := srv.URL + "/api/backup-config"
	sam := scopedAdmin(t, admin, srv.URL, "sam", models.AdminPermSettings)

	stored := map[string]any{"endpoint": "192.0.2.10:9000", "bucket": "b", "prefix": "p", "region": "r", "useSSL": true, "keepLast": 3}
	with := func(more map[string]any) map[string]any {
		body := maps.Clone(stored)
		maps.Copy(body, more)
		return body
	}
	secrets := map[string]any{"accessKey": "ak-made-up", "secretKey": "sk-made-up", "repoPassword": "rp-made-up"}
	const code = "backup_target_superadmin_only"

	refused(t, "the first target", doPut(t, sam, url, with(secrets)), code)
	if _, err := st.GetBackupConfig(); err == nil {
		t.Fatal("a refused first target was stored")
	}
	accepted(t, "a superadmin's target", doPut(t, admin, url, with(secrets)), http.StatusNoContent)
	before, err := st.GetBackupConfig()
	if err != nil {
		t.Fatal(err)
	}

	checked := checks.Load()
	for name, change := range map[string]map[string]any{
		"endpoint": {"endpoint": "192.0.2.66:9000"}, "bucket": {"bucket": "other"}, "prefix": {"prefix": ""},
		"region": {"region": "other"}, "useSSL": {"useSSL": false}, "accessKey": {"accessKey": "x"},
		"secretKey": {"secretKey": "x"}, "repoPassword": {"repoPassword": "x"},
	} {
		refused(t, "another "+name, doPut(t, sam, url, with(change)), code)
	}
	if checks.Load() != checked {
		t.Error("a refused target was still looked up")
	}
	if after, err := st.GetBackupConfig(); err != nil || *after != *before {
		t.Errorf("target after the refusals = %+v, %v; want %+v", after, err, before)
	}

	// Saving the retention neither looks the target up nor writes it.
	apiSrv.CheckBucket = func(context.Context, objectstore.Target) error {
		t.Error("another retention looked the target up")
		return nil
	}
	accepted(t, "another retention", doPut(t, sam, url, with(map[string]any{"keepLast": 9})), http.StatusNoContent)
	after, err := st.GetBackupConfig()
	if err != nil || after.KeepLast != 9 || after.Endpoint != before.Endpoint || after.RepoPasswordEnc != before.RepoPasswordEnc {
		t.Errorf("after another retention = %+v, %v", after, err)
	}

	apiSrv.CheckBucket = nil

	var seen struct{ Editable, TargetEditable bool }
	getJSON(t, sam, url, &seen)
	if !seen.Editable || seen.TargetEditable {
		t.Errorf("a settings admin is told %+v", seen)
	}
	getJSON(t, admin, url, &seen)
	if !seen.TargetEditable {
		t.Errorf("a superadmin is told %+v", seen)
	}
	accepted(t, "a superadmin's new target", doPut(t, admin, url, with(map[string]any{"bucket": "other"})), http.StatusNoContent)
}

// The image of a managed database host handles every database on it, so the
// database-hosts permission deploys the panel's default and leaves any other to
// superadmins.
func TestAManagedDatabaseHostsImageIsTheSuperadmins(t *testing.T) {
	ts, admin, st, _, _ := newTestServerFull(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	dana := scopedAdmin(t, admin, ts.URL, "dana", models.AdminPermDatabaseHosts)
	const code = "database_host_image_superadmin_only"
	const other = "registry.example/mariadb:x"

	url := ts.URL + "/api/database-hosts"
	host := func(name, image string) map[string]any {
		return map[string]any{"name": name, "kind": "managed", "storageSize": "1Gi", "image": image}
	}
	refused(t, "a new host with an image", post(t, dana, url, host("a", other)), code)
	if hosts, err := st.ListDatabaseHosts(); err != nil || len(hosts) != 0 {
		t.Fatalf("hosts after the refusal = %+v, %v", hosts, err)
	}
	accepted(t, "a new host with the default image", post(t, dana, url, host("b", "")), http.StatusCreated)
	accepted(t, "a new host naming the default image", post(t, dana, url, host("c", reconciler.DefaultMariaDBImage)), http.StatusCreated)
	hosts, err := st.ListDatabaseHosts()
	if err != nil || len(hosts) != 2 {
		t.Fatalf("hosts = %+v, %v", hosts, err)
	}
	one := url + "/" + itoa(hosts[0].ID)
	image := func() string {
		t.Helper()
		h, err := st.GetDatabaseHost(hosts[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		return h.Image
	}

	refused(t, "another image", doPatch(t, dana, one, map[string]any{"image": other}), code)
	if got := image(); got != reconciler.DefaultMariaDBImage {
		t.Errorf("image after the refusal = %s", got)
	}
	accepted(t, "a superadmin's image", doPatch(t, admin, one, map[string]any{"image": other}), http.StatusOK)
	accepted(t, "the stored image sent back", doPatch(t, dana, one, map[string]any{"image": other, "maxDatabases": 5}), http.StatusOK)
	refused(t, "back to the default", doPatch(t, dana, one, map[string]any{"image": reconciler.DefaultMariaDBImage}), code)
	if got := image(); got != other {
		t.Errorf("image = %s, want the superadmin's", got)
	}
}

// The databases of a host, their logins and their dumps go to the address it
// advertises: once it holds some, only a superadmin moves it.
func TestAHostWithDatabasesIsMovedByASuperadmin(t *testing.T) {
	ts, admin, st, apiSrv, _ := newTestServerFull(t)
	apiSrv.CheckDatabaseHost = func(context.Context, *models.DatabaseHost) {} // no connection leaves the test
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	dana := scopedAdmin(t, admin, ts.URL, "dana", models.AdminPermDatabaseHosts)
	const code = "database_host_address_superadmin_only"

	for _, h := range []*models.DatabaseHost{
		{Name: "managed", Kind: models.DBHostManaged, Host: "mariadb.quetzal-db-1.svc", Port: 3306, AdminUser: "root", Namespace: "quetzal-db-one"},
		{Name: "external", Kind: models.DBHostExternal, Host: "192.0.2.10", Port: 3306, AdminUser: "root", ConnectHost: "db.example", ConnectPort: 3306},
	} {
		if err := st.CreateDatabaseHost(h, "made-up-pw"); err != nil {
			t.Fatal(err)
		}
		url := ts.URL + "/api/database-hosts/" + itoa(h.ID)
		same := map[string]any{"host": h.Host, "port": h.Port, "connectHost": h.ConnectHost, "connectPort": h.ConnectPort}
		with := func(more map[string]any) map[string]any {
			body := maps.Clone(same)
			maps.Copy(body, more)
			return body
		}

		accepted(t, h.Name+": an empty host moved", doPatch(t, dana, url, with(map[string]any{"connectHost": "new.example"})), http.StatusOK)
		accepted(t, h.Name+": and back", doPatch(t, dana, url, same), http.StatusOK)

		if err := st.CreateServerDatabase(&models.ServerDatabase{ServerID: 1, HostID: h.ID, DatabaseName: "s1_" + h.Name, Username: "u1_" + h.Name, Remote: "%"}, "made-up"); err != nil {
			t.Fatal(err)
		}
		moves := []map[string]any{{"connectHost": "new.example"}, {"connectPort": 3307}}
		if h.Kind == models.DBHostExternal {
			moves = append(moves, map[string]any{"host": "192.0.2.66", "adminPassword": "x"}, map[string]any{"port": 3307, "adminPassword": "x"}, map[string]any{"connectHost": ""})
		}
		for _, m := range moves {
			refused(t, h.Name+": a host in use moved", doPatch(t, dana, url, with(m)), code)
		}
		got, err := st.GetDatabaseHost(h.ID)
		if err != nil || got.Host != h.Host || got.Port != h.Port || got.ConnectHost != h.ConnectHost || got.ConnectPort != h.ConnectPort {
			t.Errorf("%s after the refusals = %+v, %v", h.Name, got, err)
		}
		accepted(t, h.Name+": its cap changed", doPatch(t, dana, url, with(map[string]any{"maxDatabases": 9})), http.StatusOK)
		accepted(t, h.Name+": moved by a superadmin", doPatch(t, admin, url, with(map[string]any{"connectHost": "new.example"})), http.StatusOK)
	}
}

// A cluster receives the secrets of the servers on it and the panel's backup
// keys, so the clusters permission manages the registered ones and leaves
// registering one, or pointing it elsewhere, to superadmins.
func TestWhereAClusterIsIsTheSuperadmins(t *testing.T) {
	ts, admin, st, _, _ := newTestServerFull(t)
	post(t, admin, ts.URL+"/api/setup", map[string]string{"username": "admin", "password": "supersecret"}).Body.Close()
	carl := scopedAdmin(t, admin, ts.URL, "carl", models.AdminPermClusters)
	const code = "cluster_superadmin_only"
	url := ts.URL + "/api/clusters"

	refused(t, "a new cluster", post(t, carl, url, map[string]string{"name": "mine", "kubeconfig": fakeKubeconfig}), code)
	if _, err := st.GetClusterBySlug("mine"); err == nil {
		t.Error("a refused cluster was stored")
	}
	edge := &models.Cluster{Slug: "edge", Name: "edge"}
	if err := st.CreateCluster(edge, fakeKubeconfig); err != nil {
		t.Fatal(err)
	}
	before, err := st.GetCluster(edge.ID)
	if err != nil {
		t.Fatal(err)
	}
	one := url + "/" + itoa(edge.ID)
	refused(t, "another kubeconfig", doPatch(t, carl, one, map[string]string{"name": "x", "kubeconfig": fakeKubeconfig}), code)
	if after, err := st.GetCluster(edge.ID); err != nil || after.KubeconfigEnc != before.KubeconfigEnc || after.Name != "edge" {
		t.Errorf("cluster after the refusal = %+v, %v", after, err)
	}
	accepted(t, "another name and hostname", doPatch(t, carl, one, map[string]string{"name": "north", "endpointHost": "play.example"}), http.StatusOK)
	accepted(t, "a superadmin's kubeconfig", doPatch(t, admin, one, map[string]string{"kubeconfig": fakeKubeconfig}), http.StatusOK)
	accepted(t, "removing it", doMethod(t, carl, http.MethodDelete, one, nil), http.StatusNoContent)
}
