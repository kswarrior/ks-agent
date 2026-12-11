package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	Root            string
	Port            string
	Workspace       string
	DBPath          string
	DBManagedByEnv  bool
	SkillsDirs      []string
	MCPFile         string
	LSPFile         string
	ConfigDir       string
	ProjectRegistry string
	DistDir         string
	EngineBin       string
	EngineDebug     bool
	ShellTimeoutMS  int
	ToolOutputLimit int
	PreviewBind     string
	PreviewProxy    string
}

func FromEnv() *Config {
	root := strings.TrimSpace(os.Getenv("KS_ROOT_DIR"))
	if root == "" {
		root, _ = os.Getwd()
	}
	root, _ = filepath.Abs(root)

	workspace := strings.TrimSpace(os.Getenv("KS_PROJECTS_DIR"))
	if workspace == "" {
		workspace = strings.TrimSpace(os.Getenv("KS_WORKSPACE"))
	}
	if workspace == "" {
		workspace = filepath.Join(root, "project")
	}
	workspace, _ = filepath.Abs(workspace)

	configDir := filepath.Join(root, ".ks-agent")
	mcpFile := strings.TrimSpace(os.Getenv("KS_MCP_CONFIG"))
	if mcpFile == "" {
		mcpFile = filepath.Join(configDir, "mcp.json")
	}
	lspFile := strings.TrimSpace(os.Getenv("KS_LSP_CONFIG"))
	if lspFile == "" {
		lspFile = filepath.Join(configDir, "lsp.json")
	}

	skillsEnv := strings.TrimSpace(os.Getenv("KS_SKILLS_DIR"))
	var skillsDirs []string
	if skillsEnv != "" {
		for _, part := range filepath.SplitList(skillsEnv) {
			if part = strings.TrimSpace(part); part != "" {
				skillsDirs = append(skillsDirs, abs(part))
			}
		}
	} else {
		skillsDirs = []string{
			filepath.Join(configDir, "skills"),
			filepath.Join(root, "skills"),
			filepath.Join(root, ".opencode", "skills"),
		}
	}

	dbManaged := false
	dbPath := strings.TrimSpace(os.Getenv("KS_DB_PATH"))
	if dbPath == "" {
		dbPath = strings.TrimSpace(os.Getenv("KS_SQLITE_PATH"))
	}
	if dbPath == "" {
		dataDir := strings.TrimSpace(os.Getenv("KS_DATA_DIR"))
		if dataDir == "" {
			dataDir = filepath.Join(root, "storage")
		}
		dbPath = filepath.Join(abs(dataDir), "ksagent.db")
	} else {
		dbManaged = true
	}
	dbPath = abs(dbPath)

	engineBin := strings.TrimSpace(os.Getenv("KS_ENGINE_BIN"))
	if engineBin == "" {
		candidates := []string{
			filepath.Join(root, "bin", "ks-engine"),
			filepath.Join(root, "engine", "target", "release", "ks-engine"),
			filepath.Join(root, "engine", "target", "debug", "ks-engine"),
		}
		for _, c := range candidates {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				engineBin = c
				break
			}
		}
		if engineBin == "" {
			engineBin = candidates[0]
		}
	}

	return &Config{
		Root:            root,
		Port:            envOr("PORT", "8080"),
		Workspace:       workspace,
		DBPath:          dbPath,
		DBManagedByEnv:  dbManaged,
		SkillsDirs:      skillsDirs,
		MCPFile:         abs(mcpFile),
		LSPFile:         abs(lspFile),
		ConfigDir:       configDir,
		ProjectRegistry: filepath.Join(configDir, "projects.json"),
		DistDir:         filepath.Join(root, "dist"),
		EngineBin:       engineBin,
		EngineDebug:     os.Getenv("KS_ENGINE_DEBUG") == "1",
		ShellTimeoutMS:  envInt("KS_SHELL_TIMEOUT_MS", 120000),
		ToolOutputLimit: envInt("KS_TOOL_OUTPUT_LIMIT_CHARS", 50000),
		PreviewBind:     envOr("KS_PREVIEW_BIND", "127.0.0.1"),
		PreviewProxy:    envOr("KS_PREVIEW_PROXY_BIND", ""),
	}
}

func (c *Config) EnsureDirs() error {
	for _, dir := range []string{
		c.ConfigDir,
		filepath.Dir(c.DBPath),
		c.Workspace,
		c.SkillsDirs[0],
		filepath.Dir(c.ProjectRegistry),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
	}
	for _, dir := range c.SkillsDirs[1:] {
		_ = os.MkdirAll(dir, 0o755)
	}
	return nil
}

func (c *Config) Addr() string { return net.JoinHostPort("", c.Port) }

func (c *Config) DefaultDBPath() string { return filepath.Join(c.Root, "storage", "ksagent.db") }
func (c *Config) DefaultDBDir() string  { return filepath.Join(c.Root, "storage") }

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key)))
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}

func abs(p string) string {
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[2:])
		}
	}
	a, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return a
}

func ExpandPath(p string) string { return abs(strings.TrimSpace(p)) }
