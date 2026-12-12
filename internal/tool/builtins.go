package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/2945979144/PersonalAgent/internal/config"
)

// RegisterBuiltins registers core domain-agnostic Agent primitives (Progressive Disclosure + user clarification).
// Feishu / private-domain ops tools will be registered alongside these in Phase 1.
func RegisterBuiltins(reg *Registry, skillProvider func() []config.Skill) {
	reg.Register(&loadSkillTool{skillProvider: skillProvider})
	reg.Register(&askUserTool{})
}

// ---------- 1. load_skill (Progressive Disclosure) ----------

type loadSkillTool struct {
	skillProvider func() []config.Skill
}

func (t *loadSkillTool) Name() string    { return "load_skill" }
func (t *loadSkillTool) Risk() RiskLevel { return RiskReadOnly }
func (t *loadSkillTool) Description() string {
	return "Progressive Disclosure: load the full SOP instructions of a registered on-demand Skill block by skill_id before executing specialized workflows."
}
func (t *loadSkillTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"skill_id": {"type": "string", "description": "Identifier of the enabled skill listed in the system prompt catalog."}
		},
		"required": ["skill_id"],
		"additionalProperties": false
	}`)
}

func (t *loadSkillTool) Execute(_ context.Context, _ ExecContext, rawArgs string) (ExecResult, error) {
	var args struct {
		SkillID string `json:"skill_id"`
	}
	if err := DecodeStrictJSON(t.Name(), rawArgs, &args); err != nil {
		return ExecResult{}, err
	}
	target := strings.TrimSpace(args.SkillID)
	if target == "" {
		return ExecResult{}, &ValidationError{ToolName: t.Name(), Message: "skill_id must not be empty"}
	}
	var skills []config.Skill
	if t.skillProvider != nil {
		skills = t.skillProvider()
	} else {
		skills = config.DefaultSkills()
	}
	available := make([]string, 0, len(skills))
	for _, s := range skills {
		if !s.Enabled {
			continue
		}
		available = append(available, s.ID)
		if strings.EqualFold(s.ID, target) {
			payload := map[string]any{
				"skill_id":     s.ID,
				"name":         s.Name,
				"instructions": s.Instructions,
			}
			out, _ := json.MarshalIndent(payload, "", "  ")
			return ExecResult{Output: string(out)}, nil
		}
	}
	return ExecResult{}, &ValidationError{
		ToolName: t.Name(),
		Message:  fmt.Sprintf("skill %q not found or disabled. Available enabled skills: %v", target, available),
	}
}

// ---------- 2. ask_user ----------

type askUserTool struct{}

func (t *askUserTool) Name() string    { return "ask_user" }
func (t *askUserTool) Risk() RiskLevel { return RiskInteractive }
func (t *askUserTool) Description() string {
	return "Pause execution and ask the user a clarifying question when the request is genuinely ambiguous."
}
func (t *askUserTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"question": {"type": "string", "description": "Clear, concise question for the user."},
			"options": {
				"type": "array",
				"items": {"type": "string"},
				"description": "Optional list of suggested choices (empty array if free-text)."
			}
		},
		"required": ["question", "options"],
		"additionalProperties": false
	}`)
}

func (t *askUserTool) Execute(_ context.Context, _ ExecContext, rawArgs string) (ExecResult, error) {
	var args struct {
		Question string   `json:"question"`
		Options  []string `json:"options"`
	}
	if err := DecodeStrictJSON(t.Name(), rawArgs, &args); err != nil {
		return ExecResult{}, err
	}
	if strings.TrimSpace(args.Question) == "" {
		return ExecResult{}, &ValidationError{ToolName: t.Name(), Message: "question must not be empty"}
	}
	qJSON, _ := json.Marshal(args)
	return ExecResult{
		Output:            "Paused and waiting for user input.",
		PauseForUserInput: true,
		PendingQuestion:   string(qJSON),
	}, nil
}
