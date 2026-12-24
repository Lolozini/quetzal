package dbprovision

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/lolozini/quetzal/internal/models"
)

// statementServer is a MySQL server that lets anyone in and records the
// statements it is sent. answer gives the one-column rows of a statement, or
// ok=false for a statement that has none; fail refuses one.
type statementServer struct {
	conn   Conn
	mu     sync.Mutex
	seen   []string
	answer func(q string) (rows []string, ok bool)
	fail   func(q string) bool
}

func newStatementServer(t *testing.T) *statementServer {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	s := &statementServer{conn: Conn{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, User: "root", Password: "made-up", TLSMode: models.DBTLSDisabled}}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s
}

func (s *statementServer) statements() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.seen...)
}

// has returns the statements that start with prefix.
func (s *statementServer) has(prefix string) []string {
	var out []string
	for _, q := range s.statements() {
		if strings.HasPrefix(q, prefix) {
			out = append(out, q)
		}
	}
	return out
}

func (s *statementServer) serve(c net.Conn) {
	defer c.Close()
	read := func() (byte, []byte, error) {
		h := make([]byte, 4)
		if _, err := io.ReadFull(c, h); err != nil {
			return 0, nil, err
		}
		b := make([]byte, int(h[0])|int(h[1])<<8|int(h[2])<<16)
		_, err := io.ReadFull(c, b)
		return h[3], b, err
	}
	seq := byte(0)
	write := func(p []byte) {
		seq++
		_, _ = c.Write(append([]byte{byte(len(p)), byte(len(p) >> 8), byte(len(p) >> 16), seq}, p...))
	}
	str := func(v string) []byte { return append([]byte{byte(len(v))}, v...) }
	ok, eof := []byte{0, 0, 0, 2, 0, 0, 0}, []byte{0xfe, 0, 0, 2, 0}
	if _, err := c.Write(greeting(false)); err != nil {
		return
	}
	var err error
	if seq, _, err = read(); err != nil {
		return
	}
	write(ok)
	for {
		var b []byte
		if seq, b, err = read(); err != nil || len(b) == 0 || b[0] == 1 { // COM_QUIT
			return
		}
		if b[0] != 3 { // COM_QUERY; the others are a ping
			write(ok)
			continue
		}
		q := string(b[1:])
		s.mu.Lock()
		s.seen = append(s.seen, q)
		s.mu.Unlock()
		if s.fail != nil && s.fail(q) {
			write(append(binary.LittleEndian.AppendUint16([]byte{0xff}, 1227), "#42000refused"...))
			continue
		}
		var rows []string
		isSet := false
		if s.answer != nil {
			rows, isSet = s.answer(q)
		}
		if !isSet {
			write(ok)
			continue
		}
		write([]byte{1})
		var col []byte
		for _, v := range []string{"def", "", "", "", "v", "v"} {
			col = append(col, str(v)...)
		}
		write(append(col, 12, 33, 0, 255, 0, 0, 0, 253, 0, 0, 0, 0, 0)) // a string column
		write(eof)
		for _, r := range rows {
			write(str(r))
		}
		write(eof)
	}
}

// seesAll answers as a host whose administrator holds PROCESS, and where no
// account has a connection open.
func seesAll(q string) ([]string, bool) {
	switch {
	case strings.Contains(q, "USER_PRIVILEGES"):
		return []string{"1"}, true
	case strings.Contains(q, "PROCESSLIST"):
		return nil, true
	}
	return nil, false
}

// A login that began before the password changed is checked against the old
// one. MySQL lists it under no account until it is through: it is closed too.
func TestLoginsUnderWayEndWithAPassword(t *testing.T) {
	s := newStatementServer(t)
	s.answer = func(q string) ([]string, bool) {
		switch {
		case strings.Contains(q, "PROCESSLIST") && strings.Contains(q, "USER = 'u1_abc'") && !strings.Contains(q, "USER = 'unauthenticated user'"):
			return []string{"41"}, true
		case strings.Contains(q, "PROCESSLIST"):
			return []string{"41", "77"}, true
		}
		return nil, false
	}
	ctx := context.Background()
	if err := RotatePassword(ctx, s.conn, "u1_abc", "%", "password2"); err != nil {
		t.Fatal(err)
	}
	if got := s.has("KILL"); !slices.Equal(got, []string{"KILL 41", "KILL 77"}) {
		t.Errorf("a rotation closed %q, want the account's connection and the login under way", got)
	}
	if err := Deprovision(ctx, s.conn, "s1_abc", "u1_abc", "%"); err != nil {
		t.Fatal(err)
	}
	if got := s.has("KILL"); len(got) != 4 {
		t.Errorf("a rotation and a drop closed %q", got)
	}
}

// An administrator without PROCESS is shown its own connections only, and no
// error: a rotation then says that the others may still be open.
func TestARotationThatSeesNoConnectionSaysSo(t *testing.T) {
	s := newStatementServer(t)
	s.answer = func(q string) ([]string, bool) {
		switch {
		case strings.Contains(q, "USER_PRIVILEGES") && strings.Contains(q, "'PROCESS'"):
			return []string{"0"}, true
		case strings.Contains(q, "PROCESSLIST"):
			return nil, true
		}
		return nil, false
	}
	ctx := context.Background()
	if err := RotatePassword(ctx, s.conn, "u1_abc", "%", "password2"); !errors.Is(err, ErrSessionsOpen) {
		t.Errorf("a rotation that cannot see the connections = %v, want ErrSessionsOpen", err)
	}
	if got := s.has("ALTER USER"); len(got) != 1 {
		t.Errorf("the password was changed %d times, want once", len(got))
	}
	if err := Deprovision(ctx, s.conn, "s1_abc", "u1_abc", "%"); err != nil {
		t.Errorf("a drop that cannot see them = %v", err)
	}
	s.answer = seesAll
	if err := RotatePassword(ctx, s.conn, "u1_abc", "%", "password3"); err != nil {
		t.Errorf("a rotation that sees them, and finds none = %v", err)
	}
}

// The accounts of a host share its connections: each may hold a part of them,
// from the start, and from its next rotation when it was made before.
func TestAnAccountHasAConnectionLimit(t *testing.T) {
	s := newStatementServer(t)
	s.answer = seesAll
	ctx := context.Background()
	if err := Provision(ctx, s.conn, "s1_abc", "u1_abc", "%", "password1"); err != nil {
		t.Fatal(err)
	}
	if err := RotatePassword(ctx, s.conn, "u1_abc", "%", "password2"); err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"CREATE USER", "ALTER USER"} {
		if got := s.has(prefix); len(got) != 1 || !strings.HasSuffix(got[0], " WITH MAX_USER_CONNECTIONS 50") {
			t.Errorf("%s = %q, want one with a connection limit", prefix, got)
		}
	}
}

// An account has rights on its database, not on every name that looks like it.
func TestAGrantNamesOneDatabase(t *testing.T) {
	s := newStatementServer(t)
	if err := Provision(context.Background(), s.conn, "s1_abc", "u1_abc", "%", "password1"); err != nil {
		t.Fatal(err)
	}
	want := "GRANT ALL PRIVILEGES ON `s1\\_abc`.* TO `u1_abc`@'%'"
	if got := s.has("GRANT"); len(got) != 1 || got[0] != want {
		t.Errorf("granted %q, want %q", got, want)
	}
}

// A MySQL with partial_revokes on reads the name in a grant as it is written:
// escaped, it would be the name of no database, and the account refused its own.
func TestAGrantNamesOneDatabaseWherePartialRevokesIsOn(t *testing.T) {
	s := newStatementServer(t)
	s.answer = func(q string) ([]string, bool) {
		if q == "SELECT @@partial_revokes" {
			return []string{"1"}, true
		}
		return nil, false
	}
	if err := Provision(context.Background(), s.conn, "s1_abc", "u1_abc", "%", "password1"); err != nil {
		t.Fatal(err)
	}
	want := "GRANT ALL PRIVILEGES ON `s1_abc`.* TO `u1_abc`@'%'"
	if got := s.has("GRANT"); len(got) != 1 || got[0] != want {
		t.Errorf("granted %q, want %q", got, want)
	}
	// Off, or unknown to the server: escaped.
	for _, answer := range []func(string) ([]string, bool){
		func(q string) ([]string, bool) { return []string{"0"}, q == "SELECT @@partial_revokes" },
		nil,
	} {
		s := newStatementServer(t)
		s.answer = answer
		s.fail = func(q string) bool { return answer == nil && q == "SELECT @@partial_revokes" }
		if err := Provision(context.Background(), s.conn, "s1_abc", "u1_abc", "%", "password1"); err != nil {
			t.Fatal(err)
		}
		want := "GRANT ALL PRIVILEGES ON `s1\\_abc`.* TO `u1_abc`@'%'"
		if got := s.has("GRANT"); len(got) != 1 || got[0] != want {
			t.Errorf("granted %q, want %q", got, want)
		}
	}
}

// The panel itself connects to a private address only once a superadmin
// approved it, as the servers do.
func TestAnAddressNobodyApprovedMustBePublic(t *testing.T) {
	s := newStatementServer(t)
	host := &models.DatabaseHost{Kind: models.DBHostExternal, Host: s.conn.Host, Port: s.conn.Port, AdminUser: "root", TLSMode: models.DBTLSDisabled}
	if err := Ping(context.Background(), HostConn(host, "pw")); !errors.Is(err, ErrAddressNotApproved) {
		t.Errorf("not approved: %v, want ErrAddressNotApproved", err)
	}
	host.AddressTrusted = true
	if err := Ping(context.Background(), HostConn(host, "pw")); err != nil {
		t.Errorf("approved: %v", err)
	}
	if HostConn(&models.DatabaseHost{Kind: models.DBHostManaged}, "pw").PublicOnly {
		t.Error("a managed host, in the cluster, is held to public addresses")
	}
}

// A server checks a password at login only: changing it, or dropping the
// account, closes what is open.
func TestConnectionsEndWithTheirPassword(t *testing.T) {
	s := newStatementServer(t)
	s.answer = func(q string) ([]string, bool) {
		if strings.Contains(q, "PROCESSLIST") && strings.Contains(q, "USER = 'u1_abc'") {
			return []string{"41", "42"}, true
		}
		return nil, false
	}
	ctx := context.Background()
	if err := RotatePassword(ctx, s.conn, "u1_abc", "%", "password2"); err != nil {
		t.Fatal(err)
	}
	if got := s.has("KILL"); !slices.Equal(got, []string{"KILL 41", "KILL 42"}) {
		t.Errorf("a rotation closed %q", got)
	}
	if err := Deprovision(ctx, s.conn, "s1_abc", "u1_abc", "%"); err != nil {
		t.Fatal(err)
	}
	if got := s.has("KILL"); len(got) != 4 {
		t.Errorf("a rotation and a drop closed %q", got)
	}
	all := s.statements()
	drop := slices.IndexFunc(all, func(q string) bool { return strings.HasPrefix(q, "DROP DATABASE") })
	if last := slices.Index(all[4:], "KILL 42") + 4; drop < last {
		t.Errorf("the database was dropped before its connections: %q", all)
	}
	s.fail = func(q string) bool { return strings.HasPrefix(q, "KILL") }
	if err := RotatePassword(ctx, s.conn, "u1_abc", "%", "password3"); !errors.Is(err, ErrSessionsOpen) {
		t.Errorf("a rotation that may not close them = %v, want ErrSessionsOpen", err)
	}
	if err := Deprovision(ctx, s.conn, "s1_abc", "u1_abc", "%"); err != nil {
		t.Errorf("a drop that may not close them = %v", err)
	}
}
