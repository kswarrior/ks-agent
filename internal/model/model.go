package model

type Project struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	CreatedAt int64  `json:"createdAt"`
}

type BackupSource string

const (
	BackupCreated  BackupSource = "created"
	BackupUploaded BackupSource = "uploaded"
	BackupURL      BackupSource = "url"
)

type Backup struct {
	ID            string       `json:"id"`
	ProjectID     string       `json:"projectId"`
	Name          string       `json:"name"`
	Path          string       `json:"path"`
	Size          int64        `json:"size"`
	IncludesChats bool         `json:"includesChats"`
	Source        BackupSource `json:"source"`
	CreatedAt     int64        `json:"createdAt"`
	Exists        bool         `json:"exists"`
}

type BackupRestoreResult struct {
	OK       bool `json:"ok"`
	Files    int  `json:"files"`
	Chats    int  `json:"chats"`
	Messages int  `json:"messages"`
}

type Chat struct {
	ID        string  `json:"id"`
	ProjectID string  `json:"projectId"`
	Title     string  `json:"title"`
	ModelID   *string `json:"modelId"`
	CreatedAt int64   `json:"createdAt"`
	UpdatedAt int64   `json:"updatedAt"`
}

type ToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ToolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function ToolCallFunction `json:"function"`
}

type Message struct {
	ID               string     `json:"id"`
	ChatID           string     `json:"chatId"`
	Role             string     `json:"role"`
	Content          string     `json:"content"`
	Reasoning        string     `json:"reasoning"`
	ToolCalls        []ToolCall `json:"toolCalls"`
	ToolCallID       *string    `json:"toolCallId"`
	ModelID          *string    `json:"modelId"`
	DurationMS       *int64     `json:"durationMs"`
	CompletionTokens *int64     `json:"completionTokens"`
	GenerationMS     *int64     `json:"generationMs"`
	CreatedAt        int64      `json:"createdAt"`
}

type ChatSummary struct {
	ChatID           string `json:"chatId"`
	Summary          string `json:"summary"`
	CoveredMessageID string `json:"coveredMessageId"`
	UpdatedAt        int64  `json:"updatedAt"`
}

type SubagentRecordTool struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Arguments  string `json:"arguments"`
	Status     string `json:"status"`
	Output     string `json:"output,omitempty"`
	DurationMS int64  `json:"durationMs,omitempty"`
}

type SubagentContextSummary struct {
	Summary         string `json:"summary"`
	CoveredMessages int    `json:"coveredMessages"`
	TotalMessages   int    `json:"totalMessages"`
	UpdatedAt       int64  `json:"updatedAt"`
}

type SubagentRecord struct {
	ID             string                  `json:"id"`
	ChatID         string                  `json:"chatId"`
	RunID          string                  `json:"runId,omitempty"`
	ParentCallID   string                  `json:"parentCallId"`
	Role           string                  `json:"role"`
	Task           string                  `json:"task"`
	ModelID        string                  `json:"modelId,omitempty"`
	Status         string                  `json:"status"`
	Content        string                  `json:"content"`
	Summary        string                  `json:"summary"`
	Steps          int64                   `json:"steps"`
	MaxSteps       int64                   `json:"maxSteps"`
	DurationMS     int64                   `json:"durationMs,omitempty"`
	Tools          []SubagentRecordTool    `json:"tools"`
	ContextTokens  int64                   `json:"contextTokens,omitempty"`
	ContextWindow  int64                   `json:"contextWindow,omitempty"`
	ContextSummary *SubagentContextSummary `json:"contextSummary,omitempty"`
	SummaryBusy    bool                    `json:"summaryBusy,omitempty"`
	SummaryError   string                  `json:"summaryError,omitempty"`
	CreatedAt      int64                   `json:"createdAt"`
	UpdatedAt      int64                   `json:"updatedAt"`
}

type Provider struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	BaseURL        string `json:"baseUrl"`
	APIKey         string `json:"apiKey"`
	ModelsEndpoint string `json:"modelsEndpoint,omitempty"`
	CreatedAt      int64  `json:"createdAt"`
}

type ProviderPublic struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	BaseURL        string `json:"baseUrl"`
	ModelsEndpoint string `json:"modelsEndpoint"`
	HasKey         bool   `json:"hasKey"`
	CreatedAt      int64  `json:"createdAt"`
}

func (p Provider) Public() ProviderPublic {
	return ProviderPublic{
		ID: p.ID, Name: p.Name, BaseURL: p.BaseURL, ModelsEndpoint: p.ModelsEndpoint,
		HasKey: p.APIKey != "", CreatedAt: p.CreatedAt,
	}
}

type ModelEntry struct {
	ID            string `json:"id"`
	ProviderID    string `json:"providerId"`
	Name          string `json:"name"`
	ModelID       string `json:"modelId"`
	ContextWindow int64  `json:"contextWindow"`
	Vision        bool   `json:"vision"`
	Audio         bool   `json:"audio"`
	CreatedAt     int64  `json:"createdAt"`
	ProviderName  string `json:"providerName,omitempty"`
}

// ModelSeed describes a model to add to a provider during discovery sync.
type ModelSeed struct {
	ModelID string
	Name    string
}

type ExtensionTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type ExtensionInfo struct {
	Name        string          `json:"name"`
	Version     string          `json:"version"`
	Description string          `json:"description"`
	Tools       []ExtensionTool `json:"tools"`
	Hooks       []string        `json:"hooks"`
	Status      string          `json:"status"`
	Error       string          `json:"error,omitempty"`
}

type KnowledgeScope string
type KnowledgeSource string

const (
	KnowledgeGlobal  KnowledgeScope = "global"
	KnowledgeProject KnowledgeScope = "project"

	KnowledgeManual    KnowledgeSource = "manual"
	KnowledgeGenerated KnowledgeSource = "generated"
)

type KnowledgeEntry struct {
	ID        string          `json:"id"`
	Scope     KnowledgeScope  `json:"scope"`
	ProjectID *string         `json:"projectId"`
	Title     string          `json:"title"`
	Content   string          `json:"content"`
	Enabled   bool            `json:"enabled"`
	Source    KnowledgeSource `json:"source"`
	CreatedAt int64           `json:"createdAt"`
	UpdatedAt int64           `json:"updatedAt"`
}

type ChatKnowledgeInfo struct {
	ID        string          `json:"id"`
	Scope     KnowledgeScope  `json:"scope"`
	ProjectID *string         `json:"projectId"`
	Title     string          `json:"title"`
	Source    KnowledgeSource `json:"source"`
	Enabled   bool            `json:"enabled"`
	CreatedAt int64           `json:"createdAt"`
	UpdatedAt int64           `json:"updatedAt"`
}

type KnowledgeJobStatus string

const (
	KnowledgeJobRunning   KnowledgeJobStatus = "running"
	KnowledgeJobCompleted KnowledgeJobStatus = "completed"
	KnowledgeJobError     KnowledgeJobStatus = "error"
)

type KnowledgeJob struct {
	ID         string             `json:"id"`
	ProjectID  string             `json:"projectId"`
	ModelID    string             `json:"modelId,omitempty"`
	Status     KnowledgeJobStatus `json:"status"`
	StartedAt  int64              `json:"startedAt"`
	FinishedAt int64              `json:"finishedAt,omitempty"`
	EntryID    string             `json:"entryId,omitempty"`
	Error      string             `json:"error,omitempty"`
}

type SkillInfo struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Path        string   `json:"path"`
	Source      string   `json:"source"`
	Writable    bool     `json:"writable"`
	Projects    []string `json:"projects"`
}

type SkillDetail struct {
	SkillInfo
	Content string `json:"content"`
}

type McpToolInfo struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type McpServerInfo struct {
	Name           string        `json:"name"`
	Transport      string        `json:"transport"`
	Tools          []McpToolInfo `json:"tools"`
	Status         string        `json:"status"`
	Error          string        `json:"error,omitempty"`
	InstallCommand string        `json:"installCommand,omitempty"`
	Projects       []string      `json:"projects"`
}

type McpServerDetail struct {
	McpServerInfo
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args"`
	Env       map[string]string `json:"env"`
	Cwd       string            `json:"cwd,omitempty"`
	URL       string            `json:"url,omitempty"`
	Headers   map[string]string `json:"headers"`
	TimeoutMS int64             `json:"timeoutMs"`
}

type LspServerInfo struct {
	Name           string   `json:"name"`
	Command        string   `json:"command"`
	Extensions     []string `json:"extensions"`
	LanguageID     string   `json:"languageId"`
	InstallCommand string   `json:"installCommand,omitempty"`
	Status         string   `json:"status"`
	Error          string   `json:"error,omitempty"`
	Projects       []string `json:"projects"`
}

type LspServerDetail struct {
	LspServerInfo
	Args                  []string          `json:"args"`
	Env                   map[string]string `json:"env"`
	InitializationOptions map[string]any    `json:"initializationOptions,omitempty"`
}

type ChatExtensionsState struct {
	Skills     []ChatSkill     `json:"skills"`
	Knowledge  []ChatKnowledge `json:"knowledge"`
	McpServers []ChatMcpServer `json:"mcpServers"`
	LspServers []ChatLspServer `json:"lspServers"`
	// BrowserEnabled reflects the per-chat browser toggle combined with the
	// global KS_BROWSER_ENABLED server setting.
	BrowserEnabled bool `json:"browserEnabled"`
}

type ChatSkill struct {
	SkillInfo
	Enabled bool `json:"enabled"`
}

type ChatKnowledge struct {
	ChatKnowledgeInfo
	Enabled bool `json:"enabled"`
}

type ChatMcpServer struct {
	McpServerInfo
	Enabled bool `json:"enabled"`
}

type ChatLspServer struct {
	LspServerInfo
	Enabled bool `json:"enabled"`
}

type RetrySettings struct {
	Enabled             bool    `json:"enabled"`
	Unlimited           bool    `json:"unlimited"`
	MaxRetries          int     `json:"maxRetries"`
	BaseDelayMS         int     `json:"baseDelayMs"`
	MaxDelayMS          int     `json:"maxDelayMs"`
	Multiplier          float64 `json:"multiplier"`
	Jitter              bool    `json:"jitter"`
	RetryOnNetwork      bool    `json:"retryOnNetwork"`
	RetryOnServerErrors bool    `json:"retryOnServerErrors"`
	RetryOnStatusCodes  []int   `json:"retryOnStatusCodes"`
	HonorRetryAfter     bool    `json:"honorRetryAfter"`
}

type DatabaseSettings struct {
	Path             string `json:"path"`
	Directory        string `json:"directory"`
	DefaultPath      string `json:"defaultPath"`
	DefaultDirectory string `json:"defaultDirectory"`
	SizeBytes        int64  `json:"sizeBytes"`
	ManagedByEnv     bool   `json:"managedByEnv"`
}

type Question struct {
	ID                string   `json:"id"`
	ChatID            string   `json:"chatId"`
	Header            string   `json:"header"`
	Question          string   `json:"question"`
	Options           []string `json:"options"`
	AllowCustom       bool     `json:"allowCustom"`
	CustomPlaceholder string   `json:"customPlaceholder,omitempty"`
	Status            string   `json:"status"`
	Answer            *string  `json:"answer"`
	SelectedOption    *string  `json:"selectedOption"`
	ToolCallID        *string  `json:"toolCallId"`
	CreatedAt         int64    `json:"createdAt"`
	AnsweredAt        *int64   `json:"answeredAt"`
}

type PreviewDetection struct {
	Command        string  `json:"command"`
	Port           int     `json:"port"`
	Framework      string  `json:"framework"`
	Cwd            string  `json:"cwd"`
	Script         *string `json:"script"`
	PackageManager *string `json:"packageManager"`
	Note           string  `json:"note"`
}

type PreviewStatus struct {
	ProjectID string           `json:"projectId"`
	Status    string           `json:"status"`
	Command   string           `json:"command"`
	Port      int              `json:"port"`
	Cwd       string           `json:"cwd"`
	Framework string           `json:"framework"`
	ProxyPort *int             `json:"proxyPort"`
	ProxyPath *string          `json:"proxyPath"`
	URL       *string          `json:"url"`
	Output    string           `json:"output"`
	Error     *string          `json:"error"`
	Owned     bool             `json:"owned"`
	Detected  PreviewDetection `json:"detected"`
	StartedAt *int64           `json:"startedAt"`
	ReadyAt   *int64           `json:"readyAt"`
}

type AndroidStatus struct {
	ProjectID      string  `json:"projectId"`
	Status         string  `json:"status"`
	Stage          string  `json:"stage"`
	Token          string  `json:"token,omitempty"`
	Serial         string  `json:"serial,omitempty"`
	AVD            string  `json:"avd,omitempty"`
	PackageName    string  `json:"packageName,omitempty"`
	Activity       string  `json:"activity,omitempty"`
	APKPath        string  `json:"apkPath,omitempty"`
	Module         string  `json:"module,omitempty"`
	SDKRoot        string  `json:"sdkRoot,omitempty"`
	AndroidProject bool    `json:"androidProject"`
	Width          int     `json:"width,omitempty"`
	Height         int     `json:"height,omitempty"`
	Rotation       int     `json:"rotation"`
	KVM            bool    `json:"kvm"`
	Acceleration   string  `json:"acceleration"`
	RAMMB          int     `json:"ramMb"`
	PID            int     `json:"pid,omitempty"`
	StartedAt      *int64  `json:"startedAt"`
	ReadyAt        *int64  `json:"readyAt"`
	Output         string  `json:"output"`
	Error          *string `json:"error"`
	StreamPath     string  `json:"streamPath,omitempty"`
	UIAttached     bool    `json:"uiAttached"`
	Note           string  `json:"note,omitempty"`
}

type ToolDef struct {
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

type ToolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Category    string `json:"category"`
}

type ToolSettings struct {
	Tools    []ToolInfo `json:"tools"`
	Disabled []string   `json:"disabled"`
}

type ToolFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type ToolResult struct {
	OK     bool   `json:"ok"`
	Output string `json:"output"`
}

type AgentEvent map[string]any
