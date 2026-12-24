package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/lolozini/quetzal/internal/dbprovision"
	"github.com/lolozini/quetzal/internal/models"
)

func databaseOperationFixture(t *testing.T) (*Server, *models.User, *models.Server, *models.DatabaseHost) {
	t.Helper()
	s := eggTestServer(t)
	u := &models.User{Username: "owner"}
	if err := s.Store.CreateUser(u); err != nil {
		t.Fatal(err)
	}
	srv := &models.Server{OwnerID: u.ID, Slug: "database-audit", Namespace: "quetzal-srv-database-audit"}
	if err := s.Store.CreateServer(srv); err != nil {
		t.Fatal(err)
	}
	h := &models.DatabaseHost{Name: "host", Kind: models.DBHostExternal, Host: "unused", Port: 3306, AdminUser: "root", MaxDatabases: 1}
	if err := s.Store.CreateDatabaseHost(h, "adminpass"); err != nil {
		t.Fatal(err)
	}
	return s, u, srv, h
}

func databaseOperationRequest(u *models.User, serverID, databaseID uint, body string) *http.Request {
	r := asUser(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)), u)
	r.SetPathValue("id", fmt.Sprint(serverID))
	r.SetPathValue("dbid", fmt.Sprint(databaseID))
	return r
}

func TestConcurrentDatabaseProvisionReservesCapacity(t *testing.T) {
	s, u, srv, h := databaseOperationFixture(t)
	original := provisionDatabase
	t.Cleanup(func() { provisionDatabase = original })
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	provisioned := 0
	provisionDatabase = func(context.Context, dbprovision.Conn, string, string, string, string) error {
		mu.Lock()
		provisioned++
		mu.Unlock()
		first := false
		once.Do(func() { first = true; close(entered) })
		if first {
			<-release
		}
		return nil
	}
	call := func() *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		s.handleCreateServerDatabase(rr, databaseOperationRequest(u, srv.ID, 0, fmt.Sprintf(`{"hostId":%d}`, h.ID)))
		return rr
	}
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- call() }()
	<-entered
	second := call()
	close(release)
	one := <-first
	if one.Code != http.StatusCreated {
		t.Errorf("first = %d %s", one.Code, one.Body)
	}
	if second.Code != http.StatusConflict {
		t.Errorf("second = %d %s, want 409", second.Code, second.Body)
	}
	if provisioned != 1 {
		t.Errorf("remote databases created = %d, want 1", provisioned)
	}
	if n, err := s.Store.CountDatabasesOnHost(h.ID); err != nil || n != 1 {
		t.Errorf("stored count = %d, %v", n, err)
	}
}

func TestConcurrentDatabaseRotationsKeepRemoteAndStoredSecretTogether(t *testing.T) {
	s, u, srv, h := databaseOperationFixture(t)
	d := &models.ServerDatabase{ServerID: srv.ID, HostID: h.ID, DatabaseName: "database", Username: "dbuser", Remote: "%"}
	if err := s.Store.CreateServerDatabase(d, "oldpassword"); err != nil {
		t.Fatal(err)
	}
	original := rotateDatabasePassword
	t.Cleanup(func() { rotateDatabasePassword = original })
	entered, asked := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	remotePassword, calls := "oldpassword", 0
	rotateDatabasePassword = func(_ context.Context, _ dbprovision.Conn, _, _, password string) error {
		mu.Lock()
		remotePassword = password
		calls++
		first := calls == 1
		mu.Unlock()
		if first {
			close(entered)
			<-asked
		}
		return nil
	}
	call := func() *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		s.handleRotateServerDatabase(rr, databaseOperationRequest(u, srv.ID, d.ID, ""))
		return rr
	}
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- call() }()
	<-entered
	two := call()
	close(asked)
	one := <-first
	if one.Code != http.StatusOK {
		t.Errorf("first = %d %s", one.Code, one.Body)
	}
	if two.Code != http.StatusConflict || !strings.Contains(two.Body.String(), `"database_rotation_active"`) {
		t.Errorf("second = %d %s, want 409 database_rotation_active", two.Code, two.Body)
	}
	stored, err := s.Store.GetServerDatabase(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	password, err := s.Store.ServerDatabasePassword(stored)
	if err != nil {
		t.Fatal(err)
	}
	if password != remotePassword {
		t.Error("stored password no longer authenticates against the remote account")
	}
}

func TestDatabaseRotationRestoresSecretAfterUncertainRemoteFailure(t *testing.T) {
	s, u, srv, h := databaseOperationFixture(t)
	d := &models.ServerDatabase{ServerID: srv.ID, HostID: h.ID, DatabaseName: "database", Username: "dbuser", Remote: "%"}
	if err := s.Store.CreateServerDatabase(d, "oldpassword"); err != nil {
		t.Fatal(err)
	}
	original := rotateDatabasePassword
	t.Cleanup(func() { rotateDatabasePassword = original })
	remotePassword := "oldpassword"
	calls := 0
	rotateDatabasePassword = func(_ context.Context, _ dbprovision.Conn, _, _, password string) error {
		remotePassword = password
		calls++
		if calls == 1 {
			return fmt.Errorf("response lost after ALTER")
		}
		return nil
	}
	rr := httptest.NewRecorder()
	s.handleRotateServerDatabase(rr, databaseOperationRequest(u, srv.ID, d.ID, ""))
	if rr.Code != http.StatusBadGateway {
		t.Errorf("rotate = %d %s, want 502", rr.Code, rr.Body)
	}
	stored, err := s.Store.GetServerDatabase(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	password, err := s.Store.ServerDatabasePassword(stored)
	if err != nil {
		t.Fatal(err)
	}
	if password != "oldpassword" || remotePassword != password {
		t.Error("failed rotation did not restore the previous usable secret")
	}
}

func TestFailedDatabaseProvisionReleasesOnlyConfirmedCleanup(t *testing.T) {
	for _, cleanupFails := range []bool{false, true} {
		t.Run(fmt.Sprint(cleanupFails), func(t *testing.T) {
			s, u, srv, h := databaseOperationFixture(t)
			oldProvision, oldDeprovision := provisionDatabase, deprovisionDatabase
			t.Cleanup(func() { provisionDatabase, deprovisionDatabase = oldProvision, oldDeprovision })
			exists := false
			provisionDatabase = func(context.Context, dbprovision.Conn, string, string, string, string) error {
				exists = true
				return fmt.Errorf("lost provisioning response")
			}
			deprovisionDatabase = func(ctx context.Context, _ dbprovision.Conn, _, _, _ string) error {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if cleanupFails {
					return fmt.Errorf("cleanup unavailable")
				}
				exists = false
				return nil
			}
			rr := httptest.NewRecorder()
			s.handleCreateServerDatabase(rr, databaseOperationRequest(u, srv.ID, 0, fmt.Sprintf(`{"hostId":%d}`, h.ID)))
			if rr.Code != http.StatusBadGateway {
				t.Errorf("create = %d %s, want 502", rr.Code, rr.Body)
			}
			n, err := s.Store.CountDatabasesOnHost(h.ID)
			if err != nil {
				t.Fatal(err)
			}
			if cleanupFails {
				if !exists || n != 1 {
					t.Errorf("uncertain remote database lost reservation: exists=%v count=%d", exists, n)
				}
			} else if exists || n != 0 {
				t.Errorf("confirmed cleanup left remote database or reservation: exists=%v count=%d", exists, n)
			}
		})
	}
}

// Deleting a database does not depend on its host answering, nor on the client
// waiting: what is not dropped then is left to the controller, and counts.
func TestADeletedDatabaseIsRememberedUntilItIsDropped(t *testing.T) {
	for _, fails := range []bool{false, true} {
		t.Run(fmt.Sprint(fails), func(t *testing.T) {
			s, u, srv, h := databaseOperationFixture(t)
			d := &models.ServerDatabase{ServerID: srv.ID, HostID: h.ID, DatabaseName: "database", Username: "dbuser", Remote: "%"}
			if err := s.Store.CreateServerDatabase(d, "oldpassword"); err != nil {
				t.Fatal(err)
			}
			original := deprovisionDatabase
			t.Cleanup(func() { deprovisionDatabase = original })
			dropped := false
			deprovisionDatabase = func(ctx context.Context, _ dbprovision.Conn, db, _, _ string) error {
				if fails {
					return fmt.Errorf("i/o timeout")
				}
				dropped = ctx.Err() == nil && db == "database"
				return ctx.Err()
			}
			gone, leave := context.WithCancel(context.Background())
			leave() // the client went away
			req := databaseOperationRequest(u, srv.ID, d.ID, "")
			rr := httptest.NewRecorder()
			s.handleDeleteServerDatabase(rr, req.WithContext(mergeCancel(req.Context(), gone)))
			if rr.Code != http.StatusNoContent {
				t.Fatalf("delete = %d %s", rr.Code, rr.Body)
			}
			if _, err := s.Store.GetServerDatabase(d.ID); err == nil {
				t.Error("the database is still listed")
			}
			used, err := s.Store.DatabaseSlotsUsed(h.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !fails && (!dropped || used != 0) {
				t.Errorf("dropped=%v, %d still to drop", dropped, used)
			}
			if fails && used != 1 {
				t.Errorf("%d to drop after a host that does not answer, want 1", used)
			}
		})
	}
}

// mergeCancel is ctx with the cancellation of another.
func mergeCancel(ctx, other context.Context) context.Context {
	ctx, cancel := context.WithCancel(ctx)
	context.AfterFunc(other, cancel)
	if other.Err() != nil {
		cancel()
	}
	return ctx
}

func TestAServersDatabaseLimitIsSaid(t *testing.T) {
	s, u, srv, _ := databaseOperationFixture(t)
	h := &models.DatabaseHost{Name: "roomy", Kind: models.DBHostExternal, Host: "unused", Port: 3306, AdminUser: "root"}
	if err := s.Store.CreateDatabaseHost(h, "adminpass"); err != nil {
		t.Fatal(err)
	}
	original := provisionDatabase
	t.Cleanup(func() { provisionDatabase = original })
	provisionDatabase = func(context.Context, dbprovision.Conn, string, string, string, string) error { return nil }
	for i := range models.MaxDatabasesPerServer + 1 {
		rr := httptest.NewRecorder()
		s.handleCreateServerDatabase(rr, databaseOperationRequest(u, srv.ID, 0, fmt.Sprintf(`{"hostId":%d}`, h.ID)))
		if i < models.MaxDatabasesPerServer {
			if rr.Code != http.StatusCreated {
				t.Fatalf("database %d = %d %s", i+1, rr.Code, rr.Body)
			}
		} else if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), `"database_limit_reached"`) || !strings.Contains(rr.Body.String(), `"max":10`) {
			t.Errorf("one too many = %d %s", rr.Code, rr.Body)
		}
	}
}

// What a database host says when it fails names its administration address and
// account: that is for those who administer the hosts.
func TestAHostsFailureIsDetailedToItsAdministratorsAlone(t *testing.T) {
	s, owner, srv, h := databaseOperationFixture(t)
	d := &models.ServerDatabase{ServerID: srv.ID, HostID: h.ID, DatabaseName: "database", Username: "dbuser", Remote: "%"}
	if err := s.Store.CreateServerDatabase(d, "oldpassword"); err != nil {
		t.Fatal(err)
	}
	h2 := &models.DatabaseHost{Name: "second", Kind: models.DBHostExternal, Host: "unused", Port: 3306, AdminUser: "root"}
	if err := s.Store.CreateDatabaseHost(h2, "adminpass"); err != nil {
		t.Fatal(err)
	}
	p, dp, rt := provisionDatabase, deprovisionDatabase, rotateDatabasePassword
	t.Cleanup(func() { provisionDatabase, deprovisionDatabase, rotateDatabasePassword = p, dp, rt })
	said := fmt.Errorf("dial tcp 10.9.8.7:3306: refused for 'dbroot'")
	cleanup := error(nil)
	provisionDatabase = func(context.Context, dbprovision.Conn, string, string, string, string) error { return said }
	deprovisionDatabase = func(context.Context, dbprovision.Conn, string, string, string) error { return cleanup }
	rotateDatabasePassword = func(context.Context, dbprovision.Conn, string, string, string) error { return said }
	admin := &models.User{Username: "root", IsAdmin: true}
	if err := s.Store.CreateUser(admin); err != nil {
		t.Fatal(err)
	}
	for _, u := range []*models.User{owner, admin} {
		for name, call := range map[string]func(http.ResponseWriter){
			"create": func(w http.ResponseWriter) {
				cleanup = nil
				s.handleCreateServerDatabase(w, databaseOperationRequest(u, srv.ID, 0, fmt.Sprintf(`{"hostId":%d}`, h2.ID)))
			},
			"create, cleanup failing": func(w http.ResponseWriter) {
				cleanup = said
				s.handleCreateServerDatabase(w, databaseOperationRequest(u, srv.ID, 0, fmt.Sprintf(`{"hostId":%d}`, h2.ID)))
			},
			"rotate": func(w http.ResponseWriter) {
				s.handleRotateServerDatabase(w, databaseOperationRequest(u, srv.ID, d.ID, ""))
			},
		} {
			rr := httptest.NewRecorder()
			call(rr)
			if rr.Code != http.StatusBadGateway {
				t.Errorf("%s by %s = %d %s", name, u.Username, rr.Code, rr.Body)
			}
			if told := strings.Contains(rr.Body.String(), "10.9.8.7") || strings.Contains(rr.Body.String(), "dbroot"); told != u.IsAdmin {
				t.Errorf("%s by %s answered %s", name, u.Username, rr.Body)
			}
		}
	}
}

// The password is changed even when the host would not close the connections
// opened with the old one, and the answer says so.
func TestARotationSaysWhichConnectionsItLeft(t *testing.T) {
	s, u, srv, h := databaseOperationFixture(t)
	d := &models.ServerDatabase{ServerID: srv.ID, HostID: h.ID, DatabaseName: "database", Username: "dbuser", Remote: "%"}
	if err := s.Store.CreateServerDatabase(d, "oldpassword"); err != nil {
		t.Fatal(err)
	}
	original := rotateDatabasePassword
	t.Cleanup(func() { rotateDatabasePassword = original })
	calls := 0
	rotateDatabasePassword = func(context.Context, dbprovision.Conn, string, string, string) error {
		calls++
		return fmt.Errorf("%w: denied", dbprovision.ErrSessionsOpen)
	}
	rr := httptest.NewRecorder()
	s.handleRotateServerDatabase(rr, databaseOperationRequest(u, srv.ID, d.ID, ""))
	if rr.Code != http.StatusOK || calls != 1 || !strings.Contains(rr.Body.String(), `"connectionsKept":true`) {
		t.Errorf("rotate = %d %s after %d calls", rr.Code, rr.Body, calls)
	}
}

// readHook runs once, when the body is first read.
type readHook struct {
	io.Reader
	hook func()
}

func (r *readHook) Read(p []byte) (int, error) {
	if r.hook != nil {
		r.hook()
		r.hook = nil
	}
	return r.Reader.Read(p)
}

// An update whose body is slow to come does not put back the address, nor the
// trust in it, that someone else changed meanwhile.
func TestASlowHostUpdateKeepsWhatChangedMeanwhile(t *testing.T) {
	s, _, _, h := databaseOperationFixture(t)
	s.CheckDatabaseHost = func(context.Context, *models.DatabaseHost) {}
	h.AddressTrusted, h.Host, h.TLSMode = true, "10.0.0.1", models.DBTLSDisabled
	if err := s.Store.UpdateDatabaseHost(h, nil); err != nil {
		t.Fatal(err)
	}
	admin := &models.User{Username: "root", IsAdmin: true}
	if err := s.Store.CreateUser(admin); err != nil {
		t.Fatal(err)
	}
	body := &readHook{Reader: strings.NewReader(`{"name":"renamed"}`), hook: func() {
		now, err := s.Store.GetDatabaseHost(h.ID)
		if err != nil {
			t.Error(err)
			return
		}
		now.Host, now.AddressTrusted, now.TLSMode = "db.example.com", false, models.DBTLSVerify
		if err := s.Store.UpdateDatabaseHost(now, nil); err != nil {
			t.Error(err)
		}
	}}
	req := asUser(httptest.NewRequest(http.MethodPatch, "/", body), admin)
	req.SetPathValue("hid", fmt.Sprint(h.ID))
	rr := httptest.NewRecorder()
	s.handleUpdateDatabaseHost(rr, req)
	got, err := s.Store.GetDatabaseHost(h.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rr.Code != http.StatusOK || got.Name != "renamed" || got.Host != "db.example.com" || got.AddressTrusted || got.TLSMode != models.DBTLSVerify {
		t.Errorf("update = %d, host %+v", rr.Code, got)
	}
}
