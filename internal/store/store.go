package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ks-agent/internal/apperr"
	"ks-agent/internal/config"
	"ks-agent/internal/model"

	_ "modernc.org/sqlite"
)

type Store struct {
	mu      sync.RWMutex
	db      *sql.DB
	path    string
	cfg     *config.Config
	locFile string
}

var ErrNoRows = sql.ErrNoRows

type schemaObject struct {
	name string
	sql  string
}

func New(cfg *config.Config) (*Store, error) {
	s := &Store{cfg: cfg, locFile: filepath.Join(cfg.ConfigDir, "database-location.json")}
	path := cfg.DBPath
	if !cfg.DBManagedByEnv {
		if raw, err := os.ReadFile(s.locFile); err == nil {
			var loc struct {
				Path string `json:"path"`
			}
			if json.Unmarshal(raw, &loc) == nil && strings.TrimSpace(loc.Path) != "" {
				path = config.ExpandPath(loc.Path)
			}
		}
	}
	if err := s.open(path); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) open(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("cannot create database directory: %w", err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return fmt.Errorf("cannot open database: %w", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode = WAL`); err != nil {
		db.Close()
		return err
	}
	if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		db.Close()
		return err
	}
	if _, err := db.Exec(`PRAGMA busy_timeout = 5000`); err != nil {
		db.Close()
		return err
	}
	s.db = db
	s.path = path
	if err := s.initSchema(); err != nil {
		db.Close()
		return err
	}
	return nil
}

func (s *Store) initSchema() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS projects (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, path TEXT NOT NULL,
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS chats (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			title TEXT NOT NULL,
			model_id TEXT,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS messages (
			id TEXT PRIMARY KEY,
			chat_id TEXT NOT NULL,
			role TEXT NOT NULL,
			content TEXT NOT NULL,
			reasoning TEXT NOT NULL DEFAULT '',
			tool_calls TEXT,
			tool_call_id TEXT,
			model_id TEXT,
			duration_ms INTEGER,
			completion_tokens INTEGER,
			generation_ms INTEGER,
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS chat_summaries (
			chat_id TEXT PRIMARY KEY,
			summary TEXT NOT NULL,
			covered_message_id TEXT NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS subagent_records (
			id TEXT PRIMARY KEY,
			chat_id TEXT NOT NULL,
			run_id TEXT NOT NULL DEFAULT '',
			parent_call_id TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL,
			task TEXT NOT NULL,
			model_id TEXT,
			status TEXT NOT NULL,
			content TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL DEFAULT '',
			steps INTEGER NOT NULL DEFAULT 0,
			max_steps INTEGER NOT NULL DEFAULT 0,
			duration_ms INTEGER,
			tools TEXT NOT NULL DEFAULT '[]',
			context_tokens INTEGER,
			context_window INTEGER,
			context_summary TEXT,
			summary_busy INTEGER NOT NULL DEFAULT 0,
			summary_error TEXT,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS questions (
			id TEXT PRIMARY KEY,
			chat_id TEXT NOT NULL,
			header TEXT NOT NULL,
			question TEXT NOT NULL,
			options TEXT NOT NULL,
			allow_custom INTEGER NOT NULL DEFAULT 0,
			custom_placeholder TEXT,
			status TEXT NOT NULL,
			answer TEXT,
			selected_option TEXT,
			tool_call_id TEXT,
			created_at INTEGER NOT NULL,
			answered_at INTEGER
		)`,
		`CREATE TABLE IF NOT EXISTS providers (
			id TEXT PRIMARY KEY, name TEXT NOT NULL, base_url TEXT NOT NULL,
			api_key TEXT NOT NULL, models_endpoint TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS models (
			id TEXT PRIMARY KEY,
			provider_id TEXT NOT NULL,
			name TEXT NOT NULL,
			model_id TEXT NOT NULL,
			context_window INTEGER NOT NULL DEFAULT 200000,
			vision INTEGER NOT NULL DEFAULT 0,
			audio INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS knowledge (
			id TEXT PRIMARY KEY,
			scope TEXT NOT NULL,
			project_id TEXT,
			title TEXT NOT NULL,
			content TEXT NOT NULL,
			enabled INTEGER NOT NULL DEFAULT 1,
			source TEXT NOT NULL,
			created_at INTEGER NOT NULL,
			updated_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS settings (
			key TEXT PRIMARY KEY, value TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS backups (
			id TEXT PRIMARY KEY,
			project_id TEXT NOT NULL,
			name TEXT NOT NULL,
			path TEXT NOT NULL,
			size INTEGER NOT NULL,
			includes_chats INTEGER NOT NULL DEFAULT 0,
			source TEXT NOT NULL,
			created_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS chat_disabled_extensions (
			chat_id TEXT NOT NULL,
			kind TEXT NOT NULL,
			name TEXT NOT NULL,
			PRIMARY KEY (chat_id, kind, name)
		)`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return err
		}
	}
	hadModelCapabilities := s.hasColumn("models", "vision")
	for _, col := range []schemaObject{
		{"models_endpoint", `ALTER TABLE providers ADD COLUMN models_endpoint TEXT NOT NULL DEFAULT ''`},
		{"context_window", `ALTER TABLE models ADD COLUMN context_window INTEGER NOT NULL DEFAULT 200000`},
		{"vision", `ALTER TABLE models ADD COLUMN vision INTEGER NOT NULL DEFAULT 0`},
		{"audio", `ALTER TABLE models ADD COLUMN audio INTEGER NOT NULL DEFAULT 0`},
		{"scope", `ALTER TABLE knowledge ADD COLUMN scope TEXT NOT NULL DEFAULT 'global'`},
		{"project_id", `ALTER TABLE knowledge ADD COLUMN project_id TEXT`},
		{"enabled", `ALTER TABLE knowledge ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1`},
		{"source", `ALTER TABLE knowledge ADD COLUMN source TEXT NOT NULL DEFAULT 'manual'`},
		{"reasoning", `ALTER TABLE messages ADD COLUMN reasoning TEXT NOT NULL DEFAULT ''`},
		{"completion_tokens", `ALTER TABLE messages ADD COLUMN completion_tokens INTEGER`},
		{"generation_ms", `ALTER TABLE messages ADD COLUMN generation_ms INTEGER`},
	} {
		if err := s.ensureColumn(col); err != nil {
			return err
		}
	}
	if !hadModelCapabilities {
		// Backfill capabilities for models created before capability flags
		// existed. Rows added later keep explicit user choices.
		rows, err := s.db.Query(`SELECT id, model_id FROM models`)
		if err == nil {
			type existingModel struct{ id, modelID string }
			items := []existingModel{}
			for rows.Next() {
				var item existingModel
				if rows.Scan(&item.id, &item.modelID) == nil {
					items = append(items, item)
				}
			}
			rows.Close()
			for _, item := range items {
				vision, audio := model.InferCapabilities(item.modelID)
				if vision || audio {
					_, _ = s.db.Exec(`UPDATE models SET vision = ?, audio = ? WHERE id = ?`,
						boolToInt(vision), boolToInt(audio), item.id)
				}
			}
		}
	}
	_, _ = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_messages_chat ON messages(chat_id, created_at)`)
	_, _ = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_chats_project ON chats(project_id, updated_at)`)
	_, _ = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_backups_project ON backups(project_id, created_at)`)
	_, _ = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_subagents_chat ON subagent_records(chat_id, created_at)`)
	_, _ = s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_subagents_parent ON subagent_records(parent_call_id)`)
	return nil
}

func (s *Store) ensureColumn(col schemaObject) error {
	table := strings.Split(strings.TrimSpace(col.sql), " ")[2]
	if s.hasColumn(table, col.name) {
		return nil
	}
	_, err := s.db.Exec(col.sql)
	if err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
		return err
	}
	return nil
}

func (s *Store) hasColumn(table, column string) bool {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notNull, pk int
		var dflt any
		if rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk) == nil && name == column {
			return true
		}
	}
	return false
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func NewID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func Now() int64 { return time.Now().UnixMilli() }

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

func (s *Store) Path() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.path
}

// Projects
func (s *Store) ListProjects() ([]model.Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT id, name, path, created_at FROM projects ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Project{}
	for rows.Next() {
		var p model.Project
		if err := rows.Scan(&p.ID, &p.Name, &p.Path, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetProject(id string) (*model.Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var p model.Project
	err := s.db.QueryRow(`SELECT id, name, path, created_at FROM projects WHERE id = ?`, id).
		Scan(&p.ID, &p.Name, &p.Path, &p.CreatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, apperr.NotFound("project not found")
		}
		return nil, err
	}
	return &p, nil
}

func (s *Store) CreateProject(name, path string) (*model.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := Now()
	p := &model.Project{ID: NewID(), Name: name, Path: path, CreatedAt: now}
	_, err := s.db.Exec(`INSERT INTO projects (id, name, path, created_at) VALUES (?, ?, ?, ?)`, p.ID, p.Name, p.Path, p.CreatedAt)
	return p, err
}

func (s *Store) UpdateProject(id, name, path string) (*model.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE projects SET name = ?, path = ? WHERE id = ?`, name, path, id)
	if err != nil {
		return nil, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return nil, apperr.NotFound("project not found")
	}
	var p model.Project
	if err := s.db.QueryRow(`SELECT id, name, path, created_at FROM projects WHERE id = ?`, id).Scan(&p.ID, &p.Name, &p.Path, &p.CreatedAt); err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) DeleteProject(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM projects WHERE id = ?`, id).Scan(&n)
	if n == 0 {
		return apperr.NotFound("project not found")
	}
	for _, stmt := range []string{
		`DELETE FROM messages WHERE chat_id IN (SELECT id FROM chats WHERE project_id = ?)`,
		`DELETE FROM questions WHERE chat_id IN (SELECT id FROM chats WHERE project_id = ?)`,
		`DELETE FROM chat_summaries WHERE chat_id IN (SELECT id FROM chats WHERE project_id = ?)`,
		`DELETE FROM subagent_records WHERE chat_id IN (SELECT id FROM chats WHERE project_id = ?)`,
		`DELETE FROM chat_disabled_extensions WHERE chat_id IN (SELECT id FROM chats WHERE project_id = ?)`,
		`DELETE FROM chats WHERE project_id = ?`,
		`DELETE FROM backups WHERE project_id = ?`,
		`DELETE FROM knowledge WHERE scope = 'project' AND project_id = ?`,
		`DELETE FROM projects WHERE id = ?`,
	} {
		if _, err := tx.Exec(stmt, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Chats
func (s *Store) ListChats(projectID string) ([]model.Chat, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT id, project_id, title, model_id, created_at, updated_at FROM chats WHERE project_id = ? ORDER BY updated_at DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Chat{}
	for rows.Next() {
		var c model.Chat
		var mid sql.NullString
		if err := rows.Scan(&c.ID, &c.ProjectID, &c.Title, &mid, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		c.ModelID = nullStringPtr(mid)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetChat(id string) (*model.Chat, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.getChat(id)
}

func (s *Store) getChat(id string) (*model.Chat, error) {
	var c model.Chat
	var mid sql.NullString
	err := s.db.QueryRow(`SELECT id, project_id, title, model_id, created_at, updated_at FROM chats WHERE id = ?`, id).
		Scan(&c.ID, &c.ProjectID, &c.Title, &mid, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, apperr.NotFound("chat not found")
		}
		return nil, err
	}
	c.ModelID = nullStringPtr(mid)
	return &c, nil
}

func (s *Store) CreateChat(projectID, title string, modelID *string) (*model.Chat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := Now()
	c := &model.Chat{ID: NewID(), ProjectID: projectID, Title: title, ModelID: modelID, CreatedAt: now, UpdatedAt: now}
	_, err := s.db.Exec(`INSERT INTO chats (id, project_id, title, model_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		c.ID, c.ProjectID, c.Title, c.ModelID, c.CreatedAt, c.UpdatedAt)
	return c, err
}

func (s *Store) InsertChat(c model.Chat) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO chats (id, project_id, title, model_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		c.ID, c.ProjectID, c.Title, c.ModelID, c.CreatedAt, c.UpdatedAt)
	return err
}

func (s *Store) UpdateChat(id, title string, modelID *string) (*model.Chat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`UPDATE chats SET title = ?, model_id = ?, updated_at = ? WHERE id = ?`, title, modelID, Now(), id); err != nil {
		return nil, err
	}
	return s.getChat(id)
}

func (s *Store) TouchChat(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE chats SET updated_at = ? WHERE id = ?`, Now(), id)
	return err
}

func (s *Store) SetChatModel(id string, modelID *string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE chats SET model_id = ?, updated_at = ? WHERE id = ?`, modelID, Now(), id)
	return err
}

func (s *Store) DeleteChat(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		`DELETE FROM messages WHERE chat_id = ?`,
		`DELETE FROM questions WHERE chat_id = ?`,
		`DELETE FROM chat_summaries WHERE chat_id = ?`,
		`DELETE FROM subagent_records WHERE chat_id = ?`,
		`DELETE FROM chat_disabled_extensions WHERE chat_id = ?`,
		`DELETE FROM chats WHERE id = ?`,
	} {
		if _, err := tx.Exec(stmt, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Messages
func (s *Store) ListMessages(chatID string) ([]model.Message, error) {
	return s.ListMessagesAfter(chatID, 0)
}

func (s *Store) ListMessagesAfter(chatID string, after int64) ([]model.Message, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT id, chat_id, role, content, reasoning, tool_calls, tool_call_id, model_id, duration_ms, completion_tokens, generation_ms, created_at
		FROM messages WHERE chat_id = ? AND created_at > ? ORDER BY created_at ASC, rowid ASC`, chatID, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Message{}
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) InsertMessage(m model.Message) (*model.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m.ID == "" {
		m.ID = NewID()
	}
	if m.CreatedAt == 0 {
		m.CreatedAt = Now()
	}
	if m.ToolCalls == nil {
		m.ToolCalls = []model.ToolCall{}
	}
	calls, _ := json.Marshal(m.ToolCalls)
	_, err := s.db.Exec(`INSERT INTO messages (id, chat_id, role, content, reasoning, tool_calls, tool_call_id, model_id, duration_ms, completion_tokens, generation_ms, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, m.ID, m.ChatID, m.Role, m.Content, m.Reasoning, string(calls), m.ToolCallID, m.ModelID, m.DurationMS, m.CompletionTokens, m.GenerationMS, m.CreatedAt)
	if err != nil {
		return nil, err
	}
	_, _ = s.db.Exec(`UPDATE chats SET updated_at = ? WHERE id = ?`, Now(), m.ChatID)
	return &m, nil
}

func (s *Store) DeleteMessagesFrom(chatID string, after int64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM messages WHERE chat_id = ? AND created_at >= ?`, chatID, after)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// DeletePromptMessages removes a user prompt and every message that belongs to
// its turn (assistant replies and tool results) up to the next user prompt.
// The chat summary is cleared too so deleted content cannot leak back into the
// model context through a generated handoff summary.
func (s *Store) DeletePromptMessages(chatID, userMessageID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var startRow int64
	err = tx.QueryRow(`SELECT rowid FROM messages WHERE chat_id = ? AND id = ? AND role = 'user'`, chatID, userMessageID).Scan(&startRow)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, apperr.NotFound("prompt not found")
	}
	if err != nil {
		return 0, err
	}
	var endRow sql.NullInt64
	if err := tx.QueryRow(`SELECT MIN(rowid) FROM messages WHERE chat_id = ? AND role = 'user' AND rowid > ?`, chatID, startRow).Scan(&endRow); err != nil {
		return 0, err
	}
	query := `SELECT tool_calls FROM messages WHERE chat_id = ? AND rowid >= ? AND role = 'assistant'`
	args := []any{chatID, startRow}
	if endRow.Valid {
		query = `SELECT tool_calls FROM messages WHERE chat_id = ? AND rowid >= ? AND rowid < ? AND role = 'assistant'`
		args = []any{chatID, startRow, endRow.Int64}
	}
	rows, err := tx.Query(query, args...)
	if err != nil {
		return 0, err
	}
	parentCallIDs := map[string]bool{}
	for rows.Next() {
		var raw sql.NullString
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return 0, err
		}
		if !raw.Valid || raw.String == "" {
			continue
		}
		var calls []model.ToolCall
		if json.Unmarshal([]byte(raw.String), &calls) == nil {
			for _, call := range calls {
				if call.ID != "" {
					parentCallIDs[call.ID] = true
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	var res sql.Result
	if endRow.Valid {
		res, err = tx.Exec(`DELETE FROM messages WHERE chat_id = ? AND rowid >= ? AND rowid < ?`, chatID, startRow, endRow.Int64)
	} else {
		res, err = tx.Exec(`DELETE FROM messages WHERE chat_id = ? AND rowid >= ?`, chatID, startRow)
	}
	if err != nil {
		return 0, err
	}
	for callID := range parentCallIDs {
		if _, err := tx.Exec(`DELETE FROM subagent_records WHERE chat_id = ? AND parent_call_id = ?`, chatID, callID); err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(`DELETE FROM chat_summaries WHERE chat_id = ?`, chatID); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func scanMessage(rows interface{ Scan(...any) error }) (model.Message, error) {
	var m model.Message
	var calls, toolCallID, modelID sql.NullString
	var duration, completionTokens, generationMS sql.NullInt64
	if err := rows.Scan(&m.ID, &m.ChatID, &m.Role, &m.Content, &m.Reasoning, &calls, &toolCallID, &modelID, &duration, &completionTokens, &generationMS, &m.CreatedAt); err != nil {
		return m, err
	}
	m.ToolCalls = []model.ToolCall{}
	if calls.Valid && calls.String != "" {
		_ = json.Unmarshal([]byte(calls.String), &m.ToolCalls)
		if m.ToolCalls == nil {
			m.ToolCalls = []model.ToolCall{}
		}
	}
	m.ToolCallID = nullStringPtr(toolCallID)
	m.ModelID = nullStringPtr(modelID)
	if duration.Valid {
		v := duration.Int64
		m.DurationMS = &v
	}
	if completionTokens.Valid {
		v := completionTokens.Int64
		m.CompletionTokens = &v
	}
	if generationMS.Valid {
		v := generationMS.Int64
		m.GenerationMS = &v
	}
	return m, nil
}

// Summary
func (s *Store) GetChatSummary(chatID string) (*model.ChatSummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var c model.ChatSummary
	err := s.db.QueryRow(`SELECT chat_id, summary, covered_message_id, updated_at FROM chat_summaries WHERE chat_id = ?`, chatID).
		Scan(&c.ChatID, &c.Summary, &c.CoveredMessageID, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *Store) SaveChatSummary(c model.ChatSummary) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.UpdatedAt == 0 {
		c.UpdatedAt = Now()
	}
	_, err := s.db.Exec(`INSERT INTO chat_summaries (chat_id, summary, covered_message_id, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(chat_id) DO UPDATE SET summary=excluded.summary, covered_message_id=excluded.covered_message_id, updated_at=excluded.updated_at`,
		c.ChatID, c.Summary, c.CoveredMessageID, c.UpdatedAt)
	return err
}

func (s *Store) DeleteChatSummary(chatID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM chat_summaries WHERE chat_id = ?`, chatID)
	return err
}

// Subagent records
const subagentColumns = `id, chat_id, run_id, parent_call_id, role, task, model_id, status, content, summary, steps, max_steps, duration_ms, tools, context_tokens, context_window, context_summary, summary_busy, summary_error, created_at, updated_at`

func scanSubagentRecord(rows interface{ Scan(...any) error }) (model.SubagentRecord, error) {
	var rec model.SubagentRecord
	var modelID, tools, contextSummary, summaryError sql.NullString
	var durationMS, contextTokens, contextWindow sql.NullInt64
	var summaryBusy int
	if err := rows.Scan(
		&rec.ID,
		&rec.ChatID,
		&rec.RunID,
		&rec.ParentCallID,
		&rec.Role,
		&rec.Task,
		&modelID,
		&rec.Status,
		&rec.Content,
		&rec.Summary,
		&rec.Steps,
		&rec.MaxSteps,
		&durationMS,
		&tools,
		&contextTokens,
		&contextWindow,
		&contextSummary,
		&summaryBusy,
		&summaryError,
		&rec.CreatedAt,
		&rec.UpdatedAt,
	); err != nil {
		return rec, err
	}
	if modelID.Valid {
		rec.ModelID = modelID.String
	}
	if durationMS.Valid {
		rec.DurationMS = durationMS.Int64
	}
	if contextTokens.Valid {
		rec.ContextTokens = contextTokens.Int64
	}
	if contextWindow.Valid {
		rec.ContextWindow = contextWindow.Int64
	}
	if summaryError.Valid {
		rec.SummaryError = summaryError.String
	}
	rec.SummaryBusy = summaryBusy != 0
	rec.Tools = []model.SubagentRecordTool{}
	if tools.Valid && strings.TrimSpace(tools.String) != "" {
		_ = json.Unmarshal([]byte(tools.String), &rec.Tools)
		if rec.Tools == nil {
			rec.Tools = []model.SubagentRecordTool{}
		}
	}
	if contextSummary.Valid && strings.TrimSpace(contextSummary.String) != "" {
		var parsed model.SubagentContextSummary
		if json.Unmarshal([]byte(contextSummary.String), &parsed) == nil {
			rec.ContextSummary = &parsed
		}
	}
	return rec, nil
}

func (s *Store) ListSubagentRecords(chatID string) ([]model.SubagentRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.listSubagentRecordsLocked(chatID)
}

func (s *Store) listSubagentRecordsLocked(chatID string) ([]model.SubagentRecord, error) {
	rows, err := s.db.Query(`SELECT `+subagentColumns+` FROM subagent_records WHERE chat_id = ? ORDER BY created_at ASC, rowid ASC`, chatID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.SubagentRecord{}
	for rows.Next() {
		rec, err := scanSubagentRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (s *Store) UpsertSubagentRecord(rec model.SubagentRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.upsertSubagentRecordLocked(rec)
}

func (s *Store) upsertSubagentRecordLocked(rec model.SubagentRecord) error {
	if rec.CreatedAt == 0 {
		rec.CreatedAt = Now()
	}
	if rec.UpdatedAt == 0 {
		rec.UpdatedAt = rec.CreatedAt
	}
	if rec.Tools == nil {
		rec.Tools = []model.SubagentRecordTool{}
	}
	toolsJSON, err := json.Marshal(rec.Tools)
	if err != nil {
		return err
	}
	var modelID any
	if rec.ModelID != "" {
		modelID = rec.ModelID
	}
	var durationMS any
	if rec.DurationMS > 0 {
		durationMS = rec.DurationMS
	}
	var contextTokens any
	if rec.ContextTokens > 0 {
		contextTokens = rec.ContextTokens
	}
	var contextWindow any
	if rec.ContextWindow > 0 {
		contextWindow = rec.ContextWindow
	}
	var contextSummaryJSON any
	if rec.ContextSummary != nil {
		raw, err := json.Marshal(rec.ContextSummary)
		if err != nil {
			return err
		}
		contextSummaryJSON = string(raw)
	}
	summaryBusy := 0
	if rec.SummaryBusy {
		summaryBusy = 1
	}
	_, err = s.db.Exec(`INSERT INTO subagent_records (`+subagentColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			chat_id=excluded.chat_id,
			run_id=excluded.run_id,
			parent_call_id=excluded.parent_call_id,
			role=excluded.role,
			task=excluded.task,
			model_id=excluded.model_id,
			status=excluded.status,
			content=excluded.content,
			summary=excluded.summary,
			steps=excluded.steps,
			max_steps=excluded.max_steps,
			duration_ms=excluded.duration_ms,
			tools=excluded.tools,
			context_tokens=excluded.context_tokens,
			context_window=excluded.context_window,
			context_summary=excluded.context_summary,
			summary_busy=excluded.summary_busy,
			summary_error=excluded.summary_error,
			updated_at=excluded.updated_at`,
		rec.ID, rec.ChatID, rec.RunID, rec.ParentCallID, rec.Role, rec.Task, modelID, rec.Status,
		rec.Content, rec.Summary, rec.Steps, rec.MaxSteps, durationMS, string(toolsJSON),
		contextTokens, contextWindow, contextSummaryJSON, summaryBusy, rec.SummaryError,
		rec.CreatedAt, rec.UpdatedAt,
	)
	return err
}

// FailRunningSubagents marks unfinished subagent records as failed. When runID
// is empty it applies to every running subagent of the chat.
func (s *Store) FailRunningSubagents(chatID, runID, message string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	query := `SELECT ` + subagentColumns + ` FROM subagent_records WHERE chat_id = ? AND status = 'running'`
	args := []any{chatID}
	if runID != "" {
		query += ` AND run_id = ?`
		args = append(args, runID)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return err
	}
	records := []model.SubagentRecord{}
	for rows.Next() {
		rec, err := scanSubagentRecord(rows)
		if err != nil {
			rows.Close()
			return err
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	now := Now()
	for i := range records {
		rec := &records[i]
		rec.Status = "error"
		if strings.TrimSpace(rec.Summary) == "" {
			rec.Summary = message
		}
		rec.SummaryBusy = false
		for j := range rec.Tools {
			if rec.Tools[j].Status == "running" {
				rec.Tools[j].Status = "error"
			}
		}
		rec.UpdatedAt = now
		if err := s.upsertSubagentRecordLocked(*rec); err != nil {
			return err
		}
	}
	return nil
}

// Providers
func (s *Store) ListProviders() ([]model.Provider, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT id, name, base_url, api_key, models_endpoint, created_at FROM providers ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Provider{}
	for rows.Next() {
		var p model.Provider
		if err := rows.Scan(&p.ID, &p.Name, &p.BaseURL, &p.APIKey, &p.ModelsEndpoint, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetProvider(id string) (*model.Provider, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.getProvider(id)
}

func (s *Store) getProvider(id string) (*model.Provider, error) {
	var p model.Provider
	err := s.db.QueryRow(`SELECT id, name, base_url, api_key, models_endpoint, created_at FROM providers WHERE id = ?`, id).
		Scan(&p.ID, &p.Name, &p.BaseURL, &p.APIKey, &p.ModelsEndpoint, &p.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperr.NotFound("provider not found")
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) CreateProvider(name, baseURL, apiKey, modelsEndpoint string) (*model.Provider, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := &model.Provider{
		ID: NewID(), Name: name, BaseURL: baseURL, APIKey: apiKey,
		ModelsEndpoint: modelsEndpoint, CreatedAt: Now(),
	}
	_, err := s.db.Exec(
		`INSERT INTO providers (id, name, base_url, api_key, models_endpoint, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		p.ID, p.Name, p.BaseURL, p.APIKey, p.ModelsEndpoint, p.CreatedAt,
	)
	return p, err
}

func (s *Store) UpdateProvider(id, name, baseURL, modelsEndpoint string, apiKey *string) (*model.Provider, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if apiKey != nil {
		_, err := s.db.Exec(
			`UPDATE providers SET name = ?, base_url = ?, models_endpoint = ?, api_key = ? WHERE id = ?`,
			name, baseURL, modelsEndpoint, *apiKey, id,
		)
		if err != nil {
			return nil, err
		}
	} else {
		_, err := s.db.Exec(
			`UPDATE providers SET name = ?, base_url = ?, models_endpoint = ? WHERE id = ?`,
			name, baseURL, modelsEndpoint, id,
		)
		if err != nil {
			return nil, err
		}
	}
	return s.getProvider(id)
}

func (s *Store) DeleteProvider(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var n int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM providers WHERE id = ?`, id).Scan(&n)
	if n == 0 {
		return apperr.NotFound("provider not found")
	}
	if _, err := tx.Exec(`DELETE FROM models WHERE provider_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM providers WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// Models
func (s *Store) ListModels() ([]model.ModelEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT m.id, m.provider_id, m.name, m.model_id, m.context_window, m.vision, m.audio, m.created_at, p.name
		FROM models m JOIN providers p ON p.id = m.provider_id ORDER BY m.created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ModelEntry{}
	for rows.Next() {
		var m model.ModelEntry
		if err := rows.Scan(&m.ID, &m.ProviderID, &m.Name, &m.ModelID, &m.ContextWindow, &m.Vision, &m.Audio, &m.CreatedAt, &m.ProviderName); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) GetModel(id string) (*model.ModelEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.getModelLocked(id)
}

func (s *Store) getModelLocked(id string) (*model.ModelEntry, error) {
	var m model.ModelEntry
	err := s.db.QueryRow(`SELECT m.id, m.provider_id, m.name, m.model_id, m.context_window, m.vision, m.audio, m.created_at, p.name
		FROM models m JOIN providers p ON p.id = m.provider_id WHERE m.id = ?`, id).
		Scan(&m.ID, &m.ProviderID, &m.Name, &m.ModelID, &m.ContextWindow, &m.Vision, &m.Audio, &m.CreatedAt, &m.ProviderName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperr.NotFound("model not found")
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}

func (s *Store) CreateModel(providerID, name, modelID string, contextWindow int64) (*model.ModelEntry, error) {
	vision, audio := model.InferCapabilities(modelID)
	return s.CreateModelWithCapabilities(providerID, name, modelID, contextWindow, vision, audio)
}

func (s *Store) CreateModelWithCapabilities(providerID, name, modelID string, contextWindow int64, vision, audio bool) (*model.ModelEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := &model.ModelEntry{
		ID: NewID(), ProviderID: providerID, Name: name, ModelID: modelID,
		ContextWindow: contextWindow, Vision: vision, Audio: audio, CreatedAt: Now(),
	}
	_, err := s.db.Exec(`INSERT INTO models (id, provider_id, name, model_id, context_window, vision, audio, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.ProviderID, m.Name, m.ModelID, m.ContextWindow, boolToInt(m.Vision), boolToInt(m.Audio), m.CreatedAt)
	return m, err
}

// AddProviderModels inserts discovered models for a provider, skipping model
// ids that are already registered under it. Existing models are left untouched.
func (s *Store) AddProviderModels(providerID string, seeds []model.ModelSeed) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var providerCount int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM providers WHERE id = ?`, providerID).Scan(&providerCount); err != nil {
		return 0, err
	}
	if providerCount == 0 {
		return 0, apperr.NotFound("provider not found")
	}
	rows, err := tx.Query(`SELECT model_id FROM models WHERE provider_id = ?`, providerID)
	if err != nil {
		return 0, err
	}
	existing := map[string]struct{}{}
	for rows.Next() {
		var modelID string
		if err := rows.Scan(&modelID); err != nil {
			rows.Close()
			return 0, err
		}
		existing[modelID] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	now := Now()
	added := 0
	for _, seed := range seeds {
		modelID := strings.TrimSpace(seed.ModelID)
		if modelID == "" || len(modelID) > 500 || strings.ContainsRune(modelID, 0) {
			continue
		}
		if _, exists := existing[modelID]; exists {
			continue
		}
		name := strings.TrimSpace(seed.Name)
		if name == "" || len(name) > 100 || strings.ContainsRune(name, 0) {
			name = modelID
			if len(name) > 100 {
				name = strings.TrimSpace(name[:100])
			}
		}
		entryID := NewID()
		vision, audio := model.InferCapabilities(modelID)
		if _, err := tx.Exec(`INSERT INTO models (id, provider_id, name, model_id, context_window, vision, audio, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			entryID, providerID, name, modelID, 128000, boolToInt(vision), boolToInt(audio), now+int64(added)); err != nil {
			return 0, err
		}
		existing[modelID] = struct{}{}
		added++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return added, nil
}

func (s *Store) UpdateModel(id, providerID, name, modelID string, contextWindow int64, vision, audio bool) (*model.ModelEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`UPDATE models SET provider_id = ?, name = ?, model_id = ?, context_window = ?, vision = ?, audio = ? WHERE id = ?`,
		providerID, name, modelID, contextWindow, boolToInt(vision), boolToInt(audio), id); err != nil {
		return nil, err
	}
	m, err := s.getModelLocked(id)
	if err != nil {
		return nil, err
	}
	return m, nil
}

func (s *Store) DeleteModel(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM models WHERE id = ?`, id)
	return err
}

// Settings
func (s *Store) GetSetting(key string) (string, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var v string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return v, true, nil
}

func (s *Store) ListSettings(prefix string) (map[string]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT key, value FROM settings WHERE key LIKE ?`, prefix+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		out[key] = value
	}
	return out, rows.Err()
}

func (s *Store) SetSetting(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

func (s *Store) DeleteSetting(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM settings WHERE key = ?`, key)
	return err
}

// Knowledge
func (s *Store) ListKnowledge(scope model.KnowledgeScope, projectID string) ([]model.KnowledgeEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	query := `SELECT id, scope, project_id, title, content, enabled, source, created_at, updated_at FROM knowledge`
	var rows *sql.Rows
	var err error
	if scope == model.KnowledgeProject {
		rows, err = s.db.Query(query+` WHERE scope = 'project' AND project_id = ? ORDER BY updated_at DESC`, projectID)
	} else if scope == model.KnowledgeGlobal {
		rows, err = s.db.Query(query + ` WHERE scope = 'global' ORDER BY updated_at DESC`)
	} else {
		rows, err = s.db.Query(query + ` ORDER BY scope ASC, updated_at DESC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.KnowledgeEntry{}
	for rows.Next() {
		k, err := scanKnowledge(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) GetKnowledge(id string) (*model.KnowledgeEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT id, scope, project_id, title, content, enabled, source, created_at, updated_at FROM knowledge WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, apperr.NotFound("knowledge entry not found")
	}
	k, err := scanKnowledge(rows)
	if err != nil {
		return nil, err
	}
	return &k, nil
}

func scanKnowledge(rows interface{ Scan(...any) error }) (model.KnowledgeEntry, error) {
	var k model.KnowledgeEntry
	var pid sql.NullString
	var enabled int
	if err := rows.Scan(&k.ID, &k.Scope, &pid, &k.Title, &k.Content, &enabled, &k.Source, &k.CreatedAt, &k.UpdatedAt); err != nil {
		return k, err
	}
	k.ProjectID = nullStringPtr(pid)
	k.Enabled = enabled != 0
	return k, nil
}

func (s *Store) CreateKnowledge(k model.KnowledgeEntry) (*model.KnowledgeEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if k.ID == "" {
		k.ID = NewID()
	}
	if k.CreatedAt == 0 {
		k.CreatedAt = Now()
	}
	k.UpdatedAt = Now()
	_, err := s.db.Exec(`INSERT INTO knowledge (id, scope, project_id, title, content, enabled, source, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		k.ID, k.Scope, k.ProjectID, k.Title, k.Content, boolInt(k.Enabled), k.Source, k.CreatedAt, k.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &k, nil
}

func (s *Store) UpdateKnowledge(id, title, content string, enabled *bool) (*model.KnowledgeEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := Now()
	if enabled != nil {
		_, err := s.db.Exec(`UPDATE knowledge SET title = ?, content = ?, enabled = ?, updated_at = ? WHERE id = ?`, title, content, boolInt(*enabled), now, id)
		if err != nil {
			return nil, err
		}
	} else {
		_, err := s.db.Exec(`UPDATE knowledge SET title = ?, content = ?, updated_at = ? WHERE id = ?`, title, content, now, id)
		if err != nil {
			return nil, err
		}
	}
	rows, err := s.db.Query(`SELECT id, scope, project_id, title, content, enabled, source, created_at, updated_at FROM knowledge WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, apperr.NotFound("knowledge entry not found")
	}
	k, err := scanKnowledge(rows)
	if err != nil {
		return nil, err
	}
	return &k, nil
}

func (s *Store) DeleteKnowledge(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM knowledge WHERE id = ?`, id)
	return err
}

// Chat disabled extensions
func (s *Store) ListChatDisabled(chatID string) (map[string][]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT kind, name FROM chat_disabled_extensions WHERE chat_id = ?`, chatID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var kind, name string
		if err := rows.Scan(&kind, &name); err != nil {
			return nil, err
		}
		out[kind] = append(out[kind], name)
	}
	return out, rows.Err()
}

func (s *Store) SetChatDisabled(chatID, kind string, names []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM chat_disabled_extensions WHERE chat_id = ? AND kind = ?`, chatID, kind); err != nil {
		return err
	}
	for _, name := range names {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO chat_disabled_extensions (chat_id, kind, name) VALUES (?, ?, ?)`, chatID, kind, name); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Questions
func (s *Store) CreateQuestion(q model.Question) (*model.Question, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if q.ID == "" {
		q.ID = NewID()
	}
	if q.CreatedAt == 0 {
		q.CreatedAt = Now()
	}
	options, _ := json.Marshal(q.Options)
	_, err := s.db.Exec(`INSERT INTO questions (id, chat_id, header, question, options, allow_custom, custom_placeholder, status, answer, selected_option, tool_call_id, created_at, answered_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, q.ID, q.ChatID, q.Header, q.Question, string(options), boolInt(q.AllowCustom), q.CustomPlaceholder, q.Status, q.Answer, q.SelectedOption, q.ToolCallID, q.CreatedAt, q.AnsweredAt)
	if err != nil {
		return nil, err
	}
	return &q, nil
}

func (s *Store) GetQuestion(id string) (*model.Question, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.getQuestion(id)
}

func (s *Store) getQuestion(id string) (*model.Question, error) {
	var q model.Question
	var options string
	var allow int
	var answer, selected, toolCall sql.NullString
	var answered sql.NullInt64
	err := s.db.QueryRow(`SELECT id, chat_id, header, question, options, allow_custom, custom_placeholder, status, answer, selected_option, tool_call_id, created_at, answered_at
		FROM questions WHERE id = ?`, id).Scan(&q.ID, &q.ChatID, &q.Header, &q.Question, &options, &allow, &q.CustomPlaceholder, &q.Status, &answer, &selected, &toolCall, &q.CreatedAt, &answered)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apperr.NotFound("question not found")
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(options), &q.Options)
	if q.Options == nil {
		q.Options = []string{}
	}
	q.AllowCustom = allow != 0
	q.Answer = nullStringPtr(answer)
	q.SelectedOption = nullStringPtr(selected)
	q.ToolCallID = nullStringPtr(toolCall)
	if answered.Valid {
		v := answered.Int64
		q.AnsweredAt = &v
	}
	return &q, nil
}

func (s *Store) AnswerQuestion(id, answer string, selected *string) (*model.Question, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := Now()
	res, err := s.db.Exec(`UPDATE questions SET status = 'answered', answer = ?, selected_option = ?, answered_at = ? WHERE id = ? AND status = 'pending'`, answer, selected, now, id)
	if err != nil {
		return nil, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		if _, err := s.getQuestion(id); err != nil {
			return nil, err
		}
		return nil, apperr.Conflict("question already answered")
	}
	return s.getQuestion(id)
}

// CancelQuestion marks a pending question as cancelled (e.g. the run was
// stopped or the confirmation context expired) so it cannot resurface as a
// stale pending card in later runs.
func (s *Store) CancelQuestion(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE questions SET status = 'cancelled', answered_at = ? WHERE id = ? AND status = 'pending'`, Now(), id)
	return err
}

func (s *Store) DeleteQuestion(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM questions WHERE id = ?`, id)
	return err
}

// Backups
func (s *Store) ListBackups(projectID string) ([]model.Backup, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT id, project_id, name, path, size, includes_chats, source, created_at FROM backups WHERE project_id = ? ORDER BY created_at DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Backup{}
	for rows.Next() {
		b, err := scanBackup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) GetBackup(id string) (*model.Backup, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.getBackup(id)
}

func (s *Store) getBackup(id string) (*model.Backup, error) {
	rows, err := s.db.Query(`SELECT id, project_id, name, path, size, includes_chats, source, created_at FROM backups WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, apperr.NotFound("backup not found")
	}
	b, err := scanBackup(rows)
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func scanBackup(rows interface{ Scan(...any) error }) (model.Backup, error) {
	var b model.Backup
	var incl int
	if err := rows.Scan(&b.ID, &b.ProjectID, &b.Name, &b.Path, &b.Size, &incl, &b.Source, &b.CreatedAt); err != nil {
		return b, err
	}
	b.IncludesChats = incl != 0
	if st, err := os.Stat(b.Path); err == nil {
		b.Exists = true
		b.Size = st.Size()
	}
	return b, nil
}

func (s *Store) CreateBackup(b model.Backup) (*model.Backup, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b.ID == "" {
		b.ID = NewID()
	}
	if b.CreatedAt == 0 {
		b.CreatedAt = Now()
	}
	_, err := s.db.Exec(`INSERT INTO backups (id, project_id, name, path, size, includes_chats, source, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.ProjectID, b.Name, b.Path, b.Size, boolInt(b.IncludesChats), b.Source, b.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (s *Store) UpdateBackup(b model.Backup) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE backups SET name = ?, path = ?, size = ?, includes_chats = ?, source = ? WHERE id = ?`,
		b.Name, b.Path, b.Size, boolInt(b.IncludesChats), b.Source, b.ID)
	return err
}

func (s *Store) DeleteBackup(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM backups WHERE id = ?`, id)
	return err
}

func (s *Store) ImportChats(projectID string, chats []model.Chat, messages []model.Message, summaries map[string]model.ChatSummary) (int, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	now := Now()
	chatCount, msgCount := 0, 0
	seen := map[string]string{}
	messageIDs := map[string]map[string]string{}
	lastMessageID := map[string]string{}
	for _, c := range chats {
		newID := NewID()
		seen[c.ID] = newID
		title := strings.TrimSpace(c.Title)
		if title == "" {
			title = "Restored chat"
		}
		if runes := []rune(title); len(runes) > 120 {
			title = string(runes[:120])
		}
		modelID := c.ModelID
		if modelID != nil {
			var exists int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM models WHERE id = ?`, *modelID).Scan(&exists); err != nil {
				return 0, 0, err
			}
			if exists == 0 {
				modelID = nil
			}
		}
		createdAt := c.CreatedAt
		if createdAt == 0 {
			createdAt = now
		}
		updatedAt := c.UpdatedAt
		if updatedAt == 0 {
			updatedAt = createdAt
		}
		if _, err := tx.Exec(`INSERT INTO chats (id, project_id, title, model_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
			newID, projectID, title, modelID, createdAt, updatedAt); err != nil {
			continue
		}
		chatCount++
		messageIDs[c.ID] = map[string]string{}
	}
	for _, m := range messages {
		newChat, ok := seen[m.ChatID]
		if !ok {
			continue
		}
		role := m.Role
		if role != "system" && role != "user" && role != "assistant" && role != "tool" {
			role = "user"
		}
		createdAt := m.CreatedAt
		if createdAt == 0 {
			createdAt = now
		}
		calls := normalizeImportedToolCalls(m.ToolCalls)
		var callsJSON any
		if len(calls) > 0 {
			data, _ := json.Marshal(calls)
			callsJSON = string(data)
		}
		newID := NewID()
		if _, err := tx.Exec(`INSERT INTO messages (id, chat_id, role, content, reasoning, tool_calls, tool_call_id, model_id, duration_ms, completion_tokens, generation_ms, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			newID, newChat, role, m.Content, m.Reasoning, callsJSON, m.ToolCallID, m.ModelID, m.DurationMS, m.CompletionTokens, m.GenerationMS, createdAt); err != nil {
			return 0, 0, err
		}
		if m.ID != "" {
			messageIDs[m.ChatID][m.ID] = newID
		}
		lastMessageID[m.ChatID] = newID
		msgCount++
	}
	for sourceChatID, summary := range summaries {
		newChat, ok := seen[sourceChatID]
		if !ok || strings.TrimSpace(summary.Summary) == "" {
			continue
		}
		covered := messageIDs[sourceChatID][summary.CoveredMessageID]
		if covered == "" {
			covered = lastMessageID[sourceChatID]
		}
		if covered == "" {
			continue
		}
		updatedAt := summary.UpdatedAt
		if updatedAt == 0 {
			updatedAt = now
		}
		if _, err := tx.Exec(`INSERT INTO chat_summaries (chat_id, summary, covered_message_id, updated_at) VALUES (?, ?, ?, ?)`,
			newChat, summary.Summary, covered, updatedAt); err != nil {
			return 0, 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, err
	}
	return chatCount, msgCount, nil
}

func normalizeImportedToolCalls(calls []model.ToolCall) []model.ToolCall {
	out := []model.ToolCall{}
	for _, call := range calls {
		if call.ID == "" || call.Function.Name == "" {
			continue
		}
		if call.Type == "" {
			call.Type = "function"
		}
		out = append(out, call)
	}
	return out
}

// Database management
func (s *Store) SizeBytes() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var total int64
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if st, err := os.Stat(s.path + suffix); err == nil {
			total += st.Size()
		}
	}
	return total
}

func (s *Store) Settings() model.DatabaseSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settingsLocked()
}

func (s *Store) Relocate(input string) (model.DatabaseSettings, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return s.Settings(), apperr.BadRequest("database path is required")
	}
	target := config.ExpandPath(input)
	info, statErr := os.Stat(target)
	if statErr == nil && info.IsDir() {
		target = filepath.Join(target, "ksagent.db")
	} else if statErr != nil && filepath.Ext(target) == "" {
		target = filepath.Join(target, "ksagent.db")
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return s.Settings(), apperr.BadRequest("cannot create database directory: %v", err)
	}
	probe, err := os.CreateTemp(filepath.Dir(target), ".ks-agent-write-*")
	if err != nil {
		return s.Settings(), apperr.BadRequest("database directory is not writable: %v", err)
	}
	probe.Close()
	os.Remove(probe.Name())

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg.DBManagedByEnv {
		return s.settingsLocked(), apperr.BadRequest("database path is managed by KS_DB_PATH")
	}
	if samePath(target, s.path) {
		return s.settingsLocked(), nil
	}
	if _, err := os.Stat(target); err == nil {
		return s.settingsLocked(), apperr.Conflict("database already exists at %s", target)
	}
	if _, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return s.settingsLocked(), apperr.Conflict("database is busy, try again")
	}
	tmp := target + ".tmp-" + NewID()
	if err := copyFile(s.path, tmp); err != nil {
		return s.settingsLocked(), apperr.BadRequest("cannot copy database: %v", err)
	}
	verify, err := sql.Open("sqlite", "file:"+tmp+"?mode=ro")
	if err != nil {
		os.Remove(tmp)
		return s.settingsLocked(), apperr.BadRequest("cannot verify database: %v", err)
	}
	var check string
	err = verify.QueryRow(`PRAGMA integrity_check`).Scan(&check)
	verify.Close()
	if err != nil || strings.ToLower(strings.TrimSpace(check)) != "ok" {
		os.Remove(tmp)
		return s.settingsLocked(), apperr.BadRequest("copied database failed integrity check")
	}
	if err := s.db.Close(); err != nil {
		os.Remove(tmp)
		return s.settingsLocked(), apperr.Conflict("database is busy, try again")
	}
	oldPath := s.path
	if err := os.Rename(tmp, target); err != nil {
		_ = s.open(oldPath)
		os.Remove(tmp)
		return s.settingsLocked(), apperr.BadRequest("cannot move database into place: %v", err)
	}
	if err := s.open(target); err != nil {
		_ = s.open(oldPath)
		_ = os.Remove(target)
		return s.settingsLocked(), apperr.BadRequest("cannot open relocated database: %v", err)
	}
	_ = os.WriteFile(s.locFile, []byte(fmt.Sprintf("{\"path\":%q}\n", target)), 0o644)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if oldPath != target {
			_ = os.Remove(oldPath + suffix)
		}
	}
	return s.settingsLocked(), nil
}

func (s *Store) settingsLocked() model.DatabaseSettings {
	var total int64
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if st, err := os.Stat(s.path + suffix); err == nil {
			total += st.Size()
		}
	}
	return model.DatabaseSettings{
		Path: s.path, Directory: filepath.Dir(s.path),
		DefaultPath: s.cfg.DefaultDBPath(), DefaultDirectory: s.cfg.DefaultDBDir(),
		SizeBytes: total, ManagedByEnv: s.cfg.DBManagedByEnv,
	}
}

// Convenience
func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func nullStringPtr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func samePath(a, b string) bool {
	aa, _ := filepath.Abs(a)
	bb, _ := filepath.Abs(b)
	return aa == bb
}

func (s *Store) ListQuestions(chatID string) ([]model.Question, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT id, chat_id, header, question, options, allow_custom, custom_placeholder, status, answer, selected_option, tool_call_id, created_at, answered_at
		FROM questions WHERE chat_id = ? ORDER BY created_at ASC`, chatID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Question{}
	for rows.Next() {
		var q model.Question
		var options string
		var allow int
		var answer, selected, toolCall sql.NullString
		var answered sql.NullInt64
		if err := rows.Scan(&q.ID, &q.ChatID, &q.Header, &q.Question, &options, &allow, &q.CustomPlaceholder, &q.Status, &answer, &selected, &toolCall, &q.CreatedAt, &answered); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(options), &q.Options)
		if q.Options == nil {
			q.Options = []string{}
		}
		q.AllowCustom = allow != 0
		q.Answer = nullStringPtr(answer)
		q.SelectedOption = nullStringPtr(selected)
		q.ToolCallID = nullStringPtr(toolCall)
		if answered.Valid {
			v := answered.Int64
			q.AnsweredAt = &v
		}
		out = append(out, q)
	}
	return out, rows.Err()
}
