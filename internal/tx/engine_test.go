package tx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/2945979144/PersonalAgent/internal/indexer"
	"github.com/2945979144/PersonalAgent/internal/storage"
)

func setupTxEnv(t *testing.T) (*Engine, *storage.Store, string, string) {
	t.Helper()
	wsDir := t.TempDir()
	dataDir := t.TempDir()

	st, err := storage.Open(filepath.Join(dataDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	ws := storage.Workspace{ID: "ws-1", Name: "Notes", RootPath: wsDir}
	if err := st.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(ctx, storage.Session{ID: "sess-1", WorkspaceID: "ws-1", Title: "T"}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateRun(ctx, storage.Run{ID: "run-1", SessionID: "sess-1", Status: storage.RunStatusRunning, Model: "deepseek-flash"}); err != nil {
		t.Fatal(err)
	}

	idx := indexer.New(st)
	eng := NewEngine(st, idx, filepath.Join(dataDir, "snapshots"))
	return eng, st, wsDir, "run-1"
}

func TestTxEngine_StageCommitAndFullRollback(t *testing.T) {
	eng, _, wsDir, runID := setupTxEnv(t)
	ctx := context.Background()

	// Seed initial workspace files
	origNote := "---\ntags: []\n---\n# Channel\nGo channels.\n"
	origOld := "# Obsolete Note\n"
	origMove := "# Move Me\nContent.\n"
	if err := os.WriteFile(filepath.Join(wsDir, "chan.md"), []byte(origNote), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "old.md"), []byte(origOld), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "move.md"), []byte(origMove), 0o644); err != nil {
		t.Fatal(err)
	}

	cs, err := eng.GetOrCreatePendingChangeSet(ctx, "ws-1", runID)
	if err != nil {
		t.Fatal(err)
	}

	// Stage 4 mutation types: patch, create, delete, move
	pItem, err := eng.StagePatch(ctx, wsDir, cs.ID, "chan.md", "tags: []", "tags: [golang]")
	if err != nil {
		t.Fatalf("StagePatch: %v", err)
	}
	if !strings.Contains(pItem.UnifiedDiff, "+tags: [golang]") {
		t.Fatalf("expected unified diff, got %s", pItem.UnifiedDiff)
	}

	if _, err := eng.StageCreate(ctx, wsDir, cs.ID, "summary/report.md", "# Summary\nAll organized.\n"); err != nil {
		t.Fatalf("StageCreate: %v", err)
	}
	if _, _, err := eng.StageMoveOrDelete(ctx, "ws-1", wsDir, cs.ID, "old.md", ""); err != nil {
		t.Fatalf("StageDelete: %v", err)
	}
	if _, _, err := eng.StageMoveOrDelete(ctx, "ws-1", wsDir, cs.ID, "move.md", "archive/moved.md"); err != nil {
		t.Fatalf("StageMove: %v", err)
	}

	// Before commit, disk MUST remain untouched!
	gotBefore, _ := os.ReadFile(filepath.Join(wsDir, "chan.md"))
	if string(gotBefore) != origNote {
		t.Fatalf("disk should be untouched before commit")
	}

	// Commit all
	committed, err := eng.Commit(ctx, cs.ID, nil)
	if err != nil {
		t.Fatalf("Commit failed: %v", err)
	}
	if committed.Status != storage.ChangeSetCommitted {
		t.Fatalf("expected committed status, got %s", committed.Status)
	}

	// Verify disk after commit
	gotPatched, _ := os.ReadFile(filepath.Join(wsDir, "chan.md"))
	if !strings.Contains(string(gotPatched), "tags: [golang]") {
		t.Fatalf("patched content mismatch: %s", gotPatched)
	}
	if _, err := os.Stat(filepath.Join(wsDir, "summary", "report.md")); err != nil {
		t.Fatalf("created file missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wsDir, "old.md")); !os.IsNotExist(err) {
		t.Fatalf("deleted file still exists")
	}
	if _, err := os.Stat(filepath.Join(wsDir, "archive", "moved.md")); err != nil {
		t.Fatalf("moved file missing at target: %v", err)
	}

	// One-click Rollback
	rolled, err := eng.Rollback(ctx, cs.ID)
	if err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	if rolled.Status != storage.ChangeSetRolledBack {
		t.Fatalf("expected rolled_back status, got %s", rolled.Status)
	}

	// Verify disk is 100% restored to original state!
	restoredChan, _ := os.ReadFile(filepath.Join(wsDir, "chan.md"))
	if string(restoredChan) != origNote {
		t.Fatalf("chan.md not restored: %q", restoredChan)
	}
	if _, err := os.Stat(filepath.Join(wsDir, "summary", "report.md")); !os.IsNotExist(err) {
		t.Fatalf("created report.md should be removed on rollback")
	}
	restoredOld, err := os.ReadFile(filepath.Join(wsDir, "old.md"))
	if err != nil || string(restoredOld) != origOld {
		t.Fatalf("old.md not restored: %q err=%v", restoredOld, err)
	}
	restoredMove, err := os.ReadFile(filepath.Join(wsDir, "move.md"))
	if err != nil || string(restoredMove) != origMove {
		t.Fatalf("move.md not restored: %q err=%v", restoredMove, err)
	}
	if _, err := os.Stat(filepath.Join(wsDir, "archive", "moved.md")); !os.IsNotExist(err) {
		t.Fatalf("moved target should be removed on rollback")
	}
}

func TestTxEngine_OptimisticLockConflict(t *testing.T) {
	eng, _, wsDir, runID := setupTxEnv(t)
	ctx := context.Background()

	filePath := filepath.Join(wsDir, "doc.md")
	if err := os.WriteFile(filePath, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}

	cs, _ := eng.GetOrCreatePendingChangeSet(ctx, "ws-1", runID)
	if _, err := eng.StagePatch(ctx, wsDir, cs.ID, "doc.md", "world", "go"); err != nil {
		t.Fatal(err)
	}

	// External modification after staging
	if err := os.WriteFile(filePath, []byte("hello external edit"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := eng.Commit(ctx, cs.ID, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict, got %v", err)
	}
}

func TestTxEngine_SelectiveApproval(t *testing.T) {
	eng, _, wsDir, runID := setupTxEnv(t)
	ctx := context.Background()

	cs, _ := eng.GetOrCreatePendingChangeSet(ctx, "ws-1", runID)
	item1, err := eng.StageCreate(ctx, wsDir, cs.ID, "keep.md", "# Keep\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.StageCreate(ctx, wsDir, cs.ID, "skip.md", "# Skip\n"); err != nil {
		t.Fatal(err)
	}

	if _, err := eng.Commit(ctx, cs.ID, []string{item1.ID}); err != nil {
		t.Fatalf("selective commit failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wsDir, "keep.md")); err != nil {
		t.Fatalf("keep.md should exist")
	}
	if _, err := os.Stat(filepath.Join(wsDir, "skip.md")); !os.IsNotExist(err) {
		t.Fatalf("skip.md should NOT be created when deselected")
	}
}
