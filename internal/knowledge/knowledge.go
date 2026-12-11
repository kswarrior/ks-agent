package knowledge

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"ks-agent/internal/apperr"
	"ks-agent/internal/model"
	"ks-agent/internal/store"
)

type Completer func(ctx context.Context, project model.Project, modelID, system, user string) (string, error)

type Service struct {
	store *store.Store
	mu    sync.Mutex
	jobs  map[string]model.KnowledgeJob
	run   Completer
}

func New(st *store.Store) *Service {
	return &Service{store: st, jobs: map[string]model.KnowledgeJob{}}
}

func (s *Service) SetCompleter(run Completer) { s.run = run }

func (s *Service) Status(projectID string) *model.KnowledgeJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	job, ok := s.jobs[projectID]
	if !ok {
		return nil
	}
	copy := job
	return &copy
}

func (s *Service) Start(project model.Project, modelID string) (*model.KnowledgeJob, error) {
	if strings.TrimSpace(modelID) == "" {
		return nil, apperr.BadRequest("modelId is required")
	}
	if s.run == nil {
		return nil, apperr.BadRequest("agent engine is not available")
	}
	s.mu.Lock()
	if job, ok := s.jobs[project.ID]; ok && job.Status == model.KnowledgeJobRunning {
		s.mu.Unlock()
		return nil, apperr.Conflict("a knowledge generation job is already running")
	}
	job := model.KnowledgeJob{ID: store.NewID(), ProjectID: project.ID, ModelID: modelID, Status: model.KnowledgeJobRunning, StartedAt: store.Now()}
	s.jobs[project.ID] = job
	s.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		content, err := s.run(ctx, project, modelID, knowledgeSystemPrompt, s.projectTranscript(project.Path))
		s.mu.Lock()
		current := s.jobs[project.ID]
		current.FinishedAt = store.Now()
		current.Status = model.KnowledgeJobCompleted
		if err != nil {
			current.Status = model.KnowledgeJobError
			current.Error = err.Error()
			s.jobs[project.ID] = current
			s.mu.Unlock()
			return
		}
		current.EntryID = ""
		s.jobs[project.ID] = current
		s.mu.Unlock()
		title := "Project summary - " + project.Name
		entry, err := s.store.CreateKnowledge(model.KnowledgeEntry{
			Scope: model.KnowledgeProject, ProjectID: &project.ID, Title: title,
			Content: strings.TrimSpace(content), Enabled: true, Source: model.KnowledgeGenerated,
		})
		s.mu.Lock()
		current = s.jobs[project.ID]
		if err != nil {
			current.Status = model.KnowledgeJobError
			current.Error = err.Error()
		} else {
			current.EntryID = entry.ID
			current.Status = model.KnowledgeJobCompleted
		}
		current.FinishedAt = store.Now()
		s.jobs[project.ID] = current
		s.mu.Unlock()
	}()
	return &job, nil
}

func (s *Service) projectTranscript(root string) string {
	type fileItem struct {
		path string
		size int64
	}
	files := []fileItem{}
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (name == ".git" || name == "node_modules" || name == "dist" || name == "build" || name == "target" || name == ".next" || name == "vendor" || name == "__pycache__") {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 256*1024 {
			return nil
		}
		files = append(files, fileItem{path: path, size: info.Size()})
		return nil
	})
	sort.Slice(files, func(i, j int) bool {
		pi := strings.Count(files[i].path, string(filepath.Separator))
		pj := strings.Count(files[j].path, string(filepath.Separator))
		if pi != pj {
			return pi < pj
		}
		return files[i].path < files[j].path
	})
	var b strings.Builder
	limit := 120000
	read := 0
	first := []string{}
	for _, item := range files {
		rel, _ := filepath.Rel(root, item.path)
		first = append(first, filepath.ToSlash(rel))
		if read >= limit || len(first) > 400 {
			continue
		}
		data, err := os.ReadFile(item.path)
		if err != nil {
			continue
		}
		text := string(data)
		if strings.ContainsRune(text, 0) {
			continue
		}
		if len(text) > 6000 {
			text = text[:6000] + "\n[...truncated]"
		}
		piece := fmt.Sprintf("\n\n--- FILE: %s ---\n%s", filepath.ToSlash(rel), text)
		if read+len(piece) > limit {
			piece = piece[:limit-read]
		}
		b.WriteString(piece)
		read += len(piece)
	}
	return "Project files:\n" + strings.Join(first, "\n") + b.String()
}

const knowledgeSystemPrompt = `You are KS Agent. Write durable project knowledge for future coding sessions.

Produce concise Markdown with these sections:
# Overview
# Architecture
# Key paths
# Commands
# Conventions
# Risks and gotchas

Only state facts supported by the supplied files. Do not invent commands, APIs or behavior. Keep it under 3500 words.`
