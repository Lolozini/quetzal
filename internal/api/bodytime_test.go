package api

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testLimit = 300 * time.Millisecond

// timedServer answers what became of a request's body, under testLimit.
func timedServer(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	ts := httptest.NewServer(receiveWithin(h, testLimit, testLimit))
	t.Cleanup(ts.Close)
	return strings.TrimPrefix(ts.URL, "http://")
}

func open(t *testing.T, addr, head string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(10 * testLimit))
	if _, err := io.WriteString(c, head+"\r\nHost: panel\r\nContent-Length: 10\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	return c
}

func readBody(w http.ResponseWriter, r *http.Request) {
	if _, err := io.ReadAll(r.Body); err != nil {
		w.WriteHeader(http.StatusBadRequest)
	}
}

// A request that stops arriving is given up, whether its handler waits for the
// rest or has answered without it.
func TestARequestHasSoLongToArrive(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"read":     readBody,
		"not read": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) },
	} {
		for _, head := range []string{"POST /api/login HTTP/1.1", "PUT /api/servers/1/files/content HTTP/1.1"} {
			t.Run(name+" "+head, func(t *testing.T) {
				c := open(t, timedServer(t, h), head)
				_, _ = io.WriteString(c, "12345")
				// The server hangs up: everything it has to say comes, then the end.
				said, err := io.ReadAll(c)
				if err != nil {
					t.Fatalf("still open after %v: %v", 10*testLimit, err)
				}
				if !strings.HasPrefix(string(said), "HTTP/1.1 400") {
					t.Errorf("answered %q, want 400", said)
				}
			})
		}
	}
}

// A file takes the time its size asks for, as long as it keeps coming; any other
// request is to be there in time.
func TestAFileMayArriveSlowly(t *testing.T) {
	for head, status := range map[string]int{
		"PUT /api/servers/1/uploads/2 HTTP/1.1": http.StatusOK,
		"POST /api/users HTTP/1.1":              http.StatusBadRequest,
	} {
		c := open(t, timedServer(t, readBody), head)
		go func() {
			for range 10 {
				time.Sleep(testLimit / 5)
				if _, err := io.WriteString(c, "x"); err != nil {
					return
				}
			}
		}()
		r, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			t.Fatal(err)
		}
		if r.StatusCode != status {
			t.Errorf("%s = %d, want %d", head, r.StatusCode, status)
		}
	}
}

// Once a request is there, its answer takes the time it takes.
func TestAnAnswerIsNotHurried(t *testing.T) {
	addr := timedServer(t, func(w http.ResponseWriter, r *http.Request) {
		readBody(w, r)
		select {
		case <-r.Context().Done():
			w.WriteHeader(http.StatusInternalServerError)
		case <-time.After(3 * testLimit):
			fmt.Fprint(w, "done")
		}
	})
	r, err := http.Post("http://"+addr+"/api/servers", "application/json", strings.NewReader(`{"name":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if r.StatusCode != http.StatusOK {
		t.Errorf("answered %d: the request was ended under its handler", r.StatusCode)
	}
}
