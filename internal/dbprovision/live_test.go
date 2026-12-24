package dbprovision

import (
	"bufio"
	"context"
	"crypto/sha1"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/lolozini/quetzal/internal/models"
)

// EnvLiveHost names a MariaDB or MySQL server to run the statements of this
// package against, as "user:password@host:port" of an account that may do
// anything there. The tests create and drop databases and accounts whose names
// start with "qzlive".
//
//	docker run -d -p 3306:3306 -e MARIADB_ROOT_PASSWORD=quetzal mariadb:12.3
//	QUETZAL_TEST_DBHOST='root:quetzal@127.0.0.1:3306' go test -run Live ./internal/dbprovision/
const EnvLiveHost = "QUETZAL_TEST_DBHOST"

func liveConn(t *testing.T) Conn {
	t.Helper()
	v := os.Getenv(EnvLiveHost)
	if v == "" {
		t.Skip("set " + EnvLiveHost + " to user:password@host:port of a MariaDB or MySQL server")
	}
	at := strings.LastIndex(v, "@")
	user, password, _ := strings.Cut(v[:max(at, 0)], ":")
	host, port, err := net.SplitHostPort(v[at+1:])
	if at < 0 || err != nil {
		t.Fatalf("%s is not user:password@host:port", EnvLiveHost)
	}
	p, _ := strconv.Atoi(port)
	return Conn{Host: host, Port: p, User: user, Password: password, TLSMode: models.DBTLSDisabled}
}

// liveAdmin runs statements as the administrator.
func liveAdmin(t *testing.T, c Conn) *sql.DB {
	t.Helper()
	db, err := c.open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// liveTenant opens one connection as a database's account.
func liveTenant(t *testing.T, c Conn, user, password, dbName string) (*sql.Conn, error) {
	t.Helper()
	cfg := mysql.NewConfig()
	cfg.Net, cfg.Addr = "tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	cfg.User, cfg.Passwd, cfg.DBName = user, password, dbName
	cfg.Timeout, cfg.ReadTimeout = 5*time.Second, 20*time.Second
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	t.Cleanup(func() { db.Close() })
	return db.Conn(context.Background())
}

// liveNames returns a database and an account of that name, dropped at the end.
func liveNames(t *testing.T, c Conn, suffix string) (dbName, user string) {
	t.Helper()
	dbName, user = "qzlive_"+suffix, "qzlive_"+suffix
	drop := func() { _ = Deprovision(context.Background(), c, dbName, user, "%") }
	drop()
	t.Cleanup(drop)
	return dbName, user
}

// An account reaches its own database and no other, whatever the other's name:
// "_" in a grant is a wildcard unless it is escaped.
func TestLiveAccountIsHeldToItsDatabase(t *testing.T) {
	c := liveConn(t)
	admin := liveAdmin(t, c)
	dbName, user := liveNames(t, c, "a_b")
	const password = "LivePassword0001"
	// The name the unescaped grant would also have covered.
	for _, q := range []string{"DROP DATABASE IF EXISTS `qzlive_aXb`", "CREATE DATABASE `qzlive_aXb`", "CREATE TABLE `qzlive_aXb`.t (i INT)"} {
		if _, err := admin.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { admin.Exec("DROP DATABASE IF EXISTS `qzlive_aXb`") })
	if err := Provision(context.Background(), c, dbName, user, "%", password); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	conn, err := liveTenant(t, c, user, password, dbName)
	if err != nil {
		t.Fatalf("the account cannot open its own database: %v", err)
	}
	if _, err := conn.ExecContext(context.Background(), "CREATE TABLE t (i INT)"); err != nil {
		t.Fatalf("the account cannot write to its own database: %v", err)
	}
	if _, err := conn.ExecContext(context.Background(), "SELECT * FROM `qzlive_aXb`.t"); err == nil {
		t.Fatal("the account read a table of a database whose name differs from its own by one character")
	}
}

// One more connection than the account may have is refused.
func TestLiveConnectionLimit(t *testing.T) {
	c := liveConn(t)
	dbName, user := liveNames(t, c, "conn")
	const password = "LivePassword0002"
	if err := Provision(context.Background(), c, dbName, user, "%", password); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	for i := 0; i < models.MaxDatabaseConnections; i++ {
		if _, err := liveTenant(t, c, user, password, dbName); err != nil {
			t.Fatalf("connection %d: %v", i+1, err)
		}
	}
	if _, err := liveTenant(t, c, user, password, dbName); err == nil {
		t.Fatalf("connection %d was accepted", models.MaxDatabaseConnections+1)
	}
}

// A rotation ends the connections opened with the old password, one in the
// middle of a statement included.
func TestLiveRotationClosesSessions(t *testing.T) {
	c := liveConn(t)
	dbName, user := liveNames(t, c, "rot")
	const old, next = "LivePassword0003", "LivePassword0004"
	if err := Provision(context.Background(), c, dbName, user, "%", old); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	idle, err := liveTenant(t, c, user, old, dbName)
	if err != nil {
		t.Fatal(err)
	}
	busy, err := liveTenant(t, c, user, old, dbName)
	if err != nil {
		t.Fatal(err)
	}
	slept := make(chan error, 1)
	go func() {
		_, err := busy.ExecContext(context.Background(), "SELECT SLEEP(15)")
		if err == nil {
			err = busy.PingContext(context.Background())
		}
		slept <- err
	}()
	time.Sleep(500 * time.Millisecond)
	if err := RotatePassword(context.Background(), c, user, "%", next); err != nil {
		t.Fatalf("RotatePassword: %v", err)
	}
	if err := idle.PingContext(context.Background()); err == nil {
		t.Error("an idle connection opened with the old password still answers")
	}
	select {
	case err := <-slept:
		if err == nil {
			t.Error("a connection busy during the rotation still answers")
		}
	case <-time.After(10 * time.Second):
		t.Error("a connection busy during the rotation was not interrupted")
	}
	if _, err := liveTenant(t, c, user, old, dbName); err == nil {
		t.Error("the old password still logs in")
	}
	if _, err := liveTenant(t, c, user, next, dbName); err != nil {
		t.Errorf("the new password does not log in: %v", err)
	}
}

// A login begun with the old password and finished after the rotation is not
// let in: the server reads the account once, when the login begins.
func TestLiveRotationEndsLoginsUnderWay(t *testing.T) {
	c := liveConn(t)
	dbName, user := liveNames(t, c, "half")
	const old, next = "LivePassword0005", "LivePassword0006"
	if err := Provision(context.Background(), c, dbName, user, "%", old); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	login := beginNativeLogin(t, c, user)
	if err := RotatePassword(context.Background(), c, user, "%", next); err != nil {
		t.Fatalf("RotatePassword: %v", err)
	}
	if err := login.finish(old); err == nil {
		t.Fatal("a login begun before the rotation got in with the old password after it")
	}
}

// A rotation by an administrator that cannot see the others' connections says
// that they may still be open.
func TestLiveRotationWithoutProcessPrivilege(t *testing.T) {
	c := liveConn(t)
	admin := liveAdmin(t, c)
	dbName, user := liveNames(t, c, "blind")
	const old, next = "LivePassword0007", "LivePassword0008"
	if err := Provision(context.Background(), c, dbName, user, "%", old); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	// What creating databases and accounts takes, and no more.
	for _, q := range []string{
		"DROP USER IF EXISTS 'qzlive_admin'@'%'",
		"CREATE USER 'qzlive_admin'@'%' IDENTIFIED BY 'LivePassword0009'",
		"GRANT ALL PRIVILEGES ON `qzlive\\_%`.* TO 'qzlive_admin'@'%' WITH GRANT OPTION",
		"GRANT CREATE USER, RELOAD ON *.* TO 'qzlive_admin'@'%'",
	} {
		if _, err := admin.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	t.Cleanup(func() { admin.Exec("DROP USER IF EXISTS 'qzlive_admin'@'%'") })
	blind := c
	blind.User, blind.Password = "qzlive_admin", "LivePassword0009"

	kept, err := liveTenant(t, c, user, old, dbName)
	if err != nil {
		t.Fatal(err)
	}
	err = RotatePassword(context.Background(), blind, user, "%", next)
	stillOpen := kept.PingContext(context.Background()) == nil
	switch {
	case err != nil && !errors.Is(err, ErrSessionsOpen):
		t.Fatalf("RotatePassword: %v", err)
	case stillOpen && err == nil:
		t.Fatal("the connection opened with the old password is still open, and the rotation said nothing of it")
	}
	t.Logf("still open: %v, rotation said: %v", stillOpen, err)
}

// nativeLogin is a login stopped where the server waits for the proof of the
// password, after it has read the account.
type nativeLogin struct {
	t        *testing.T
	conn     net.Conn
	r        *bufio.Reader
	seq      byte
	scramble []byte
}

func (l *nativeLogin) read() []byte {
	l.t.Helper()
	head := make([]byte, 4)
	if _, err := io.ReadFull(l.r, head); err != nil {
		l.t.Fatalf("read a packet: %v", err)
	}
	body := make([]byte, int(head[0])|int(head[1])<<8|int(head[2])<<16)
	if _, err := io.ReadFull(l.r, body); err != nil {
		l.t.Fatalf("read a packet: %v", err)
	}
	l.seq = head[3] + 1
	return body
}

func (l *nativeLogin) write(body []byte) error {
	head := []byte{byte(len(body)), byte(len(body) >> 8), byte(len(body) >> 16), l.seq}
	l.seq++
	_, err := l.conn.Write(append(head, body...))
	return err
}

// beginNativeLogin names the account and a method the account does not use, so
// that the server asks for mysql_native_password and waits.
func beginNativeLogin(t *testing.T, c Conn, user string) *nativeLogin {
	t.Helper()
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.Port)), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	l := &nativeLogin{t: t, conn: conn, r: bufio.NewReader(conn)}
	l.read() // the greeting
	const protocol41, secureConnection, pluginAuth, longPassword = 0x200, 0x8000, 0x80000, 0x1
	caps := uint32(protocol41 | secureConnection | pluginAuth | longPassword)
	p := []byte{byte(caps), byte(caps >> 8), byte(caps >> 16), byte(caps >> 24), 0, 0, 0, 1, 45}
	p = append(p, make([]byte, 23)...)
	p = append(p, user...)
	p = append(p, 0, 0) // end of the name, no proof yet
	p = append(p, "mysql_clear_password\x00"...)
	if err := l.write(p); err != nil {
		t.Fatal(err)
	}
	asked := l.read()
	if len(asked) == 0 || asked[0] != 0xfe {
		t.Skipf("the server did not ask for another method (first byte %#x): %q", asked[:min(len(asked), 1)], asked)
	}
	name, rest, _ := strings.Cut(string(asked[1:]), "\x00")
	if name != "mysql_native_password" {
		t.Skipf("the account logs in by %s, which this test does not speak", name)
	}
	l.scramble = []byte(strings.TrimRight(rest, "\x00"))
	return l
}

// finish sends the proof of password and runs a statement.
func (l *nativeLogin) finish(password string) error {
	h1 := sha1.Sum([]byte(password))
	h2 := sha1.Sum(h1[:])
	h3 := sha1.Sum(append(append([]byte{}, l.scramble...), h2[:]...))
	proof := make([]byte, len(h1))
	for i := range proof {
		proof[i] = h1[i] ^ h3[i]
	}
	if err := l.write(proof); err != nil {
		return err
	}
	head := make([]byte, 4)
	if _, err := io.ReadFull(l.r, head); err != nil {
		return fmt.Errorf("the server closed the connection: %w", err)
	}
	body := make([]byte, int(head[0])|int(head[1])<<8|int(head[2])<<16)
	if _, err := io.ReadFull(l.r, body); err != nil {
		return err
	}
	if len(body) == 0 || body[0] != 0x00 {
		return fmt.Errorf("the server refused the login: %q", body)
	}
	l.seq = 0
	if err := l.write(append([]byte{0x03}, "SELECT 1"...)); err != nil {
		return err
	}
	if _, err := io.ReadFull(l.r, head); err != nil {
		return fmt.Errorf("logged in, then closed: %w", err)
	}
	return nil
}
