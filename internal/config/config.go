package config

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"ks-agent/internal/embedded"
)

type Config struct {
	Root            string
	Port            string
	Workspace       string
	DBPath          string
	DBManagedByEnv  bool
	SkillsDirs      []string
	ExtensionsDir   string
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

	AndroidSDK               string
	AndroidAVDHome           string
	AndroidRAMMB             int
	AndroidCores             int
	AndroidBootTimeoutSec    int
	AndroidIdleTimeoutSec    int
	AndroidBuildTimeoutSec   int
	AndroidInstallTimeoutSec int

	// LoginPassword is the optional UI login password (KS_LOGIN_PASSWORD).
	// Login is only effective when this is set; the on/off toggle in
	// Settings → Security persists the enabled flag in the DB.
	LoginPassword       string
	BrowserEnabled      bool
	BrowserBin          string
	BrowserProfileDir   string
	BrowserHeadless     bool
	BrowserIdleTimeout  int
	BrowserDownloadRoot string
	BrowserUploadDirs   []string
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
	extensionsDir := abs(envOr("KS_EXTENSIONS_DIR", filepath.Join(root, "extensions")))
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
		// Release builds ship ks-agent and ks-engine side by side; the
		// engine next to the running executable wins over the dev paths.
		if exe, exeErr := os.Executable(); exeErr == nil {
			exeDir := filepath.Dir(exe)
			sibling := filepath.Join(exeDir, "ks-engine")
			candidates = append([]string{sibling, filepath.Join(exeDir, "bin", "ks-engine")}, candidates...)
		}
		for _, c := range candidates {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				engineBin = c
				break
			}
		}
		if engineBin == "" {
			// Release builds embed the Rust engine binary; extract it to a
			// temp file when no engine is found on disk.
			if emb, ok := embeddedEngineBin(); ok {
				engineBin = emb
			} else {
				engineBin = candidates[0]
			}
		}
	}

	androidSDK := strings.TrimSpace(os.Getenv("KS_ANDROID_SDK"))
	if androidSDK == "" {
		androidSDK = strings.TrimSpace(os.Getenv("ANDROID_HOME"))
	}
	if androidSDK == "" {
		androidSDK = strings.TrimSpace(os.Getenv("ANDROID_SDK_ROOT"))
	}
	androidAVDHome := strings.TrimSpace(os.Getenv("KS_ANDROID_AVD_HOME"))
	if androidAVDHome == "" {
		androidAVDHome = filepath.Join(configDir, "android", "avd")
	}
	androidAVDHome = abs(androidAVDHome)

	return &Config{
		Root:            root,
		Port:            envOr("PORT", "8080"),
		Workspace:       workspace,
		DBPath:          dbPath,
		DBManagedByEnv:  dbManaged,
		SkillsDirs:      skillsDirs,
		ExtensionsDir:   extensionsDir,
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

		AndroidSDK:               androidSDK,
		AndroidAVDHome:           androidAVDHome,
		AndroidRAMMB:             envIntRange("KS_ANDROID_RAM_MB", 2048, 1024, 6144),
		AndroidCores:             envIntRange("KS_ANDROID_CORES", 2, 1, 8),
		AndroidBootTimeoutSec:    envIntRange("KS_ANDROID_BOOT_TIMEOUT_SEC", 600, 30, 3600),
		AndroidIdleTimeoutSec:    envIntRange("KS_ANDROID_IDLE_TIMEOUT_SEC", 180, 15, 3600),
		AndroidBuildTimeoutSec:   envIntRange("KS_ANDROID_BUILD_TIMEOUT_SEC", 600, 30, 3600),
		AndroidInstallTimeoutSec: envIntRange("KS_ANDROID_INSTALL_TIMEOUT_SEC", 300, 30, 3600),

		LoginPassword:       loginPasswordFromEnv(),
		BrowserEnabled:      envBool("KS_BROWSER_ENABLED", true),
		BrowserBin:          strings.TrimSpace(os.Getenv("KS_BROWSER_BIN")),
		BrowserProfileDir:   abs(envOr("KS_BROWSER_PROFILE_DIR", filepath.Join(configDir, "browser", "profile"))),
		BrowserHeadless:     envBool("KS_BROWSER_HEADLESS", defaultBrowserHeadless()),
		BrowserIdleTimeout:  envIntRange("KS_BROWSER_IDLE_TIMEOUT_SEC", 1800, 30, 86400),
		BrowserDownloadRoot: abs(envOr("KS_BROWSER_DOWNLOAD_DIR", filepath.Join(configDir, "browser", "downloads"))),
		BrowserUploadDirs:   absList(os.Getenv("KS_BROWSER_UPLOAD_DIRS")),
	}
}

func defaultBrowserHeadless() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	if strings.TrimSpace(os.Getenv("DISPLAY")) != "" || strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY")) != "" {
		return false
	}
	return true
}

func absList(raw string) []string {
	var out []string
	for _, part := range filepath.SplitList(raw) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out = append(out, abs(part))
	}
	return out
}

func loginPasswordFromEnv() string {
	if v := strings.TrimSpace(os.Getenv("KS_LOGIN_PASSWORD")); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv("KS_AUTH_PASSWORD"))
}

func envBool(key string, fallback bool) bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch value {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

func envIntRange(key string, fallback, minValue, maxValue int) int {
	value := envInt(key, fallback)
	if value < minValue {
		return minValue
	}
	if value > maxValue {
		return maxValue
	}
	return value
}

func (c *Config) EnsureDirs() error {
	dirs := []string{
		c.ConfigDir,
		filepath.Dir(c.DBPath),
		c.Workspace,
		c.SkillsDirs[0],
		filepath.Dir(c.ProjectRegistry),
	}
	if strings.TrimSpace(c.ExtensionsDir) != "" {
		dirs = append(dirs, c.ExtensionsDir)
	}
	for _, dir := range dirs {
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

// embeddedEngineBin extracts the embedded Rust engine binary to a temp file
// (release builds only) and returns its path, or ok=false when not built with
// the release tag.
func embeddedEngineBin() (string, bool) {
	return embeddedEngineBinImpl()
}

//go:build !release
func embeddedEngineBinImpl() (string, bool) { return "", false }

//go:build release
func embeddedEngineBinImpl() (string, bool) {
	if len(embedded.Engine) == 0 {
		return "", false
	}
	dir, err := os.MkdirTemp("", "ks-agent-engine-*")
	if err != nil {
		return "", false
	}
	path := filepath.Join(dir, "ks-engine")
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	if err := os.WriteFile(path, embedded.Engine, 0o755); err != nil {
		return "", false
	}
	return path, true
}
