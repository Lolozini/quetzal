package webui

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

// D15: the panel's half megabyte of script went out uncompressed and was
// fetched again on every visit. Assets named by their content are cached for
// good and compressed for whoever takes gzip; index.html is checked again
// every time, so a release is seen at once.
func TestTheUIIsCompressedAndCached(t *testing.T) {
	script := strings.Repeat("console.log('quetzal');\n", 400)
	h := handlerFor(fstest.MapFS{
		"index.html":           {Data: []byte("<!doctype html>" + strings.Repeat("<!-- x -->", 200))},
		"assets/index-ab12.js": {Data: []byte(script)},
		"assets/tiny-cd34.css": {Data: []byte("a{}")},
		"favicon.svg":          {Data: []byte("<svg/>")},
	})
	get := func(path, enc string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if enc != "" {
			req.Header.Set("Accept-Encoding", enc)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}

	w := get("/assets/index-ab12.js", "gzip, deflate, br")
	if w.Header().Get("Content-Encoding") != "gzip" || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("a script asset: encoding %q, cache %q; want gzip and immutable", w.Header().Get("Content-Encoding"), w.Header().Get("Cache-Control"))
	}
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") || w.Header().Get("Vary") != "Accept-Encoding" {
		t.Errorf("a script asset: type %q, vary %q", w.Header().Get("Content-Type"), w.Header().Get("Vary"))
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(zr); !bytes.Equal(b, []byte(script)) {
		t.Error("the compressed script is not the script")
	}

	if w := get("/assets/index-ab12.js", ""); w.Header().Get("Content-Encoding") != "" || w.Body.String() != script {
		t.Errorf("a client that takes no gzip got encoding %q", w.Header().Get("Content-Encoding"))
	}
	if w := get("/assets/index-ab12.js", "gzip;q=0"); w.Header().Get("Content-Encoding") != "" {
		t.Error("a client that refused gzip got it")
	}
	if w := get("/assets/tiny-cd34.css", "gzip"); w.Header().Get("Content-Encoding") != "" || w.Body.String() != "a{}" {
		t.Errorf("a tiny file was compressed (%q)", w.Header().Get("Content-Encoding"))
	}
	for _, path := range []string{"/", "/servers/12"} {
		w := get(path, "gzip")
		if w.Header().Get("Cache-Control") != "no-cache" || w.Header().Get("Content-Encoding") != "gzip" {
			t.Errorf("%s: cache %q, encoding %q; want no-cache and gzip", path, w.Header().Get("Cache-Control"), w.Header().Get("Content-Encoding"))
		}
	}
	if w := get("/favicon.svg", "gzip"); w.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("a file outside assets/ is cached as %q, want no-cache", w.Header().Get("Cache-Control"))
	}
}
