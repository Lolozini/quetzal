package api

import (
	_ "embed"
	"net/http"
)

//go:embed openapi.yaml
var openapiSpec []byte

// redocScript is bundles/redoc.standalone.js of the npm package redoc 2.5.4,
// as published: the page runs on the panel's origin, with its reader's session,
// so what it runs is what was reviewed. To update it, replace the files of
// redoc/ with another version's, and redocSum (docs_test.go) with its SHA-256.
//
//go:embed redoc/redoc.standalone.js
var redocScript []byte

// redocHTML renders the embedded OpenAPI spec with Redoc. The spec is the
// source of truth, usable with any OpenAPI tooling via /api/openapi.yaml.
const redocHTML = `<!DOCTYPE html>
<html>
  <head>
    <title>Quetzal API</title>
    <meta charset="utf-8"/>
    <meta name="viewport" content="width=device-width, initial-scale=1"/>
    <style>body { margin: 0; padding: 0; }</style>
  </head>
  <body>
    <redoc spec-url="openapi.yaml"></redoc>
    <script src="docs/redoc.js"></script>
  </body>
</html>`

// handleOpenAPISpec serves the machine-readable API contract.
func (s *Server) handleOpenAPISpec(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/yaml")
	_, _ = w.Write(openapiSpec)
}

// docsCSP relaxes the panel policy for this one page: Redoc styles itself at
// runtime and searches in a worker it makes. It runs no script but the panel's
// own, stays framing- and object-free, and grants nothing to the rest of the
// panel.
const docsCSP = "default-src 'self'; " +
	"script-src 'self'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; " +
	"font-src 'self' data:; " +
	"worker-src 'self' blob:; " +
	"connect-src 'self'; " +
	"frame-ancestors 'none'; " +
	"base-uri 'none'; " +
	"object-src 'none'"

// handleDocs serves human-readable API docs rendered from the spec.
func (s *Server) handleDocs(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", docsCSP)
	_, _ = w.Write([]byte(redocHTML))
}

// handleDocsScript serves the viewer. It changes with the panel's version alone.
func (s *Server) handleDocsScript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "max-age=3600")
	_, _ = w.Write(redocScript)
}
