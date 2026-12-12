package agent

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/2945979144/PersonalAgent/internal/config"
	"github.com/2945979144/PersonalAgent/internal/llm"
	"github.com/2945979144/PersonalAgent/internal/storage"
	"github.com/2945979144/PersonalAgent/internal/tool"
)

type scriptedProvider struct {
	turns []llm.ChatResponse
	idx   atomic.Int32
}

func (p *scriptedProvider) Chat(_ context.Context, req llm.ChatRequest) (llm.ChatResponse, error) {
	i := int(p.idx.Add(1)) - 1
	if i >= len(p.turns) {
		return llm.ChatResponse{Message: llm.Message{Role: "assistant", Content: "done"}}, nil
	}
	r := p.turns[i]
	if r.Message.Content != "" && req.Callbacks.OnContentDelta != nil {
		req.Callbacks.OnContentDelta(r.Message.Content)
	}
	return r, nil
}

func TestOrchestrator_SelfCorrectionAndSkillLoading(t *testing.T) {
	dataDir := t.TempDir()

	cfg, _ := config.Default()
	cfg.DataDir = dataDir
	st, err := storage.Open(filepath.Join(dataDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	reg := tool.NewRegistry()
	tool.RegisterBuiltins(reg, config.DefaultSkills)

	// Turn 1: bad skill_id (triggers Layer 3 validation_retry self-correction)
	// Turn 2: valid skill_id (loads ops_recruit_writer)
	// Turn 3: final assistant response (completes Run)
	mockLLM := &scriptedProvider{
		turns: []llm.ChatResponse{
			{
				Message: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{{
						ID:   "call_1",
						Type: "function",
						Function: llm.FunctionCall{
							Name:      "load_skill",
							Arguments: `{"skill_id":"bad_skill"}`,
						},
					}},
				},
				Usage: llm.Usage{PromptTokens: 100, CompletionTokens: 20},
			},
			{
				Message: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{{
						ID:   "call_2",
						Type: "function",
						Function: llm.FunctionCall{
							Name:      "load_skill",
							Arguments: `{"skill_id":"ops_recruit_writer"}`,
						},
					}},
				},
				Usage: llm.Usage{PromptTokens: 120, CompletionTokens: 25},
			},
			{
				Message: llm.Message{
					Role:    "assistant",
					Content: "已按三版招募文规范生成完成。",
				},
				Usage: llm.Usage{PromptTokens: 140, CompletionTokens: 30},
			},
		},
	}

	orch := NewOrchestrator(cfg, st, reg, mockLLM)
	ctx := context.Background()
	_ = st.CreateSession(ctx, storage.Session{ID: "sess-1", Title: "新会话"})

	run, err := orch.StartRun(ctx, "sess-1", "帮我生成周四三版招募文", "disabled")
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	var cur storage.Run
	for time.Now().Before(deadline) {
		cur, _ = st.GetRun(ctx, run.ID)
		if cur.Status == storage.RunStatusCompleted || cur.Status == storage.RunStatusFailed {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if cur.Status != storage.RunStatusCompleted {
		t.Fatalf("expected completed, got %s (err=%s)", cur.Status, cur.ErrorMessage)
	}

	steps, _ := st.ListRunSteps(ctx, run.ID)
	foundRetry := false
	for _, s := range steps {
		if s.StepType == "validation_retry" {
			foundRetry = true
		}
	}
	if !foundRetry {
		t.Fatalf("expected validation_retry trace step, got %+v", steps)
	}
}
