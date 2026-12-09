package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/2945979144/PersonalAgent/internal/config"
	"github.com/2945979144/PersonalAgent/internal/indexer"
	"github.com/2945979144/PersonalAgent/internal/sandbox"
	"github.com/2945979144/PersonalAgent/internal/storage"
	"github.com/2945979144/PersonalAgent/internal/tx"
)

// RegisterBuiltins registers the 9 atomic workspace tools defined in docs/architecture.md.
// skillProvider supplies live enabled skills from Local AppConfig (optional in tests).
func RegisterBuiltins(reg *Registry, store *storage.Store, idx *indexer.Indexer, txEngine *tx.Engine, skillProvider func() []config.Skill) {
	reg.Register(&fsListTool{})
	reg.Register(&mdSearchTool{store: store, indexer: idx})
	reg.Register(&mdQueryMetaTool{store: store, indexer: idx})
	reg.Register(&mdReadTool{})
	reg.Register(&loadSkillTool{skillProvider: skillProvider})
	reg.Register(&askUserTool{})
	reg.Register(&mdStagePatchTool{txEngine: txEngine})
	reg.Register(&fsStageCreateTool{txEngine: txEngine})
	reg.Register(&fsStageMoveOrDeleteTool{txEngine: txEngine})
}

// ---------- 1. fs_list ----------

type fsListTool struct{}

func (t *fsListTool) Name() string      { return "fs_list" }
func (t *fsListTool) Risk() RiskLevel   { return RiskReadOnly }
func (t *fsListTool) Description() string {
	return "List directories and Markdown files inside the authorized workspace. Use dir_path='' for workspace root."
}
func (t *fsListTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"dir_path": {"type": "string", "description": "Workspace-relative directory path, or empty string for root."},
			"max_depth": {"type": "integer", "description": "Maximum recursion depth (1 to 5, default 3)."}
		},
		"required": ["dir_path", "max_depth"],
		"additionalProperties": false
	}`)
}

func (t *fsListTool) Execute(_ context.Context, execCtx ExecContext, rawArgs string) (ExecResult, error) {
	var args struct {
		DirPath  string `json:"dir_path"`
		MaxDepth int    `json:"max_depth"`
	}
	if err := DecodeStrictJSON(t.Name(), rawArgs, &args); err != nil {
		return ExecResult{}, err
	}
	if args.MaxDepth <= 0 {
		args.MaxDepth = 3
	}
	if args.MaxDepth > 5 {
		args.MaxDepth = 5
	}

	jail, err := sandbox.NewPathJail(execCtx.WorkspaceRoot)
	if err != nil {
		return ExecResult{}, err
	}
	rp, err := jail.Resolve(args.DirPath)
	if err != nil {
		return ExecResult{}, &ValidationError{ToolName: t.Name(), Message: err.Error()}
	}
	info, err := os.Stat(rp.AbsPath)
	if err != nil || !info.IsDir() {
		return ExecResult{}, &ValidationError{ToolName: t.Name(), Message: fmt.Sprintf("directory does not exist: %q", args.DirPath)}
	}

	type entry struct {
		Path  string `json:"path"`
		IsDir bool   `json:"is_dir"`
		Size  int64  `json:"size,omitempty"`
	}
	entries := make([]entry, 0)
	const maxEntries = 200
	truncated := false

	_ = filepath.WalkDir(rp.AbsPath, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if p == rp.AbsPath {
			return nil
		}
		name := d.Name()
		if strings.HasPrefix(name, ".") || name == "node_modules" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		relToStart, _ := filepath.Rel(rp.AbsPath, p)
		depth := strings.Count(filepath.ToSlash(relToStart), "/") + 1
		if depth > args.MaxDepth {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if len(entries) >= maxEntries {
			truncated = true
			return fs.SkipAll
		}
		relToRoot, _ := filepath.Rel(jail.Root(), p)
		var size int64
		if !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				size = fi.Size()
			}
		}
		entries = append(entries, entry{
			Path:  filepath.ToSlash(relToRoot),
			IsDir: d.IsDir(),
			Size:  size,
		})
		return nil
	})

	payload := map[string]any{
		"dir":       rp.RelPath,
		"count":     len(entries),
		"truncated": truncated,
		"entries":   entries,
	}
	out, _ := json.MarshalIndent(payload, "", "  ")
	return ExecResult{Output: string(out)}, nil
}

// ---------- 2. md_search ----------

type mdSearchTool struct {
	store   *storage.Store
	indexer *indexer.Indexer
}

func (t *mdSearchTool) Name() string    { return "md_search" }
func (t *mdSearchTool) Risk() RiskLevel { return RiskReadOnly }
func (t *mdSearchTool) Description() string {
	return "Full-text search across workspace Markdown titles, tags, and body using SQLite FTS5. Prefer this before reading files one by one."
}
func (t *mdSearchTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {"type": "string", "description": "Search keywords, tag name, or topic phrase."},
			"limit": {"type": "integer", "description": "Maximum number of hits to return (1 to 20, default 10)."}
		},
		"required": ["query", "limit"],
		"additionalProperties": false
	}`)
}

func (t *mdSearchTool) Execute(ctx context.Context, execCtx ExecContext, rawArgs string) (ExecResult, error) {
	var args struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := DecodeStrictJSON(t.Name(), rawArgs, &args); err != nil {
		return ExecResult{}, err
	}
	if strings.TrimSpace(args.Query) == "" {
		return ExecResult{}, &ValidationError{ToolName: t.Name(), Message: "query must not be empty"}
	}
	if args.Limit <= 0 {
		args.Limit = 10
	}
	if args.Limit > 20 {
		args.Limit = 20
	}

	if t.indexer != nil {
		_, _ = t.indexer.SyncWorkspace(ctx, execCtx.WorkspaceID, execCtx.WorkspaceRoot)
	}
	hits, err := t.store.SearchMdFTS(ctx, execCtx.WorkspaceID, args.Query, args.Limit)
	if err != nil {
		return ExecResult{}, err
	}
	payload := map[string]any{
		"query": args.Query,
		"count": len(hits),
		"hits":  hits,
	}
	out, _ := json.MarshalIndent(payload, "", "  ")
	return ExecResult{Output: string(out)}, nil
}

// ---------- 3. md_query_meta ----------

type mdQueryMetaTool struct {
	store   *storage.Store
	indexer *indexer.Indexer
}

func (t *mdQueryMetaTool) Name() string    { return "md_query_meta" }
func (t *mdQueryMetaTool) Risk() RiskLevel { return RiskReadOnly }
func (t *mdQueryMetaTool) Description() string {
	return "Deterministically filter workspace Markdown documents by directory prefix, tag, or any YAML frontmatter key/value (e.g., mastery='weak', category='go', status='draft'). Pass empty string for unused filters."
}
func (t *mdQueryMetaTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"dir_prefix": {"type": "string", "description": "Optional workspace-relative directory prefix (e.g., 'bank/go'), or empty string."},
			"tag": {"type": "string", "description": "Optional exact tag to match (case-insensitive), or empty string."},
			"meta_key": {"type": "string", "description": "Optional YAML frontmatter key (e.g., 'mastery', 'category', 'difficulty', 'status'), or empty string."},
			"meta_value": {"type": "string", "description": "Optional expected value for meta_key (e.g., 'weak', 'go'), or empty string to match any value."},
			"limit": {"type": "integer", "description": "Maximum number of matched documents (1 to 100, default 30)."}
		},
		"required": ["dir_prefix", "tag", "meta_key", "meta_value", "limit"],
		"additionalProperties": false
	}`)
}

func (t *mdQueryMetaTool) Execute(ctx context.Context, execCtx ExecContext, rawArgs string) (ExecResult, error) {
	var args struct {
		DirPrefix string `json:"dir_prefix"`
		Tag       string `json:"tag"`
		MetaKey   string `json:"meta_key"`
		MetaValue string `json:"meta_value"`
		Limit     int    `json:"limit"`
	}
	if err := DecodeStrictJSON(t.Name(), rawArgs, &args); err != nil {
		return ExecResult{}, err
	}
	if t.indexer != nil {
		_, _ = t.indexer.SyncWorkspace(ctx, execCtx.WorkspaceID, execCtx.WorkspaceRoot)
	}
	hits, err := t.store.QueryMdMeta(ctx, execCtx.WorkspaceID, args.DirPrefix, args.Tag, args.MetaKey, args.MetaValue, args.Limit)
	if err != nil {
		return ExecResult{}, err
	}
	payload := map[string]any{
		"count": len(hits),
		"hits":  hits,
	}
	out, _ := json.MarshalIndent(payload, "", "  ")
	return ExecResult{Output: string(out)}, nil
}

// ---------- 4. load_skill (Progressive Disclosure) ----------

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

// ---------- 3. md_read ----------

type mdReadTool struct{}

func (t *mdReadTool) Name() string    { return "md_read" }
func (t *mdReadTool) Risk() RiskLevel { return RiskReadOnly }
func (t *mdReadTool) Description() string {
	return "Read a Markdown file in full, outline-only (frontmatter + headings), or specific line range (1-based inclusive)."
}
func (t *mdReadTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"path": {"type": "string", "description": "Workspace-relative path to the Markdown file."},
			"mode": {"type": "string", "enum": ["full", "outline", "range"], "description": "Reading mode: full, outline, or range."},
			"start_line": {"type": "integer", "description": "1-based start line when mode='range' (use 0 otherwise)."},
			"end_line": {"type": "integer", "description": "1-based end line when mode='range' (use 0 otherwise)."}
		},
		"required": ["path", "mode", "start_line", "end_line"],
		"additionalProperties": false
	}`)
}

func (t *mdReadTool) Execute(_ context.Context, execCtx ExecContext, rawArgs string) (ExecResult, error) {
	var args struct {
		Path      string `json:"path"`
		Mode      string `json:"mode"`
		StartLine int    `json:"start_line"`
		EndLine   int    `json:"end_line"`
	}
	if err := DecodeStrictJSON(t.Name(), rawArgs, &args); err != nil {
		return ExecResult{}, err
	}
	jail, err := sandbox.NewPathJail(execCtx.WorkspaceRoot)
	if err != nil {
		return ExecResult{}, err
	}
	rp, err := jail.ResolveMarkdown(args.Path)
	if err != nil {
		return ExecResult{}, &ValidationError{ToolName: t.Name(), Message: err.Error()}
	}
	raw, err := os.ReadFile(rp.AbsPath)
	if err != nil {
		return ExecResult{}, &ValidationError{ToolName: t.Name(), Message: fmt.Sprintf("cannot read file %q: %v", rp.RelPath, err)}
	}
	content := strings.ReplaceAll(string(raw), "\r\n", "\n")

	if args.Mode == "outline" {
		parsed := indexer.ParseMarkdown(rp.RelPath, content)
		payload := map[string]any{
			"path":        rp.RelPath,
			"title":       parsed.Title,
			"tags":        parsed.Tags,
			"frontmatter": parsed.Frontmatter,
			"headings":    parsed.Headings,
			"links":       parsed.Links,
			"total_lines": len(strings.Split(content, "\n")),
		}
		out, _ := json.MarshalIndent(payload, "", "  ")
		return ExecResult{Output: string(out)}, nil
	}

	lines := strings.Split(content, "\n")
	start := 1
	end := len(lines)
	if args.Mode == "range" {
		if args.StartLine > 0 {
			start = args.StartLine
		}
		if args.EndLine > 0 && args.EndLine < end {
			end = args.EndLine
		}
		if start > end || start > len(lines) {
			return ExecResult{}, &ValidationError{
				ToolName: t.Name(),
				Message:  fmt.Sprintf("invalid line range %d-%d for file with %d lines", start, end, len(lines)),
			}
		}
	}

	selected := strings.Join(lines[start-1:end], "\n")
	const maxChars = 12000
	truncated := false
	if len(selected) > maxChars {
		selected = selected[:maxChars] + "\n... [TRUNCATED: use mode='range' to read remaining lines]"
		truncated = true
	}

	payload := map[string]any{
		"path":        rp.RelPath,
		"total_lines": len(lines),
		"start_line":  start,
		"end_line":    end,
		"truncated":   truncated,
		"content":     selected,
	}
	out, _ := json.MarshalIndent(payload, "", "  ")
	return ExecResult{Output: string(out)}, nil
}

// ---------- 4. ask_user ----------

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

// ---------- 5. md_stage_patch ----------

type mdStagePatchTool struct {
	txEngine *tx.Engine
}

func (t *mdStagePatchTool) Name() string    { return "md_stage_patch" }
func (t *mdStagePatchTool) Risk() RiskLevel { return RiskMutating }
func (t *mdStagePatchTool) Description() string {
	return "Stage a surgical text replacement (old_text -> new_text) on an existing Markdown file. Does NOT modify disk until user approves."
}
func (t *mdStagePatchTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"path": {"type": "string", "description": "Workspace-relative path to the existing Markdown file."},
			"old_text": {"type": "string", "description": "Exact existing text snippet to replace (must match uniquely)."},
			"new_text": {"type": "string", "description": "Replacement text."},
			"reason": {"type": "string", "description": "Brief explanation of why this edit is proposed."}
		},
		"required": ["path", "old_text", "new_text", "reason"],
		"additionalProperties": false
	}`)
}

func (t *mdStagePatchTool) Execute(ctx context.Context, execCtx ExecContext, rawArgs string) (ExecResult, error) {
	var args struct {
		Path    string `json:"path"`
		OldText string `json:"old_text"`
		NewText string `json:"new_text"`
		Reason  string `json:"reason"`
	}
	if err := DecodeStrictJSON(t.Name(), rawArgs, &args); err != nil {
		return ExecResult{}, err
	}
	cs, err := t.txEngine.GetOrCreatePendingChangeSet(ctx, execCtx.WorkspaceID, execCtx.RunID)
	if err != nil {
		return ExecResult{}, err
	}
	item, err := t.txEngine.StagePatch(ctx, execCtx.WorkspaceRoot, cs.ID, args.Path, args.OldText, args.NewText)
	if err != nil {
		if errors.Is(err, tx.ErrMatchNotFound) || errors.Is(err, tx.ErrAmbiguousMatch) ||
			errors.Is(err, sandbox.ErrPathEscape) || errors.Is(err, sandbox.ErrForbiddenPath) || errors.Is(err, sandbox.ErrInvalidPath) {
			return ExecResult{}, &ValidationError{
				ToolName: t.Name(),
				Message:  err.Error() + " — call md_read first to inspect exact content.",
			}
		}
		return ExecResult{}, &ValidationError{ToolName: t.Name(), Message: err.Error()}
	}
	payload := map[string]any{
		"status":       "staged_for_approval",
		"changeset_id": cs.ID,
		"item_id":      item.ID,
		"path":         item.TargetPath,
		"reason":       args.Reason,
		"unified_diff": item.UnifiedDiff,
	}
	out, _ := json.MarshalIndent(payload, "", "  ")
	return ExecResult{
		Output:       string(out),
		ChangeSetID:  cs.ID,
		StagedItemID: item.ID,
	}, nil
}

// ---------- 6. fs_stage_create ----------

type fsStageCreateTool struct {
	txEngine *tx.Engine
}

func (t *fsStageCreateTool) Name() string    { return "fs_stage_create" }
func (t *fsStageCreateTool) Risk() RiskLevel { return RiskMutating }
func (t *fsStageCreateTool) Description() string {
	return "Stage creating a new Markdown file (e.g., index note or summary report). Does NOT modify disk until user approves."
}
func (t *fsStageCreateTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"path": {"type": "string", "description": "Workspace-relative path for the new Markdown file."},
			"content": {"type": "string", "description": "Full Markdown content of the new file."},
			"reason": {"type": "string", "description": "Brief explanation of why this file is created."}
		},
		"required": ["path", "content", "reason"],
		"additionalProperties": false
	}`)
}

func (t *fsStageCreateTool) Execute(ctx context.Context, execCtx ExecContext, rawArgs string) (ExecResult, error) {
	var args struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		Reason  string `json:"reason"`
	}
	if err := DecodeStrictJSON(t.Name(), rawArgs, &args); err != nil {
		return ExecResult{}, err
	}
	cs, err := t.txEngine.GetOrCreatePendingChangeSet(ctx, execCtx.WorkspaceID, execCtx.RunID)
	if err != nil {
		return ExecResult{}, err
	}
	item, err := t.txEngine.StageCreate(ctx, execCtx.WorkspaceRoot, cs.ID, args.Path, args.Content)
	if err != nil {
		return ExecResult{}, &ValidationError{ToolName: t.Name(), Message: err.Error()}
	}
	payload := map[string]any{
		"status":       "staged_for_approval",
		"changeset_id": cs.ID,
		"item_id":      item.ID,
		"path":         item.TargetPath,
		"reason":       args.Reason,
	}
	out, _ := json.MarshalIndent(payload, "", "  ")
	return ExecResult{
		Output:       string(out),
		ChangeSetID:  cs.ID,
		StagedItemID: item.ID,
	}, nil
}

// ---------- 7. fs_stage_move_or_delete ----------

type fsStageMoveOrDeleteTool struct {
	txEngine *tx.Engine
}

func (t *fsStageMoveOrDeleteTool) Name() string    { return "fs_stage_move_or_delete" }
func (t *fsStageMoveOrDeleteTool) Risk() RiskLevel { return RiskMutating }
func (t *fsStageMoveOrDeleteTool) Description() string {
	return "Stage renaming/moving a Markdown file (provide target_path) or deleting it (set target_path=''). Automatically detects backlinks. Does NOT touch disk until user approves."
}
func (t *fsStageMoveOrDeleteTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"source_path": {"type": "string", "description": "Existing workspace-relative Markdown path."},
			"target_path": {"type": "string", "description": "New destination path for move/rename, or empty string to delete."},
			"reason": {"type": "string", "description": "Brief explanation of why this file should be moved or deleted."}
		},
		"required": ["source_path", "target_path", "reason"],
		"additionalProperties": false
	}`)
}

func (t *fsStageMoveOrDeleteTool) Execute(ctx context.Context, execCtx ExecContext, rawArgs string) (ExecResult, error) {
	var args struct {
		SourcePath string `json:"source_path"`
		TargetPath string `json:"target_path"`
		Reason     string `json:"reason"`
	}
	if err := DecodeStrictJSON(t.Name(), rawArgs, &args); err != nil {
		return ExecResult{}, err
	}
	cs, err := t.txEngine.GetOrCreatePendingChangeSet(ctx, execCtx.WorkspaceID, execCtx.RunID)
	if err != nil {
		return ExecResult{}, err
	}
	item, backlinks, err := t.txEngine.StageMoveOrDelete(ctx, execCtx.WorkspaceID, execCtx.WorkspaceRoot, cs.ID, args.SourcePath, args.TargetPath)
	if err != nil {
		return ExecResult{}, &ValidationError{ToolName: t.Name(), Message: err.Error()}
	}
	payload := map[string]any{
		"status":            "staged_for_approval",
		"changeset_id":      cs.ID,
		"item_id":           item.ID,
		"op_type":           item.OpType,
		"source_path":       item.SourcePath,
		"target_path":       item.TargetPath,
		"backlink_warnings": backlinks,
		"reason":            args.Reason,
	}
	out, _ := json.MarshalIndent(payload, "", "  ")
	return ExecResult{
		Output:       string(out),
		ChangeSetID:  cs.ID,
		StagedItemID: item.ID,
	}, nil
}
