package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"ks-agent/internal/git"
)

func (s *Server) gitStatus(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	status, err := git.GetStatus(root)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, status)
}

func (s *Server) gitInit(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	if err := git.Init(root); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) gitDiff(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	staged := r.URL.Query().Get("staged")
	diff, err := git.GetDiff(root, r.URL.Query().Get("path"), staged == "1" || staged == "true")
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, diff)
}

type gitPathsRequest struct {
	Paths []string `json:"paths"`
}

func (s *Server) gitPathsAction(w http.ResponseWriter, r *http.Request, action func(string, []string) error) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	var body gitPathsRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := action(root, body.Paths); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) gitStage(w http.ResponseWriter, r *http.Request) {
	s.gitPathsAction(w, r, git.Stage)
}

func (s *Server) gitUnstage(w http.ResponseWriter, r *http.Request) {
	s.gitPathsAction(w, r, git.Unstage)
}

func (s *Server) gitDiscard(w http.ResponseWriter, r *http.Request) {
	s.gitPathsAction(w, r, git.Discard)
}

func (s *Server) gitCommit(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	var body struct {
		Message string `json:"message"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	hash, err := git.Commit(root, body.Message)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "hash": hash})
}

func (s *Server) gitLog(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	limit := 20
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			limit = n
		}
	}
	commits, err := git.GetLog(root, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, commits)
}

func (s *Server) gitBranches(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	branches, err := git.GetBranches(root)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, branches)
}

func (s *Server) gitCheckout(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	var body struct {
		Branch string `json:"branch"`
		Create bool   `json:"create"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := git.Checkout(root, body.Branch, body.Create); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) gitPush(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	out, err := git.Push(root)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "output": out})
}

func (s *Server) gitPull(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.project(w, r)
	if !ok {
		return
	}
	out, err := git.Pull(root)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "output": out})
}
