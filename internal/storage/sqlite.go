package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("record not found")

type Store struct {
	db *sql.DB
}

// Open initializes the SQLite database in WAL mode and runs idempotent schema migrations.
func Open(dbPath string) (*Store, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", dbPath, err)
	}
	// SQLite handles concurrent readers well in WAL mode, while serializing writers via 1 conn avoids SQLITE_BUSY.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	pragmas := []string{
		"PRAGMA journal_mode = WAL;",
		"PRAGMA foreign_keys = ON;",
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA synchronous = NORMAL;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("exec pragma %q: %w", p, err)
		}
	}

	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate schema: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS workspaces (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	root_path TEXT NOT NULL UNIQUE,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS sessions (
	id TEXT PRIMARY KEY,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	title TEXT NOT NULL,
	thinking_mode TEXT NOT NULL DEFAULT 'disabled',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS messages (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	run_id TEXT NOT NULL DEFAULT '',
	role TEXT NOT NULL,
	content TEXT NOT NULL DEFAULT '',
	reasoning_content TEXT NOT NULL DEFAULT '',
	tool_calls_json TEXT NOT NULL DEFAULT '',
	tool_call_id TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_messages_session_created ON messages(session_id, created_at);

CREATE TABLE IF NOT EXISTS runs (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	status TEXT NOT NULL,
	model TEXT NOT NULL,
	thinking_mode TEXT NOT NULL DEFAULT 'disabled',
	total_steps INTEGER NOT NULL DEFAULT 0,
	prompt_tokens INTEGER NOT NULL DEFAULT 0,
	cached_tokens INTEGER NOT NULL DEFAULT 0,
	completion_tokens INTEGER NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	error_message TEXT NOT NULL DEFAULT '',
	pending_question TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	finished_at DATETIME
);
CREATE INDEX IF NOT EXISTS idx_runs_session_created ON runs(session_id, created_at);

CREATE TABLE IF NOT EXISTS run_steps (
	id TEXT PRIMARY KEY,
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	step_index INTEGER NOT NULL,
	step_type TEXT NOT NULL,
	tool_name TEXT NOT NULL DEFAULT '',
	input_json TEXT NOT NULL DEFAULT '',
	output_text TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_run_steps_run_idx ON run_steps(run_id, step_index);

CREATE TABLE IF NOT EXISTS tx_changesets (
	id TEXT PRIMARY KEY,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
	status TEXT NOT NULL,
	summary TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	committed_at DATETIME,
	rolled_back_at DATETIME
);
CREATE INDEX IF NOT EXISTS idx_tx_changesets_ws ON tx_changesets(workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_tx_changesets_run ON tx_changesets(run_id);

CREATE TABLE IF NOT EXISTS tx_items (
	id TEXT PRIMARY KEY,
	changeset_id TEXT NOT NULL REFERENCES tx_changesets(id) ON DELETE CASCADE,
	op_type TEXT NOT NULL,
	source_path TEXT NOT NULL DEFAULT '',
	target_path TEXT NOT NULL DEFAULT '',
	base_sha256 TEXT NOT NULL DEFAULT '',
	staged_content TEXT NOT NULL DEFAULT '',
	unified_diff TEXT NOT NULL DEFAULT '',
	backlink_warnings_json TEXT NOT NULL DEFAULT '[]',
	snapshot_path TEXT NOT NULL DEFAULT '',
	approved INTEGER NOT NULL DEFAULT 1,
	apply_status TEXT NOT NULL DEFAULT 'pending'
);
CREATE INDEX IF NOT EXISTS idx_tx_items_cs ON tx_items(changeset_id);

CREATE TABLE IF NOT EXISTS md_documents (
	id TEXT PRIMARY KEY,
	workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
	rel_path TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	tags TEXT NOT NULL DEFAULT '',
	content_sha256 TEXT NOT NULL,
	mtime_unix INTEGER NOT NULL,
	frontmatter_json TEXT NOT NULL DEFAULT '{}',
	headings_json TEXT NOT NULL DEFAULT '[]',
	links_json TEXT NOT NULL DEFAULT '[]',
	indexed_at DATETIME NOT NULL,
	UNIQUE(workspace_id, rel_path)
);
CREATE INDEX IF NOT EXISTS idx_md_docs_ws ON md_documents(workspace_id);

CREATE VIRTUAL TABLE IF NOT EXISTS md_fts USING fts5(
	workspace_id UNINDEXED,
	rel_path,
	title,
	tags,
	body,
	tokenize = 'unicode61'
);
`
	_, err := s.db.Exec(schema)
	return err
}

// ---------- Workspaces ----------

func (s *Store) CreateWorkspace(ctx context.Context, ws Workspace) error {
	now := time.Now().UTC()
	if ws.CreatedAt.IsZero() {
		ws.CreatedAt = now
	}
	ws.UpdatedAt = now
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO workspaces (id, name, root_path, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		ws.ID, ws.Name, ws.RootPath, ws.CreatedAt, ws.UpdatedAt,
	)
	return err
}

func (s *Store) GetWorkspace(ctx context.Context, id string) (Workspace, error) {
	var ws Workspace
	err := s.db.QueryRowContext(ctx, `
		SELECT w.id, w.name, w.root_path,
			(SELECT COUNT(*) FROM md_documents d WHERE d.workspace_id = w.id) AS file_count,
			w.created_at, w.updated_at
		FROM workspaces w WHERE w.id = ?`, id,
	).Scan(&ws.ID, &ws.Name, &ws.RootPath, &ws.FileCount, &ws.CreatedAt, &ws.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Workspace{}, ErrNotFound
	}
	return ws, err
}

func (s *Store) ListWorkspaces(ctx context.Context) ([]Workspace, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT w.id, w.name, w.root_path,
			(SELECT COUNT(*) FROM md_documents d WHERE d.workspace_id = w.id) AS file_count,
			w.created_at, w.updated_at
		FROM workspaces w ORDER BY w.updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Workspace, 0)
	for rows.Next() {
		var ws Workspace
		if err := rows.Scan(&ws.ID, &ws.Name, &ws.RootPath, &ws.FileCount, &ws.CreatedAt, &ws.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, ws)
	}
	return out, rows.Err()
}

func (s *Store) DeleteWorkspace(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM md_fts WHERE workspace_id = ?`, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM workspaces WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// ---------- Sessions ----------

func (s *Store) CreateSession(ctx context.Context, sess Session) error {
	now := time.Now().UTC()
	if sess.CreatedAt.IsZero() {
		sess.CreatedAt = now
	}
	sess.UpdatedAt = now
	if sess.ThinkingMode == "" {
		sess.ThinkingMode = "disabled"
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (id, workspace_id, title, thinking_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		sess.ID, sess.WorkspaceID, sess.Title, sess.ThinkingMode, sess.CreatedAt, sess.UpdatedAt,
	)
	return err
}

func (s *Store) GetSession(ctx context.Context, id string) (Session, error) {
	var sess Session
	err := s.db.QueryRowContext(ctx,
		`SELECT id, workspace_id, title, thinking_mode, created_at, updated_at FROM sessions WHERE id = ?`, id,
	).Scan(&sess.ID, &sess.WorkspaceID, &sess.Title, &sess.ThinkingMode, &sess.CreatedAt, &sess.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	return sess, err
}

func (s *Store) ListSessions(ctx context.Context, workspaceID string) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_id, title, thinking_mode, created_at, updated_at
		 FROM sessions WHERE workspace_id = ? ORDER BY updated_at DESC`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Session, 0)
	for rows.Next() {
		var sess Session
		if err := rows.Scan(&sess.ID, &sess.WorkspaceID, &sess.Title, &sess.ThinkingMode, &sess.CreatedAt, &sess.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

func (s *Store) UpdateSessionTitle(ctx context.Context, id, title string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET title = ?, updated_at = ? WHERE id = ?`, title, time.Now().UTC(), id)
	return err
}

func (s *Store) UpdateSessionThinkingMode(ctx context.Context, id, mode string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sessions SET thinking_mode = ?, updated_at = ? WHERE id = ?`, mode, time.Now().UTC(), id)
	return err
}

// ---------- Messages ----------

func (s *Store) AppendMessage(ctx context.Context, msg Message) error {
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO messages (id, session_id, run_id, role, content, reasoning_content, tool_calls_json, tool_call_id, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		msg.ID, msg.SessionID, msg.RunID, msg.Role, msg.Content, msg.ReasoningContent, msg.ToolCallsJSON, msg.ToolCallID, msg.CreatedAt,
	)
	if err == nil {
		_, _ = s.db.ExecContext(ctx, `UPDATE sessions SET updated_at = ? WHERE id = ?`, msg.CreatedAt, msg.SessionID)
	}
	return err
}

func (s *Store) ListMessages(ctx context.Context, sessionID string) ([]Message, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, session_id, run_id, role, content, reasoning_content, tool_calls_json, tool_call_id, created_at
		 FROM messages WHERE session_id = ? ORDER BY created_at ASC, rowid ASC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Message, 0)
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.SessionID, &m.RunID, &m.Role, &m.Content, &m.ReasoningContent, &m.ToolCallsJSON, &m.ToolCallID, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ---------- Runs & RunSteps ----------

func (s *Store) CreateRun(ctx context.Context, run Run) error {
	if run.CreatedAt.IsZero() {
		run.CreatedAt = time.Now().UTC()
	}
	if run.ThinkingMode == "" {
		run.ThinkingMode = "disabled"
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO runs (id, session_id, status, model, thinking_mode, total_steps, prompt_tokens, cached_tokens, completion_tokens, duration_ms, error_message, pending_question, created_at, finished_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.ID, run.SessionID, run.Status, run.Model, run.ThinkingMode,
		run.TotalSteps, run.PromptTokens, run.CachedTokens, run.CompletionTokens,
		run.DurationMS, run.ErrorMessage, run.PendingQuestion, run.CreatedAt, run.FinishedAt,
	)
	return err
}

func (s *Store) GetRun(ctx context.Context, id string) (Run, error) {
	var r Run
	var finished sql.NullTime
	err := s.db.QueryRowContext(ctx,
		`SELECT id, session_id, status, model, thinking_mode, total_steps, prompt_tokens, cached_tokens, completion_tokens, duration_ms, error_message, pending_question, created_at, finished_at
		 FROM runs WHERE id = ?`, id,
	).Scan(
		&r.ID, &r.SessionID, &r.Status, &r.Model, &r.ThinkingMode,
		&r.TotalSteps, &r.PromptTokens, &r.CachedTokens, &r.CompletionTokens,
		&r.DurationMS, &r.ErrorMessage, &r.PendingQuestion, &r.CreatedAt, &finished,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	if finished.Valid {
		t := finished.Time
		r.FinishedAt = &t
	}
	return r, err
}

func (s *Store) ListRunsBySession(ctx context.Context, sessionID string) ([]Run, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, session_id, status, model, thinking_mode, total_steps, prompt_tokens, cached_tokens, completion_tokens, duration_ms, error_message, pending_question, created_at, finished_at
		 FROM runs WHERE session_id = ? ORDER BY created_at DESC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Run, 0)
	for rows.Next() {
		var r Run
		var finished sql.NullTime
		if err := rows.Scan(
			&r.ID, &r.SessionID, &r.Status, &r.Model, &r.ThinkingMode,
			&r.TotalSteps, &r.PromptTokens, &r.CachedTokens, &r.CompletionTokens,
			&r.DurationMS, &r.ErrorMessage, &r.PendingQuestion, &r.CreatedAt, &finished,
		); err != nil {
			return nil, err
		}
		if finished.Valid {
			t := finished.Time
			r.FinishedAt = &t
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) UpdateRun(ctx context.Context, run Run) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE runs SET status = ?, total_steps = ?, prompt_tokens = ?, cached_tokens = ?, completion_tokens = ?, duration_ms = ?, error_message = ?, pending_question = ?, finished_at = ?
		 WHERE id = ?`,
		run.Status, run.TotalSteps, run.PromptTokens, run.CachedTokens, run.CompletionTokens,
		run.DurationMS, run.ErrorMessage, run.PendingQuestion, run.FinishedAt, run.ID,
	)
	return err
}

func (s *Store) AppendRunStep(ctx context.Context, step RunStep) error {
	if step.CreatedAt.IsZero() {
		step.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO run_steps (id, run_id, step_index, step_type, tool_name, input_json, output_text, status, duration_ms, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		step.ID, step.RunID, step.StepIndex, step.StepType, step.ToolName,
		step.InputJSON, step.OutputText, step.Status, step.DurationMS, step.CreatedAt,
	)
	return err
}

func (s *Store) ListRunSteps(ctx context.Context, runID string) ([]RunStep, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, run_id, step_index, step_type, tool_name, input_json, output_text, status, duration_ms, created_at
		 FROM run_steps WHERE run_id = ? ORDER BY step_index ASC, rowid ASC`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]RunStep, 0)
	for rows.Next() {
		var st RunStep
		if err := rows.Scan(&st.ID, &st.RunID, &st.StepIndex, &st.StepType, &st.ToolName, &st.InputJSON, &st.OutputText, &st.Status, &st.DurationMS, &st.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// ---------- Transactions (ChangeSets & Items) ----------

func (s *Store) CreateChangeSet(ctx context.Context, cs TxChangeSet) error {
	if cs.CreatedAt.IsZero() {
		cs.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO tx_changesets (id, workspace_id, run_id, status, summary, created_at, committed_at, rolled_back_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		cs.ID, cs.WorkspaceID, cs.RunID, cs.Status, cs.Summary, cs.CreatedAt, cs.CommittedAt, cs.RolledBackAt,
	)
	return err
}

func (s *Store) GetChangeSet(ctx context.Context, id string) (TxChangeSet, error) {
	var cs TxChangeSet
	var committed, rolled sql.NullTime
	err := s.db.QueryRowContext(ctx,
		`SELECT id, workspace_id, run_id, status, summary, created_at, committed_at, rolled_back_at
		 FROM tx_changesets WHERE id = ?`, id,
	).Scan(&cs.ID, &cs.WorkspaceID, &cs.RunID, &cs.Status, &cs.Summary, &cs.CreatedAt, &committed, &rolled)
	if errors.Is(err, sql.ErrNoRows) {
		return TxChangeSet{}, ErrNotFound
	}
	if err != nil {
		return TxChangeSet{}, err
	}
	if committed.Valid {
		t := committed.Time
		cs.CommittedAt = &t
	}
	if rolled.Valid {
		t := rolled.Time
		cs.RolledBackAt = &t
	}
	items, err := s.ListTxItems(ctx, cs.ID)
	if err != nil {
		return TxChangeSet{}, err
	}
	cs.Items = items
	return cs, nil
}

func (s *Store) GetChangeSetByRun(ctx context.Context, runID string) (TxChangeSet, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM tx_changesets WHERE run_id = ? ORDER BY created_at DESC LIMIT 1`, runID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return TxChangeSet{}, ErrNotFound
	}
	if err != nil {
		return TxChangeSet{}, err
	}
	return s.GetChangeSet(ctx, id)
}

func (s *Store) ListChangeSetsByWorkspace(ctx context.Context, workspaceID string) ([]TxChangeSet, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_id, run_id, status, summary, created_at, committed_at, rolled_back_at
		 FROM tx_changesets WHERE workspace_id = ? ORDER BY created_at DESC`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]TxChangeSet, 0)
	for rows.Next() {
		var cs TxChangeSet
		var committed, rolled sql.NullTime
		if err := rows.Scan(&cs.ID, &cs.WorkspaceID, &cs.RunID, &cs.Status, &cs.Summary, &cs.CreatedAt, &committed, &rolled); err != nil {
			return nil, err
		}
		if committed.Valid {
			t := committed.Time
			cs.CommittedAt = &t
		}
		if rolled.Valid {
			t := rolled.Time
			cs.RolledBackAt = &t
		}
		out = append(out, cs)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		items, err := s.ListTxItems(ctx, out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Items = items
	}
	return out, nil
}

func (s *Store) UpdateChangeSetStatus(ctx context.Context, id string, status ChangeSetStatus, summary string) error {
	now := time.Now().UTC()
	switch status {
	case ChangeSetCommitted:
		_, err := s.db.ExecContext(ctx, `UPDATE tx_changesets SET status = ?, summary = COALESCE(NULLIF(?, ''), summary), committed_at = ? WHERE id = ?`, status, summary, now, id)
		return err
	case ChangeSetRolledBack:
		_, err := s.db.ExecContext(ctx, `UPDATE tx_changesets SET status = ?, summary = COALESCE(NULLIF(?, ''), summary), rolled_back_at = ? WHERE id = ?`, status, summary, now, id)
		return err
	default:
		_, err := s.db.ExecContext(ctx, `UPDATE tx_changesets SET status = ?, summary = COALESCE(NULLIF(?, ''), summary) WHERE id = ?`, status, summary, id)
		return err
	}
}

func (s *Store) AddTxItem(ctx context.Context, item TxItem) error {
	approvedInt := 0
	if item.Approved {
		approvedInt = 1
	}
	if item.ApplyStatus == "" {
		item.ApplyStatus = "pending"
	}
	if item.BacklinkWarningsJSON == "" {
		item.BacklinkWarningsJSON = "[]"
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO tx_items (id, changeset_id, op_type, source_path, target_path, base_sha256, staged_content, unified_diff, backlink_warnings_json, snapshot_path, approved, apply_status)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		item.ID, item.ChangeSetID, item.OpType, item.SourcePath, item.TargetPath, item.BaseSHA256,
		item.StagedContent, item.UnifiedDiff, item.BacklinkWarningsJSON, item.SnapshotPath, approvedInt, item.ApplyStatus,
	)
	return err
}

func (s *Store) ListTxItems(ctx context.Context, changeSetID string) ([]TxItem, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, changeset_id, op_type, source_path, target_path, base_sha256, staged_content, unified_diff, backlink_warnings_json, snapshot_path, approved, apply_status
		 FROM tx_items WHERE changeset_id = ? ORDER BY rowid ASC`, changeSetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]TxItem, 0)
	for rows.Next() {
		var it TxItem
		var approvedInt int
		if err := rows.Scan(
			&it.ID, &it.ChangeSetID, &it.OpType, &it.SourcePath, &it.TargetPath, &it.BaseSHA256,
			&it.StagedContent, &it.UnifiedDiff, &it.BacklinkWarningsJSON, &it.SnapshotPath, &approvedInt, &it.ApplyStatus,
		); err != nil {
			return nil, err
		}
		it.Approved = approvedInt != 0
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) UpdateTxItemApply(ctx context.Context, itemID string, approved bool, applyStatus, snapshotPath string) error {
	approvedInt := 0
	if approved {
		approvedInt = 1
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE tx_items SET approved = ?, apply_status = ?, snapshot_path = COALESCE(NULLIF(?, ''), snapshot_path) WHERE id = ?`,
		approvedInt, applyStatus, snapshotPath, itemID,
	)
	return err
}

// ---------- Markdown Documents & FTS5 ----------

func (s *Store) UpsertMdDocument(ctx context.Context, doc MdDocument) error {
	if doc.IndexedAt.IsZero() {
		doc.IndexedAt = time.Now().UTC()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO md_documents (id, workspace_id, rel_path, title, tags, content_sha256, mtime_unix, frontmatter_json, headings_json, links_json, indexed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(workspace_id, rel_path) DO UPDATE SET
			title = excluded.title,
			tags = excluded.tags,
			content_sha256 = excluded.content_sha256,
			mtime_unix = excluded.mtime_unix,
			frontmatter_json = excluded.frontmatter_json,
			headings_json = excluded.headings_json,
			links_json = excluded.links_json,
			indexed_at = excluded.indexed_at`,
		doc.ID, doc.WorkspaceID, doc.RelPath, doc.Title, doc.Tags, doc.ContentSHA256,
		doc.MTimeUnix, doc.FrontmatterJSON, doc.HeadingsJSON, doc.LinksJSON, doc.IndexedAt,
	)
	if err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM md_fts WHERE workspace_id = ? AND rel_path = ?`, doc.WorkspaceID, doc.RelPath); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO md_fts (workspace_id, rel_path, title, tags, body) VALUES (?, ?, ?, ?, ?)`,
		doc.WorkspaceID, doc.RelPath, doc.Title, doc.Tags, doc.Body,
	); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteMdDocument(ctx context.Context, workspaceID, relPath string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM md_documents WHERE workspace_id = ? AND rel_path = ?`, workspaceID, relPath); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM md_fts WHERE workspace_id = ? AND rel_path = ?`, workspaceID, relPath); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ListMdDocuments(ctx context.Context, workspaceID string) ([]MdDocument, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_id, rel_path, title, tags, content_sha256, mtime_unix, frontmatter_json, headings_json, links_json, indexed_at
		 FROM md_documents WHERE workspace_id = ? ORDER BY rel_path ASC`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]MdDocument, 0)
	for rows.Next() {
		var d MdDocument
		if err := rows.Scan(&d.ID, &d.WorkspaceID, &d.RelPath, &d.Title, &d.Tags, &d.ContentSHA256, &d.MTimeUnix, &d.FrontmatterJSON, &d.HeadingsJSON, &d.LinksJSON, &d.IndexedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SearchMdFTS queries the FTS5 index and falls back to LIKE substring matching for CJK / partial terms.
func (s *Store) SearchMdFTS(ctx context.Context, workspaceID, query string, limit int) ([]SearchHit, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return []SearchHit{}, nil
	}

	// Build a safe FTS5 query by quoting tokens so punctuation never causes syntax errors.
	ftsExpr := buildSafeFTSQuery(q)
	rows, err := s.db.QueryContext(ctx, `
		SELECT f.rel_path, f.title, f.tags,
			snippet(md_fts, 4, '[', ']', '...', 24) AS snip,
			COALESCE(d.headings_json, '[]'),
			COALESCE(d.frontmatter_json, '{}')
		FROM md_fts f
		LEFT JOIN md_documents d ON d.workspace_id = f.workspace_id AND d.rel_path = f.rel_path
		WHERE f.workspace_id = ? AND md_fts MATCH ?
		ORDER BY bm25(md_fts)
		LIMIT ?`, workspaceID, ftsExpr, limit)
	if err == nil {
		defer rows.Close()
		hits := make([]SearchHit, 0)
		for rows.Next() {
			var h SearchHit
			if scanErr := rows.Scan(&h.RelPath, &h.Title, &h.Tags, &h.Snippet, &h.HeadingsJSON, &h.FrontmatterJSON); scanErr != nil {
				return nil, scanErr
			}
			hits = append(hits, h)
		}
		if len(hits) > 0 {
			return hits, rows.Err()
		}
	}

	// Fallback substring match (especially helpful for Chinese multi-character phrases with unicode61 tokenizer).
	like := "%" + q + "%"
	rows2, err := s.db.QueryContext(ctx, `
		SELECT f.rel_path, f.title, f.tags, substr(f.body, 1, 200),
			COALESCE(d.headings_json, '[]'),
			COALESCE(d.frontmatter_json, '{}')
		FROM md_fts f
		LEFT JOIN md_documents d ON d.workspace_id = f.workspace_id AND d.rel_path = f.rel_path
		WHERE f.workspace_id = ? AND (f.rel_path LIKE ? OR f.title LIKE ? OR f.tags LIKE ? OR f.body LIKE ?)
		LIMIT ?`, workspaceID, like, like, like, like, limit)
	if err != nil {
		return nil, err
	}
	defer rows2.Close()

	hits := make([]SearchHit, 0)
	for rows2.Next() {
		var h SearchHit
		if err := rows2.Scan(&h.RelPath, &h.Title, &h.Tags, &h.Snippet, &h.HeadingsJSON, &h.FrontmatterJSON); err != nil {
			return nil, err
		}
		hits = append(hits, h)
	}
	return hits, rows2.Err()
}

func buildSafeFTSQuery(q string) string {
	fields := strings.Fields(q)
	if len(fields) == 0 {
		return `""`
	}
	parts := make([]string, 0, len(fields))
	for _, f := range fields {
		escaped := strings.ReplaceAll(f, `"`, `""`)
		parts = append(parts, `"`+escaped+`"`)
	}
	return strings.Join(parts, " OR ")
}

// QueryMdMeta performs deterministic structured filtering over indexed Markdown frontmatter and directory prefixes.
func (s *Store) QueryMdMeta(ctx context.Context, workspaceID, dirPrefix, tag, metaKey, metaVal string, limit int) ([]MetaQueryHit, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	docs, err := s.ListMdDocuments(ctx, workspaceID)
	if err != nil {
		return nil, err
	}

	dirNorm := strings.Trim(strings.ReplaceAll(strings.TrimSpace(dirPrefix), `\`, "/"), "/")
	tagNorm := strings.ToLower(strings.TrimSpace(tag))
	keyNorm := strings.ToLower(strings.TrimSpace(metaKey))
	valNorm := strings.ToLower(strings.TrimSpace(metaVal))

	out := make([]MetaQueryHit, 0)
	for _, d := range docs {
		if dirNorm != "" {
			if d.RelPath != dirNorm && !strings.HasPrefix(d.RelPath, dirNorm+"/") {
				continue
			}
		}

		var fm map[string]any
		if err := json.Unmarshal([]byte(d.FrontmatterJSON), &fm); err != nil || fm == nil {
			fm = map[string]any{}
		}
		var headings []string
		_ = json.Unmarshal([]byte(d.HeadingsJSON), &headings)
		if headings == nil {
			headings = []string{}
		}

		tagList := make([]string, 0)
		for _, t := range strings.Split(d.Tags, ",") {
			if tt := strings.TrimSpace(t); tt != "" {
				tagList = append(tagList, tt)
			}
		}

		if tagNorm != "" {
			matched := false
			for _, t := range tagList {
				if strings.ToLower(t) == tagNorm {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}

		if keyNorm != "" {
			matched := false
			for k, v := range fm {
				if strings.ToLower(k) == keyNorm {
					if valNorm == "" {
						matched = true
					} else {
						switch tv := v.(type) {
						case string:
							matched = strings.ToLower(strings.TrimSpace(tv)) == valNorm
						case []any:
							for _, item := range tv {
								if strings.ToLower(strings.TrimSpace(fmt.Sprint(item))) == valNorm {
									matched = true
									break
								}
							}
						default:
							matched = strings.ToLower(strings.TrimSpace(fmt.Sprint(v))) == valNorm
						}
					}
					break
				}
			}
			if !matched {
				continue
			}
		}

		out = append(out, MetaQueryHit{
			RelPath:     d.RelPath,
			Title:       d.Title,
			Tags:        tagList,
			Frontmatter: fm,
			Headings:    headings,
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}
