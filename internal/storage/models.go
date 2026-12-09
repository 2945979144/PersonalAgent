package storage

import "time"

type RunStatus string

const (
	RunStatusRunning          RunStatus = "running"
	RunStatusAwaitingInput    RunStatus = "awaiting_input"
	RunStatusAwaitingApproval RunStatus = "awaiting_approval"
	RunStatusCommitting       RunStatus = "committing"
	RunStatusCompleted        RunStatus = "completed"
	RunStatusFailed           RunStatus = "failed"
	RunStatusCancelled        RunStatus = "cancelled"
	RunStatusRolledBack       RunStatus = "rolled_back"
)

type ChangeSetStatus string

const (
	ChangeSetPending    ChangeSetStatus = "pending"
	ChangeSetCommitted  ChangeSetStatus = "committed"
	ChangeSetRejected   ChangeSetStatus = "rejected"
	ChangeSetRolledBack ChangeSetStatus = "rolled_back"
)

type TxOpType string

const (
	TxOpPatch  TxOpType = "patch"
	TxOpCreate TxOpType = "create"
	TxOpMove   TxOpType = "move"
	TxOpDelete TxOpType = "delete"
)

type Workspace struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	RootPath  string    `json:"root_path"`
	FileCount int       `json:"file_count"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Session struct {
	ID           string    `json:"id"`
	WorkspaceID  string    `json:"workspace_id"`
	Title        string    `json:"title"`
	ThinkingMode string    `json:"thinking_mode"` // "disabled" | "enabled"
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type Message struct {
	ID               string    `json:"id"`
	SessionID        string    `json:"session_id"`
	RunID            string    `json:"run_id,omitempty"`
	Role             string    `json:"role"` // "system" | "user" | "assistant" | "tool"
	Content          string    `json:"content"`
	ReasoningContent string    `json:"reasoning_content,omitempty"`
	ToolCallsJSON    string    `json:"tool_calls_json,omitempty"`
	ToolCallID       string    `json:"tool_call_id,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

type Run struct {
	ID               string     `json:"id"`
	SessionID        string     `json:"session_id"`
	Status           RunStatus  `json:"status"`
	Model            string     `json:"model"`
	ThinkingMode     string     `json:"thinking_mode"`
	TotalSteps       int        `json:"total_steps"`
	PromptTokens     int        `json:"prompt_tokens"`
	CachedTokens     int        `json:"cached_tokens"`
	CompletionTokens int        `json:"completion_tokens"`
	DurationMS       int64      `json:"duration_ms"`
	ErrorMessage     string     `json:"error_message,omitempty"`
	PendingQuestion  string     `json:"pending_question,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	FinishedAt       *time.Time `json:"finished_at,omitempty"`
}

type RunStep struct {
	ID         string    `json:"id"`
	RunID      string    `json:"run_id"`
	StepIndex  int       `json:"step_index"`
	StepType   string    `json:"step_type"` // "llm_call" | "tool_call" | "validation_retry" | "approval"
	ToolName   string    `json:"tool_name,omitempty"`
	InputJSON  string    `json:"input_json,omitempty"`
	OutputText string    `json:"output_text,omitempty"`
	Status     string    `json:"status"` // "ok" | "error"
	DurationMS int64     `json:"duration_ms"`
	CreatedAt  time.Time `json:"created_at"`
}

type TxChangeSet struct {
	ID           string          `json:"id"`
	WorkspaceID  string          `json:"workspace_id"`
	RunID        string          `json:"run_id"`
	Status       ChangeSetStatus `json:"status"`
	Summary      string          `json:"summary"`
	Items        []TxItem        `json:"items,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
	CommittedAt  *time.Time      `json:"committed_at,omitempty"`
	RolledBackAt *time.Time      `json:"rolled_back_at,omitempty"`
}

type TxItem struct {
	ID                   string   `json:"id"`
	ChangeSetID          string   `json:"changeset_id"`
	OpType               TxOpType `json:"op_type"`
	SourcePath           string   `json:"source_path"`
	TargetPath           string   `json:"target_path"`
	BaseSHA256           string   `json:"base_sha256"`
	StagedContent        string   `json:"staged_content,omitempty"`
	UnifiedDiff          string   `json:"unified_diff"`
	BacklinkWarningsJSON string   `json:"backlink_warnings_json,omitempty"`
	SnapshotPath         string   `json:"snapshot_path,omitempty"`
	Approved             bool     `json:"approved"`
	ApplyStatus          string   `json:"apply_status"` // "pending" | "applied" | "skipped" | "reverted"
}

type MdDocument struct {
	ID              string    `json:"id"`
	WorkspaceID     string    `json:"workspace_id"`
	RelPath         string    `json:"rel_path"`
	Title           string    `json:"title"`
	Tags            string    `json:"tags"`
	Body            string    `json:"-"`
	ContentSHA256   string    `json:"content_sha256"`
	MTimeUnix       int64     `json:"mtime_unix"`
	FrontmatterJSON string    `json:"frontmatter_json"`
	HeadingsJSON    string    `json:"headings_json"`
	LinksJSON       string    `json:"links_json"`
	IndexedAt       time.Time `json:"indexed_at"`
}

type SearchHit struct {
	RelPath         string `json:"rel_path"`
	Title           string `json:"title"`
	Tags            string `json:"tags"`
	Snippet         string `json:"snippet"`
	HeadingsJSON    string `json:"headings_json"`
	FrontmatterJSON string `json:"frontmatter_json"`
}

type MetaQueryHit struct {
	RelPath     string         `json:"rel_path"`
	Title       string         `json:"title"`
	Tags        []string       `json:"tags"`
	Frontmatter map[string]any `json:"frontmatter"`
	Headings    []string       `json:"headings"`
}

