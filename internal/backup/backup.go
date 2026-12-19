package backup

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"ks-agent/internal/apperr"
	"ks-agent/internal/model"
	"ks-agent/internal/store"
)

const (
	manifestName    = ".ks-agent-backup.json"
	maxBackupBytes  = 512 * 1024 * 1024
	maxRestoreBytes = 1024 * 1024 * 1024
)

type manifest struct {
	Format        string         `json:"format"`
	Version       int            `json:"version"`
	CreatedAt     int64          `json:"createdAt"`
	IncludesChats bool           `json:"includesChats"`
	Project       map[string]any `json:"project"`
	Chats         []manifestChat `json:"chats"`
}

type manifestChat struct {
	ID        string            `json:"id"`
	Title     string            `json:"title"`
	ModelID   *string           `json:"modelId"`
	CreatedAt int64             `json:"createdAt"`
	UpdatedAt int64             `json:"updatedAt"`
	Messages  []manifestMessage `json:"messages"`
	Summary   *manifestSummary  `json:"summary"`
}

type manifestMessage struct {
	ID               string           `json:"id"`
	Role             string           `json:"role"`
	Content          string           `json:"content"`
	Reasoning        string           `json:"reasoning,omitempty"`
	ToolCalls        []model.ToolCall `json:"toolCalls"`
	ToolCallID       *string          `json:"toolCallId"`
	ModelID          *string          `json:"modelId"`
	DurationMS       *int64           `json:"durationMs"`
	CompletionTokens *int64           `json:"completionTokens,omitempty"`
	GenerationMS     *int64           `json:"generationMs,omitempty"`
	CreatedAt        int64            `json:"createdAt"`
}

type manifestSummary struct {
	Summary          string `json:"summary"`
	CoveredMessageID string `json:"coveredMessageId"`
	UpdatedAt        int64  `json:"updatedAt"`
}

type Service struct {
	Store *store.Store
}

func (s *Service) List(projectID string) ([]model.Backup, error) {
	return s.Store.ListBackups(projectID)
}

func (s *Service) Create(project model.Project, body map[string]any) (*model.Backup, error) {
	includeChats, _ := body["includesChats"].(bool)
	if v, ok := body["includeChats"].(bool); ok {
		includeChats = v
	}
	location := strings.TrimSpace(str(body["location"]))
	if location == "" {
		location = strings.TrimSpace(str(body["directory"]))
	}
	dir, err := resolveBackupDirectory(project, location)
	if err != nil {
		return nil, err
	}
	name := sanitizeName(str(body["name"]))
	if name == "" {
		name = projectSlug(project.Name) + "-backup-" + time.Now().UTC().Format("2006-01-02-15-04-05") + ".zip"
	}
	dest := filepath.Join(dir, name)
	if _, err := os.Stat(dest); err == nil {
		return nil, apperr.Conflict("a backup named %q already exists", name)
	}
	m := manifest{
		Format: "ks-agent-backup", Version: 1, CreatedAt: store.Now(), IncludesChats: includeChats,
		Project: map[string]any{"id": project.ID, "name": project.Name, "path": project.Path},
		Chats:   []manifestChat{},
	}
	if includeChats {
		chats, _ := s.Store.ListChats(project.ID)
		for _, chat := range chats {
			mc := manifestChat{ID: chat.ID, Title: chat.Title, ModelID: chat.ModelID, CreatedAt: chat.CreatedAt, UpdatedAt: chat.UpdatedAt, Messages: []manifestMessage{}}
			msgs, _ := s.Store.ListMessages(chat.ID)
			for _, msg := range msgs {
				mc.Messages = append(mc.Messages, manifestMessage{ID: msg.ID, Role: msg.Role, Content: msg.Content, Reasoning: msg.Reasoning, ToolCalls: msg.ToolCalls, ToolCallID: msg.ToolCallID, ModelID: msg.ModelID, DurationMS: msg.DurationMS, CompletionTokens: msg.CompletionTokens, GenerationMS: msg.GenerationMS, CreatedAt: msg.CreatedAt})
			}
			if summary, _ := s.Store.GetChatSummary(chat.ID); summary != nil {
				mc.Summary = &manifestSummary{Summary: summary.Summary, CoveredMessageID: summary.CoveredMessageID, UpdatedAt: summary.UpdatedAt}
			}
			m.Chats = append(m.Chats, mc)
		}
	}
	excluded := map[string]bool{}
	if existing, err := s.Store.ListBackups(project.ID); err == nil {
		for _, b := range existing {
			excluded[filepath.Clean(b.Path)] = true
		}
	}
	if err := writeZip(project.Path, dest, &m, excluded); err != nil {
		_ = os.Remove(dest)
		return nil, err
	}
	st, err := os.Stat(dest)
	if err != nil {
		return nil, err
	}
	b, err := s.Store.CreateBackup(model.Backup{
		ProjectID: project.ID, Name: name, Path: dest, Size: st.Size(),
		IncludesChats: includeChats, Source: model.BackupCreated,
	})
	if err != nil {
		return nil, err
	}
	b.Exists = true
	return b, nil
}

func (s *Service) Upload(project model.Project, name, location string, r io.Reader) (*model.Backup, error) {
	dir, err := resolveBackupDirectory(project, location)
	if err != nil {
		return nil, err
	}
	name = sanitizeName(name)
	if name == "" {
		name = projectSlug(project.Name) + "-backup-" + time.Now().UTC().Format("2006-01-02-15-04-05") + ".zip"
	}
	dest := uniqueBackupPath(dir, name)
	f, err := os.Create(dest)
	if err != nil {
		return nil, apperr.BadRequest("cannot save uploaded backup: %v", err)
	}
	written, err := io.Copy(f, io.LimitReader(r, maxBackupBytes+1))
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		os.Remove(dest)
		return nil, apperr.BadRequest("cannot save uploaded backup")
	}
	if written == 0 {
		os.Remove(dest)
		return nil, apperr.BadRequest("the backup file is empty")
	}
	if written > maxBackupBytes {
		os.Remove(dest)
		return nil, apperr.New(413, "the backup file exceeds the 512 MB limit")
	}
	chats, _, err := readManifest(dest)
	if err != nil {
		os.Remove(dest)
		return nil, apperr.BadRequest("the selected file is not a valid ZIP backup")
	}
	b, err := s.Store.CreateBackup(model.Backup{ProjectID: project.ID, Name: filepath.Base(dest), Path: dest, Size: written, IncludesChats: chats, Source: model.BackupUploaded})
	if err != nil {
		return nil, err
	}
	b.Exists = true
	return b, nil
}

func (s *Service) FromURL(project model.Project, rawURL, name, location string) (*model.Backup, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, apperr.BadRequest("backup URL is required")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, apperr.BadRequest("backup URL is invalid")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, apperr.BadRequest("backup URL must use http or https")
	}
	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Get(rawURL)
	if err != nil {
		return nil, apperr.New(502, "could not download backup: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, apperr.New(502, "backup download failed (HTTP %d)", resp.StatusCode)
	}
	if resp.ContentLength > maxBackupBytes {
		return nil, apperr.New(413, "the backup file exceeds the 512 MB limit")
	}
	if strings.TrimSpace(name) == "" {
		name = remoteFileName(parsed, resp.Header.Get("Content-Disposition"), defaultBackupName(project.Name))
	}
	return s.Upload(project, name, location, resp.Body)
}

func (s *Service) Delete(projectID, id string) error {
	b, err := s.Store.GetBackup(id)
	if err != nil {
		return err
	}
	if b.ProjectID != projectID {
		return apperr.NotFound("backup not found")
	}
	if err := os.Remove(b.Path); err != nil && !os.IsNotExist(err) {
		return apperr.BadRequest("cannot remove backup file: %v", err)
	}
	return s.Store.DeleteBackup(id)
}

func (s *Service) Restore(project model.Project, id string) (*model.BackupRestoreResult, error) {
	b, err := s.Store.GetBackup(id)
	if err != nil {
		return nil, err
	}
	if b.ProjectID != project.ID {
		return nil, apperr.NotFound("backup not found")
	}
	files, m, err := extractZip(project.Path, b.Path)
	if err != nil {
		return nil, err
	}
	chats, messages := 0, 0
	if m != nil && m.IncludesChats {
		chatList := make([]model.Chat, 0, len(m.Chats))
		msgList := []model.Message{}
		summaries := map[string]model.ChatSummary{}
		for _, mc := range m.Chats {
			chatList = append(chatList, model.Chat{ID: mc.ID, ProjectID: project.ID, Title: mc.Title, ModelID: mc.ModelID, CreatedAt: mc.CreatedAt, UpdatedAt: mc.UpdatedAt})
			for _, msg := range mc.Messages {
				msgList = append(msgList, model.Message{ID: msg.ID, ChatID: mc.ID, Role: msg.Role, Content: msg.Content, Reasoning: msg.Reasoning, ToolCalls: msg.ToolCalls, ToolCallID: msg.ToolCallID, ModelID: msg.ModelID, DurationMS: msg.DurationMS, CompletionTokens: msg.CompletionTokens, GenerationMS: msg.GenerationMS, CreatedAt: msg.CreatedAt})
			}
			if mc.Summary != nil && strings.TrimSpace(mc.Summary.Summary) != "" {
				summaries[mc.ID] = model.ChatSummary{ChatID: mc.ID, Summary: mc.Summary.Summary, CoveredMessageID: mc.Summary.CoveredMessageID, UpdatedAt: mc.Summary.UpdatedAt}
			}
		}
		var err error
		chats, messages, err = s.Store.ImportChats(project.ID, chatList, msgList, summaries)
		if err != nil {
			return nil, err
		}
	}
	return &model.BackupRestoreResult{OK: true, Files: files, Chats: chats, Messages: messages}, nil
}

func writeZip(root, dest string, m *manifest, excluded map[string]bool) error {
	tmp := dest + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	var total int64
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		clean := filepath.Clean(path)
		if rel == manifestName || clean == filepath.Clean(dest) || clean == filepath.Clean(tmp) || excluded[clean] {
			return nil
		}
		if d.IsDir() {
			_, err := zw.Create(rel + "/")
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		total += info.Size()
		if total > maxBackupBytes {
			return apperr.New(413, "project is too large to back up (over 512 MB)")
		}
		header, _ := zip.FileInfoHeader(info)
		header.Name = rel
		header.Method = zip.Deflate
		w, err := zw.CreateHeader(header)
		if err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer in.Close()
		_, err = io.Copy(w, in)
		return err
	})
	if err == nil {
		data, _ := json.MarshalIndent(m, "", "  ")
		w, werr := zw.Create(manifestName)
		if werr == nil {
			_, werr = w.Write(append(data, '\n'))
		}
		if werr != nil {
			err = werr
		}
	}
	if closeErr := zw.Close(); err == nil {
		err = closeErr
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp, dest)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

func readManifest(file string) (bool, *manifest, error) {
	zr, err := zip.OpenReader(file)
	if err != nil {
		return false, nil, err
	}
	defer zr.Close()
	for _, entry := range zr.File {
		if entry.Name != manifestName {
			continue
		}
		rc, err := entry.Open()
		if err != nil {
			return false, nil, err
		}
		defer rc.Close()
		var m manifest
		if err := json.NewDecoder(rc).Decode(&m); err != nil {
			return false, nil, err
		}
		if m.Format != "ks-agent-backup" {
			return false, nil, nil
		}
		return m.IncludesChats, &m, nil
	}
	return false, nil, nil
}

func extractZip(root, file string) (int, *manifest, error) {
	if info, err := os.Stat(file); err != nil {
		return 0, nil, apperr.BadRequest("cannot open backup: %v", err)
	} else if info.Size() > maxRestoreBytes {
		return 0, nil, apperr.New(413, "the backup file is too large to restore")
	}
	zr, err := zip.OpenReader(file)
	if err != nil {
		return 0, nil, apperr.BadRequest("cannot open backup: %v", err)
	}
	defer zr.Close()
	files := 0
	var total int64
	var m *manifest
	for _, entry := range zr.File {
		raw := strings.ReplaceAll(entry.Name, "\\", "/")
		if raw == "" || strings.ContainsRune(raw, 0) || strings.HasPrefix(raw, "/") || isWindowsAbs(raw) || hasDotDotSegment(raw) {
			return files, m, apperr.BadRequest("backup contains an unsafe path: %s", entry.Name)
		}
		clean := filepath.Clean(filepath.FromSlash(strings.TrimPrefix(raw, "./")))
		target := filepath.Join(root, clean)
		rel, err := filepath.Rel(root, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return files, m, apperr.BadRequest("backup contains an unsafe path: %s", entry.Name)
		}
		if entry.Name == manifestName {
			rc, err := entry.Open()
			if err == nil {
				var parsed manifest
				if json.NewDecoder(rc).Decode(&parsed) == nil && parsed.Format == "ks-agent-backup" {
					m = &parsed
				}
				rc.Close()
			}
			continue
		}
		if entry.FileInfo().IsDir() {
			_ = os.MkdirAll(target, 0o755)
			continue
		}
		total += int64(entry.UncompressedSize64)
		if total > maxRestoreBytes {
			return files, m, apperr.New(413, "backup is too large to restore (over 1 GB)")
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return files, m, err
		}
		rc, err := entry.Open()
		if err != nil {
			return files, m, err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			rc.Close()
			return files, m, err
		}
		_, copyErr := io.Copy(out, io.LimitReader(rc, int64(entry.UncompressedSize64)+1))
		out.Close()
		rc.Close()
		if copyErr != nil {
			return files, m, copyErr
		}
		files++
	}
	return files, m, nil
}

func resolveBackupDirectory(project model.Project, requested string) (string, error) {
	raw := strings.TrimSpace(requested)
	if raw == "" {
		raw = project.Path
	}
	expanded := raw
	if expanded == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			expanded = home
		}
	} else if strings.HasPrefix(expanded, "~/") || strings.HasPrefix(expanded, "~\\") {
		if home, err := os.UserHomeDir(); err == nil {
			expanded = filepath.Join(home, expanded[2:])
		}
	}
	if !filepath.IsAbs(expanded) {
		expanded = filepath.Join(project.Path, expanded)
	}
	target, err := filepath.Abs(expanded)
	if err != nil {
		return "", apperr.BadRequest("invalid backup location")
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return "", apperr.BadRequest("cannot create backup folder: %v", err)
	}
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		return "", apperr.BadRequest("backup location is not a folder: %s", target)
	}
	probe, err := os.CreateTemp(target, ".ks-agent-write-*")
	if err != nil {
		return "", apperr.BadRequest("cannot write to backup location %s: %v", target, err)
	}
	probe.Close()
	os.Remove(probe.Name())
	return target, nil
}

func uniqueBackupPath(dir, name string) string {
	candidate := filepath.Join(dir, name)
	if _, err := os.Stat(candidate); os.IsNotExist(err) {
		return candidate
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 2; ; i++ {
		candidate = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, i, ext))
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
}

func defaultBackupName(projectName string) string {
	return projectSlug(projectName) + "-backup-" + time.Now().UTC().Format("2006-01-02-15-04-05") + ".zip"
}

func remoteFileName(u *url.URL, disposition, fallback string) string {
	if disposition != "" {
		for _, part := range strings.Split(disposition, ";") {
			part = strings.TrimSpace(part)
			if strings.HasPrefix(strings.ToLower(part), "filename*=") {
				value := strings.TrimPrefix(part, part[:len("filename*=")])
				value = strings.Trim(strings.TrimSpace(value), `"`)
				if idx := strings.Index(value, "''"); idx >= 0 {
					value = value[idx+2:]
				}
				if decoded, err := url.QueryUnescape(value); err == nil && decoded != "" {
					return decoded
				}
			}
		}
		for _, part := range strings.Split(disposition, ";") {
			part = strings.TrimSpace(part)
			if strings.HasPrefix(strings.ToLower(part), "filename=") {
				value := strings.TrimSpace(part[len("filename="):])
				value = strings.Trim(value, `"`)
				if value != "" {
					return value
				}
			}
		}
	}
	segments := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segments) > 0 && segments[len(segments)-1] != "" {
		if decoded, err := url.PathUnescape(segments[len(segments)-1]); err == nil && decoded != "" {
			return decoded
		}
		return segments[len(segments)-1]
	}
	return fallback
}

func isWindowsAbs(name string) bool {
	return len(name) >= 3 && ((name[0] >= 'A' && name[0] <= 'Z') || (name[0] >= 'a' && name[0] <= 'z')) && name[1] == ':' && name[2] == '/'
}

func hasDotDotSegment(name string) bool {
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return true
		}
	}
	return false
}

func sanitizeName(name string) string {
	name = strings.TrimSpace(strings.ReplaceAll(name, "\\", "/"))
	name = filepath.Base(name)
	name = regexp.MustCompile(`[\x00-\x1f<>:"|?*]`).ReplaceAllString(name, "-")
	name = strings.Trim(name, ". ")
	if name == "" || name == "." {
		return ""
	}
	if !strings.HasSuffix(strings.ToLower(name), ".zip") {
		name += ".zip"
	}
	if len(name) > 180 {
		name = name[:176] + ".zip"
	}
	return name
}

func projectSlug(name string) string {
	name = strings.TrimSpace(name)
	name = regexp.MustCompile(`[^\pL\pN._-]+`).ReplaceAllString(name, "-")
	name = strings.Trim(name, "-.")
	if len(name) > 50 {
		name = name[:50]
	}
	if name == "" {
		return "project"
	}
	return name
}

func configExpand(p string) string {
	if p == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	abs, _ := filepath.Abs(p)
	return abs
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func BufferOf(r io.Reader) (*bytes.Buffer, error) {
	var b bytes.Buffer
	_, err := io.Copy(&b, r)
	return &b, err
}

func FormatBytes(n int64) string { return fmt.Sprintf("%d", n) }
