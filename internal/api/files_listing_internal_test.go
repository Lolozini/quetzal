package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// helperListing prints n records the way the file helper does, names with
// tabs and characters JSON escapes included.
func helperListing(n int) string {
	var b strings.Builder
	for i := range n {
		kind := "f"
		if i%7 == 0 {
			kind = "d"
		}
		fmt.Fprintf(&b, "%s\t%d\t%d\t%s <&> \"%d\"\tx\x00", kind, i*3, 1727800000+i, strings.Repeat("n", i%300), i)
	}
	return b.String()
}

// The listing goes out as the helper prints it, byte for byte what writeJSON
// made of the whole listing, while the writer only ever holds a bounded part
// of it.
func TestListingWriterStreamsWhatWriteJSONWrote(t *testing.T) {
	out := helperListing(5000) + "f\t1\t2\ttail without its NUL"
	want := httptest.NewRecorder()
	writeJSON(want, http.StatusOK, parseListing(out))

	rec := httptest.NewRecorder()
	_, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	lw := newListingWriter(rec, cancel)
	for chunk := 1; len(out) > 0; chunk = chunk*3%4093 + 1 {
		n := min(chunk, len(out))
		if _, err := lw.Write([]byte(out[:n])); err != nil {
			t.Fatal(err)
		}
		out = out[n:]
		if lw.held.Len() >= listingCommitBytes || len(lw.partial) > maxListingRecord {
			t.Fatalf("the writer holds %d bytes of JSON and %d of a record", lw.held.Len(), len(lw.partial))
		}
	}
	if rec.Body.Len() == 0 {
		t.Fatal("nothing reached the client before the exec ended: the listing was held whole")
	}
	if _, err := lw.finish(nil); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Errorf("status %d, Content-Type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if got := rec.Body.String(); got != want.Body.String() {
		t.Errorf("the streamed listing (%d bytes) differs from writeJSON's (%d bytes)", len(got), want.Body.Len())
	}
	if _, err := lw.Write([]byte("f\t1\t2\tlate\x00")); err == nil {
		t.Error("a write after finish was taken")
	}
}

// An empty directory is still "[]".
func TestListingWriterEmpty(t *testing.T) {
	rec := httptest.NewRecorder()
	_, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	if _, err := newListingWriter(rec, cancel).finish(nil); err != nil {
		t.Fatal(err)
	}
	if rec.Body.String() != "[]\n" {
		t.Errorf("body = %q, want %q", rec.Body.String(), "[]\n")
	}
}

// A listing that fits in what is held back still answers a failure with an
// error status, as the listing built whole did.
func TestListingWriterHoldsASmallListingUntilTheExecSucceeds(t *testing.T) {
	rec := httptest.NewRecorder()
	_, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	lw := newListingWriter(rec, cancel)
	if _, err := lw.Write([]byte(helperListing(10))); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("exec failed")
	sent, err := lw.finish(boom)
	if err != boom {
		t.Fatalf("finish = %v, want the exec's error", err)
	}
	if sent != 0 || rec.Body.Len() != 0 {
		t.Fatalf("%d bytes reached the client before the listing was known to be whole", rec.Body.Len())
	}
}

// A record longer than any file name is refused before it is held whole, the
// exec is stopped, and the exec reporting success afterwards does not turn
// what came before into a listing.
func TestListingWriterRefusesAnEndlessRecord(t *testing.T) {
	rec := httptest.NewRecorder()
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	lw := newListingWriter(rec, cancel)
	if _, err := lw.Write([]byte(helperListing(3))); err != nil {
		t.Fatal(err)
	}
	chunk := []byte(strings.Repeat("x", 1024))
	var err error
	for i := 0; i < 8 && err == nil; i++ {
		_, err = lw.Write(chunk)
	}
	if !errors.Is(err, errListingRecordTooLong) {
		t.Fatalf("write = %v, want errListingRecordTooLong", err)
	}
	if len(lw.partial) > maxListingRecord {
		t.Errorf("held %d bytes of one record", len(lw.partial))
	}
	if !errors.Is(context.Cause(ctx), errListingRecordTooLong) {
		t.Errorf("the exec was not stopped: cause %v", context.Cause(ctx))
	}
	if _, err := lw.finish(nil); !errors.Is(err, errListingRecordTooLong) {
		t.Errorf("finish = %v after the exec reported success, want errListingRecordTooLong", err)
	}
}
