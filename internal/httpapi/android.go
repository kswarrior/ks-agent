package httpapi

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"time"

	"ks-agent/internal/android"
)

func androidToken(r *http.Request) string {
	if token := strings.TrimSpace(r.Header.Get("X-KS-Android-Token")); token != "" {
		return token
	}
	return strings.TrimSpace(r.URL.Query().Get("token"))
}

func (s *Server) androidRequireToken(w http.ResponseWriter, r *http.Request, projectID string) (string, bool) {
	if s.android.Token(projectID) == "" {
		writeJSON(w, 404, map[string]string{"error": "Android preview is not running for this project"})
		return "", false
	}
	token := androidToken(r)
	if !s.android.ValidateToken(projectID, token) {
		writeJSON(w, 403, map[string]string{"error": "invalid or missing Android preview token"})
		return "", false
	}
	return token, true
}

func (s *Server) androidAuthorizeExisting(w http.ResponseWriter, r *http.Request, projectID string) bool {
	if s.android.Token(projectID) == "" {
		return true
	}
	_, ok := s.androidRequireToken(w, r, projectID)
	return ok
}

func (s *Server) androidStatus(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	// Status polling must not refresh the idle timer: only frame capture,
	// input and explicit actions count as active use so the emulator is
	// released when the Android window is closed.
	writeJSON(w, 200, s.android.Status(project.ID, project.Path))
}

func (s *Server) androidStart(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !s.androidAuthorizeExisting(w, r, project.ID) {
		return
	}
	status, err := s.android.Start(project.ID, project.Path, "")
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, status)
}

func (s *Server) androidLaunch(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !s.androidAuthorizeExisting(w, r, project.ID) {
		return
	}
	var body map[string]any
	_ = decodeBodyOptional(r, &body)
	opts := android.LaunchOptions{
		Module:   strVal(body["module"]),
		APK:      strVal(body["apk"]),
		Package:  strVal(body["package"]),
		Activity: strVal(body["activity"]),
		Reuse:    boolVal(body["reuse"]),
	}
	status, err := s.android.Launch(project.ID, project.Path, "", opts)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, status)
}

func (s *Server) androidBuild(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !s.androidAuthorizeExisting(w, r, project.ID) {
		return
	}
	var body map[string]any
	_ = decodeBodyOptional(r, &body)
	opts := android.LaunchOptions{
		Module:   strVal(body["module"]),
		APK:      strVal(body["apk"]),
		Package:  strVal(body["package"]),
		Activity: strVal(body["activity"]),
	}
	status, err := s.android.Build(project.ID, project.Path, "", opts)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, status)
}

func (s *Server) androidInstall(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !s.androidAuthorizeExisting(w, r, project.ID) {
		return
	}
	var body map[string]any
	_ = decodeBodyOptional(r, &body)
	opts := android.LaunchOptions{
		Module:   strVal(body["module"]),
		APK:      strVal(body["apk"]),
		Package:  strVal(body["package"]),
		Activity: strVal(body["activity"]),
		Reuse:    boolVal(body["reuse"]),
	}
	status, err := s.android.Install(project.ID, project.Path, "", opts)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, status)
}

func (s *Server) androidRestart(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !s.androidAuthorizeExisting(w, r, project.ID) {
		return
	}
	var body map[string]any
	_ = decodeBodyOptional(r, &body)
	opts := android.LaunchOptions{
		Module:   strVal(body["module"]),
		APK:      strVal(body["apk"]),
		Package:  strVal(body["package"]),
		Activity: strVal(body["activity"]),
		Reuse:    boolVal(body["reuse"]),
	}
	status, err := s.android.Restart(project.ID, project.Path, "", opts)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, status)
}

func (s *Server) androidStop(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if s.android.Token(project.ID) != "" {
		if _, ok := s.androidRequireToken(w, r, project.ID); !ok {
			return
		}
	}
	s.android.Stop(project.ID)
	writeJSON(w, 200, s.android.Status(project.ID, project.Path))
}

func (s *Server) androidInput(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	token, ok := s.androidRequireToken(w, r, project.ID)
	if !ok {
		return
	}
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	input := android.Input{
		Type:       strVal(body["type"]),
		X:          intVal(body["x"]),
		Y:          intVal(body["y"]),
		X2:         intVal(body["x2"]),
		Y2:         intVal(body["y2"]),
		DurationMS: intVal(body["durationMs"]),
		Text:       strVal(body["text"]),
		Key:        strVal(body["key"]),
	}
	if raw, exists := body["rotation"]; exists {
		if n, ok := raw.(float64); ok {
			rot := int(n)
			input.Rotation = &rot
		} else if raw != nil {
			writeJSON(w, 400, map[string]string{"error": "rotation must be an integer between 0 and 3"})
			return
		}
	}
	if err := s.android.Input(project.ID, token, input); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) androidFrame(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	token, ok := s.androidRequireToken(w, r, project.ID)
	if !ok {
		return
	}
	data, err := s.android.Frame(r.Context(), project.ID, token)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) androidStream(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	token, ok := s.androidRequireToken(w, r, project.ID)
	if !ok {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]string{"error": "streaming is not supported by this connection"})
		return
	}
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=ksframe")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(http.StatusOK)
	for {
		frame, err := s.android.Frame(r.Context(), project.ID, token)
		if err != nil {
			return
		}
		var buf bytes.Buffer
		fmt.Fprintf(&buf, "--ksframe\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", len(frame))
		buf.Write(frame)
		buf.WriteString("\r\n")
		if _, err := w.Write(buf.Bytes()); err != nil {
			return
		}
		flusher.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
	}
}
