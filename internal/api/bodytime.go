package api

import (
	"errors"
	"io"
	"net/http"
	"time"
)

const (
	// bodyTimeout is how long a request has to arrive whole: two megabytes at
	// most, which the slowest line sends in less. Past it the connection is cut.
	bodyTimeout = 2 * time.Minute
	// bodyStall is how long a file being sent may stop for: how long it takes
	// altogether is up to its size.
	bodyStall = 2 * time.Minute
	// IdleTimeout is how long a connection stays open between two requests.
	IdleTimeout = 2 * time.Minute
)

// ReceiveInTime bounds the time next's requests take to arrive. The server's own
// ReadTimeout would not do: it runs on once the body is there, and ends a console,
// a download or a slow answer with it.
func ReceiveInTime(next http.Handler) http.Handler {
	return receiveWithin(next, bodyTimeout, bodyStall)
}

func receiveWithin(next http.Handler, whole, stall time.Duration) http.Handler {
	files := http.NewServeMux()
	for pattern := range streamedBodies {
		files.Handle(pattern, http.NotFoundHandler())
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil || r.Body == http.NoBody {
			next.ServeHTTP(w, r)
			return
		}
		b, limit := &timedBody{ReadCloser: r.Body, conn: http.NewResponseController(w)}, whole
		if _, pattern := files.Handler(r); pattern != "" {
			b.stall, limit = stall, stall
		}
		_ = b.conn.SetReadDeadline(time.Now().Add(limit))
		r = r.WithContext(r.Context())
		r.Body = b
		next.ServeHTTP(w, r)
	})
}

// timedBody is a request's body read under a deadline, which ends with it.
type timedBody struct {
	io.ReadCloser
	conn  *http.ResponseController
	stall time.Duration // moves the deadline on at each read, when set
}

func (b *timedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	switch {
	case errors.Is(err, io.EOF):
		// The server watches the connection from here on, to tell a handler that
		// its client left: the deadline would look like that. After any other
		// error it stays, for the server not to wait for the rest either.
		_ = b.conn.SetReadDeadline(time.Time{})
	case err == nil && b.stall > 0:
		_ = b.conn.SetReadDeadline(time.Now().Add(b.stall))
	}
	return n, err
}
