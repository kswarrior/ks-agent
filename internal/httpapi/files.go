package httpapi

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gorilla/websocket"

	"ks-agent/internal/apperr"
	"ks-agent/internal/fsx"
	"ks-agent/internal/preview"
)

func (s *Server) project(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return "", "", false
	}
	return project.ID, project.Path, true
}

func (s *Server) listFiles(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	rel, err := fsx.CleanRelative(r.URL.Query().Get("path"))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid path"})
		return
	}
	full, err := fsx.Resolve(root, rel)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid path"})
		return
	}
	st, err := os.Stat(full)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "path not found"})
		return
	}
	if !st.IsDir() {
		writeJSON(w, 400, map[string]string{"error": "not a directory"})
		return
	}
	listing, err := fsx.List(root, rel)
	if err != nil {
		writeError(w, err)
		return
	}
	entries := make([]map[string]any, 0, len(listing.Entries))
	for _, entry := range listing.Entries {
		item := map[string]any{"name": entry.Name, "type": entry.Type}
		if entry.Type == "file" && entry.Size != nil {
			item["size"] = *entry.Size
		}
		entries = append(entries, item)
		if len(entries) >= 2000 {
			break
		}
	}
	writeJSON(w, 200, map[string]any{"path": rel, "entries": entries})
}

func (s *Server) createFile(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	kind := strVal(body["kind"])
	if kind != "file" && kind != "folder" {
		writeJSON(w, 400, map[string]string{"error": `kind must be "file" or "folder"`})
		return
	}
	rel, err := validRel(body["path"])
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid path"})
		return
	}
	full, err := fsx.Resolve(root, rel)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid path"})
		return
	}
	if _, err := os.Stat(full); err == nil {
		writeJSON(w, 400, map[string]string{"error": fmt.Sprintf("%q already exists", rel)})
		return
	}
	if kind == "folder" {
		err = os.MkdirAll(full, 0o755)
	} else {
		err = os.MkdirAll(filepath.Dir(full), 0o755)
		if err == nil {
			var f *os.File
			f, err = os.OpenFile(full, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if f != nil {
				f.Close()
			}
		}
	}
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 201, map[string]any{"ok": true, "path": rel})
}

func (s *Server) moveFile(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	from, err1 := validRel(body["from"])
	to, err2 := validRel(body["to"])
	if err1 != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid source path"})
		return
	}
	if err2 != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid destination path"})
		return
	}
	src, _ := fsx.Resolve(root, from)
	dst, _ := fsx.Resolve(root, to)
	if _, err := os.Stat(src); err != nil {
		writeJSON(w, 404, map[string]string{"error": fmt.Sprintf("%q not found", from)})
		return
	}
	if _, err := os.Stat(dst); err == nil {
		writeJSON(w, 400, map[string]string{"error": fmt.Sprintf("%q already exists", to)})
		return
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if err := os.Rename(src, dst); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "path": to})
}

func (s *Server) copyFile(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	from, err1 := validRel(body["from"])
	to, err2 := validRel(body["to"])
	if err1 != nil || err2 != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid path"})
		return
	}
	src, _ := fsx.Resolve(root, from)
	dst, _ := fsx.Resolve(root, to)
	st, err := os.Stat(src)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": fmt.Sprintf("%q not found", from)})
		return
	}
	if _, err := os.Stat(dst); err == nil {
		writeJSON(w, 400, map[string]string{"error": fmt.Sprintf("%q already exists", to)})
		return
	}
	if st.IsDir() && isInside(src, dst) {
		writeJSON(w, 400, map[string]string{"error": "cannot copy a folder into itself"})
		return
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if st.IsDir() {
		err = copyTree(src, dst)
	} else {
		var in *os.File
		in, err = os.Open(src)
		if err == nil {
			defer in.Close()
			var out *os.File
			out, err = os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if err == nil {
				_, err = io.Copy(out, in)
				out.Close()
			}
		}
	}
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 201, map[string]any{"ok": true, "path": to})
}

func (s *Server) deleteFile(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	rel, err := validRel(r.URL.Query().Get("path"))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid path"})
		return
	}
	full, _ := fsx.Resolve(root, rel)
	if _, err := os.Stat(full); err != nil {
		writeJSON(w, 404, map[string]string{"error": "path not found"})
		return
	}
	if err := os.RemoveAll(full); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) readFile(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	rel, err := validRel(r.URL.Query().Get("path"))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid path"})
		return
	}
	content, err := fsx.Read(root, rel)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, content)
}

func (s *Server) writeFile(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	rel, err := validRel(body["path"])
	content, isString := body["content"].(string)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid path"})
		return
	}
	if !isString {
		writeJSON(w, 400, map[string]string{"error": "content is required"})
		return
	}
	if len(content) > fsx.MaxWriteBytes {
		writeJSON(w, 413, map[string]string{"error": "content too large"})
		return
	}
	full, _ := fsx.Resolve(root, rel)
	st, err := os.Stat(full)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "file not found"})
		return
	}
	if !st.Mode().IsRegular() {
		writeJSON(w, 400, map[string]string{"error": "not a file"})
		return
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) downloadFile(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	rel, err := validRel(r.URL.Query().Get("path"))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid path"})
		return
	}
	full, _ := fsx.Resolve(root, rel)
	st, err := os.Stat(full)
	if err != nil || !st.Mode().IsRegular() {
		writeJSON(w, 404, map[string]string{"error": "file not found"})
		return
	}
	name := filepath.Base(full)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	http.ServeFile(w, r, full)
}

func (s *Server) uploadFiles(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		writeJSON(w, 400, map[string]string{"error": "expected multipart form data"})
		return
	}
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		writeJSON(w, 400, map[string]string{"error": "failed to parse form data"})
		return
	}
	rel, err := fsx.CleanRelative(r.FormValue("path"))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid path"})
		return
	}
	target, _ := fsx.Resolve(root, rel)
	st, err := os.Stat(target)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "path not found"})
		return
	}
	if !st.IsDir() {
		writeJSON(w, 400, map[string]string{"error": "target is not a directory"})
		return
	}
	files := r.MultipartForm.File["file"]
	if len(files) == 0 {
		writeJSON(w, 400, map[string]string{"error": "no files in upload"})
		return
	}
	const maxUploadBytes = 25 << 20
	for _, header := range files {
		name := filepath.Base(header.Filename)
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
			writeJSON(w, 400, map[string]string{"error": "invalid file name"})
			return
		}
		if header.Size > maxUploadBytes {
			writeJSON(w, 400, map[string]string{"error": fmt.Sprintf("%q exceeds size limit", name)})
			return
		}
	}
	saved := []string{}
	for _, header := range files {
		name := filepath.Base(header.Filename)
		dest := filepath.Join(target, name)
		if _, err := os.Stat(dest); err == nil {
			writeJSON(w, 400, map[string]string{"error": fmt.Sprintf("%q already exists", name)})
			return
		}
		in, err := header.Open()
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			var written int64
			written, err = io.Copy(out, io.LimitReader(in, maxUploadBytes+1))
			out.Close()
			if err == nil && written > maxUploadBytes {
				_ = os.Remove(dest)
				err = fmt.Errorf("%q exceeds size limit", name)
			}
		}
		in.Close()
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		saved = append(saved, name)
	}
	writeJSON(w, 201, map[string]any{"ok": true, "saved": saved})
}

func validRel(v any) (string, error) {
	text := strVal(v)
	rel, err := fsx.CleanRelative(text)
	if err != nil || rel == "" || rel == "." {
		return "", apperr.BadRequest("invalid path")
	}
	return rel, nil
}

// Preview
func (s *Server) previewStatus(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, s.preview.Status(project.ID, project.Path))
}

func (s *Server) previewStart(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	var body map[string]any
	_ = decodeBodyOptional(r, &body)
	opts := preview.StartOptions{Command: strVal(body["command"]), Cwd: strVal(body["cwd"])}
	if v, ok := body["port"].(float64); ok {
		opts.Port = int(v)
	}
	status, err := s.preview.Start(project.ID, project.Path, opts)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 202, status)
}

func (s *Server) previewStop(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, s.preview.Stop(project.ID))
}

// Backups
func (s *Server) listBackups(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	list, err := s.backup.List(project.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, list)
}

func (s *Server) createBackup(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	b, err := s.backup.Create(*project, body)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, b)
}

func (s *Server) uploadBackup(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		writeJSON(w, 400, map[string]string{"error": "expected multipart form data"})
		return
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSON(w, 400, map[string]string{"error": "failed to parse form data"})
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "no backup file in upload"})
		return
	}
	defer file.Close()
	b, err := s.backup.Upload(*project, header.Filename, r.FormValue("location"), file)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, b)
}

func (s *Server) backupFromURL(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	b, err := s.backup.FromURL(*project, strVal(body["url"]), strVal(body["name"]), strVal(body["location"]))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, b)
}

func (s *Server) restoreBackup(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	res, err := s.backup.Restore(*project, r.PathValue("backupId"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, res)
}

func (s *Server) downloadBackup(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	b, err := s.store.GetBackup(r.PathValue("backupId"))
	if err != nil {
		writeError(w, err)
		return
	}
	if b.ProjectID != project.ID {
		writeError(w, apperr.NotFound("backup not found"))
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": b.Name}))
	http.ServeFile(w, r, b.Path)
}

func (s *Server) deleteBackup(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.backup.Delete(project.ID, r.PathValue("backupId")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// Terminal
var upgrader = websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}

func (s *Server) terminalWS(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	terminalID := r.PathValue("terminalId")
	if terminalID == "" {
		terminalID = r.URL.Query().Get("terminal")
	}
	if terminalID == "" {
		terminalID = "1"
	}
	if !validTerminalID(terminalID) {
		writeJSON(w, 400, map[string]string{"error": "invalid terminal id"})
		return
	}
	cols := clampDimension(r.URL.Query().Get("cols"), 80)
	rows := clampDimension(r.URL.Query().Get("rows"), 24)
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	session := s.terminal.GetOrCreate(project.ID+":"+terminalID, project.Path, uint16(cols), uint16(rows))
	session.Attach(ws, uint16(cols), uint16(rows))
}

func (s *Server) killTerminal(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	id := r.PathValue("terminalId")
	if !validTerminalID(id) {
		writeJSON(w, 400, map[string]string{"error": "invalid terminal id"})
		return
	}
	s.terminal.Kill(project.ID + ":" + id)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func validTerminalID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for _, ch := range id {
		if !(ch >= 'a' && ch <= 'z') && !(ch >= 'A' && ch <= 'Z') && !(ch >= '0' && ch <= '9') && ch != '_' && ch != '-' {
			return false
		}
	}
	return true
}

func clampDimension(value string, fallback int) int {
	n, err := strconv.Atoi(value)
	if err != nil || n <= 0 || n > 500 {
		return fallback
	}
	return n
}

func decodeBodyOptional(r *http.Request, out *map[string]any) error {
	defer r.Body.Close()
	data, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil || len(data) == 0 {
		*out = map[string]any{}
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		*out = map[string]any{}
		return err
	}
	if *out == nil {
		*out = map[string]any{}
	}
	return nil
}
