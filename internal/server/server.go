package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/2945979144/PersonalAgent/internal/agent"
	"github.com/2945979144/PersonalAgent/internal/config"
	"github.com/2945979144/PersonalAgent/internal/indexer"
	"github.com/2945979144/PersonalAgent/internal/llm"
	"github.com/2945979144/PersonalAgent/internal/sandbox"
	"github.com/2945979144/PersonalAgent/internal/storage"
	webui "github.com/2945979144/PersonalAgent/web"
)

type Server struct {
	cfgMgr  *config.Manager
	store   *storage.Store
	indexer *indexer.Indexer
	orch    *agent.Orchestrator
	mux     *http.ServeMux
}

func New(cfgMgr *config.Manager, store *storage.Store, idx *indexer.Indexer, orch *agent.Orchestrator) *Server {
	s := &Server{
		cfgMgr:  cfgMgr,
		store:   store,
		indexer: idx,
		orch:    orch,
		mux:     http.NewServeMux(),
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

	s.mux.HandleFunc("GET /api/workspaces", s.handleListWorkspaces)
	s.mux.HandleFunc("POST /api/workspaces", s.handleCreateWorkspace)
	s.mux.HandleFunc("DELETE /api/workspaces/{id}", s.handleDeleteWorkspace)
	s.mux.HandleFunc("GET /api/fs/browse", s.handleBrowseLocalFS)
	s.mux.HandleFunc("POST /api/fs/mkdir", s.handleCreateLocalDir)
	s.mux.HandleFunc("GET /api/workspaces/{id}/files", s.handleWorkspaceFiles)
	s.mux.HandleFunc("GET /api/workspaces/{id}/file", s.handleWorkspaceReadFile)
	s.mux.HandleFunc("POST /api/workspaces/{id}/reindex", s.handleWorkspaceReindex)
	s.mux.HandleFunc("GET /api/workspaces/{id}/sessions", s.handleListSessions)
	s.mux.HandleFunc("POST /api/workspaces/{id}/sessions", s.handleCreateSession)
	s.mux.HandleFunc("GET /api/workspaces/{id}/transactions", s.handleListTransactions)

	s.mux.HandleFunc("GET /api/sessions/{id}/messages", s.handleListMessages)
	s.mux.HandleFunc("POST /api/sessions/{id}/messages", s.handleSendMessage)
	s.mux.HandleFunc("GET /api/sessions/{id}/runs", s.handleListRuns)

	s.mux.HandleFunc("GET /api/runs/{id}", s.handleGetRun)
	s.mux.HandleFunc("GET /api/runs/{id}/steps", s.handleListRunSteps)
	s.mux.HandleFunc("GET /api/runs/{id}/events", s.handleRunEventsSSE)
	s.mux.HandleFunc("POST /api/runs/{id}/cancel", s.handleCancelRun)
	s.mux.HandleFunc("POST /api/runs/{id}/reply", s.handleReplyRun)

	s.mux.HandleFunc("GET /api/transactions/{id}", s.handleGetTransaction)
	s.mux.HandleFunc("POST /api/transactions/{id}/approve", s.handleApproveTransaction)
	s.mux.HandleFunc("POST /api/transactions/{id}/reject", s.handleRejectTransaction)
	s.mux.HandleFunc("POST /api/transactions/{id}/rollback", s.handleRollbackTransaction)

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

// ---------- Workspaces ----------

func (s *Server) handleListWorkspaces(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListWorkspaces(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workspaces": list})
}

func (s *Server) handleCreateWorkspace(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name     string `json:"name"`
		RootPath string `json:"root_path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	jail, err := sandbox.NewPathJail(body.RootPath)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid workspace root_path: "+err.Error())
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = filepath.Base(jail.Root())
	}
	now := time.Now().UTC()
	ws := storage.Workspace{
		ID:        "ws_" + uuid.NewString()[:8],
		Name:      name,
		RootPath:  jail.Root(),
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.store.CreateWorkspace(r.Context(), ws); err != nil {
		writeErr(w, http.StatusConflict, "create workspace failed: "+err.Error())
		return
	}
	stats, _ := s.indexer.SyncWorkspace(r.Context(), ws.ID, ws.RootPath)
	ws.FileCount = stats.TotalFiles
	writeJSON(w, http.StatusCreated, map[string]any{
		"workspace": ws,
		"sync":      stats,
	})
}

func (s *Server) handleDeleteWorkspace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteWorkspace(r.Context(), id); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "workspace not found")
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": id})
}

type fileNode struct {
	Name     string      `json:"name"`
	Path     string      `json:"path"`
	IsDir    bool        `json:"is_dir"`
	Size     int64       `json:"size,omitempty"`
	Children []*fileNode `json:"children,omitempty"`
}

func (s *Server) handleWorkspaceFiles(w http.ResponseWriter, r *http.Request) {
	ws, err := s.store.GetWorkspace(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "workspace not found")
		return
	}
	jail, err := sandbox.NewPathJail(ws.RootPath)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	tree := buildFileTree(jail.Root(), "")
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace_id": ws.ID,
		"root_path":    ws.RootPath,
		"tree":         tree,
	})
}

func buildFileTree(absDir, relDir string) []*fileNode {
	entries, err := os.ReadDir(absDir)
	if err != nil {
		return []*fileNode{}
	}
	nodes := make([]*fileNode, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || name == "node_modules" {
			continue
		}
		rel := name
		if relDir != "" {
			rel = relDir + "/" + name
		}
		if e.IsDir() {
			children := buildFileTree(filepath.Join(absDir, name), rel)
			nodes = append(nodes, &fileNode{
				Name:     name,
				Path:     rel,
				IsDir:    true,
				Children: children,
			})
			continue
		}
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".md" && ext != ".markdown" {
			continue
		}
		var sz int64
		if fi, err := e.Info(); err == nil {
			sz = fi.Size()
		}
		nodes = append(nodes, &fileNode{
			Name:  name,
			Path:  rel,
			IsDir: false,
			Size:  sz,
		})
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].IsDir != nodes[j].IsDir {
			return nodes[i].IsDir
		}
		return strings.ToLower(nodes[i].Name) < strings.ToLower(nodes[j].Name)
	})
	return nodes
}

func (s *Server) handleWorkspaceReadFile(w http.ResponseWriter, r *http.Request) {
	ws, err := s.store.GetWorkspace(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "workspace not found")
		return
	}
	relPath := r.URL.Query().Get("path")
	jail, err := sandbox.NewPathJail(ws.RootPath)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	rp, err := jail.ResolveMarkdown(relPath)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	raw, err := os.ReadFile(rp.AbsPath)
	if err != nil {
		writeErr(w, http.StatusNotFound, "cannot read file: "+err.Error())
		return
	}
	parsed := indexer.ParseMarkdown(rp.RelPath, string(raw))
	writeJSON(w, http.StatusOK, map[string]any{
		"path":        rp.RelPath,
		"content":     string(raw),
		"title":       parsed.Title,
		"tags":        parsed.Tags,
		"frontmatter": parsed.Frontmatter,
		"headings":    parsed.Headings,
	})
}

func (s *Server) handleWorkspaceReindex(w http.ResponseWriter, r *http.Request) {
	ws, err := s.store.GetWorkspace(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "workspace not found")
		return
	}
	stats, err := s.indexer.SyncWorkspace(r.Context(), ws.ID, ws.RootPath)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sync": stats})
}

// ---------- Sessions & Messages ----------

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListSessions(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": list})
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	wsID := r.PathValue("id")
	if _, err := s.store.GetWorkspace(r.Context(), wsID); err != nil {
		writeErr(w, http.StatusNotFound, "workspace not found")
		return
	}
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
		WorkspaceID:  wsID,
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
	cs, _ := s.store.GetChangeSetByRun(r.Context(), run.ID)
	var csPtr *storage.TxChangeSet
	if cs.ID != "" {
		csPtr = &cs
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"run":       run,
		"changeset": csPtr,
	})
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

// ---------- Transactions ----------

func (s *Server) handleListTransactions(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListChangeSetsByWorkspace(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"transactions": list})
}

func (s *Server) handleGetTransaction(w http.ResponseWriter, r *http.Request) {
	cs, err := s.store.GetChangeSet(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "transaction not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"transaction": cs})
}

func (s *Server) handleApproveTransaction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ItemIDs []string `json:"item_ids"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	cs, err := s.orch.ApproveTransaction(r.Context(), r.PathValue("id"), body.ItemIDs)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"transaction": cs})
}

func (s *Server) handleRejectTransaction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Feedback string `json:"feedback"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	cs, newRun, err := s.orch.RejectTransaction(r.Context(), r.PathValue("id"), body.Feedback)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"transaction": cs,
		"replan_run":  newRun,
	})
}

func (s *Server) handleRollbackTransaction(w http.ResponseWriter, r *http.Request) {
	cs, err := s.orch.RollbackTransaction(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"transaction": cs})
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
			_, _ = w.Write([]byte(`<!doctype html><html><body style="font-family:sans-serif;padding:40px;background:#0f172a;color:#e2e8f0"><h2>PersonalAgent Backend Running</h2><p>API is ready at <code>/api/health</code>. Run <code>cd web &amp;&amp; npm run build</code> to embed the React workbench, or start Vite dev server.</p></body></html>`))
			return
		}
		clean := strings.TrimPrefix(r.URL.Path, "/")
		if clean == "" {
			clean = "index.html"
		}
		if _, err := fs.Stat(dist, clean); err != nil {
			// SPA fallback to index.html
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
