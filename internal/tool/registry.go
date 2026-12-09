package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/2945979144/PersonalAgent/internal/llm"
)

type RiskLevel string

const (
	RiskReadOnly    RiskLevel = "read_only"
	RiskInteractive RiskLevel = "interactive"
	RiskMutating    RiskLevel = "mutating"
)

// ValidationError signals that the LLM provided malformed or invalid tool arguments.
// The runtime feeds ValidationError back as a tool message so the model can self-correct.
type ValidationError struct {
	ToolName string
	Message  string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("INVALID_ARGS(%s): %s", e.ToolName, e.Message)
}

func IsValidationError(err error) bool {
	var ve *ValidationError
	return errors.As(err, &ve)
}

type ExecContext struct {
	WorkspaceID   string
	WorkspaceRoot string
	RunID         string
}

type ExecResult struct {
	Output            string // Text returned to the LLM as role=tool
	PauseForUserInput bool   // Set true by ask_user
	PendingQuestion   string // JSON payload for ask_user
	ChangeSetID       string // Populated when a mutating tool stages an item
	StagedItemID      string
}

type Tool interface {
	Name() string
	Description() string
	Risk() RiskLevel
	ParametersSchema() json.RawMessage
	Execute(ctx context.Context, execCtx ExecContext, rawArgs string) (ExecResult, error)
}

type Registry struct {
	order []string
	tools map[string]Tool
}

func NewRegistry() *Registry {
	return &Registry{
		order: make([]string, 0),
		tools: make(map[string]Tool),
	}
}

func (r *Registry) Register(t Tool) {
	if _, exists := r.tools[t.Name()]; !exists {
		r.order = append(r.order, t.Name())
	}
	r.tools[t.Name()] = t
}

func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

func (r *Registry) Definitions() []llm.ToolDefinition {
	defs := make([]llm.ToolDefinition, 0, len(r.order))
	for _, name := range r.order {
		t := r.tools[name]
		defs = append(defs, llm.ToolDefinition{
			Type: "function",
			Function: llm.FunctionDefinition{
				Name:        t.Name(),
				Description: t.Description(),
				Parameters:  t.ParametersSchema(),
			},
		})
	}
	return defs
}

// DecodeStrictJSON cleans accidental markdown code fences and strictly decodes JSON into dst.
func DecodeStrictJSON(toolName, raw string, dst any) error {
	cleaned := strings.TrimSpace(raw)
	if strings.HasPrefix(cleaned, "```") {
		cleaned = strings.TrimPrefix(cleaned, "```json")
		cleaned = strings.TrimPrefix(cleaned, "```")
		cleaned = strings.TrimSuffix(cleaned, "```")
		cleaned = strings.TrimSpace(cleaned)
	}
	if cleaned == "" {
		cleaned = "{}"
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(cleaned)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return &ValidationError{
			ToolName: toolName,
			Message:  fmt.Sprintf("JSON argument parse error: %v. Please match the exact parameter schema.", err),
		}
	}
	return nil
}
