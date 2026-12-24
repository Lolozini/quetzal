package api

import (
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/lolozini/quetzal/internal/apierr"
	"github.com/lolozini/quetzal/internal/note"
)

// File operations beyond the one-path basics: copying, acting on several
// entries at once, and packing or unpacking archives that are already on the
// server. They follow Pterodactyl's file manager, whose users expect them.

// fileJobTimeout bounds a write that streams through the panel, which has to
// cover a large file on a slow uplink.
const fileJobTimeout = time.Hour

// maxBulkFiles bounds how many entries one request may name.
const maxBulkFiles = 1000

// maxNameBytes is the longest name a file can have on Linux.
const maxNameBytes = 255

// bulkRequest names entries of one directory.
type bulkRequest struct {
	// Root is the directory, relative to the data root ("" = the root).
	Root  string   `json:"root"`
	Files []string `json:"files"`
}

// checkNames validates entry names: plain names within Root, never a path.
func checkNames(names []string) error {
	if len(names) == 0 {
		return apierr.New("files_required", "no files given")
	}
	if len(names) > maxBulkFiles {
		return apierr.Newf("files_too_many", apierr.Params{"max": maxBulkFiles}, "at most %d files at once", maxBulkFiles)
	}
	seen := map[string]bool{}
	for _, n := range names {
		if len(n) > maxNameBytes {
			short := strings.ToValidUTF8(n[:64], "") + "…"
			return apierr.Newf("file_name_invalid", apierr.Params{"name": short}, "invalid file name %q: longer than %d bytes", short, maxNameBytes)
		}
		if n == "" || n == "." || n == ".." || strings.ContainsAny(n, "/\x00") {
			return apierr.Newf("file_name_invalid", apierr.Params{"name": n}, "invalid file name %q", n)
		}
		if seen[n] {
			return apierr.Newf("file_name_duplicate", apierr.Params{"name": n}, "%q is given twice", n)
		}
		seen[n] = true
	}
	return nil
}

func (s *Server) handleBulkDelete(w http.ResponseWriter, r *http.Request) {
	srv, root, cs, cfg, pod, ok := s.fileContext(w, r)
	if !ok {
		return
	}
	var req bulkRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	if err := checkNames(req.Files); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if outsideRoot(w, req.Root) {
		return
	}
	dir := jail(root, req.Root)
	cmd := fileCommand(root, "delete")
	for _, f := range req.Files {
		cmd = append(cmd, dir+"/"+f)
	}
	err := s.fileJobExec(r, srv, cs, cfg, pod, fileStreamTimeout, cmd, io.Discard)
	s.auditFiles(r, srv, "files.delete", bulkNote(req.Root, req.Files, ""), err)
	if err != nil {
		writeFileOpError(w, "delete failed", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type moveRequest struct {
	bulkRequest
	// Destination is the folder to move into, relative to the data root.
	Destination string `json:"destination"`
}

func (s *Server) handleBulkMove(w http.ResponseWriter, r *http.Request) {
	srv, root, cs, cfg, pod, ok := s.fileContext(w, r)
	if !ok {
		return
	}
	var req moveRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	if err := checkNames(req.Files); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if outsideRoot(w, req.Root, req.Destination) {
		return
	}
	dir := jail(root, req.Root)
	dest := jail(root, req.Destination)
	cmd := fileCommand(root, "move", dest)
	for _, f := range req.Files {
		cmd = append(cmd, dir+"/"+f)
	}
	err := s.fileJobExec(r, srv, cs, cfg, pod, fileStreamTimeout, cmd, io.Discard)
	s.auditFiles(r, srv, "files.move", bulkNote(req.Root, req.Files, req.Destination), err)
	if err != nil {
		writeFileOpError(w, "move failed", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// copyCandidates lists the names a copy may take, as Wings names them:
// "name copy.ext", then "name copy 1.ext" and on. An archive's double extension
// stays whole (world copy.tar.gz), and a dotfile has no extension to split.
func copyCandidates(name string) []string {
	base, ext := splitExt(name)
	out := []string{base + " copy" + ext}
	for i := 1; i <= 50; i++ {
		out = append(out, fmt.Sprintf("%s copy %d%s", base, i, ext))
	}
	return out
}

func splitExt(name string) (string, string) {
	lower := strings.ToLower(name)
	for _, e := range []string{".tar.gz", ".tar.bz2", ".tar.xz", ".tar.zst"} {
		if strings.HasSuffix(lower, e) && len(name) > len(e) {
			return name[:len(name)-len(e)], name[len(name)-len(e):]
		}
	}
	ext := path.Ext(name)
	if ext == name {
		return name, ""
	}
	return strings.TrimSuffix(name, ext), ext
}

type copyRequest struct {
	// Path is the file or folder to copy, relative to the data root.
	Path string `json:"path"`
}

func (s *Server) handleCopyFile(w http.ResponseWriter, r *http.Request) {
	srv, root, cs, cfg, pod, ok := s.fileContext(w, r)
	if !ok {
		return
	}
	var req copyRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	if outsideRoot(w, req.Path) {
		return
	}
	rel := path.Clean("/" + req.Path)
	if rel == "/" {
		writeCode(w, http.StatusBadRequest, "copy_source_required", "choose a file or folder to copy")
		return
	}
	done, ok := s.fileJob(w, r, srv)
	if !ok {
		return
	}
	defer done()
	src := jail(root, rel)
	cmd := fileCommand(root, "copy", src)
	for _, c := range copyCandidates(path.Base(rel)) {
		cmd = append(cmd, path.Join(path.Dir(src), c))
	}
	var out strings.Builder
	if err := s.fileJobExec(r, srv, cs, cfg, pod, fileStreamTimeout, cmd, &out); err != nil {
		s.auditFiles(r, srv, "files.copy", note.Text(strings.TrimPrefix(rel, "/")), err)
		writeFileOpError(w, "copy failed", err)
		return
	}
	name := path.Base(out.String())
	s.auditFiles(r, srv, "files.copy", note.Text(strings.TrimPrefix(rel, "/")+" -> "+name), nil)
	writeJSON(w, http.StatusOK, map[string]string{"name": name})
}

func (s *Server) handleCompressFiles(w http.ResponseWriter, r *http.Request) {
	srv, root, cs, cfg, pod, ok := s.fileContext(w, r)
	if !ok {
		return
	}
	var req bulkRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	if err := checkNames(req.Files); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if outsideRoot(w, req.Root) {
		return
	}
	done, ok := s.fileJob(w, r, srv)
	if !ok {
		return
	}
	defer done()
	name := "archive-" + time.Now().UTC().Format("2006-01-02-150405") + ".tar.gz"
	cmd := append(fileCommand(root, "compress", jail(root, req.Root), name), req.Files...)
	err := s.fileJobExec(r, srv, cs, cfg, pod, fileStreamTimeout, cmd, io.Discard)
	s.auditFiles(r, srv, "files.compress", bulkNote(req.Root, req.Files, name), err)
	if err != nil {
		writeFileOpError(w, "archive failed", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": name})
}

// archiveFormat says how an archive is unpacked, from its name: "zip", or
// tar's compression flag ("-" for a plain tar).
func archiveFormat(name string) (string, bool) {
	lower := strings.ToLower(name)
	has := func(exts ...string) bool {
		for _, e := range exts {
			if strings.HasSuffix(lower, e) {
				return true
			}
		}
		return false
	}
	switch {
	case has(".zip"):
		return "zip", true
	case has(".tar"):
		return "-", true
	case has(".tar.gz", ".tgz"):
		return "z", true
	case has(".tar.bz2", ".tbz2"):
		return "j", true
	case has(".tar.xz", ".txz"):
		return "J", true
	}
	return "", false
}

type decompressRequest struct {
	// Path is the archive, relative to the data root.
	Path string `json:"path"`
}

func (s *Server) handleDecompressFile(w http.ResponseWriter, r *http.Request) {
	srv, root, cs, cfg, pod, ok := s.fileContext(w, r)
	if !ok {
		return
	}
	var req decompressRequest
	if err := decodeJSON(r, &req); err != nil {
		writeCode(w, http.StatusBadRequest, "invalid_body", "invalid body")
		return
	}
	if outsideRoot(w, req.Path) {
		return
	}
	format, ok := archiveFormat(req.Path)
	if !ok {
		writeCode(w, http.StatusBadRequest, "archive_format_unsupported", "not an archive that can be extracted (.zip, .tar, .tar.gz/.tgz, .tar.bz2, .tar.xz)")
		return
	}
	done, ok := s.fileJob(w, r, srv)
	if !ok {
		return
	}
	defer done()
	cmd := fileCommand(root, "decompress", jail(root, req.Path), format)
	err := s.fileJobExec(r, srv, cs, cfg, pod, fileStreamTimeout, cmd, io.Discard)
	s.auditFiles(r, srv, "files.decompress", note.Text(req.Path), err)
	if err != nil {
		writeFileOpError(w, "extract failed", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// bulkNote is what the activity says of a bulk request: the first few names, and
// how many there are besides. to is where they went, if anywhere.
func bulkNote(root string, files []string, to string) note.Note {
	shown := files
	if len(shown) > 5 {
		shown = shown[:5]
	}
	p := note.Params{"files": shown}
	d := strings.Join(shown, ", ")
	if more := len(files) - len(shown); more > 0 {
		d += fmt.Sprintf(" and %d more", more)
		p["more"] = more
	}
	if root = strings.Trim(root, "/"); root != "" {
		d = root + ": " + d
		p["folder"] = root
	}
	if to != "" {
		d += " -> " + to
		p["to"] = to
	}
	return note.Newf("files_selected", p, "%s", d)
}
