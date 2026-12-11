package backup

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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
	Format        string            `json:"format"`
	Version       int               `json:"version"`
	CreatedAt     int64             `json:"createdAt"`
	IncludesChats bool              `json:"includesChats"`
	Project       map[string]any    `json:"project"`
	Chats         []manifestChat    `json:"chats"`
}

type manifestChat struct {
	ID         string            `json:"id"`
	Title      string            `json:"title"`
	ModelID    *string           `json:"modelId"`
	CreatedAt  int64             `json:"createdAt"`
	UpdatedAt  int64             `json:"updatedAt"`
	Messages   []manifestMessage `json:"messages"`
	Summary    *manifestSummary  `json:"summary"`
}

type manifestMessage struct {
	ID         string           `json:"id"`
	Role       string           `json:"role"`
	Content    string           `json:"content"`
	ToolCalls  []model.ToolCall `json:"toolCalls"`
	ToolCallID *string          `json:"toolCallId"`
	ModelID    *string          `json:"modelId"`
	DurationMS *int64           `json:"durationMs"`
	CreatedAt  int64            `json:"createdAt"`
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
	dir := project.Path
	if location != "" {
		dir = configExpand(location)
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(project.Path, dir)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, apperr.BadRequest("cannot create backup folder: %v", err)
	}
	name := sanitizeName(str(body["name"]))
	if name == "" {
		name = projectSlug(project.Name) + "-backup-" + time.Now().Format("2006-01-02-15-04-05") + ".zip"
	}
	dest := filepath.Join(dir, name)
	if _, err := os.Stat(dest); err == nil {
		return nil, apperr.Conflict("a backup named %q already exists", name)
	}
	m := manifest{
		Format: "ks-agent-backup", Version: 1, CreatedAt: store.Now(), IncludesChats: includeChats,
		Project: map[string]any{"id": project.ID, "name": project.Name, "path": project.Path},
		Chats: []manifestChat{},
	}
	if includeChats {
		chats, _ := s.Store.ListChats(project.ID)
		for _, chat := range chats {
			mc := manifestChat{ID: chat.ID, Title: chat.Title, ModelID: chat.ModelID, CreatedAt: chat.CreatedAt, UpdatedAt: chat.UpdatedAt, Messages: []manifestMessage{}}
			msgs, _ := s.Store.ListMessages(chat.ID)
			for _, msg := range msgs {
				mc.Messages = append(mc.Messages, manifestMessage{ID: msg.ID, Role: msg.Role, Content: msg.Content, ToolCalls: msg.ToolCalls, ToolCallID: msg.ToolCallID, ModelID: msg.ModelID, DurationMS: msg.DurationMS, CreatedAt: msg.CreatedAt})
			}
			if summary, _ := s.Store.GetChatSummary(chat.ID); summary != nil {
				mc.Summary = &manifestSummary{Summary: summary.Summary, CoveredMessageID: summary.CoveredMessageID, UpdatedAt: summary.UpdatedAt}
			}
			m.Chats = append(m.Chats, mc)
		}
	}
	if err := writeZip(project.Path, dest, &m); err != nil {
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

func (s *Service) Upload(project model.Project, name string, r io.Reader) (*model.Backup, error) {
	name = sanitizeName(name)
	if name == "" {
		name = projectSlug(project.Name) + "-backup-upload-" + time.Now().Format("20060102-150405") + ".zip"
	}
	dir := project.Path
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	dest := filepath.Join(dir, name)
	f, err := os.Create(dest)
	if err != nil {
		return nil, err
	}
	written, err := io.Copy(f, io.LimitReader(r, maxBackupBytes+1))
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		os.Remove(dest)
		return nil, apperr.BadRequest("cannot save uploaded backup")
	}
	if written > maxBackupBytes {
		os.Remove(dest)
		return nil, apperr.New(413, "backup is too large (over 512 MB)")
	}
	chats, _, err := readManifest(dest)
	if err != nil {
		chats = false
	}
	b, err := s.Store.CreateBackup(model.Backup{ProjectID: project.ID, Name: name, Path: dest, Size: written, IncludesChats: chats, Source: model.BackupUploaded})
	if err != nil {
		return nil, err
	}
	b.Exists = true
	return b, nil
}

func (s *Service) FromURL(project model.Project, rawURL, name string) (*model.Backup, error) {
	rawURL = strings.TrimSpace(rawURL)
	if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
		return nil, apperr.BadRequest("url must be an http(s) URL")
	}
	resp, err := http.Get(rawURL)
	if err != nil {
		return nil, apperr.BadRequest("could not download backup: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, apperr.BadRequest("download failed with HTTP %d", resp.StatusCode)
	}
	if name == "" {
		name = filepath.Base(strings.Split(rawURL, "?")[0])
	}
	return s.Upload(project, name, resp.Body)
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
		for _, mc := range m.Chats {
			chatList = append(chatList, model.Chat{ID: mc.ID, ProjectID: project.ID, Title: mc.Title, ModelID: mc.ModelID, CreatedAt: mc.CreatedAt, UpdatedAt: mc.UpdatedAt})
			for _, msg := range mc.Messages {
				msgList = append(msgList, model.Message{ID: msg.ID, ChatID: mc.ID, Role: msg.Role, Content: msg.Content, ToolCalls: msg.ToolCalls, ToolCallID: msg.ToolCallID, ModelID: msg.ModelID, DurationMS: msg.DurationMS, CreatedAt: msg.CreatedAt})
			}
		}
		chats, messages, _ = s.Store.ImportChats(project.ID, chatList, msgList)
	}
	return &model.BackupRestoreResult{OK: true, Files: files, Chats: chats, Messages: messages}, nil
}

func writeZip(root, dest string, m *manifest) error {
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
		if rel == manifestName || filepath.Clean(path) == filepath.Clean(dest) || filepath.Clean(path) == filepath.Clean(tmp) {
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
		return m.IncludesChats, &m, nil
	}
	return false, nil, nil
}

func extractZip(root, file string) (int, *manifest, error) {
	zr, err := zip.OpenReader(file)
	if err != nil {
		return 0, nil, apperr.BadRequest("cannot open backup: %v", err)
	}
	defer zr.Close()
	files := 0
	var total int64
	var m *manifest
	for _, entry := range zr.File {
		name := filepath.ToSlash(entry.Name)
		clean := filepath.Clean(filepath.FromSlash(name))
		target := filepath.Join(root, clean)
		rel, err := filepath.Rel(root, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return files, m, apperr.BadRequest("backup contains an unsafe path")
		}
		if entry.Name == manifestName {
			rc, err := entry.Open()
			if err == nil {
				var parsed manifest
				if json.NewDecoder(rc).Decode(&parsed) == nil {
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
