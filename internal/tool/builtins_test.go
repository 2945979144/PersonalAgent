package tool

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/2945979144/PersonalAgent/internal/config"
	"github.com/2945979144/PersonalAgent/internal/indexer"
	"github.com/2945979144/PersonalAgent/internal/storage"
	"github.com/2945979144/PersonalAgent/internal/tx"
)

func TestBuiltins_ReadSearchStageAndValidationErrors(t *testing.T) {
	wsDir := t.TempDir()
	dataDir := t.TempDir()

	if err := os.WriteFile(filepath.Join(wsDir, "go-notes.md"), []byte("---\ntags: [go]\ncategory: go\nmastery: weak\n---\n# Goroutines\nLightweight threads.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := storage.Open(filepath.Join(dataDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	_ = st.CreateWorkspace(ctx, storage.Workspace{ID: "ws-1", Name: "Notes", RootPath: wsDir})
	_ = st.CreateSession(ctx, storage.Session{ID: "s-1", WorkspaceID: "ws-1", Title: "Chat"})
	_ = st.CreateRun(ctx, storage.Run{ID: "r-1", SessionID: "s-1", Status: storage.RunStatusRunning, Model: "deepseek-flash"})

	idx := indexer.New(st)
	txEng := tx.NewEngine(st, idx, filepath.Join(dataDir, "snaps"))
	reg := NewRegistry()
	RegisterBuiltins(reg, st, idx, txEng, config.DefaultSkills)

	if defs := reg.Definitions(); len(defs) != 9 {
		t.Fatalf("expected 9 builtin tools, got %d", len(defs))
	}

	execCtx := ExecContext{WorkspaceID: "ws-1", WorkspaceRoot: wsDir, RunID: "r-1"}

	// 1. fs_list
	listTool, _ := reg.Get("fs_list")
	res, err := listTool.Execute(ctx, execCtx, `{"dir_path":"","max_depth":2}`)
	if err != nil || !strings.Contains(res.Output, "go-notes.md") {
		t.Fatalf("fs_list failed: res=%+v err=%v", res, err)
	}

	// 2. md_search
	searchTool, _ := reg.Get("md_search")
	res, err = searchTool.Execute(ctx, execCtx, `{"query":"Goroutines","limit":5}`)
	if err != nil || !strings.Contains(res.Output, "go-notes.md") {
		t.Fatalf("md_search failed: res=%+v err=%v", res, err)
	}

	// 3. md_read outline
	readTool, _ := reg.Get("md_read")
	res, err = readTool.Execute(ctx, execCtx, `{"path":"go-notes.md","mode":"outline","start_line":0,"end_line":0}`)
	if err != nil || !strings.Contains(res.Output, "# Goroutines") {
		t.Fatalf("md_read outline failed: res=%+v err=%v", res, err)
	}

	// 4. ValidationError on path escape (should trigger self-correction, not panic)
	_, err = readTool.Execute(ctx, execCtx, `{"path":"../../etc/passwd","mode":"full","start_line":0,"end_line":0}`)
	if !IsValidationError(err) {
		t.Fatalf("expected ValidationError for path escape, got %v", err)
	}

	// 5. ValidationError on old_text mismatch
	patchTool, _ := reg.Get("md_stage_patch")
	_, err = patchTool.Execute(ctx, execCtx, `{"path":"go-notes.md","old_text":"nonexistent","new_text":"x","reason":"test"}`)
	if !IsValidationError(err) {
		t.Fatalf("expected ValidationError on patch miss, got %v", err)
	}

	// 6. Valid patch stages into ChangeSet
	res, err = patchTool.Execute(ctx, execCtx, `{"path":"go-notes.md","old_text":"tags: [go]","new_text":"tags: [go, concurrency]","reason":"add tag"}`)
	if err != nil || res.ChangeSetID == "" {
		t.Fatalf("expected staged patch, res=%+v err=%v", res, err)
	}

	// 7. md_query_meta deterministic frontmatter query
	metaTool, _ := reg.Get("md_query_meta")
	res, err = metaTool.Execute(ctx, execCtx, `{"dir_prefix":"","tag":"go","meta_key":"mastery","meta_value":"weak","limit":10}`)
	if err != nil || !strings.Contains(res.Output, "go-notes.md") {
		t.Fatalf("md_query_meta failed: res=%+v err=%v", res, err)
	}

	// 8. load_skill progressive disclosure + invalid skill self-correction error
	skillTool, _ := reg.Get("load_skill")
	res, err = skillTool.Execute(ctx, execCtx, `{"skill_id":"interview_ingest"}`)
	if err != nil || !strings.Contains(res.Output, "SOP") {
		t.Fatalf("load_skill failed: res=%+v err=%v", res, err)
	}
	if _, err := skillTool.Execute(ctx, execCtx, `{"skill_id":"nonexistent_skill"}`); !IsValidationError(err) {
		t.Fatalf("expected ValidationError for unknown skill, got %v", err)
	}
}
