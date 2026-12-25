package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"ks-agent/internal/apperr"
	"ks-agent/internal/model"
)

func (s *Server) getTools(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	writeJSON(w, 200, s.runner.ToolSettings(ctx))
}

func (s *Server) putTools(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name    string `json:"name"`
		Enabled *bool  `json:"enabled"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || len(name) > 200 {
		writeError(w, apperr.BadRequest("name must be a non-empty tool name of 200 characters or fewer"))
		return
	}
	if body.Enabled == nil {
		writeError(w, apperr.BadRequest("enabled must be a boolean"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	settings := s.runner.ToolSettings(ctx)
	found := false
	for _, tool := range settings.Tools {
		if tool.Name == name {
			found = true
			break
		}
	}
	if !found {
		writeError(w, apperr.NotFound("tool not found"))
		return
	}
	disabled, err := s.runner.SetDisabledToolEnabled(name, *body.Enabled)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, model.ToolSettings{Tools: settings.Tools, Disabled: disabled})
}
