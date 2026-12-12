package storage

import "time"

type RunStatus string

const (
	RunStatusRunning       RunStatus = "running"
	RunStatusAwaitingInput RunStatus = "awaiting_input"
	RunStatusCompleted     RunStatus = "completed"
	RunStatusFailed        RunStatus = "failed"
	RunStatusCancelled     RunStatus = "cancelled"
)

type Session struct {
	ID           string    `json:"id"`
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
	StepType   string    `json:"step_type"` // "llm_call" | "tool_call" | "validation_retry"
	ToolName   string    `json:"tool_name,omitempty"`
	InputJSON  string    `json:"input_json,omitempty"`
	OutputText string    `json:"output_text,omitempty"`
	Status     string    `json:"status"` // "ok" | "error"
	DurationMS int64     `json:"duration_ms"`
	CreatedAt  time.Time `json:"created_at"`
}
