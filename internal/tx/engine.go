package tx

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/pmezard/go-difflib/difflib"

	"github.com/2945979144/PersonalAgent/internal/indexer"
	"github.com/2945979144/PersonalAgent/internal/sandbox"
	"github.com/2945979144/PersonalAgent/internal/storage"
)

var (
	ErrConflict       = errors.New("file modified externally since staging (sha256 mismatch)")
	ErrInvalidTxState = errors.New("invalid transaction state for operation")
	ErrMatchNotFound  = errors.New("target text not found in file")
	ErrAmbiguousMatch = errors.New("target text matched multiple occurrences; provide more surrounding context")
)

type Engine struct {
	store        *storage.Store
	indexer      *indexer.Indexer
	snapshotsDir string
}

func NewEngine(store *storage.Store, idx *indexer.Indexer, snapshotsDir string) *Engine {
	return &Engine{
		store:        store,
		indexer:      idx,
		snapshotsDir: snapshotsDir,
	}
}

// GetOrCreatePendingChangeSet returns the active pending ChangeSet for a run, creating one if needed.
func (e *Engine) GetOrCreatePendingChangeSet(ctx context.Context, workspaceID, runID string) (storage.TxChangeSet, error) {
	cs, err := e.store.GetChangeSetByRun(ctx, runID)
	if err == nil && cs.Status == storage.ChangeSetPending {
		return cs, nil
	}
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return storage.TxChangeSet{}, err
	}
	cs = storage.TxChangeSet{
		ID:          "tx_" + uuid.NewString()[:8],
		WorkspaceID: workspaceID,
		RunID:       runID,
		Status:      storage.ChangeSetPending,
		Summary:     "Staged workspace mutations awaiting approval",
	}
	if err := e.store.CreateChangeSet(ctx, cs); err != nil {
		return storage.TxChangeSet{}, err
	}
	return cs, nil
}

// StagePatch validates a surgical search-and-replace against a workspace Markdown file and stages the diff.
func (e *Engine) StagePatch(ctx context.Context, wsRoot, changeSetID, relPath, oldText, newText string) (storage.TxItem, error) {
	jail, err := sandbox.NewPathJail(wsRoot)
	if err != nil {
		return storage.TxItem{}, err
	}
	rp, err := jail.ResolveMarkdown(relPath)
	if err != nil {
		return storage.TxItem{}, err
	}
	raw, err := os.ReadFile(rp.AbsPath)
	if err != nil {
		return storage.TxItem{}, fmt.Errorf("read %s: %w", rp.RelPath, err)
	}
	baseSHA := sha256Hex(raw)
	orig := strings.ReplaceAll(string(raw), "\r\n", "\n")
	oldNorm := strings.ReplaceAll(oldText, "\r\n", "\n")
	newNorm := strings.ReplaceAll(newText, "\r\n", "\n")

	// If this file already has a staged patch in the same changeset, chain on top of its latest staged content
	// so multi-edit sequences on one file compose cleanly.
	existingItems, _ := e.store.ListTxItems(ctx, changeSetID)
	baseText := orig
	for _, it := range existingItems {
		if (it.OpType == storage.TxOpPatch || it.OpType == storage.TxOpCreate) && it.TargetPath == rp.RelPath {
			baseText = it.StagedContent
		}
	}

	if oldNorm == "" {
		return storage.TxItem{}, fmt.Errorf("old_text must not be empty; use fs_stage_create for new files")
	}
	count := strings.Count(baseText, oldNorm)
	if count == 0 {
		return storage.TxItem{}, fmt.Errorf("%w: could not locate old_text in %s", ErrMatchNotFound, rp.RelPath)
	}
	if count > 1 {
		return storage.TxItem{}, fmt.Errorf("%w (%d occurrences in %s)", ErrAmbiguousMatch, count, rp.RelPath)
	}

	updated := strings.Replace(baseText, oldNorm, newNorm, 1)
	diffText, err := buildUnifiedDiff(rp.RelPath, rp.RelPath, baseText, updated)
	if err != nil {
		return storage.TxItem{}, err
	}

	item := storage.TxItem{
		ID:            "item_" + uuid.NewString()[:8],
		ChangeSetID:   changeSetID,
		OpType:        storage.TxOpPatch,
		SourcePath:    rp.RelPath,
		TargetPath:    rp.RelPath,
		BaseSHA256:    baseSHA,
		StagedContent: updated,
		UnifiedDiff:   diffText,
		Approved:      true,
		ApplyStatus:   "pending",
	}
	if err := e.store.AddTxItem(ctx, item); err != nil {
		return storage.TxItem{}, err
	}
	return item, nil
}

// StageCreate stages creating a brand new Markdown file.
func (e *Engine) StageCreate(ctx context.Context, wsRoot, changeSetID, relPath, content string) (storage.TxItem, error) {
	jail, err := sandbox.NewPathJail(wsRoot)
	if err != nil {
		return storage.TxItem{}, err
	}
	rp, err := jail.ResolveMarkdown(relPath)
	if err != nil {
		return storage.TxItem{}, err
	}
	if _, err := os.Stat(rp.AbsPath); err == nil {
		return storage.TxItem{}, fmt.Errorf("target file already exists: %s (use md_stage_patch to modify)", rp.RelPath)
	}

	normContent := strings.ReplaceAll(content, "\r\n", "\n")
	diffText, err := buildUnifiedDiff("/dev/null", rp.RelPath, "", normContent)
	if err != nil {
		return storage.TxItem{}, err
	}

	item := storage.TxItem{
		ID:            "item_" + uuid.NewString()[:8],
		ChangeSetID:   changeSetID,
		OpType:        storage.TxOpCreate,
		SourcePath:    "",
		TargetPath:    rp.RelPath,
		BaseSHA256:    "",
		StagedContent: normContent,
		UnifiedDiff:   diffText,
		Approved:      true,
		ApplyStatus:   "pending",
	}
	if err := e.store.AddTxItem(ctx, item); err != nil {
		return storage.TxItem{}, err
	}
	return item, nil
}

// StageMoveOrDelete stages moving/renaming a file (when targetPath != "") or deleting it (when targetPath == "").
func (e *Engine) StageMoveOrDelete(ctx context.Context, workspaceID, wsRoot, changeSetID, sourcePath, targetPath string) (storage.TxItem, []string, error) {
	jail, err := sandbox.NewPathJail(wsRoot)
	if err != nil {
		return storage.TxItem{}, nil, err
	}
	srcRP, err := jail.ResolveMarkdown(sourcePath)
	if err != nil {
		return storage.TxItem{}, nil, err
	}
	raw, err := os.ReadFile(srcRP.AbsPath)
	if err != nil {
		return storage.TxItem{}, nil, fmt.Errorf("source file not found (%s): %w", srcRP.RelPath, err)
	}
	baseSHA := sha256Hex(raw)

	var backlinks []string
	if e.indexer != nil {
		backlinks, _ = e.indexer.FindBacklinks(ctx, workspaceID, srcRP.RelPath)
	}
	if backlinks == nil {
		backlinks = []string{}
	}
	blJSON, _ := json.Marshal(backlinks)

	var opType storage.TxOpType
	var targetRel string
	var diffText string

	if strings.TrimSpace(targetPath) == "" {
		opType = storage.TxOpDelete
		targetRel = ""
		diffText, err = buildUnifiedDiff(srcRP.RelPath, "/dev/null", strings.ReplaceAll(string(raw), "\r\n", "\n"), "")
		if err != nil {
			return storage.TxItem{}, nil, err
		}
	} else {
		dstRP, err := jail.ResolveMarkdown(targetPath)
		if err != nil {
			return storage.TxItem{}, nil, err
		}
		if dstRP.RelPath == srcRP.RelPath {
			return storage.TxItem{}, nil, fmt.Errorf("source and target paths are identical: %s", srcRP.RelPath)
		}
		if _, err := os.Stat(dstRP.AbsPath); err == nil {
			return storage.TxItem{}, nil, fmt.Errorf("target path already exists: %s", dstRP.RelPath)
		}
		opType = storage.TxOpMove
		targetRel = dstRP.RelPath
		diffText = fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ rename/move file (%d bytes) @@\n", srcRP.RelPath, dstRP.RelPath, len(raw))
	}

	item := storage.TxItem{
		ID:                   "item_" + uuid.NewString()[:8],
		ChangeSetID:          changeSetID,
		OpType:               opType,
		SourcePath:           srcRP.RelPath,
		TargetPath:           targetRel,
		BaseSHA256:           baseSHA,
		UnifiedDiff:          diffText,
		BacklinkWarningsJSON: string(blJSON),
		Approved:             true,
		ApplyStatus:          "pending",
	}
	if err := e.store.AddTxItem(ctx, item); err != nil {
		return storage.TxItem{}, nil, err
	}
	return item, backlinks, nil
}

// Commit validates optimistic locks (SHA256), snapshots affected files, applies selected items atomically,
// and auto-rolls back if any I/O failure occurs mid-commit.
func (e *Engine) Commit(ctx context.Context, changeSetID string, approvedItemIDs []string) (storage.TxChangeSet, error) {
	cs, err := e.store.GetChangeSet(ctx, changeSetID)
	if err != nil {
		return storage.TxChangeSet{}, err
	}
	if cs.Status != storage.ChangeSetPending {
		return cs, fmt.Errorf("%w: changeset %s is %s", ErrInvalidTxState, cs.ID, cs.Status)
	}

	ws, err := e.store.GetWorkspace(ctx, cs.WorkspaceID)
	if err != nil {
		return cs, fmt.Errorf("load workspace: %w", err)
	}
	jail, err := sandbox.NewPathJail(ws.RootPath)
	if err != nil {
		return cs, err
	}

	selectedSet := make(map[string]bool)
	if len(approvedItemIDs) > 0 {
		for _, id := range approvedItemIDs {
			selectedSet[id] = true
		}
	} else {
		for _, it := range cs.Items {
			if it.Approved {
				selectedSet[it.ID] = true
			}
		}
	}

	toApply := make([]storage.TxItem, 0, len(cs.Items))
	for _, it := range cs.Items {
		if selectedSet[it.ID] {
			toApply = append(toApply, it)
		} else {
			_ = e.store.UpdateTxItemApply(ctx, it.ID, false, "skipped", "")
		}
	}
	if len(toApply) == 0 {
		return cs, fmt.Errorf("no approved items selected for commit")
	}

	// Pre-flight optimistic concurrency verification before touching disk.
	mutatedInTx := make(map[string]bool)
	for _, it := range toApply {
		switch it.OpType {
		case storage.TxOpPatch, storage.TxOpDelete, storage.TxOpMove:
			srcRP, err := jail.ResolveMarkdown(it.SourcePath)
			if err != nil {
				return cs, err
			}
			if !mutatedInTx[srcRP.RelPath] {
				raw, err := os.ReadFile(srcRP.AbsPath)
				if err != nil {
					return cs, fmt.Errorf("pre-flight read %s: %w", srcRP.RelPath, err)
				}
				if sha256Hex(raw) != it.BaseSHA256 {
					return cs, fmt.Errorf("%w: %s", ErrConflict, srcRP.RelPath)
				}
			}
			if it.OpType == storage.TxOpMove {
				dstRP, err := jail.ResolveMarkdown(it.TargetPath)
				if err != nil {
					return cs, err
				}
				if !mutatedInTx[dstRP.RelPath] {
					if _, err := os.Stat(dstRP.AbsPath); err == nil {
						return cs, fmt.Errorf("pre-flight target exists: %s", dstRP.RelPath)
					}
				}
				mutatedInTx[dstRP.RelPath] = true
			}
			mutatedInTx[srcRP.RelPath] = true
		case storage.TxOpCreate:
			dstRP, err := jail.ResolveMarkdown(it.TargetPath)
			if err != nil {
				return cs, err
			}
			if !mutatedInTx[dstRP.RelPath] {
				if _, err := os.Stat(dstRP.AbsPath); err == nil {
					return cs, fmt.Errorf("pre-flight create target already exists: %s", dstRP.RelPath)
				}
			}
			mutatedInTx[dstRP.RelPath] = true
		}
	}

	txSnapDir := filepath.Join(e.snapshotsDir, cs.ID)
	if err := os.MkdirAll(txSnapDir, 0o755); err != nil {
		return cs, fmt.Errorf("create snapshot dir: %w", err)
	}

	applied := make([]storage.TxItem, 0, len(toApply))
	for _, it := range toApply {
		snapPath, applyErr := e.applyOne(jail, txSnapDir, it)
		if applyErr != nil {
			// Mid-commit failure: automatically roll back everything already applied in LIFO order.
			_ = e.revertItems(ctx, jail, applied)
			_ = e.store.UpdateChangeSetStatus(ctx, cs.ID, storage.ChangeSetRolledBack, "Auto-rolled back due to apply error: "+applyErr.Error())
			return cs, fmt.Errorf("commit failed on %s (%s) and was auto-rolled back: %w", it.ID, it.OpType, applyErr)
		}
		it.SnapshotPath = snapPath
		it.ApplyStatus = "applied"
		it.Approved = true
		_ = e.store.UpdateTxItemApply(ctx, it.ID, true, "applied", snapPath)
		applied = append(applied, it)
	}

	if err := e.store.UpdateChangeSetStatus(ctx, cs.ID, storage.ChangeSetCommitted, ""); err != nil {
		return cs, err
	}
	if e.indexer != nil {
		_, _ = e.indexer.SyncWorkspace(ctx, ws.ID, ws.RootPath)
	}
	return e.store.GetChangeSet(ctx, cs.ID)
}

// Rollback reverts all applied mutations of a committed ChangeSet in strict reverse (LIFO) order.
func (e *Engine) Rollback(ctx context.Context, changeSetID string) (storage.TxChangeSet, error) {
	cs, err := e.store.GetChangeSet(ctx, changeSetID)
	if err != nil {
		return storage.TxChangeSet{}, err
	}
	if cs.Status != storage.ChangeSetCommitted {
		return cs, fmt.Errorf("%w: only committed changesets can be rolled back (status=%s)", ErrInvalidTxState, cs.Status)
	}
	ws, err := e.store.GetWorkspace(ctx, cs.WorkspaceID)
	if err != nil {
		return cs, err
	}
	jail, err := sandbox.NewPathJail(ws.RootPath)
	if err != nil {
		return cs, err
	}

	applied := make([]storage.TxItem, 0, len(cs.Items))
	for _, it := range cs.Items {
		if it.ApplyStatus == "applied" {
			applied = append(applied, it)
		}
	}
	if err := e.revertItems(ctx, jail, applied); err != nil {
		return cs, err
	}
	if err := e.store.UpdateChangeSetStatus(ctx, cs.ID, storage.ChangeSetRolledBack, ""); err != nil {
		return cs, err
	}
	if e.indexer != nil {
		_, _ = e.indexer.SyncWorkspace(ctx, ws.ID, ws.RootPath)
	}
	return e.store.GetChangeSet(ctx, cs.ID)
}

func (e *Engine) Reject(ctx context.Context, changeSetID, reason string) (storage.TxChangeSet, error) {
	cs, err := e.store.GetChangeSet(ctx, changeSetID)
	if err != nil {
		return storage.TxChangeSet{}, err
	}
	if cs.Status != storage.ChangeSetPending {
		return cs, fmt.Errorf("%w: changeset %s is %s", ErrInvalidTxState, cs.ID, cs.Status)
	}
	summary := cs.Summary
	if strings.TrimSpace(reason) != "" {
		summary = "Rejected: " + strings.TrimSpace(reason)
	}
	if err := e.store.UpdateChangeSetStatus(ctx, cs.ID, storage.ChangeSetRejected, summary); err != nil {
		return cs, err
	}
	return e.store.GetChangeSet(ctx, cs.ID)
}

func (e *Engine) applyOne(jail *sandbox.PathJail, snapDir string, it storage.TxItem) (string, error) {
	switch it.OpType {
	case storage.TxOpPatch:
		rp, err := jail.ResolveMarkdown(it.TargetPath)
		if err != nil {
			return "", err
		}
		snapPath := filepath.Join(snapDir, it.ID+".bak")
		if err := copyFile(rp.AbsPath, snapPath); err != nil {
			return "", fmt.Errorf("snapshot %s: %w", rp.RelPath, err)
		}
		if err := atomicWriteFile(rp.AbsPath, []byte(it.StagedContent)); err != nil {
			return "", fmt.Errorf("write patch %s: %w", rp.RelPath, err)
		}
		return snapPath, nil

	case storage.TxOpCreate:
		rp, err := jail.ResolveMarkdown(it.TargetPath)
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(filepath.Dir(rp.AbsPath), 0o755); err != nil {
			return "", fmt.Errorf("mkdir parent for %s: %w", rp.RelPath, err)
		}
		if err := atomicWriteFile(rp.AbsPath, []byte(it.StagedContent)); err != nil {
			return "", fmt.Errorf("create %s: %w", rp.RelPath, err)
		}
		return "", nil

	case storage.TxOpDelete:
		rp, err := jail.ResolveMarkdown(it.SourcePath)
		if err != nil {
			return "", err
		}
		snapPath := filepath.Join(snapDir, it.ID+".bak")
		if err := copyFile(rp.AbsPath, snapPath); err != nil {
			return "", fmt.Errorf("snapshot before delete %s: %w", rp.RelPath, err)
		}
		if err := os.Remove(rp.AbsPath); err != nil {
			return "", fmt.Errorf("delete %s: %w", rp.RelPath, err)
		}
		return snapPath, nil

	case storage.TxOpMove:
		srcRP, err := jail.ResolveMarkdown(it.SourcePath)
		if err != nil {
			return "", err
		}
		dstRP, err := jail.ResolveMarkdown(it.TargetPath)
		if err != nil {
			return "", err
		}
		snapPath := filepath.Join(snapDir, it.ID+".bak")
		if err := copyFile(srcRP.AbsPath, snapPath); err != nil {
			return "", fmt.Errorf("snapshot before move %s: %w", srcRP.RelPath, err)
		}
		if err := os.MkdirAll(filepath.Dir(dstRP.AbsPath), 0o755); err != nil {
			return "", fmt.Errorf("mkdir target dir for %s: %w", dstRP.RelPath, err)
		}
		if err := os.Rename(srcRP.AbsPath, dstRP.AbsPath); err != nil {
			// Fallback copy + remove in case of cross-device rename
			if err2 := copyFile(srcRP.AbsPath, dstRP.AbsPath); err2 != nil {
				return "", fmt.Errorf("move %s -> %s: %w", srcRP.RelPath, dstRP.RelPath, err)
			}
			_ = os.Remove(srcRP.AbsPath)
		}
		return snapPath, nil
	default:
		return "", fmt.Errorf("unknown op_type: %s", it.OpType)
	}
}

func (e *Engine) revertItems(ctx context.Context, jail *sandbox.PathJail, applied []storage.TxItem) error {
	for i := len(applied) - 1; i >= 0; i-- {
		it := applied[i]
		switch it.OpType {
		case storage.TxOpCreate:
			rp, err := jail.ResolveMarkdown(it.TargetPath)
			if err != nil {
				return err
			}
			if err := os.Remove(rp.AbsPath); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("revert create %s: %w", rp.RelPath, err)
			}
		case storage.TxOpPatch:
			rp, err := jail.ResolveMarkdown(it.TargetPath)
			if err != nil {
				return err
			}
			if err := copyFile(it.SnapshotPath, rp.AbsPath); err != nil {
				return fmt.Errorf("revert patch %s: %w", rp.RelPath, err)
			}
		case storage.TxOpDelete:
			rp, err := jail.ResolveMarkdown(it.SourcePath)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(rp.AbsPath), 0o755); err != nil {
				return err
			}
			if err := copyFile(it.SnapshotPath, rp.AbsPath); err != nil {
				return fmt.Errorf("revert delete %s: %w", rp.RelPath, err)
			}
		case storage.TxOpMove:
			srcRP, err := jail.ResolveMarkdown(it.SourcePath)
			if err != nil {
				return err
			}
			dstRP, err := jail.ResolveMarkdown(it.TargetPath)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(srcRP.AbsPath), 0o755); err != nil {
				return err
			}
			if err := copyFile(it.SnapshotPath, srcRP.AbsPath); err != nil {
				return fmt.Errorf("restore moved source %s: %w", srcRP.RelPath, err)
			}
			if err := os.Remove(dstRP.AbsPath); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("remove moved target %s: %w", dstRP.RelPath, err)
			}
		}
		_ = e.store.UpdateTxItemApply(ctx, it.ID, it.Approved, "reverted", it.SnapshotPath)
	}
	return nil
}

func buildUnifiedDiff(fromName, toName, before, after string) (string, error) {
	ud := difflib.UnifiedDiff{
		A:        difflib.SplitLines(before),
		B:        difflib.SplitLines(after),
		FromFile: "a/" + fromName,
		ToFile:   "b/" + toName,
		Context:  3,
	}
	return difflib.GetUnifiedDiffString(ud)
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func copyFile(src, dst string) error {
	raw, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return atomicWriteFile(dst, raw)
}

func atomicWriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".pagent-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		// On Windows os.Rename may fail if destination exists on older filesystems; fallback overwrite.
		if writeErr := os.WriteFile(path, data, 0o644); writeErr != nil {
			_ = os.Remove(tmpName)
			return writeErr
		}
		_ = os.Remove(tmpName)
	}
	return nil
}
