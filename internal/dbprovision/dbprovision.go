// Package dbprovision creates and removes databases and scoped users on a
// MySQL/MariaDB server, for the per-server "databases" feature. MySQL can't
// parameterize identifiers, so every name is validated against a strict
// allow-list and the credentials it generates use a safe character set — there
// is no path for caller- or user-supplied text to reach a statement unescaped.
package dbprovision

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/lolozini/quetzal/internal/models"
	"github.com/lolozini/quetzal/internal/safefetch"
)

// Conn describes an admin connection to a database server.
type Conn struct {
	Host     string
	Port     int
	User     string
	Password string
	// TLSMode is one of the models.DBTLS* modes. The zero value requires TLS
	// and verifies the server's certificate: this connection logs in as the
	// server's administrator and sends every password it sets, so it never
	// falls back to plaintext unless told to.
	TLSMode string
	// TLSCA is PEM CA certificates that replace the system roots in verify mode.
	TLSCA string
	// PublicOnly refuses to connect to a private address or to the cluster's
	// own: the host's address was not approved by a superadmin.
	PublicOnly bool
}

// HostConn returns the admin connection to a registered host. An external host
// is reached over whatever network lies between it and the panel, and gets the
// TLS mode its administrator chose. A managed host is Quetzal's own MariaDB,
// reached in-cluster through its Service, and is administered as before,
// without TLS.
func HostConn(h *models.DatabaseHost, password string) Conn {
	host, port := h.AdminAddr()
	c := Conn{Host: host, Port: port, User: h.AdminUser, Password: password, TLSMode: h.TLSMode, TLSCA: h.TLSCA}
	if h.Kind == models.DBHostManaged {
		c.TLSMode, c.TLSCA = models.DBTLSDisabled, ""
	}
	c.PublicOnly = h.Kind != models.DBHostManaged && !h.AddressTrusted
	return c
}

var (
	// ErrInvalidName rejects a database or user name that isn't a plain
	// identifier (defense in depth: generated names always pass).
	ErrInvalidName = errors.New("dbprovision: invalid identifier")
	// ErrInvalidRemote rejects an unexpected allowed-from host pattern.
	ErrInvalidRemote = errors.New("dbprovision: invalid remote host pattern")
	// ErrInvalidPassword rejects a password outside the safe set.
	ErrInvalidPassword = errors.New("dbprovision: invalid password")
	// ErrAddressNotApproved refuses to connect to an address that is not
	// public and that no superadmin approved (Conn.PublicOnly).
	ErrAddressNotApproved = errors.New("this address is private or in the cluster: a superadmin must approve it first")
	// ErrInvalidTLSMode rejects a TLS mode that isn't one of models.DBTLS*.
	ErrInvalidTLSMode = errors.New(`dbprovision: tlsMode must be "verify", "skip-verify" or "disabled"`)
	// ErrInvalidTLSCA rejects a CA bundle holding no PEM certificate.
	ErrInvalidTLSCA = errors.New("dbprovision: tlsCA holds no PEM certificate")
)

const identAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// validIdent allows only [A-Za-z0-9_], 1..64 chars: safe to backtick-quote.
func validIdent(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// validRemote allows the MySQL user "host" part: letters, digits and % . _ - :
// (covers "%", "10.0.%", "host.internal"). No quotes can appear.
func validRemote(s string) bool {
	if s == "" || len(s) > 255 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '%' || c == '.' || c == '_' || c == '-' || c == ':') {
			return false
		}
	}
	return true
}

// validPassword allows only [A-Za-z0-9] (8..128): safe inside '...'. Generated
// passwords use this set, so no escaping is ever required.
func validPassword(s string) bool {
	if len(s) < 8 || len(s) > 128 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func randString(n int) string {
	b := make([]byte, n)
	max := big.NewInt(int64(len(identAlphabet)))
	for i := range b {
		k, _ := rand.Int(rand.Reader, max)
		b[i] = identAlphabet[k.Int64()]
	}
	return string(b)
}

// GenerateName returns "<prefix><serverID>_<rand>" trimmed to a valid identifier
// (e.g. "s12_a8f3kd9q"). prefix should be a single safe letter.
func GenerateName(prefix string, serverID uint) string {
	return fmt.Sprintf("%s%d_%s", prefix, serverID, randString(8))
}

// GeneratePassword returns a 24-char alphanumeric password.
func GeneratePassword() string { return randString(24) }

// CheckTLS reports whether mode and ca are a TLS setting a Conn accepts.
func CheckTLS(mode, ca string) error {
	switch mode {
	case "", models.DBTLSVerify, models.DBTLSSkipVerify, models.DBTLSDisabled:
	default:
		return ErrInvalidTLSMode
	}
	if ca != "" && !x509.NewCertPool().AppendCertsFromPEM([]byte(ca)) {
		return ErrInvalidTLSCA
	}
	return nil
}

// tlsConfig returns the TLS the connection requires, nil for none. Whatever
// the mode, the driver's fallback to plaintext stays off: a server that offers
// no TLS, or a greeting stripped of the offer on the way, ends the connection
// before the login is sent.
func (c Conn) tlsConfig() (*tls.Config, error) {
	if err := CheckTLS(c.TLSMode, c.TLSCA); err != nil {
		return nil, err
	}
	switch c.TLSMode {
	case models.DBTLSDisabled:
		return nil, nil
	case models.DBTLSSkipVerify:
		return &tls.Config{InsecureSkipVerify: true}, nil
	}
	t := &tls.Config{ServerName: c.Host}
	if c.TLSCA != "" {
		t.RootCAs = x509.NewCertPool()
		t.RootCAs.AppendCertsFromPEM([]byte(c.TLSCA))
	}
	return t, nil
}

func (c Conn) config(dbName string) (*mysql.Config, error) {
	cfg := mysql.NewConfig()
	cfg.User = c.User
	cfg.Passwd = c.Password
	cfg.Net = "tcp"
	cfg.Addr = net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	cfg.DBName = dbName
	cfg.AllowNativePasswords = true
	cfg.Timeout = 10 * time.Second
	cfg.ReadTimeout = 10 * time.Second
	cfg.WriteTimeout = 10 * time.Second
	if c.PublicOnly {
		cfg.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := safefetch.SafeDialer().DialContext(ctx, network, addr)
			if errors.Is(err, safefetch.ErrBlocked) {
				return nil, ErrAddressNotApproved
			}
			return conn, err
		}
	}
	t, err := c.tlsConfig()
	if err != nil {
		return nil, err
	}
	cfg.TLS = t
	cfg.AllowFallbackToPlaintext = false
	return cfg, nil
}

func (c Conn) open() (*sql.DB, error) {
	cfg, err := c.config("")
	if err != nil {
		return nil, err
	}
	// A connector keeps cfg.TLS, which a DSN string cannot carry.
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(2)
	db.SetConnMaxLifetime(30 * time.Second)
	return db, nil
}

// Ping verifies the admin connection works (used by the host "test" action).
func Ping(ctx context.Context, c Conn) error {
	db, err := c.open()
	if err != nil {
		return err
	}
	defer db.Close()
	return db.PingContext(ctx)
}

// Provision creates the database, the scoped user and grants. It is idempotent
// (IF NOT EXISTS), so a retried create doesn't fail.
func Provision(ctx context.Context, c Conn, dbName, user, remote, password string) error {
	if !validIdent(dbName) || !validIdent(user) {
		return ErrInvalidName
	}
	if !validRemote(remote) {
		return ErrInvalidRemote
	}
	if !validPassword(password) {
		return ErrInvalidPassword
	}
	db, err := c.open()
	if err != nil {
		return err
	}
	defer db.Close()
	stmts := []string{
		fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci", dbName),
		fmt.Sprintf("CREATE USER IF NOT EXISTS `%s`@'%s' %s", user, remote, accountOptions(password)),
		fmt.Sprintf("GRANT ALL PRIVILEGES ON `%s`.* TO `%s`@'%s'", grantName(ctx, db, dbName), user, remote),
		"FLUSH PRIVILEGES",
	}
	for _, q := range stmts {
		if _, err := db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// grantName is a database's name as a grant on it says it. In a grant, "_"
// stands for any character, and every name has one: it is escaped. A MySQL
// with partial_revokes on reads names as they are written, and the escape
// there would name a database that does not exist.
func grantName(ctx context.Context, db *sql.DB, dbName string) string {
	var literal bool
	// MariaDB and MySQL before 8.0.16 do not know the variable.
	if err := db.QueryRowContext(ctx, "SELECT @@partial_revokes").Scan(&literal); err == nil && literal {
		return dbName
	}
	return strings.ReplaceAll(dbName, "_", `\_`)
}

// Deprovision drops the user and the database (best-effort: it tries both even
// if one fails, returning the first error).
func Deprovision(ctx context.Context, c Conn, dbName, user, remote string) error {
	if !validIdent(dbName) || !validIdent(user) {
		return ErrInvalidName
	}
	if !validRemote(remote) {
		return ErrInvalidRemote
	}
	db, err := c.open()
	if err != nil {
		return err
	}
	defer db.Close()
	var firstErr error
	for i, q := range []string{
		fmt.Sprintf("DROP USER IF EXISTS `%s`@'%s'", user, remote),
		fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", dbName),
		"FLUSH PRIVILEGES",
	} {
		if _, err := db.ExecContext(ctx, q); err != nil && firstErr == nil {
			firstErr = err
		}
		if i == 0 {
			// A connection still open could hold a table, and the drop with it.
			_ = endSessions(ctx, db, user)
		}
	}
	return firstErr
}

// accountOptions is what CREATE USER and ALTER USER say of a server's account.
// A rotation says it whole, so an account made before a limit gets it then.
func accountOptions(password string) string {
	return fmt.Sprintf("IDENTIFIED BY '%s' WITH MAX_USER_CONNECTIONS %d", password, models.MaxDatabaseConnections)
}

// ErrSessionsOpen means the password was changed, and that connections opened
// with the old one may still be there.
var ErrSessionsOpen = errors.New("the password was changed, but the connections already open could not be closed")

// seesEveryConnection counts the PROCESS privilege among those the account
// connected holds itself; one that has it through a role reads as without.
const seesEveryConnection = "SELECT COUNT(*) FROM information_schema.USER_PRIVILEGES WHERE PRIVILEGE_TYPE = 'PROCESS'" +
	" AND GRANTEE = CONCAT('''', REPLACE(CURRENT_USER(), '@', '''@'''), '''')"

// endSessions closes the connections an account has open, and the logins that
// may be its own: the server checks a password at login only, against what the
// account was when the login began. It fails when it cannot tell whether there
// are any.
func endSessions(ctx context.Context, db *sql.DB, user string) error {
	// MariaDB lists a login under way by the account it names. MySQL lists it
	// as below until it is through, and has read the old password by then: those
	// are closed whoever they are, and a client that was logging in tries again.
	rows, err := db.QueryContext(ctx, fmt.Sprintf(
		"SELECT ID FROM information_schema.PROCESSLIST WHERE USER = '%s' OR USER = 'unauthenticated user'", user))
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []uint64
	for rows.Next() {
		var id uint64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(ids) == 0 {
		// An account without PROCESS is shown its own connections and no error:
		// an empty list then says nothing of what the others have open.
		var sees int
		if err := db.QueryRowContext(ctx, seesEveryConnection).Scan(&sees); err != nil {
			return err
		}
		if sees == 0 {
			return errors.New("the administrator account is not shown the connections of the others (PROCESS privilege)")
		}
	}
	var firstErr error
	for _, id := range ids {
		_, err := db.ExecContext(ctx, fmt.Sprintf("KILL %d", id))
		var refused *mysql.MySQLError
		if errors.As(err, &refused) && refused.Number == 1094 { // it ended by itself
			continue
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// RotatePassword sets a new password for an existing user and closes the
// connections opened with the old one, or returns ErrSessionsOpen.
func RotatePassword(ctx context.Context, c Conn, user, remote, password string) error {
	if !validIdent(user) {
		return ErrInvalidName
	}
	if !validRemote(remote) {
		return ErrInvalidRemote
	}
	if !validPassword(password) {
		return ErrInvalidPassword
	}
	db, err := c.open()
	if err != nil {
		return err
	}
	defer db.Close()
	q := fmt.Sprintf("ALTER USER `%s`@'%s' %s", user, remote, accountOptions(password))
	if _, err := db.ExecContext(ctx, q); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, "FLUSH PRIVILEGES"); err != nil {
		return err
	}
	if err := endSessions(ctx, db, user); err != nil {
		return fmt.Errorf("%w: %v", ErrSessionsOpen, err)
	}
	return nil
}
