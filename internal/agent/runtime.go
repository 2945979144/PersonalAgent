package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/2945979144/PersonalAgent/internal/config"
	"github.com/2945979144/PersonalAgent/internal/indexer"
	"github.com/2945979144/PersonalAgent/internal/llm"
	"github.com/2945979144/PersonalAgent/internal/storage"
	"github.com/2945979144/PersonalAgent/internal/tool"
	"github.com/2945979144/PersonalAgent/internal/tx"
)

// Orchestrator coordinates concurrent sessions, workspace write locks, FSM runs, and transactions.
type Orchestrator struct {
	cfg      *config.Config
	store    *storage.Store
	indexer  *indexer.Indexer
	txEngine *tx.Engine
	registry *tool.Registry
	bus      *EventBus

	mu            sync.RWMutex
	provider      llm.Provider
	wsLocks       map[string]*sync.RWMutex
	activeCancels map[string]context.CancelFunc
}

func NewOrchestrator(
	cfg *config.Config,
	store *storage.Store,
	idx *indexer.Indexer,
	txEngine *tx.Engine,
	registry *tool.Registry,
	provider llm.Provider,
) *Orchestrator {
	return &Orchestrator{
		cfg:           cfg,
		store:         store,
		indexer:       idx,
		txEngine:      txEngine,
		registry:      registry,
		bus:           NewEventBus(),
		provider:      provider,
		wsLocks:       make(map[string]*sync.RWMutex),
		activeCancels: make(map[string]context.CancelFunc),
	}
}

func (o *Orchestrator) EventBus() *EventBus {
	return o.bus
}

func (o *Orchestrator) SetProvider(p llm.Provider) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.provider = p
}

// UpdateConfig hot-applies a new AppConfig snapshot (model, guardrails, provider) without restarting.
func (o *Orchestrator) UpdateConfig(cfg *config.Config, p llm.Provider) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.cfg = cfg.Clone()
	if p != nil {
		o.provider = p
	}
}

func (o *Orchestrator) getConfig() *config.Config {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.cfg.Clone()
}

func (o *Orchestrator) getProvider() llm.Provider {
	o.mu.RLock()
	defer o.mu.RUnlock()
	return o.provider
}

func (o *Orchestrator) workspaceLock(wsID string) *sync.RWMutex {
	o.mu.Lock()
	defer o.mu.Unlock()
	lk, ok := o.wsLocks[wsID]
	if !ok {
		lk = &sync.RWMutex{}
		o.wsLocks[wsID] = lk
	}
	return lk
}

func (o *Orchestrator) registerCancel(runID string, cancel context.CancelFunc) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.activeCancels[runID] = cancel
}

func (o *Orchestrator) clearCancel(runID string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.activeCancels, runID)
}

func (o *Orchestrator) CancelRun(runID string) bool {
	o.mu.RLock()
	cancel, ok := o.activeCancels[runID]
	o.mu.RUnlock()
	if ok {
		cancel()
		return true
	}
	return false
}

// StartRun appends a user message to the session and launches an asynchronous FSM run.
func (o *Orchestrator) StartRun(ctx context.Context, sessionID, userContent, thinkingMode string) (storage.Run, error) {
	userContent = strings.TrimSpace(userContent)
	if userContent == "" {
		return storage.Run{}, errors.New("message content must not be empty")
	}
	sess, err := o.store.GetSession(ctx, sessionID)
	if err != nil {
		return storage.Run{}, fmt.Errorf("load session: %w", err)
	}
	ws, err := o.store.GetWorkspace(ctx, sess.WorkspaceID)
	if err != nil {
		return storage.Run{}, fmt.Errorf("load workspace: %w", err)
	}

	if thinkingMode == "" {
		thinkingMode = sess.ThinkingMode
	}
	if thinkingMode != "enabled" {
		thinkingMode = "disabled"
	} else if sess.ThinkingMode != thinkingMode {
		_ = o.store.UpdateSessionThinkingMode(ctx, sess.ID, thinkingMode)
	}

	// Auto-title new session from first user message
	if sess.Title == "" || sess.Title == "New Session" || sess.Title == "新会话" {
		title := userContent
		runes := []rune(title)
		if len(runes) > 28 {
			title = string(runes[:28]) + "..."
		}
		_ = o.store.UpdateSessionTitle(ctx, sess.ID, title)
	}

	cfg := o.getConfig()
	run := storage.Run{
		ID:           "run_" + uuid.NewString()[:8],
		SessionID:    sess.ID,
		Status:       storage.RunStatusRunning,
		Model:        cfg.LLM.Model,
		ThinkingMode: thinkingMode,
		CreatedAt:    time.Now().UTC(),
	}
	if err := o.store.CreateRun(ctx, run); err != nil {
		return storage.Run{}, err
	}

	if err := o.store.AppendMessage(ctx, storage.Message{
		ID:        "msg_" + uuid.NewString()[:8],
		SessionID: sess.ID,
		RunID:     run.ID,
		Role:      "user",
		Content:   userContent,
	}); err != nil {
		return storage.Run{}, err
	}

	runCtx, cancel := context.WithCancel(context.Background())
	o.registerCancel(run.ID, cancel)

	go o.executeFSM(runCtx, cancel, ws, sess, run)
	return run, nil
}

// ReplyToRun resumes a run paused in AWAITING_INPUT by appending the user's clarification and starting a continuation run.
func (o *Orchestrator) ReplyToRun(ctx context.Context, runID, answer string) (storage.Run, error) {
	prevRun, err := o.store.GetRun(ctx, runID)
	if err != nil {
		return storage.Run{}, err
	}
	if prevRun.Status != storage.RunStatusAwaitingInput {
		return storage.Run{}, fmt.Errorf("run %s is not awaiting user input (status=%s)", runID, prevRun.Status)
	}
	now := time.Now().UTC()
	prevRun.Status = storage.RunStatusCompleted
	prevRun.PendingQuestion = ""
	prevRun.FinishedAt = &now
	_ = o.store.UpdateRun(ctx, prevRun)

	return o.StartRun(ctx, prevRun.SessionID, answer, prevRun.ThinkingMode)
}

// ApproveTransaction acquires the workspace write lock, commits selected ChangeSet items, and updates Run status.
func (o *Orchestrator) ApproveTransaction(ctx context.Context, txID string, approvedItemIDs []string) (storage.TxChangeSet, error) {
	cs, err := o.store.GetChangeSet(ctx, txID)
	if err != nil {
		return storage.TxChangeSet{}, err
	}
	lk := o.workspaceLock(cs.WorkspaceID)
	lk.Lock()
	defer lk.Unlock()

	committed, err := o.txEngine.Commit(ctx, txID, approvedItemIDs)
	if err != nil {
		return committed, err
	}

	if run, rErr := o.store.GetRun(ctx, cs.RunID); rErr == nil {
		now := time.Now().UTC()
		run.Status = storage.RunStatusCompleted
		run.FinishedAt = &now
		_ = o.store.UpdateRun(ctx, run)
	}
	return committed, nil
}

// RejectTransaction marks the pending ChangeSet as rejected and optionally launches a re-planning Run with feedback.
func (o *Orchestrator) RejectTransaction(ctx context.Context, txID, feedback string) (storage.TxChangeSet, *storage.Run, error) {
	cs, err := o.store.GetChangeSet(ctx, txID)
	if err != nil {
		return storage.TxChangeSet{}, nil, err
	}
	rejected, err := o.txEngine.Reject(ctx, txID, feedback)
	if err != nil {
		return rejected, nil, err
	}

	run, rErr := o.store.GetRun(ctx, cs.RunID)
	if rErr == nil {
		now := time.Now().UTC()
		run.Status = storage.RunStatusCancelled
		run.FinishedAt = &now
		_ = o.store.UpdateRun(ctx, run)
	}

	if strings.TrimSpace(feedback) != "" && rErr == nil {
		newRun, err := o.StartRun(ctx, run.SessionID, "我拒绝了刚才的变更计划，请按以下意见重新规划：\n"+strings.TrimSpace(feedback), run.ThinkingMode)
		if err != nil {
			return rejected, nil, err
		}
		return rejected, &newRun, nil
	}
	return rejected, nil, nil
}

// RollbackTransaction acquires the workspace write lock and reverts a committed ChangeSet.
func (o *Orchestrator) RollbackTransaction(ctx context.Context, txID string) (storage.TxChangeSet, error) {
	cs, err := o.store.GetChangeSet(ctx, txID)
	if err != nil {
		return storage.TxChangeSet{}, err
	}
	lk := o.workspaceLock(cs.WorkspaceID)
	lk.Lock()
	defer lk.Unlock()

	rolled, err := o.txEngine.Rollback(ctx, txID)
	if err != nil {
		return rolled, err
	}
	if run, rErr := o.store.GetRun(ctx, cs.RunID); rErr == nil {
		run.Status = storage.RunStatusRolledBack
		_ = o.store.UpdateRun(ctx, run)
	}
	return rolled, nil
}

func (o *Orchestrator) executeFSM(ctx context.Context, cancel context.CancelFunc, ws storage.Workspace, sess storage.Session, run storage.Run) {
	defer cancel()
	defer o.clearCancel(run.ID)
	defer o.bus.CloseRun(run.ID)

	startTime := time.Now()
	o.bus.Publish(run.ID, EventRunStatus, map[string]any{"status": run.Status})

	finalize := func(status storage.RunStatus, errMsg string, pendingQ string) {
		now := time.Now().UTC()
		run.Status = status
		run.DurationMS = time.Since(startTime).Milliseconds()
		run.ErrorMessage = errMsg
		run.PendingQuestion = pendingQ
		if status != storage.RunStatusAwaitingApproval && status != storage.RunStatusAwaitingInput {
			run.FinishedAt = &now
		}
		_ = o.store.UpdateRun(context.Background(), run)
		o.bus.Publish(run.ID, EventRunStatus, map[string]any{
			"status":        run.Status,
			"error_message": errMsg,
			"duration_ms":   run.DurationMS,
		})
		if status == storage.RunStatusFailed {
			o.bus.Publish(run.ID, EventRunError, map[string]any{"error": errMsg})
		} else if status == storage.RunStatusCompleted || status == storage.RunStatusCancelled {
			o.bus.Publish(run.ID, EventRunDone, map[string]any{"run": run})
		}
	}

	provider := o.getProvider()
	if provider == nil {
		finalize(storage.RunStatusFailed, "LLM provider is not initialized", "")
		return
	}

	// Ensure workspace FTS5 index is reasonably fresh before exploration.
	if o.indexer != nil {
		_, _ = o.indexer.SyncWorkspace(ctx, ws.ID, ws.RootPath)
	}

	cfg := o.getConfig()
	maxSteps := cfg.Guardrails.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 15
	}
	maxTokens := cfg.Guardrails.MaxTokenBudget
	if maxTokens <= 0 {
		maxTokens = 120000
	}
	maxValRetries := cfg.Guardrails.MaxValidationRetries
	if maxValRetries <= 0 {
		maxValRetries = 3
	}
	maxLoopRepeats := cfg.Guardrails.MaxLoopRepeats
	if maxLoopRepeats <= 0 {
		maxLoopRepeats = 3
	}

	stepIndex := 0
	consecutiveValErrors := 0
	lastCallSig := ""
	repeatCount := 0
	stagedChangeSetID := ""

	toolDefs := o.registry.Definitions()

	for turn := 0; turn < maxSteps; turn++ {
		if ctx.Err() != nil {
			finalize(storage.RunStatusCancelled, "Run cancelled by user", "")
			return
		}
		if run.PromptTokens+run.CompletionTokens > maxTokens {
			finalize(storage.RunStatusFailed, fmt.Sprintf("Guardrail tripped: token budget exceeded (%d > %d)", run.PromptTokens+run.CompletionTokens, maxTokens), "")
			return
		}

		// Build LLM context from persisted session messages (windowed safely).
		msgs, err := o.buildLLMMessages(ctx, ws, sess.ID)
		if err != nil {
			finalize(storage.RunStatusFailed, "Failed to build context: "+err.Error(), "")
			return
		}

		stepIndex++
		llmStart := time.Now()
		resp, err := provider.Chat(ctx, llm.ChatRequest{
			Model:        run.Model,
			Messages:     msgs,
			Tools:        toolDefs,
			ThinkingMode: run.ThinkingMode,
			Callbacks: llm.StreamCallbacks{
				OnThinkingDelta: func(delta string) {
					o.bus.Publish(run.ID, EventThinkingDelta, map[string]any{"delta": delta})
				},
				OnContentDelta: func(delta string) {
					o.bus.Publish(run.ID, EventContentDelta, map[string]any{"delta": delta})
				},
			},
		})
		llmDur := time.Since(llmStart).Milliseconds()

		if err != nil {
			if errors.Is(err, context.Canceled) {
				finalize(storage.RunStatusCancelled, "Run cancelled by user", "")
				return
			}
			_ = o.store.AppendRunStep(context.Background(), storage.RunStep{
				ID:         "step_" + uuid.NewString()[:8],
				RunID:      run.ID,
				StepIndex:  stepIndex,
				StepType:   "llm_call",
				Status:     "error",
				OutputText: err.Error(),
				DurationMS: llmDur,
			})
			finalize(storage.RunStatusFailed, "LLM call failed: "+err.Error(), "")
			return
		}

		run.TotalSteps = stepIndex
		run.PromptTokens += resp.Usage.PromptTokens
		run.CachedTokens += resp.Usage.CachedTokens
		run.CompletionTokens += resp.Usage.CompletionTokens
		_ = o.store.UpdateRun(context.Background(), run)

		o.bus.Publish(run.ID, EventRunUsage, map[string]any{
			"prompt_tokens":     run.PromptTokens,
			"cached_tokens":     run.CachedTokens,
			"completion_tokens": run.CompletionTokens,
			"total_steps":       run.TotalSteps,
		})

		tcJSON := ""
		if len(resp.Message.ToolCalls) > 0 {
			rawTC, _ := json.Marshal(resp.Message.ToolCalls)
			tcJSON = string(rawTC)
		}

		_ = o.store.AppendMessage(context.Background(), storage.Message{
			ID:               "msg_" + uuid.NewString()[:8],
			SessionID:        sess.ID,
			RunID:            run.ID,
			Role:             "assistant",
			Content:          resp.Message.Content,
			ReasoningContent: resp.Message.ReasoningContent,
			ToolCallsJSON:    tcJSON,
		})

		_ = o.store.AppendRunStep(context.Background(), storage.RunStep{
			ID:         "step_" + uuid.NewString()[:8],
			RunID:      run.ID,
			StepIndex:  stepIndex,
			StepType:   "llm_call",
			OutputText: truncateText(resp.Message.Content, 800),
			InputJSON:  fmt.Sprintf(`{"model":%q,"thinking":%q,"tool_calls":%d}`, run.Model, run.ThinkingMode, len(resp.Message.ToolCalls)),
			Status:     "ok",
			DurationMS: llmDur,
		})

		// If model produced no tool calls, finalize either as AWAITING_APPROVAL (if staged changes exist) or COMPLETED.
		if len(resp.Message.ToolCalls) == 0 {
			if stagedChangeSetID != "" {
				cs, csErr := o.store.GetChangeSet(context.Background(), stagedChangeSetID)
				if csErr == nil && len(cs.Items) > 0 {
					finalize(storage.RunStatusAwaitingApproval, "", "")
					o.bus.Publish(run.ID, EventApprovalRequired, map[string]any{
						"changeset": cs,
					})
					return
				}
			}
			finalize(storage.RunStatusCompleted, "", "")
			return
		}

		// Dispatch each tool call in this turn
		for _, tc := range resp.Message.ToolCalls {
			if ctx.Err() != nil {
				finalize(storage.RunStatusCancelled, "Run cancelled by user", "")
				return
			}

			// Loop detection guardrail
			sig := hashString(tc.Function.Name + ":" + tc.Function.Arguments)
			if sig == lastCallSig {
				repeatCount++
				if repeatCount >= maxLoopRepeats {
					finalize(storage.RunStatusFailed, fmt.Sprintf("Guardrail tripped: repeated identical tool call %q %d times", tc.Function.Name, repeatCount), "")
					return
				}
			} else {
				lastCallSig = sig
				repeatCount = 1
			}

			stepIndex++
			o.bus.Publish(run.ID, EventToolStart, map[string]any{
				"step_index": stepIndex,
				"tool_call":  tc,
			})

			toolStart := time.Now()
			tImpl, ok := o.registry.Get(tc.Function.Name)
			var execRes tool.ExecResult
			var execErr error
			if !ok {
				execErr = &tool.ValidationError{
					ToolName: tc.Function.Name,
					Message:  fmt.Sprintf("unknown tool %q", tc.Function.Name),
				}
			} else {
				execRes, execErr = tImpl.Execute(ctx, tool.ExecContext{
					WorkspaceID:   ws.ID,
					WorkspaceRoot: ws.RootPath,
					RunID:         run.ID,
				}, tc.Function.Arguments)
			}
			toolDur := time.Since(toolStart).Milliseconds()

			// Layer 3: Self-correction loop for validation errors
			if execErr != nil {
				if tool.IsValidationError(execErr) {
					consecutiveValErrors++
					errOutput := execErr.Error()
					_ = o.store.AppendMessage(context.Background(), storage.Message{
						ID:         "msg_" + uuid.NewString()[:8],
						SessionID:  sess.ID,
						RunID:      run.ID,
						Role:       "tool",
						Content:    errOutput,
						ToolCallID: tc.ID,
					})
					_ = o.store.AppendRunStep(context.Background(), storage.RunStep{
						ID:         "step_" + uuid.NewString()[:8],
						RunID:      run.ID,
						StepIndex:  stepIndex,
						StepType:   "validation_retry",
						ToolName:   tc.Function.Name,
						InputJSON:  tc.Function.Arguments,
						OutputText: errOutput,
						Status:     "error",
						DurationMS: toolDur,
					})
					o.bus.Publish(run.ID, EventValidationRetry, map[string]any{
						"step_index": stepIndex,
						"tool_name":  tc.Function.Name,
						"error":      errOutput,
						"attempt":    consecutiveValErrors,
					})
					if consecutiveValErrors > maxValRetries {
						finalize(storage.RunStatusFailed, fmt.Sprintf("Guardrail tripped: exceeded %d consecutive tool validation retries (%s)", maxValRetries, errOutput), "")
						return
					}
					continue
				}

				// Non-validation fatal tool error
				_ = o.store.AppendRunStep(context.Background(), storage.RunStep{
					ID:         "step_" + uuid.NewString()[:8],
					RunID:      run.ID,
					StepIndex:  stepIndex,
					StepType:   "tool_call",
					ToolName:   tc.Function.Name,
					InputJSON:  tc.Function.Arguments,
					OutputText: execErr.Error(),
					Status:     "error",
					DurationMS: toolDur,
				})
				finalize(storage.RunStatusFailed, fmt.Sprintf("Tool %s failed: %v", tc.Function.Name, execErr), "")
				return
			}

			// Tool succeeded
			consecutiveValErrors = 0
			if execRes.ChangeSetID != "" {
				stagedChangeSetID = execRes.ChangeSetID
			}

			_ = o.store.AppendMessage(context.Background(), storage.Message{
				ID:         "msg_" + uuid.NewString()[:8],
				SessionID:  sess.ID,
				RunID:      run.ID,
				Role:       "tool",
				Content:    execRes.Output,
				ToolCallID: tc.ID,
			})
			_ = o.store.AppendRunStep(context.Background(), storage.RunStep{
				ID:         "step_" + uuid.NewString()[:8],
				RunID:      run.ID,
				StepIndex:  stepIndex,
				StepType:   "tool_call",
				ToolName:   tc.Function.Name,
				InputJSON:  tc.Function.Arguments,
				OutputText: truncateText(execRes.Output, 1200),
				Status:     "ok",
				DurationMS: toolDur,
			})
			o.bus.Publish(run.ID, EventToolEnd, map[string]any{
				"step_index":   stepIndex,
				"tool_name":    tc.Function.Name,
				"output":       truncateText(execRes.Output, 600),
				"duration_ms":  toolDur,
				"changeset_id": execRes.ChangeSetID,
			})

			// Handle ask_user pause
			if execRes.PauseForUserInput {
				finalize(storage.RunStatusAwaitingInput, "", execRes.PendingQuestion)
				o.bus.Publish(run.ID, EventUserInputRequired, map[string]any{
					"question": json.RawMessage(execRes.PendingQuestion),
				})
				return
			}
		}
	}

	finalize(storage.RunStatusFailed, fmt.Sprintf("Guardrail tripped: reached max steps limit (%d)", maxSteps), "")
}

func (o *Orchestrator) buildLLMMessages(ctx context.Context, ws storage.Workspace, sessionID string) ([]llm.Message, error) {
	stored, err := o.store.ListMessages(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	// Keep the latest 40 messages while ensuring we never cut right before an orphaned "tool" message.
	const maxHistory = 40
	start := 0
	if len(stored) > maxHistory {
		start = len(stored) - maxHistory
		for start < len(stored) && stored[start].Role == "tool" {
			start++
		}
	}

	cfg := o.getConfig()
	sysPrompt := strings.TrimSpace(cfg.SystemPrompt)
	if sysPrompt == "" {
		sysPrompt = config.DefaultSystemPrompt()
	}
	sysPrompt = strings.ReplaceAll(sysPrompt, "{{workspace_name}}", ws.Name)
	sysPrompt += cfg.FormatSkillCatalog()

	msgs := make([]llm.Message, 0, len(stored)-start+1)
	msgs = append(msgs, llm.Message{
		Role:    "system",
		Content: sysPrompt,
	})

	for _, m := range stored[start:] {
		lm := llm.Message{
			Role:             m.Role,
			Content:          m.Content,
			ReasoningContent: m.ReasoningContent,
			ToolCallID:       m.ToolCallID,
		}
		if m.ToolCallsJSON != "" {
			var tcs []llm.ToolCall
			if err := json.Unmarshal([]byte(m.ToolCallsJSON), &tcs); err == nil {
				lm.ToolCalls = tcs
			}
		}
		msgs = append(msgs, lm)
	}
	return msgs, nil
}

func truncateText(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen]) + "... [truncated]"
}

func hashString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}
