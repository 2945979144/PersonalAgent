package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/2945979144/PersonalAgent/internal/agent"
	"github.com/2945979144/PersonalAgent/internal/config"
	"github.com/2945979144/PersonalAgent/internal/llm"
	"github.com/2945979144/PersonalAgent/internal/storage"
	webui "github.com/2945979144/PersonalAgent/web"
)

type Server struct {
	cfgMgr *config.Manager
	store  *storage.Store
	orch   *agent.Orchestrator
	mux    *http.ServeMux
}

func New(cfgMgr *config.Manager, store *storage.Store, orch *agent.Orchestrator) *Server {
	s := &Server{
		cfgMgr: cfgMgr,
		store:  store,
		orch:   orch,
		mux:    http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) Handler() http.Handler {
	return withCORS(s.mux)
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/config", s.handleGetConfig)
	s.mux.HandleFunc("PUT /api/config", s.handleUpdateConfig)
	s.mux.HandleFunc("GET /api/appconfig", s.handleGetAppConfig)
	s.mux.HandleFunc("PUT /api/appconfig", s.handlePublishAppConfig)
	s.mux.HandleFunc("POST /api/appconfig/reload", s.handleReloadAppConfig)
	s.mux.HandleFunc("GET /api/appconfig/history", s.handleAppConfigHistory)
	s.mux.HandleFunc("POST /api/appconfig/rollback", s.handleRollbackAppConfig)
	s.mux.HandleFunc("POST /api/appconfig/models", s.handleFetchUpstreamModels)

	s.mux.HandleFunc("GET /api/sessions", s.handleListSessions)
	s.mux.HandleFunc("POST /api/sessions", s.handleCreateSession)
	s.mux.HandleFunc("DELETE /api/sessions/{id}", s.handleDeleteSession)
	s.mux.HandleFunc("GET /api/sessions/{id}/messages", s.handleListMessages)
	s.mux.HandleFunc("POST /api/sessions/{id}/messages", s.handleSendMessage)
	s.mux.HandleFunc("GET /api/sessions/{id}/runs", s.handleListRuns)

	s.mux.HandleFunc("GET /api/runs/{id}", s.handleGetRun)
	s.mux.HandleFunc("GET /api/runs/{id}/steps", s.handleListRunSteps)
	s.mux.HandleFunc("GET /api/runs/{id}/events", s.handleRunEventsSSE)
	s.mux.HandleFunc("POST /api/runs/{id}/cancel", s.handleCancelRun)
	s.mux.HandleFunc("POST /api/runs/{id}/reply", s.handleReplyRun)

	// Embedded React SPA fallback
	s.mux.Handle("/", s.spaHandler())
}

// ---------- Health & Local AppConfig ----------

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	cfg := s.cfgMgr.Get()
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "ok",
		"config_version": cfg.Version,
		"model":          cfg.LLM.Model,
		"base_url":       cfg.LLM.BaseURL,
		"has_api_key":    cfg.HasAPIKey(),
		"data_dir":       cfg.DataDir,
	})
}

func (s *Server) handleGetConfig(w http.ResponseWriter, _ *http.Request) {
	cfg := s.cfgMgr.Get()
	writeJSON(w, http.StatusOK, map[string]any{
		"version":           cfg.Version,
		"active_profile_id": cfg.ActiveProfileID,
		"provider":          cfg.LLM.Provider,
		"base_url":          cfg.LLM.BaseURL,
		"model":             cfg.LLM.Model,
		"strict_tools":      cfg.LLM.StrictTools,
		"has_api_key":       cfg.HasAPIKey(),
		"masked_api_key":    cfg.MaskedAPIKey(),
		"guardrails":        cfg.Guardrails,
	})
}

func (s *Server) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		BaseURL     string `json:"base_url"`
		APIKey      string `json:"api_key"`
		Model       string `json:"model"`
		StrictTools *bool  `json:"strict_tools"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	cur := s.cfgMgr.Get()
	profiles := make([]config.ProfilePublishItem, 0, len(cur.Profiles))
	for _, p := range cur.Profiles {
		item := config.ProfilePublishItem{
			ID:          p.ID,
			Label:       p.Label,
			Provider:    p.Provider,
			BaseURL:     p.BaseURL,
			Model:       p.Model,
			StrictTools: p.StrictTools,
			TimeoutSec:  p.TimeoutSec,
			MaxRetries:  p.MaxRetries,
		}
		if p.ID == cur.ActiveProfileID {
			if strings.TrimSpace(body.BaseURL) != "" {
				item.BaseURL = strings.TrimSpace(body.BaseURL)
			}
			if strings.TrimSpace(body.Model) != "" {
				item.Model = strings.TrimSpace(body.Model)
			}
			if body.StrictTools != nil {
				item.StrictTools = *body.StrictTools
			}
		}
		profiles = append(profiles, item)
	}
	if _, err := s.cfgMgr.Publish(config.PublishInput{
		ChangeNote:      "Quick update active model config",
		ActiveProfileID: cur.ActiveProfileID,
		GlobalAPIKey:    body.APIKey,
		Profiles:        profiles,
		SystemPrompt:    cur.SystemPrompt,
		Skills:          cur.Skills,
		Guardrails:      cur.Guardrails,
		FeatureFlags:    cur.FeatureFlags,
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "publish config failed: "+err.Error())
		return
	}
	s.handleGetConfig(w, r)
}

func (s *Server) buildAppConfigPayload(cfg *config.Config) map[string]any {
	return map[string]any{
		"version":           cfg.Version,
		"updated_at":        cfg.UpdatedAt,
		"change_note":       cfg.ChangeNote,
		"config_file_path":  cfg.ConfigFilePath(),
		"active_profile_id": cfg.ActiveProfileID,
		"active_llm": map[string]any{
			"provider":       cfg.LLM.Provider,
			"base_url":       cfg.LLM.BaseURL,
			"model":          cfg.LLM.Model,
			"strict_tools":   cfg.LLM.StrictTools,
			"timeout_sec":    cfg.LLM.TimeoutSec,
			"max_retries":    cfg.LLM.MaxRetries,
			"has_api_key":    cfg.HasAPIKey(),
			"masked_api_key": cfg.MaskedAPIKey(),
		},
		"profiles":              cfg.Profiles,
		"system_prompt":         cfg.SystemPrompt,
		"default_system_prompt": config.DefaultSystemPrompt(),
		"skills":                cfg.Skills,
		"default_skills":        config.DefaultSkills(),
		"guardrails":            cfg.Guardrails,
		"feishu":                cfg.Feishu,
		"feature_flags":         cfg.FeatureFlags,
	}
}

func (s *Server) handleGetAppConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.buildAppConfigPayload(s.cfgMgr.Get()))
}

func (s *Server) handlePublishAppConfig(w http.ResponseWriter, r *http.Request) {
	var in config.PublishInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return
	}
	updated, err := s.cfgMgr.Publish(in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.buildAppConfigPayload(updated))
}

func (s *Server) handleReloadAppConfig(w http.ResponseWriter, _ *http.Request) {
	reloaded, err := s.cfgMgr.Reload()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.buildAppConfigPayload(reloaded))
}

func (s *Server) handleAppConfigHistory(w http.ResponseWriter, _ *http.Request) {
	hist, err := s.cfgMgr.ListHistory()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"history": hist})
}

func (s *Server) handleRollbackAppConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Version int `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Version <= 0 {
		writeErr(w, http.StatusBadRequest, "valid version is required")
		return
	}
	restored, err := s.cfgMgr.Rollback(body.Version)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.buildAppConfigPayload(restored))
}

func (s *Server) handleFetchUpstreamModels(w http.ResponseWriter, r *http.Request) {
	var body struct {
		BaseURL string `json:"base_url"`
		APIKey  string `json:"api_key"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	cur := s.cfgMgr.Get()
	baseURL := strings.TrimSpace(body.BaseURL)
	if baseURL == "" {
		baseURL = cur.LLM.BaseURL
	}
	apiKey := strings.TrimSpace(body.APIKey)
	if apiKey == "" {
		apiKey = cur.LLM.APIKey
	}
	models, err := llm.FetchAvailableModels(r.Context(), baseURL, apiKey)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"base_url": baseURL,
		"models":   models,
	})
}

// ---------- Sessions & Messages ----------

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListSessions(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": list})
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title        string `json:"title"`
		ThinkingMode string `json:"thinking_mode"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if strings.TrimSpace(body.Title) == "" {
		body.Title = "新会话"
	}
	if body.ThinkingMode != "enabled" {
		body.ThinkingMode = "disabled"
	}
	now := time.Now().UTC()
	sess := storage.Session{
		ID:           "sess_" + uuid.NewString()[:8],
		Title:        body.Title,
		ThinkingMode: body.ThinkingMode,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.store.CreateSession(r.Context(), sess); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"session": sess})
}

func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteSession(r.Context(), id); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "session not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

func (s *Server) handleListMessages(w http.ResponseWriter, r *http.Request) {
	msgs, err := s.store.ListMessages(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": msgs})
}

func (s *Server) handleSendMessage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Content      string `json:"content"`
		ThinkingMode string `json:"thinking_mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	run, err := s.orch.StartRun(r.Context(), r.PathValue("id"), body.Content, body.ThinkingMode)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"run": run})
}

func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := s.store.ListRunsBySession(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

// ---------- Runs & SSE ----------

func (s *Server) handleGetRun(w http.ResponseWriter, r *http.Request) {
	run, err := s.store.GetRun(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "run not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run})
}

func (s *Server) handleListRunSteps(w http.ResponseWriter, r *http.Request) {
	steps, err := s.store.ListRunSteps(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"steps": steps})
}

func (s *Server) handleCancelRun(w http.ResponseWriter, r *http.Request) {
	cancelled := s.orch.CancelRun(r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]any{"cancelled": cancelled})
}

func (s *Server) handleReplyRun(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Answer string `json:"answer"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	newRun, err := s.orch.ReplyToRun(r.Context(), r.PathValue("id"), body.Answer)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"run": newRun})
}

func (s *Server) handleRunEventsSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	runID := r.PathValue("id")

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	replay, ch, closed, unsub := s.orch.EventBus().Subscribe(runID)
	defer unsub()

	writeEvent := func(ev agent.Event) {
		raw, err := json.Marshal(ev)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", ev.Seq, ev.Type, raw)
		flusher.Flush()
	}

	for _, ev := range replay {
		writeEvent(ev)
	}
	if closed {
		return
	}

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			_, _ = fmt.Fprintf(w, ": heartbeat\n\n")
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			writeEvent(ev)
		}
	}
}

// ---------- Embedded SPA & Helpers ----------

func (s *Server) spaHandler() http.Handler {
	dist, err := webui.DistFS()
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "UI assets unavailable", http.StatusInternalServerError)
		})
	}
	fileServer := http.FileServer(http.FS(dist))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeErr(w, http.StatusNotFound, "api endpoint not found")
			return
		}
		if _, err := fs.Stat(dist, "index.html"); err != nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><body style="font-family:sans-serif;padding:40px;background:#0f172a;color:#e2e8f0"><h2>PersonalAgent Backend Running</h2><p>API is ready at <code>/api/health</code>.</p></body></html>`))
			return
		}
		clean := strings.TrimPrefix(r.URL.Path, "/")
		if clean == "" {
			clean = "index.html"
		}
		if _, err := fs.Stat(dist, clean); err != nil {
			raw, _ := fs.ReadFile(dist, "index.html")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(raw)
			return
		}
		fileServer.ServeHTTP(w, r)
	})
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}
