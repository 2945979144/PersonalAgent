package llm

import (
	"context"
	"encoding/json"
)

type Message struct {
	Role             string     `json:"role"`
	Content          string     `json:"content"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string     `json:"tool_call_id,omitempty"`
}

type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"` // "function"
	Function FunctionCall `json:"function"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ToolDefinition struct {
	Type     string             `json:"type"` // "function"
	Function FunctionDefinition `json:"function"`
}

type FunctionDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Strict      bool            `json:"strict,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CachedTokens     int `json:"cached_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type StreamCallbacks struct {
	OnThinkingDelta func(delta string)
	OnContentDelta  func(delta string)
}

type ChatRequest struct {
	Model          string
	Messages       []Message
	Tools          []ToolDefinition
	ThinkingMode   string // "disabled" | "enabled"
	ResponseFormat string // "" | "json_object"
	Temperature    *float64
	Callbacks      StreamCallbacks
}

type ChatResponse struct {
	Message      Message
	FinishReason string
	Usage        Usage
}

// Provider abstracts LLM backends (DeepSeek, OpenAI-compatible, or test mocks).
type Provider interface {
	Chat(ctx context.Context, req ChatRequest) (ChatResponse, error)
}
