// Package webui embeds the built React single-page app and serves it. The UI is
// compiled into the apiserver binary so Quetzal ships as a single artifact.
//
// `web/dist` is produced by `npm run build`. A committed `dist/.gitkeep` keeps
// `go build` working even when the UI hasn't been built (the handler then serves
// a small placeholder instead of the SPA).
package webui

import (
	"bytes"
	"compress/gzip"
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var distFS embed.FS

const placeholder = `<!doctype html><html><head><meta charset="utf-8"><title>Quetzal</title></head>
<body style="font-family:system-ui;background:#141416;color:#eee9e1;padding:40px">
<h1>Quetzal</h1><p>The API is running, but the web UI was not built into this binary.</p>
<p>Run <code>npm --prefix web run build</code> and rebuild, or use the Vite dev server.</p>
</body></html>`

// Handler serves the embedded SPA, falling back to index.html for client-side
// routes. When the UI is absent it serves a placeholder page.
func Handler() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		return placeholderHandler()
	}
	return handlerFor(sub)
}

// The panel's script is half a megabyte: it went out uncompressed, and fetched
// again on every visit. Vite names the files under assets/ by their content,
// so a name never serves other bytes and they are cached for good; index.html,
// which names them, is checked again every time, so a new release is seen at
// once. The text files are compressed once, at start: they hold nothing
// secret, so compressing them gives nothing away.
const (
	immutable       = "public, max-age=31536000, immutable"
	revalidate      = "no-cache"
	compressAtLeast = 1024
)

var compressible = map[string]bool{".js": true, ".css": true, ".html": true, ".svg": true, ".json": true, ".txt": true, ".map": true}

func handlerFor(sub fs.FS) http.Handler {
	index, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		return placeholderHandler() // not built (only .gitkeep present)
	}
	gzipped := map[string][]byte{}
	_ = fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !compressible[path.Ext(p)] {
			return nil
		}
		raw, err := fs.ReadFile(sub, p)
		if err != nil || len(raw) < compressAtLeast {
			return nil
		}
		var b bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
		_, _ = zw.Write(raw)
		if zw.Close() == nil && b.Len() < len(raw) {
			gzipped[p] = b.Bytes()
		}
		return nil
	})
	fileServer := http.FileServer(http.FS(sub))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" || p == "index.html" {
			serveIndex(w, r, index, gzipped["index.html"])
			return
		}
		if _, err := fs.Stat(sub, p); err != nil {
			// Unknown path: let the SPA router handle it.
			serveIndex(w, r, index, gzipped["index.html"])
			return
		}
		if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", immutable)
		} else {
			w.Header().Set("Cache-Control", revalidate)
		}
		if z, ok := gzipped[p]; ok {
			w.Header().Add("Vary", "Accept-Encoding")
			if acceptsGzip(r) {
				w.Header().Set("Content-Encoding", "gzip")
				w.Header().Set("Content-Type", contentType(p))
				_, _ = w.Write(z)
				return
			}
		}
		fileServer.ServeHTTP(w, r)
	})
}

func serveIndex(w http.ResponseWriter, r *http.Request, index, gz []byte) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", revalidate)
	if gz != nil {
		w.Header().Add("Vary", "Accept-Encoding")
		if acceptsGzip(r) {
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(gz)
			return
		}
	}
	_, _ = w.Write(index)
}

// acceptsGzip reports whether the client takes gzip (and has not refused it
// with q=0).
func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(name), "gzip") {
			q := strings.ReplaceAll(strings.TrimSpace(params), " ", "")
			return q != "q=0" && q != "q=0.0" && q != "q=0.00" && q != "q=0.000"
		}
	}
	return false
}

func contentType(p string) string {
	switch path.Ext(p) {
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".html":
		return "text/html; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".json", ".map":
		return "application/json"
	}
	return "text/plain; charset=utf-8"
}

func placeholderHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(placeholder))
	})
}
