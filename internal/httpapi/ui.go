package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
)

const (
	uiStatePrefix    = "ui."
	uiStateMaxKey    = 200
	uiStateMaxValue  = 256 * 1024
	uiStateMaxFields = 500
)

func validUIStateKey(key string) bool {
	if key == "" || len(key) > uiStateMaxKey {
		return false
	}
	for _, r := range key {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '.' || r == '_' || r == '-' || r == ':':
		default:
			return false
		}
	}
	return true
}

func (s *Server) listUIState(w http.ResponseWriter, r *http.Request) {
	raw, err := s.store.ListSettings(uiStatePrefix)
	if err != nil {
		writeError(w, err)
		return
	}
	out := map[string]any{}
	for key, value := range raw {
		if len(out) >= uiStateMaxFields {
			break
		}
		var decoded any
		if json.Unmarshal([]byte(value), &decoded) != nil {
			continue
		}
		out[strings.TrimPrefix(key, uiStatePrefix)] = decoded
	}
	writeJSON(w, 200, out)
}

func (s *Server) putUIState(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key   string          `json:"key"`
		Value json.RawMessage `json:"value"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	key := strings.TrimSpace(body.Key)
	if !validUIStateKey(key) {
		writeJSON(w, 400, map[string]string{"error": "key must be 1-200 characters using letters, digits, dot, dash, colon or underscore"})
		return
	}
	if len(body.Value) == 0 || len(body.Value) > uiStateMaxValue {
		writeJSON(w, 413, map[string]string{"error": "value is required and must be 256 KB or smaller"})
		return
	}
	var decoded any
	if json.Unmarshal(body.Value, &decoded) != nil {
		writeJSON(w, 400, map[string]string{"error": "value must be valid JSON"})
		return
	}
	if err := s.store.SetSetting(uiStatePrefix+key, string(body.Value)); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
