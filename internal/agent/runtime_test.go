package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/2945979144/PersonalAgent/internal/config"
	"github.com/2945979144/PersonalAgent/internal/indexer"
	"github.com/2945979144/PersonalAgent/internal/llm"
	"github.com/2945979144/PersonalAgent/internal/storage"
	"github.com/2945979144/PersonalAgent/internal/tool"
	"github.com/2945979144/PersonalAgent/internal/tx"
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

func TestOrchestrator_SelfCorrectionAndApprovalLifecycle(t *testing.T) {
	wsDir := t.TempDir()
	dataDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(wsDir, "note.md"), []byte("---\ntags: []\n---\n# Go Note\nConcurrency.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, _ := config.Default()
	cfg.DataDir = dataDir
	st, err := storage.Open(filepath.Join(dataDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	idx := indexer.New(st)
	txEng := tx.NewEngine(st, idx, filepath.Join(dataDir, "snapshots"))
	reg := tool.NewRegistry()
	tool.RegisterBuiltins(reg, st, idx, txEng, config.DefaultSkills)

	// Turn 1: bad patch argument (triggers Layer 3 validation_retry self-correction)
	// Turn 2: valid patch argument (stages ChangeSet)
	// Turn 3: final assistant summary (transitions Run to AWAITING_APPROVAL)
	mockLLM := &scriptedProvider{
		turns: []llm.ChatResponse{
			{
				Message: llm.Message{
					Role: "assistant",
					ToolCalls: []llm.ToolCall{{
						ID:   "call_1",
						Type: "function",
						Function: llm.FunctionCall{
							Name:      "md_stage_patch",
							Arguments: `{"path":"note.md","old_text":"wrong snippet","new_text":"tags: [go]","reason":"bad try"}`,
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
							Name:      "md_stage_patch",
							Arguments: `{"path":"note.md","old_text":"tags: []","new_text":"tags: [go]","reason":"fixed tag"}`,
						},
					}},
				},
				Usage: llm.Usage{PromptTokens: 120, CompletionTokens: 25},
			},
			{
				Message: llm.Message{
					Role:    "assistant",
					Content: "已暂存标签更新，请在右侧 Diff 面板审批。",
				},
				Usage: llm.Usage{PromptTokens: 140, CompletionTokens: 30},
			},
		},
	}

	orch := NewOrchestrator(cfg, st, idx, txEng, reg, mockLLM)
	ctx := context.Background()
	_ = st.CreateWorkspace(ctx, storage.Workspace{ID: "ws-1", Name: "Notes", RootPath: wsDir})
	_ = st.CreateSession(ctx, storage.Session{ID: "sess-1", WorkspaceID: "ws-1", Title: "New Session"})

	run, err := orch.StartRun(ctx, "sess-1", "给 note.md 加上 go 标签", "disabled")
	if err != nil {
		t.Fatalf("StartRun: %v", err)
	}

	// Wait for run to enter AWAITING_APPROVAL
	deadline := time.Now().Add(5 * time.Second)
	var cur storage.Run
	for time.Now().Before(deadline) {
		cur, _ = st.GetRun(ctx, run.ID)
		if cur.Status == storage.RunStatusAwaitingApproval || cur.Status == storage.RunStatusFailed {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if cur.Status != storage.RunStatusAwaitingApproval {
		t.Fatalf("expected awaiting_approval, got %s (err=%s)", cur.Status, cur.ErrorMessage)
	}

	// Verify validation_retry step was recorded in trace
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

	// Approve transaction and verify disk updated
	cs, err := st.GetChangeSetByRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetChangeSetByRun: %v", err)
	}
	if _, err := orch.ApproveTransaction(ctx, cs.ID, nil); err != nil {
		t.Fatalf("ApproveTransaction: %v", err)
	}
	raw, _ := os.ReadFile(filepath.Join(wsDir, "note.md"))
	if !strings.Contains(string(raw), "tags: [go]") {
		t.Fatalf("expected disk updated after approval, got %q", raw)
	}

	// Rollback and verify disk restored
	if _, err := orch.RollbackTransaction(ctx, cs.ID); err != nil {
		t.Fatalf("RollbackTransaction: %v", err)
	}
	raw2, _ := os.ReadFile(filepath.Join(wsDir, "note.md"))
	if !strings.Contains(string(raw2), "tags: []") {
		t.Fatalf("expected disk restored after rollback, got %q", raw2)
	}
}
