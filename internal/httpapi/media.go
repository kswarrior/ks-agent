package httpapi

import (
	"mime"
	"net/http"
	"os"
	"path/filepath"

	"ks-agent/internal/fsx"
	"ks-agent/internal/media"
)

// mediaFile serves image, GIF, video and audio files inline for the chat UI.
// Only an explicit allow-list of safe media MIME types is served; SVG, HTML
// and other active content are rejected.
func (s *Server) mediaFile(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	rel, err := validRel(r.URL.Query().Get("path"))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid path"})
		return
	}
	contentType, ok := media.ContentTypeForPath(rel)
	if !ok {
		writeJSON(w, 415, map[string]string{"error": "unsupported media type for inline viewing"})
		return
	}
	full, err := fsx.Resolve(root, rel)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "invalid path"})
		return
	}
	info, err := os.Stat(full)
	if err != nil || !info.Mode().IsRegular() {
		writeJSON(w, 404, map[string]string{"error": "file not found"})
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	if disposition := mime.FormatMediaType("inline", map[string]string{"filename": filepath.Base(full)}); disposition != "" {
		w.Header().Set("Content-Disposition", disposition)
	}
	http.ServeFile(w, r, full)
}
