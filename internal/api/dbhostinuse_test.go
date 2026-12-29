package api_test

import (
	"errors"
	"net/http"
	"testing"

	"gorm.io/gorm"
)

// A database host goes only when no database is left on it.
func TestADatabaseHostInUseIsKept(t *testing.T) {
	url, admin, _, _, _, st, srv, db := dbServer(t)
	base := url[:len(url)-len("/servers/"+itoa(srv.ID))]
	fail := true
	if err := st.DB().Callback().Query().Before("gorm:query").Register("test:count", func(tx *gorm.DB) {
		if fail && tx.Statement.Table == "server_databases" {
			fail = false
			_ = tx.AddError(errors.New("connection reset"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodDelete, base+"/database-hosts/"+itoa(db.HostID), nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := admin.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	if fail {
		t.Fatalf("the count was never read (status %d)", r.StatusCode)
	}
	if _, err := st.GetDatabaseHost(db.HostID); err != nil {
		n, _ := st.CountDatabasesOnHost(db.HostID)
		t.Fatalf("delete = %d; the host is gone (%v) with %d database(s) on it", r.StatusCode, err, n)
	}
}
