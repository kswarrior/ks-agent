package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"ks-agent/internal/agentrunner"
	"ks-agent/internal/android"
	"ks-agent/internal/apperr"
	"ks-agent/internal/backup"
	"ks-agent/internal/embedded"
	"ks-agent/internal/config"
	"ks-agent/internal/extensions"
	"ks-agent/internal/fsx"
	"ks-agent/internal/knowledge"
	"ks-agent/internal/lsp"
	"ks-agent/internal/mcp"
	"ks-agent/internal/model"
	"ks-agent/internal/preview"
	"ks-agent/internal/skills"
	"ks-agent/internal/store"
	"ks-agent/internal/terminal"
)

type Server struct {
	cfg       *config.Config
	store     *store.Store
	skills    *skills.Registry
	mcp       *mcp.Manager
	lsp       *lsp.Manager
	preview   *preview.Manager
	android   *android.Manager
	backup    *backup.Service
	knowledge *knowledge.Service
	runner    *agentrunner.Manager
	terminal  *terminal.Manager
	exts      *extensions.Host
	mux       *http.ServeMux

	authMu        sync.Mutex
	sessions      map[string]time.Time
	loginFailures map[string][]time.Time
}

func New(cfg *config.Config, st *store.Store, sk *skills.Registry, mc *mcp.Manager, ls *lsp.Manager, pv *preview.Manager, and *android.Manager, bk *backup.Service, kn *knowledge.Service, run *agentrunner.Manager, term *terminal.Manager, ext *extensions.Host) *Server {
	s := &Server{cfg: cfg, store: st, skills: sk, mcp: mc, lsp: ls, preview: pv, android: and, backup: bk, knowledge: kn, runner: run, terminal: term, exts: ext, mux: http.NewServeMux()}
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler { return s }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/preview/") {
		s.preview.Proxy().ServeHTTP(w, r)
		return
	}
	// Login enforcement uses the server-side effective state. Note the
	// toggle itself is intentionally not exempt: turning login off while
	// it is on must require authentication.
	if s.loginEffectivelyEnabled() && strings.HasPrefix(r.URL.Path, "/api/") && !loginExemptPath(r.URL.Path) && !s.authenticated(r) {
		writeJSON(w, 401, map[string]string{"error": "login required"})
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/health", s.health)
	s.mux.HandleFunc("GET /api/auth/status", s.authStatus)
	s.mux.HandleFunc("POST /api/auth/login", s.login)
	s.mux.HandleFunc("POST /api/auth/logout", s.logout)
	s.mux.HandleFunc("GET /api/settings/login", s.getLoginSettings)
	s.mux.HandleFunc("PUT /api/settings/login", s.putLoginSettings)
	s.mux.HandleFunc("GET /api/config", s.publicConfig)
	s.mux.HandleFunc("GET /api/projects", s.listProjects)
	s.mux.HandleFunc("GET /api/fs/directories", s.directories)
	s.mux.HandleFunc("POST /api/projects", s.createProject)
	s.mux.HandleFunc("DELETE /api/projects/{id}", s.deleteProject)
	s.mux.HandleFunc("GET /api/projects/{id}/terminal", s.terminalWS)
	s.mux.HandleFunc("GET /api/projects/{id}/terminal/{terminalId}", s.terminalWS)
	s.mux.HandleFunc("DELETE /api/projects/{id}/terminal/{terminalId}", s.killTerminal)

	s.mux.HandleFunc("GET /api/projects/{id}/preview", s.previewStatus)
	s.mux.HandleFunc("POST /api/projects/{id}/preview/start", s.previewStart)
	s.mux.HandleFunc("POST /api/projects/{id}/preview/stop", s.previewStop)

	s.mux.HandleFunc("GET /api/projects/{id}/android", s.androidStatus)
	s.mux.HandleFunc("POST /api/projects/{id}/android/start", s.androidStart)
	s.mux.HandleFunc("POST /api/projects/{id}/android/launch", s.androidLaunch)
	s.mux.HandleFunc("POST /api/projects/{id}/android/build", s.androidBuild)
	s.mux.HandleFunc("POST /api/projects/{id}/android/install", s.androidInstall)
	s.mux.HandleFunc("POST /api/projects/{id}/android/stop", s.androidStop)
	s.mux.HandleFunc("POST /api/projects/{id}/android/restart", s.androidRestart)
	s.mux.HandleFunc("POST /api/projects/{id}/android/input", s.androidInput)
	s.mux.HandleFunc("GET /api/projects/{id}/android/frame", s.androidFrame)
	s.mux.HandleFunc("GET /api/projects/{id}/android/stream", s.androidStream)

	s.mux.HandleFunc("GET /api/projects/{id}/files", s.listFiles)
	s.mux.HandleFunc("POST /api/projects/{id}/files", s.createFile)
	s.mux.HandleFunc("PATCH /api/projects/{id}/files", s.moveFile)
	s.mux.HandleFunc("POST /api/projects/{id}/files/copy", s.copyFile)
	s.mux.HandleFunc("DELETE /api/projects/{id}/files", s.deleteFile)
	s.mux.HandleFunc("GET /api/projects/{id}/files/content", s.readFile)
	s.mux.HandleFunc("PUT /api/projects/{id}/files/content", s.writeFile)
	s.mux.HandleFunc("GET /api/projects/{id}/files/download", s.downloadFile)
	s.mux.HandleFunc("POST /api/projects/{id}/files/upload", s.uploadFiles)
	s.mux.HandleFunc("GET /api/projects/{id}/media", s.mediaFile)

	s.mux.HandleFunc("GET /api/projects/{id}/git/status", s.gitStatus)
	s.mux.HandleFunc("POST /api/projects/{id}/git/init", s.gitInit)
	s.mux.HandleFunc("GET /api/projects/{id}/git/diff", s.gitDiff)
	s.mux.HandleFunc("POST /api/projects/{id}/git/stage", s.gitStage)
	s.mux.HandleFunc("POST /api/projects/{id}/git/unstage", s.gitUnstage)
	s.mux.HandleFunc("POST /api/projects/{id}/git/discard", s.gitDiscard)
	s.mux.HandleFunc("POST /api/projects/{id}/git/commit", s.gitCommit)
	s.mux.HandleFunc("GET /api/projects/{id}/git/log", s.gitLog)
	s.mux.HandleFunc("GET /api/projects/{id}/git/branches", s.gitBranches)
	s.mux.HandleFunc("POST /api/projects/{id}/git/checkout", s.gitCheckout)
	s.mux.HandleFunc("POST /api/projects/{id}/git/push", s.gitPush)
	s.mux.HandleFunc("POST /api/projects/{id}/git/pull", s.gitPull)

	s.mux.HandleFunc("GET /api/projects/{id}/backups", s.listBackups)
	s.mux.HandleFunc("POST /api/projects/{id}/backups", s.createBackup)
	s.mux.HandleFunc("POST /api/projects/{id}/backups/upload", s.uploadBackup)
	s.mux.HandleFunc("POST /api/projects/{id}/backups/url", s.backupFromURL)
	s.mux.HandleFunc("POST /api/projects/{id}/backups/{backupId}/restore", s.restoreBackup)
	s.mux.HandleFunc("GET /api/projects/{id}/backups/{backupId}/download", s.downloadBackup)
	s.mux.HandleFunc("DELETE /api/projects/{id}/backups/{backupId}", s.deleteBackup)

	s.mux.HandleFunc("GET /api/projects/{id}/chats", s.listChats)
	s.mux.HandleFunc("POST /api/projects/{id}/chats", s.createChat)
	s.mux.HandleFunc("GET /api/chats/{id}", s.getChat)
	s.mux.HandleFunc("PATCH /api/chats/{id}", s.updateChat)
	s.mux.HandleFunc("DELETE /api/chats/{id}", s.deleteChat)
	s.mux.HandleFunc("GET /api/chats/{id}/extensions", s.chatExtensions)
	s.mux.HandleFunc("PATCH /api/chats/{id}/extensions", s.patchChatExtensions)
	s.mux.HandleFunc("GET /api/chats/{id}/messages", s.listMessages)
	s.mux.HandleFunc("POST /api/chats/{id}/messages", s.postMessage)
	s.mux.HandleFunc("GET /api/chats/{id}/subagents", s.listSubagents)
	s.mux.HandleFunc("DELETE /api/chats/{id}/messages/{messageId}", s.deletePrompt)
	s.mux.HandleFunc("GET /api/chats/{id}/summary", s.getSummary)
	s.mux.HandleFunc("PUT /api/chats/{id}/summary", s.putSummary)
	s.mux.HandleFunc("DELETE /api/chats/{id}/summary", s.deleteSummary)
	s.mux.HandleFunc("POST /api/chats/{id}/summary/generate", s.generateSummary)
	s.mux.HandleFunc("GET /api/chats/{id}/events", s.events)
	s.mux.HandleFunc("GET /api/chats/{id}/events-poll", s.pollEvents)
	s.mux.HandleFunc("GET /api/chats/{id}/run", s.runStatus)
	s.mux.HandleFunc("POST /api/chats/{id}/stop", s.stopRun)
	s.mux.HandleFunc("GET /api/chats/{id}/questions", s.listQuestions)
	s.mux.HandleFunc("POST /api/chats/{id}/questions/{qid}/answer", s.answerQuestion)

	s.mux.HandleFunc("GET /api/providers", s.listProviders)
	s.mux.HandleFunc("POST /api/providers", s.createProvider)
	s.mux.HandleFunc("PATCH /api/providers/{id}", s.updateProvider)
	s.mux.HandleFunc("DELETE /api/providers/{id}", s.deleteProvider)
	s.mux.HandleFunc("POST /api/providers/discover", s.discoverProviderModels)
	s.mux.HandleFunc("POST /api/providers/{id}/models/sync", s.syncProviderModels)
	s.mux.HandleFunc("GET /api/models", s.listModels)
	s.mux.HandleFunc("POST /api/models", s.createModel)
	s.mux.HandleFunc("PATCH /api/models/{id}", s.updateModel)
	s.mux.HandleFunc("DELETE /api/models/{id}", s.deleteModel)

	s.mux.HandleFunc("GET /api/settings/retry", s.getRetry)
	s.mux.HandleFunc("PUT /api/settings/retry", s.putRetry)
	s.mux.HandleFunc("POST /api/settings/retry/reset", s.resetRetry)
	s.mux.HandleFunc("GET /api/settings/database", s.getDatabase)
	s.mux.HandleFunc("PUT /api/settings/database", s.putDatabase)
	s.mux.HandleFunc("GET /api/ui-state", s.listUIState)
	s.mux.HandleFunc("PUT /api/ui-state", s.putUIState)

	s.mux.HandleFunc("GET /api/extensions", s.listExtensions)
	s.mux.HandleFunc("POST /api/extensions/reload", s.reloadExtensions)
	s.mux.HandleFunc("GET /api/extensions/{name}", s.getExtension)

	s.mux.HandleFunc("GET /api/knowledge", s.listKnowledge)
	s.mux.HandleFunc("GET /api/knowledge/all", s.listAllKnowledge)
	s.mux.HandleFunc("POST /api/knowledge", s.createKnowledge)
	s.mux.HandleFunc("GET /api/projects/{id}/knowledge", s.listProjectKnowledge)
	s.mux.HandleFunc("POST /api/projects/{id}/knowledge", s.createProjectKnowledge)
	s.mux.HandleFunc("PATCH /api/knowledge/{id}", s.updateKnowledge)
	s.mux.HandleFunc("PUT /api/knowledge/{id}", s.updateKnowledge)
	s.mux.HandleFunc("DELETE /api/knowledge/{id}", s.deleteKnowledge)
	s.mux.HandleFunc("GET /api/projects/{id}/knowledge/summary/status", s.knowledgeStatus)
	s.mux.HandleFunc("POST /api/projects/{id}/knowledge/summary", s.generateKnowledge)
	s.mux.HandleFunc("POST /api/projects/{id}/knowledge/generate", s.generateKnowledge)

	s.mux.HandleFunc("GET /api/skills", s.listSkills)
	s.mux.HandleFunc("POST /api/skills", s.createSkill)
	s.mux.HandleFunc("GET /api/skills/{name}", s.getSkill)
	s.mux.HandleFunc("PATCH /api/skills/{name}", s.updateSkill)
	s.mux.HandleFunc("DELETE /api/skills/{name}", s.deleteSkill)
	s.mux.HandleFunc("POST /api/skills/reload", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.skills.Discover()) })

	s.mux.HandleFunc("GET /api/mcp", s.listMCP)
	s.mux.HandleFunc("POST /api/mcp", s.createMCP)
	s.mux.HandleFunc("GET /api/mcp/{name}", s.getMCP)
	s.mux.HandleFunc("PATCH /api/mcp/{name}", s.updateMCP)
	s.mux.HandleFunc("DELETE /api/mcp/{name}", s.deleteMCP)
	s.mux.HandleFunc("POST /api/mcp/{name}/install", s.installMCP)
	s.mux.HandleFunc("POST /api/mcp/reload", s.reloadMCP)

	s.mux.HandleFunc("GET /api/lsp", s.listLSP)
	s.mux.HandleFunc("POST /api/lsp", s.createLSP)
	s.mux.HandleFunc("GET /api/lsp/{name}", s.getLSP)
	s.mux.HandleFunc("PATCH /api/lsp/{name}", s.updateLSP)
	s.mux.HandleFunc("DELETE /api/lsp/{name}", s.deleteLSP)
	s.mux.HandleFunc("POST /api/lsp/{name}/install", s.installLSP)
	s.mux.HandleFunc("POST /api/lsp/reload", s.reloadLSP)

	s.mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 404, map[string]string{"error": "unknown API route: " + r.Method + " " + r.URL.Path})
	})
	s.mux.HandleFunc("/", s.static)
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	projects, _ := s.store.ListProjects()
	writeJSON(w, 200, map[string]any{
		"ok": true, "name": "ks-agent", "version": "0.3.0",
		"projects": len(projects), "extensions": s.extensionListCount(),
		"skills": len(s.skills.List()), "mcpServers": len(s.mcp.List()), "lspServers": len(s.lsp.List()),
	})
}

func (s *Server) publicConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"maxSteps":      envInt("KS_MAX_STEPS", 0),
		"maxToolOutput": s.cfg.ToolOutputLimit,
		"dockerJail":    false,
		"projectsDir":   s.cfg.Workspace,
		"skillsDirs":    s.cfg.SkillsDirs,
		"mcpConfigPath": s.cfg.MCPFile,
		"lspConfigPath": s.cfg.LSPFile,
		"extensions":    s.extensionList(),
	})
}

func (s *Server) extensionList() []model.ExtensionInfo {
	if s.exts == nil {
		return []model.ExtensionInfo{}
	}
	return s.exts.List()
}

func (s *Server) extensionListCount() int {
	return len(s.extensionList())
}

func (s *Server) listExtensions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.extensionList())
}

func (s *Server) reloadExtensions(w http.ResponseWriter, r *http.Request) {
	if s.exts == nil {
		writeJSON(w, 200, []model.ExtensionInfo{})
		return
	}
	writeJSON(w, 200, s.exts.Reload())
}

func (s *Server) getExtension(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	for _, extension := range s.extensionList() {
		if extension.Name == name {
			writeJSON(w, 200, extension)
			return
		}
	}
	writeError(w, apperr.NotFound("extension not found"))
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSON(w, 404, map[string]string{"error": "not found"})
		return
	}
	// release builds embed the frontend; dev builds read from dist/ on disk.
	if fs := staticFS(); fs != nil {
		serveEmbeddedFS(w, r, fs)
		return
	}
	dist := s.cfg.DistDir
	if st, err := os.Stat(dist); err != nil || !st.IsDir() {
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = io.WriteString(w, "KS Agent API is running. Build the web UI with `npm run build`, or use `npm run dev:web`.\n")
			return
		}
		writeJSON(w, 404, map[string]string{"error": "not found"})
		return
	}
	clean := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
	target := filepath.Join(dist, clean)
	if clean == "." || clean == "" {
		target = filepath.Join(dist, "index.html")
	}
	if st, err := os.Stat(target); err != nil || st.IsDir() {
		target = filepath.Join(dist, "index.html")
	}
	http.ServeFile(w, r, target)
}

// staticFS returns an http.FileSystem over the embedded frontend when the
// release build tag is set, or nil when running from source/dev builds.
func staticFS() http.FileSystem {
	fs, err := embeddedSubFS()
	if err != nil {
		return nil
	}
	return fs
}

//go:build !release
func embeddedSubFS() (http.FileSystem, error) {
	return nil, nil
}

//go:build release
func embeddedSubFS() (http.FileSystem, error) {
	sub, err := fs.Sub(embedded.Dist, embedded.DistDirRoot)
	if err != nil {
		return nil, err
	}
	return http.FS(sub), nil
}

func serveEmbeddedFS(w http.ResponseWriter, r *http.Request, fs http.FileSystem) {
	if r.URL.Path == "/" {
		r.URL.Path = "/index.html"
	}
	clean := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
	target := clean
	if target == "." || target == "" {
		target = "index.html"
	}
	f, err := fs.Open(target)
	if err != nil {
		f, openErr := fs.Open("index.html")
		if openErr != nil {
			writeJSON(w, 404, map[string]string{"error": "not found"})
			return
		}
		defer f.Close()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		http.ServeContent(w, r, "index.html", f.(interface {
			Stat() (os.FileInfo, error)
		}).Stat(), f)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if st.IsDir() {
		f2, openErr := fs.Open(filepath.Join(target, "index.html"))
		if openErr != nil {
			writeJSON(w, 404, map[string]string{"error": "not found"})
			return
		}
		defer f2.Close()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		http.ServeContent(w, r, "index.html", f2.(interface {
			Stat() (os.FileInfo, error)
		}).Stat(), f2)
		return
	}
	http.ServeContent(w, r, target, st.ModTime(), f)
}

// Projects
func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.store.ListProjects()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, projects)
}

func (s *Server) directories(w http.ResponseWriter, r *http.Request) {
	requested := strings.TrimSpace(r.URL.Query().Get("path"))
	start := requested
	if start == "" {
		start, _ = os.UserHomeDir()
	}
	start = config.ExpandPath(start)
	real, err := filepath.EvalSymlinks(start)
	if err != nil {
		writeJSON(w, 404, map[string]string{"error": "Cannot open folder: " + err.Error()})
		return
	}
	st, err := os.Stat(real)
	if err != nil || !st.IsDir() {
		writeJSON(w, 400, map[string]string{"error": "Path is not a folder"})
		return
	}
	entries, err := os.ReadDir(real)
	if err != nil {
		writeJSON(w, 403, map[string]string{"error": "Cannot read folder: " + err.Error()})
		return
	}
	dirs := []map[string]string{}
	for _, entry := range entries {
		full := filepath.Join(real, entry.Name())
		isDir := entry.IsDir()
		if !isDir && entry.Type()&os.ModeSymlink != 0 {
			if info, err := os.Stat(full); err == nil {
				isDir = info.IsDir()
			}
		}
		if isDir {
			dirs = append(dirs, map[string]string{"name": entry.Name(), "path": full})
		}
	}
	sort.Slice(dirs, func(i, j int) bool { return strings.ToLower(dirs[i]["name"]) < strings.ToLower(dirs[j]["name"]) })
	truncated := len(dirs) > 500
	if truncated {
		dirs = dirs[:500]
	}
	parent := filepath.Dir(real)
	if parent == real {
		parent = ""
	}
	home, _ := os.UserHomeDir()
	writeJSON(w, 200, map[string]any{
		"path": real, "parent": nullableString(parent), "directories": dirs,
		"truncated": truncated, "home": home, "projectsDir": s.cfg.Workspace, "root": s.cfg.Root,
	})
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	name := safeName(body["name"])
	if name == "" {
		writeJSON(w, 400, map[string]string{"error": "name is required (max 100 chars)"})
		return
	}
	mode := strVal(body["mode"])
	if mode != "link" && mode != "copy" && mode != "move" {
		mode = "new"
	}
	projects, _ := s.store.ListProjects()
	pathTaken := func(target string) bool {
		abs, _ := filepath.Abs(target)
		for _, p := range projects {
			pa, _ := filepath.Abs(p.Path)
			if pa == abs {
				return true
			}
		}
		return false
	}
	var target string
	if mode == "new" {
		var err error
		target, err = s.destination(body["path"], name)
		if err != nil {
			writeError(w, err)
			return
		}
		if pathTaken(target) {
			writeError(w, apperr.Conflict("a project already uses this path"))
			return
		}
		if err := os.MkdirAll(target, 0o755); err != nil {
			writeError(w, apperr.BadRequest("cannot create project folder: %v", err))
			return
		}
	} else {
		source := ""
		if raw, ok := body["sourcePath"].(string); ok {
			source = config.ExpandPath(raw)
		}
		if source == "" {
			writeError(w, apperr.BadRequest("choose an existing project folder"))
			return
		}
		real, err := filepath.EvalSymlinks(source)
		if err != nil {
			writeError(w, apperr.NotFound("project folder not found: %s", source))
			return
		}
		st, err := os.Stat(real)
		if err != nil || !st.IsDir() {
			writeError(w, apperr.BadRequest("project path is not a folder"))
			return
		}
		if real == string(filepath.Separator) {
			writeError(w, apperr.BadRequest("the filesystem root cannot be used as a project"))
			return
		}
		if mode == "link" {
			if real == s.cfg.Workspace {
				writeError(w, apperr.BadRequest("the projects directory itself cannot be a project"))
				return
			}
			if pathTaken(real) {
				writeError(w, apperr.Conflict("a project already uses this path"))
				return
			}
			target = real
		} else {
			target, err = s.destination(body["path"], filepath.Base(real))
			if err != nil {
				writeError(w, err)
				return
			}
			if pathTaken(target) {
				writeError(w, apperr.Conflict("a project already uses this path"))
				return
			}
			if target == real {
				writeError(w, apperr.BadRequest("project destination is the same as the source folder"))
				return
			}
			if isInside(real, target) {
				writeError(w, apperr.BadRequest("project destination cannot be inside the source folder"))
				return
			}
			if st, err := os.Stat(target); err == nil {
				if !st.IsDir() {
					writeError(w, apperr.Conflict("project destination already exists and is not a folder"))
					return
				}
				entries, _ := os.ReadDir(target)
				if len(entries) > 0 {
					writeError(w, apperr.Conflict("project destination already exists and is not empty"))
					return
				}
				_ = os.Remove(target)
			}
			if mode == "move" {
				for _, p := range projects {
					if filepath.Clean(p.Path) == filepath.Clean(real) || isInside(real, p.Path) {
						writeError(w, apperr.Conflict("cannot move this folder because it contains the registered project %q", p.Name))
						return
					}
				}
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				writeError(w, apperr.BadRequest("cannot create destination: %v", err))
				return
			}
			if mode == "move" {
				if err := os.Rename(real, target); err != nil {
					if err := copyTree(real, target); err != nil {
						writeError(w, apperr.BadRequest("could not move the project folder: %v", err))
						return
					}
					_ = os.RemoveAll(real)
				}
			} else if err := copyTree(real, target); err != nil {
				_ = os.RemoveAll(target)
				writeError(w, apperr.BadRequest("could not copy the project folder: %v", err))
				return
			}
		}
	}
	project, err := s.store.CreateProject(name, target)
	if err != nil {
		writeError(w, err)
		return
	}
	_, _ = s.store.CreateChat(project.ID, "New chat", nil)
	if s.exts != nil {
		go func() {
			s.exts.RunHook(context.Background(), "project.open", project.Path, map[string]any{
				"projectId": project.ID,
				"name":      name,
			})
		}()
	}
	writeJSON(w, 201, project)
}

func (s *Server) destination(requested any, fallback string) (string, error) {
	rel := strings.TrimSpace(strVal(requested))
	if rel == "" {
		rel = fallback
	}
	clean, err := fsx.CleanRelative(rel)
	if err != nil {
		return "", apperr.BadRequest("project destination must stay inside the projects directory")
	}
	if clean == "" {
		clean = fallback
	}
	target := filepath.Join(s.cfg.Workspace, filepath.FromSlash(clean))
	target, _ = filepath.Abs(target)
	if !isInside(s.cfg.Workspace, target) || samePath(target, s.cfg.Workspace) {
		return "", apperr.BadRequest("project destination must stay inside the projects directory")
	}
	return target, nil
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	deleteFolder := r.URL.Query().Get("deleteFolder") == "true"
	s.terminal.KillProject(project.ID)
	s.preview.Stop(project.ID)
	if s.android != nil {
		s.android.Stop(project.ID)
	}
	if err := s.store.DeleteProject(project.ID); err != nil {
		writeError(w, err)
		return
	}
	if deleteFolder && isInside(s.cfg.Workspace, project.Path) && !samePath(project.Path, s.cfg.Workspace) {
		_ = os.RemoveAll(project.Path)
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// Helpers
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, err error) {
	status := 500
	var appErr *apperr.Error
	if errors.As(err, &appErr) {
		status = appErr.Status
		err = appErr
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, out any) bool {
	defer r.Body.Close()
	data, err := io.ReadAll(io.LimitReader(r.Body, 16*1024*1024))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": "cannot read request body"})
		return false
	}
	if err := json.Unmarshal(data, out); err != nil {
		writeJSON(w, 400, map[string]string{"error": "JSON body required"})
		return false
	}
	return true
}

func strVal(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func boolVal(v any) bool {
	b, _ := v.(bool)
	return b
}

func intVal(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case json.Number:
		value, _ := n.Int64()
		return int(value)
	}
	return 0
}

func nonNegativeIntVal(v any) int {
	n := intVal(v)
	if n < 0 {
		return 0
	}
	return n
}

func safeName(v any) string {
	text := strings.TrimSpace(strVal(v))
	if text == "" || len(text) > 100 || strings.ContainsRune(text, 0) {
		return ""
	}
	return text
}

func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func isInside(root, child string) bool {
	ar, _ := filepath.Abs(root)
	ac, _ := filepath.Abs(child)
	rel, err := filepath.Rel(ar, ac)
	return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
}

func samePath(a, b string) bool {
	aa, _ := filepath.Abs(a)
	bb, _ := filepath.Abs(b)
	return aa == bb
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
}

func envInt(key string, fallback int) int {
	text := strings.TrimSpace(os.Getenv(key))
	if text == "" {
		return fallback
	}
	var v int
	if _, err := fmt.Sscanf(text, "%d", &v); err != nil || v <= 0 {
		return fallback
	}
	return v
}
