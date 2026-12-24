package api

import (
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/console"
	"github.com/lolozini/quetzal/internal/models"
)

// How much of the panel, and of a server's data manager, one account may have
// at work at once. Each of these holds a stream through the cluster's API for as
// long as it lasts, hours for a big download, in a process every tenant shares.
// They are counted per panel process, and well above what the panel or a script
// that waits for its answers uses.
const (
	// maxFileRequests bounds one account's file requests under way: listings,
	// downloads, uploads, and those waiting for the data manager to start.
	maxFileRequests = 32
	// maxFileJobs bounds the copies, archives and extractions under way on one
	// server, which take a core of its node each, and maxFileJobsEach those of
	// one account among them, so that nobody has them all.
	maxFileJobs     = 6
	maxFileJobsEach = 3
	// writeBufferTotal bounds the memory of the small writes that are held to
	// be tried again (see maxRetriableWrite). One that finds no room is sent
	// on as it comes, with a single try. writeBufferEach is one account's
	// part of it.
	writeBufferTotal = 64 << 20
	writeBufferEach  = 2 * maxRetriableWrite
	// maxConsoles bounds the consoles one account has open. Each looks for its
	// server's container until there is one.
	maxConsoles = 20
)

// inFlight counts what is under way for each key. The zero value is ready.
type inFlight[K comparable] struct {
	mu   sync.Mutex
	held map[K]int64
}

// take adds n to key's count unless that exceeds limit.
func (f *inFlight[K]) take(key K, n, limit int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.held[key]+n > limit {
		return false
	}
	if f.held == nil {
		f.held = map[K]int64{}
	}
	f.held[key] += n
	return true
}

func (f *inFlight[K]) give(key K, n int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.held[key] -= n; f.held[key] <= 0 {
		delete(f.held, key)
	}
}

// serverJobs names a server's jobs: one account's, or everybody's (user 0).
type serverJobs struct{ server, user uint }

// workLimits is what is under way in this process.
type workLimits struct {
	files       inFlight[uint] // by account
	jobs        inFlight[serverJobs]
	writeBuffer inFlight[uint] // by account, and 0 for everybody's
	consoles    inFlight[uint] // by account
}

// fileAuth is auth for the routes that work on a server's files.
func (s *Server) fileAuth(next http.HandlerFunc) http.Handler {
	return s.auth(func(w http.ResponseWriter, r *http.Request) {
		id := userFrom(r.Context()).ID
		if !s.work.files.take(id, 1, maxFileRequests) {
			writeErr(w, http.StatusTooManyRequests, apierr.Newf("file_request_limit_reached", apierr.Params{"max": maxFileRequests},
				"you already have %d file operations under way; wait for one to end", maxFileRequests))
			return
		}
		defer s.work.files.give(id, 1)
		next(w, r)
	})
}

// fileJob counts a job of r's on srv, or answers 429. Call done when it ends.
func (s *Server) fileJob(w http.ResponseWriter, r *http.Request, srv *models.Server) (done func(), ok bool) {
	each, all := serverJobs{srv.ID, userFrom(r.Context()).ID}, serverJobs{server: srv.ID}
	if s.work.jobs.take(each, 1, maxFileJobsEach) {
		if s.work.jobs.take(all, 1, maxFileJobs) {
			return func() {
				s.work.jobs.give(all, 1)
				s.work.jobs.give(each, 1)
			}, true
		}
		s.work.jobs.give(each, 1)
	}
	writeErr(w, http.StatusTooManyRequests, apierr.Newf("file_job_limit_reached", apierr.Params{"max": maxFileJobsEach, "total": maxFileJobs},
		"too many copies, archives or extractions under way on this server: at most %d for an account and %d in all; wait for one to end", maxFileJobsEach, maxFileJobs))
	return nil, false
}

// holdWrite reserves n bytes of memory for a write of r's, if there is room.
// Call done when they are let go of.
func (s *Server) holdWrite(r *http.Request, n int64) (done func(), ok bool) {
	id, b := userFrom(r.Context()).ID, &s.work.writeBuffer
	if n > maxRetriableWrite || !b.take(id, n, writeBufferEach) {
		return nil, false
	}
	if !b.take(0, n, writeBufferTotal) {
		b.give(id, n)
		return nil, false
	}
	return func() {
		b.give(0, n)
		b.give(id, n)
	}, true
}

// refuseConsole tells the page behind conn that its account has too many
// consoles open. A browser shows its page nothing of a refused upgrade, so this
// is said on the socket, which then closes with 1013 ("try again later").
func refuseConsole(conn *websocket.Conn) {
	e := apierr.Newf("console_limit_reached", apierr.Params{"max": maxConsoles},
		"you already have %d consoles open; close some, then reload this page", maxConsoles)
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_ = conn.WriteJSON(console.Message{Type: "error", Data: e.Message, Code: e.Code, Params: e.Params})
	_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, e.Code))
}

// downloadOnly refuses HEAD, which GET routes take too: answering it would read
// the whole file, or build the whole archive, for nobody.
func downloadOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Allow", http.MethodGet)
			writeError(w, http.StatusMethodNotAllowed, "a file is downloaded with GET; list its directory for its size")
			return
		}
		next(w, r)
	}
}
