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
	"github.com/2945979144/PersonalAgent/internal/llm"
	"github.com/2945979144/PersonalAgent/internal/storage"
	"github.com/2945979144/PersonalAgent/internal/tool"
)

// Orchestrator coordinates concurrent sessions, FSM runs, guardrails, and live event streaming.
type Orchestrator struct {
	cfg      *config.Config
	store    *storage.Store
	registry *tool.Registry
	bus      *EventBus

	mu            sync.RWMutex
	provider      llm.Provider
	activeCancels map[string]context.CancelFunc
}

func NewOrchestrator(
	cfg *config.Config,
	store *storage.Store,
	registry *tool.Registry,
	provider llm.Provider,
) *Orchestrator {
	return &Orchestrator{
		cfg:           cfg,
		store:         store,
		registry:      registry,
		bus:           NewEventBus(),
		provider:      provider,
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

	if thinkingMode == "" {
		thinkingMode = sess.ThinkingMode
	}
	if thinkingMode != "enabled" {
		thinkingMode = "disabled"
	} else if sess.ThinkingMode != thinkingMode {
		_ = o.store.UpdateSessionThinkingMode(ctx, sess.ID, thinkingMode)
	}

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

	go o.executeFSM(runCtx, cancel, sess, run)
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

func (o *Orchestrator) executeFSM(ctx context.Context, cancel context.CancelFunc, sess storage.Session, run storage.Run) {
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
		if status != storage.RunStatusAwaitingInput {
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

		msgs, err := o.buildLLMMessages(ctx, sess.ID)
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

		if len(resp.Message.ToolCalls) == 0 {
			finalize(storage.RunStatusCompleted, "", "")
			return
		}

		for _, tc := range resp.Message.ToolCalls {
			if ctx.Err() != nil {
				finalize(storage.RunStatusCancelled, "Run cancelled by user", "")
				return
			}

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
					SessionID: sess.ID,
					RunID:     run.ID,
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

			consecutiveValErrors = 0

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
				"step_index":  stepIndex,
				"tool_name":   tc.Function.Name,
				"output":      truncateText(execRes.Output, 600),
				"duration_ms": toolDur,
			})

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

func (o *Orchestrator) buildLLMMessages(ctx context.Context, sessionID string) ([]llm.Message, error) {
	stored, err := o.store.ListMessages(ctx, sessionID)
	if err != nil {
		return nil, err
	}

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
	sysPrompt += cfg.FormatSkillCatalog()

	msgs := make([]llm.Message, 0, len(stored)-start+1)
	msgs = append(msgs, llm.Message{
		Role:    "system",
		Content: sysPrompt,
	})

	slice := stored[start:]
	const (
		recentKeepFull   = 8
		toolCompactLimit = 1200
		toolPreviewRunes = 240
	)
	for idx, m := range slice {
		content := m.Content
		// Slim down older large tool outputs (e.g. earlier feishu_doc_fetch dumps) to save tokens
		// while preserving the most recent turns verbatim for follow-up edits.
		isOlder := idx < len(slice)-recentKeepFull
		if isOlder && m.Role == "tool" {
			runes := []rune(content)
			if len(runes) > toolCompactLimit {
				content = string(runes[:toolPreviewRunes]) +
					fmt.Sprintf("\n... [已折叠早期工具大输出，原长 %d 字，节省 Token；如需查看请重新调用工具]", len(runes))
			}
		}
		lm := llm.Message{
			Role:             m.Role,
			Content:          content,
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
