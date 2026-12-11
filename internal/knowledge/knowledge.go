package knowledge

import (
	"context"
	"encoding/json"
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

type OverrideCompleter func(ctx context.Context, project model.Project, modelID, system, user string, provider *model.Provider, mdl *model.ModelEntry) (string, error)

type Service struct {
	store   *store.Store
	mu      sync.Mutex
	jobs    map[string]model.KnowledgeJob
	run     Completer
	runWith OverrideCompleter
}

func New(st *store.Store) *Service {
	return &Service{store: st, jobs: map[string]model.KnowledgeJob{}}
}

func (s *Service) SetCompleter(run Completer) { s.run = run }

func (s *Service) SetOverrideCompleter(run OverrideCompleter) { s.runWith = run }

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
	return s.StartWithOverride(project, modelID, nil, nil)
}

func (s *Service) StartWithOverride(project model.Project, modelID string, provider *model.Provider, mdl *model.ModelEntry) (*model.KnowledgeJob, error) {
	s.mu.Lock()
	if job, ok := s.jobs[project.ID]; ok && job.Status == model.KnowledgeJobRunning {
		s.mu.Unlock()
		return nil, apperr.Conflict("a knowledge generation job is already running")
	}
	job := model.KnowledgeJob{ID: store.NewID(), ProjectID: project.ID, ModelID: strings.TrimSpace(modelID), Status: model.KnowledgeJobRunning, StartedAt: store.Now()}
	s.jobs[project.ID] = job
	s.mu.Unlock()

	var providerCopy *model.Provider
	var modelCopy *model.ModelEntry
	if provider != nil && mdl != nil {
		p := *provider
		m := *mdl
		providerCopy, modelCopy = &p, &m
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		entry, err := s.GenerateWithOverride(ctx, project, strings.TrimSpace(modelID), providerCopy, modelCopy)
		s.mu.Lock()
		current := s.jobs[project.ID]
		current.FinishedAt = store.Now()
		if err != nil {
			current.Status = model.KnowledgeJobError
			if ctx.Err() != nil {
				current.Error = "project summary generation timed out"
			} else {
				current.Error = err.Error()
			}
		} else {
			current.EntryID = entry.ID
			current.Status = model.KnowledgeJobCompleted
		}
		s.jobs[project.ID] = current
		s.mu.Unlock()
	}()
	return &job, nil
}

func (s *Service) Generate(ctx context.Context, project model.Project, modelID string) (*model.KnowledgeEntry, error) {
	return s.GenerateWithOverride(ctx, project, modelID, nil, nil)
}

func (s *Service) GenerateWithOverride(ctx context.Context, project model.Project, modelID string, provider *model.Provider, mdl *model.ModelEntry) (*model.KnowledgeEntry, error) {
	snapshot := scanProject(project.Path)
	content := deterministicSummary(project, snapshot)
	modelID = strings.TrimSpace(modelID)
	if modelID != "" {
		user := fmt.Sprintf("Project name: %s\nProject root: %s\n\n## Project snapshot\n%s\n\nWrite the project knowledge summary now.", project.Name, project.Path, snapshot.Text)
		var generated string
		var err error
		if provider != nil && mdl != nil {
			if s.runWith == nil {
				return nil, apperr.BadRequest("agent engine is not available")
			}
			generated, err = s.runWith(ctx, project, modelID, knowledgeSystemPrompt, user, provider, mdl)
		} else {
			if s.run == nil {
				return nil, apperr.BadRequest("agent engine is not available")
			}
			generated, err = s.run(ctx, project, modelID, knowledgeSystemPrompt, user)
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		} else if strings.TrimSpace(generated) != "" {
			content = strings.TrimSpace(generated)
		}
	}
	content = truncateKnowledge(content)
	entries, _ := s.store.ListKnowledge(model.KnowledgeProject, project.ID)
	for _, entry := range entries {
		if entry.Source == model.KnowledgeGenerated {
			return s.store.UpdateKnowledge(entry.ID, "Project summary", content, nil)
		}
	}
	return s.store.CreateKnowledge(model.KnowledgeEntry{
		Scope: model.KnowledgeProject, ProjectID: &project.ID, Title: "Project summary",
		Content: content, Enabled: true, Source: model.KnowledgeGenerated,
	})
}

func truncateKnowledge(value string) string {
	text := strings.TrimSpace(value)
	if len(text) > maxKnowledgeChars {
		text = text[:maxKnowledgeChars] + "\n[... truncated]"
	}
	return text
}

const (
	maxScannedFiles   = 1200
	maxScanDepth      = 8
	maxTreeLines      = 280
	maxSnapshotChars  = 70000
	maxKeyFileChars   = 10000
	maxKnowledgeChars = 20000
)

var skipDirs = map[string]bool{
	".git": true, ".hg": true, ".svn": true, ".cache": true, ".turbo": true,
	".next": true, ".nuxt": true, ".output": true, ".parcel-cache": true,
	".pytest_cache": true, ".mypy_cache": true, ".venv": true, "venv": true,
	"env": true, "__pycache__": true, "node_modules": true, "dist": true,
	"dist-server": true, "build": true, "coverage": true, "target": true,
	"vendor": true, "obj": true, "bin": true, ".idea": true, ".vscode": true,
}

var keyFilesList = []string{
	"package.json", "tsconfig.json", "vite.config.ts", "vite.config.js",
	"next.config.js", "next.config.mjs", "nuxt.config.ts", "svelte.config.js",
	"README.md", "README", "AGENTS.md", "plan.md", "pyproject.toml",
	"requirements.txt", "setup.py", "Pipfile", "go.mod", "Cargo.toml",
	"pom.xml", "build.gradle", "build.gradle.kts", "settings.gradle",
	"composer.json", "Gemfile", "mix.exs", "pubspec.yaml", "Dockerfile",
	"docker-compose.yml", "docker-compose.yaml", "Makefile", ".env.example",
}

type extensionCount struct {
	Extension string
	Count     int
}

type keyFile struct {
	File    string
	Content string
}

type projectSnapshot struct {
	FileCount  int
	DirCount   int
	Extensions []extensionCount
	Tree       string
	KeyFiles   []keyFile
	Text       string
}

type scanItem struct {
	absolute string
	relative string
	depth    int
}

func scanProject(root string) projectSnapshot {
	files := []string{}
	directories := []string{}
	extensionCounts := map[string]int{}
	dirCount := 0
	queue := []scanItem{{absolute: root, relative: "", depth: 0}}
	for len(queue) > 0 && len(files) < maxScannedFiles {
		current := queue[0]
		queue = queue[1:]
		entries, err := os.ReadDir(current.absolute)
		if err != nil {
			continue
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			if len(files) >= maxScannedFiles {
				break
			}
			if entry.Type()&fs.ModeSymlink != 0 {
				continue
			}
			absolute := filepath.Join(current.absolute, entry.Name())
			relative := entry.Name()
			if current.relative != "" {
				relative = current.relative + "/" + entry.Name()
			}
			if entry.IsDir() {
				if skipDirs[entry.Name()] || current.depth >= maxScanDepth {
					continue
				}
				dirCount++
				directories = append(directories, relative)
				queue = append(queue, scanItem{absolute: absolute, relative: relative, depth: current.depth + 1})
			} else if entry.Type().IsRegular() {
				files = append(files, relative)
				extensionCounts[extensionOf(relative)]++
			}
		}
	}
	sort.Strings(files)
	sort.Strings(directories)
	extensions := make([]extensionCount, 0, len(extensionCounts))
	for extension, count := range extensionCounts {
		extensions = append(extensions, extensionCount{Extension: extension, Count: count})
	}
	sort.Slice(extensions, func(i, j int) bool {
		if extensions[i].Count != extensions[j].Count {
			return extensions[i].Count > extensions[j].Count
		}
		return extensions[i].Extension < extensions[j].Extension
	})
	treeLines := make([]string, 0, maxTreeLines+1)
	for i, file := range files {
		if i >= maxTreeLines {
			treeLines = append(treeLines, fmt.Sprintf("- ... %d more files", len(files)-maxTreeLines))
			break
		}
		treeLines = append(treeLines, "- "+file)
	}
	tree := strings.Join(treeLines, "\n")
	keyFiles := []keyFile{}
	keyBudget := maxSnapshotChars - len(tree) - 4000
	for _, file := range keyFilesList {
		if keyBudget <= 500 {
			break
		}
		info, err := os.Stat(filepath.Join(root, file))
		if err != nil || !info.Mode().IsRegular() || info.Size() > 500000 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, file))
		if err != nil || strings.ContainsRune(string(data), 0) {
			continue
		}
		limit := maxKeyFileChars
		if keyBudget < limit {
			limit = keyBudget
		}
		content := string(data)
		if len(content) > limit {
			content = content[:limit] + "\n[... truncated]"
		}
		keyFiles = append(keyFiles, keyFile{File: file, Content: content})
		keyBudget -= len(content)
	}
	directoryPreview := []string{}
	for i, dir := range directories {
		if i >= 80 {
			break
		}
		directoryPreview = append(directoryPreview, "- "+dir+"/")
	}
	if len(directoryPreview) == 0 {
		directoryPreview = []string{"- (root only)"}
	}
	if len(treeLines) == 0 {
		treeLines = []string{"- (empty project)"}
	}
	fileTypePreview := []string{}
	for i, entry := range extensions {
		if i >= 15 {
			break
		}
		fileTypePreview = append(fileTypePreview, fmt.Sprintf("%s (%d)", entry.Extension, entry.Count))
	}
	fileTypes := strings.Join(fileTypePreview, ", ")
	if fileTypes == "" {
		fileTypes = "none"
	}
	scanned := fmt.Sprintf("%d", len(files))
	if len(files) >= maxScannedFiles {
		scanned += "+"
	}
	lines := []string{
		"Files scanned: " + scanned,
		fmt.Sprintf("Directories: %d", dirCount),
		"File types: " + fileTypes,
		"",
		"Directories:",
		strings.Join(directoryPreview, "\n"),
		"",
		"Files:",
		strings.Join(treeLines, "\n"),
		"",
		"Key file contents:",
	}
	for _, file := range keyFiles {
		lines = append(lines, "--- "+file.File+" ---\n"+file.Content)
	}
	text := strings.Join(lines, "\n")
	if len(text) > maxSnapshotChars {
		text = text[:maxSnapshotChars]
	}
	return projectSnapshot{FileCount: len(files), DirCount: dirCount, Extensions: extensions, Tree: tree, KeyFiles: keyFiles, Text: text}
}

func extensionOf(file string) string {
	extension := strings.ToLower(filepath.Ext(file))
	if extension != "" {
		return extension
	}
	base := strings.ToLower(filepath.Base(file))
	if strings.HasPrefix(base, ".") {
		return base
	}
	return "(none)"
}

func deterministicSummary(project model.Project, snapshot projectSnapshot) string {
	topExtensions := []string{}
	for _, entry := range snapshot.Extensions {
		if entry.Extension == "(none)" {
			continue
		}
		topExtensions = append(topExtensions, fmt.Sprintf("`%s` (%d)", entry.Extension, entry.Count))
		if len(topExtensions) >= 8 {
			break
		}
	}
	keyFileLines := []string{}
	for _, entry := range snapshot.KeyFiles {
		keyFileLines = append(keyFileLines, "- "+entry.File)
	}
	if len(keyFileLines) == 0 {
		keyFileLines = []string{"- (no standard project files found)"}
	}
	structure := "- (empty project)"
	if snapshot.Tree != "" {
		treeParts := strings.Split(snapshot.Tree, "\n")
		if len(treeParts) > 40 {
			treeParts = treeParts[:40]
		}
		structure = strings.Join(treeParts, "\n")
	}
	scripts := [][2]string{}
	packages := []string{}
	for _, entry := range snapshot.KeyFiles {
		if entry.File != "package.json" {
			continue
		}
		var parsed struct {
			Scripts         map[string]string `json:"scripts"`
			Dependencies    map[string]any    `json:"dependencies"`
			DevDependencies map[string]any    `json:"devDependencies"`
		}
		if json.Unmarshal([]byte(entry.Content), &parsed) != nil {
			break
		}
		scriptNames := make([]string, 0, len(parsed.Scripts))
		for name := range parsed.Scripts {
			scriptNames = append(scriptNames, name)
		}
		sort.Strings(scriptNames)
		for _, name := range scriptNames {
			if len(scripts) >= 12 {
				break
			}
			scripts = append(scripts, [2]string{name, parsed.Scripts[name]})
		}
		for name := range parsed.Dependencies {
			packages = append(packages, name)
		}
		for name := range parsed.DevDependencies {
			packages = append(packages, name)
		}
		sort.Strings(packages)
		if len(packages) > 15 {
			packages = packages[:15]
		}
		break
	}
	buildLines := []string{}
	if len(scripts) > 0 {
		for _, script := range scripts {
			buildLines = append(buildLines, fmt.Sprintf("- `npm run %s`: %s", script[0], script[1]))
		}
	} else if len(snapshot.KeyFiles) > 0 && hasKeyFile(snapshot.KeyFiles, "package.json") {
		buildLines = append(buildLines, "- package.json is present but its scripts could not be read.")
	} else {
		buildLines = append(buildLines, "- No package.json scripts were detected.")
	}
	if hasKeyFile(snapshot.KeyFiles, "Dockerfile") {
		buildLines = append(buildLines, "- A Dockerfile is present.")
	}
	packageLine := ""
	if len(packages) > 0 {
		packageLine = "\nKey packages: " + strings.Join(packages, ", ") + "."
	}
	techStack := "No common source file types were detected."
	if len(topExtensions) > 0 {
		techStack = "Detected file types: " + strings.Join(topExtensions, ", ") + "."
	}
	return fmt.Sprintf(`## Overview
%s is a project at %s. The scan found %d files in %d directories.

## Tech Stack
%s%s

## Structure
%s

## Build and Run
%s

## Key Files
%s

## Conventions
- Follow the existing file layout and naming shown above.
- Read a file before editing it; do not assume contents from this summary.

## Important Notes
- This summary was generated from the project tree and key configuration files.
- Generated %s. Refresh it after large structural changes.`,
		project.Name, project.Path, snapshot.FileCount, snapshot.DirCount,
		techStack, packageLine, structure, strings.Join(buildLines, "\n"),
		strings.Join(keyFileLines, "\n"), time.Now().UTC().Format(time.RFC3339Nano))
}

func hasKeyFile(files []keyFile, name string) bool {
	for _, file := range files {
		if file.File == name {
			return true
		}
	}
	return false
}

const knowledgeSystemPrompt = `You maintain persistent project knowledge for a coding agent.

Write a factual, compact handoff that lets another chat work in this project without re-exploring everything. Use Markdown with these sections:

## Overview
## Tech Stack
## Structure
## Build and Run
## Key Files
## Conventions
## Important Notes

Rules:
- Use only evidence from the provided project snapshot. Do not invent scripts, paths, commands or dependencies.
- Mention exact paths, package scripts, frameworks and entry points when present.
- Call out missing or ambiguous information explicitly.
- Do not include large code blocks or secrets.
- Keep it under 1200 words.`
