package reconciler

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/lolozini/quetzal/internal/models"
)

// A lookup that fails for a moment does not withdraw the way to a database host.
func TestADatabaseHostStaysReachableThroughAFailedLookup(t *testing.T) {
	r := &Reconciler{}
	h := &models.DatabaseHost{Name: "ext", Kind: models.DBHostExternal, Host: "db.lan.example", Port: 3306, AddressTrusted: true}
	r.Resolve = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("192.168.7.9")}, nil }
	if got := r.dbHostPeers(h); len(got) != 1 {
		t.Fatalf("fixture: %v", got)
	}
	a := r.lookups["db.lan.example"]
	a.expires = time.Now().Add(-time.Second)
	r.lookups["db.lan.example"] = a
	r.Resolve = func(context.Context, string) ([]net.IP, error) {
		return nil, &net.DNSError{Err: "i/o timeout", IsTimeout: true}
	}
	if got := r.dbHostPeers(h); len(got) != 1 {
		t.Errorf("one DNS timeout: %v, want the address known a moment ago", got)
	}
	a = r.lookups["db.lan.example"]
	a.expires = time.Now().Add(-time.Second)
	r.lookups["db.lan.example"] = a
	r.Resolve = func(context.Context, string) ([]net.IP, error) {
		return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
	}
	if got := r.dbHostPeers(h); len(got) != 0 {
		t.Errorf("a host that no longer exists: %v, want no way through", got)
	}
}
