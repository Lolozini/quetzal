package api_test

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"testing"
)

// redocSum is the SHA-256 of redoc 2.5.4's bundles/redoc.standalone.js.
const redocSum = "dcaf76612bc4a3fbcc923a8966dee2f6146a5f32e5ce1b6f02dd60cbbf89500b"

// The API documentation runs the viewer the panel ships, as it was published.
func TestTheDocsViewerIsThePanelsOwn(t *testing.T) {
	ts, c := newTestServer(t)
	r, err := c.Get(ts.URL + "/api/docs")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if !strings.Contains(string(page), `<script src="docs/redoc.js">`) {
		t.Fatalf("the page does not load the panel's viewer: %s", page)
	}
	r, err = c.Get(ts.URL + "/api/docs/redoc.js")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	sum := sha256.Sum256(b)
	if r.StatusCode != http.StatusOK || hex.EncodeToString(sum[:]) != redocSum {
		t.Errorf("viewer = %d, SHA-256 %x", r.StatusCode, sum)
	}
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Errorf("viewer served as %q: a browser told not to guess would not run it", ct)
	}
}
