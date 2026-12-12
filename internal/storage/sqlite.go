package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
CREATE TABLE IF NOT EXISTS sessions (
	id TEXT PRIMARY KEY,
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

CREATE TABLE IF NOT EXISTS feishu_events (
	message_id TEXT PRIMARY KEY,
	chat_id TEXT NOT NULL DEFAULT '',
	sender_id TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS feishu_doc_tx (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL DEFAULT '',
	doc_token TEXT NOT NULL,
	action TEXT NOT NULL DEFAULT 'write',
	pre_revision_id INTEGER NOT NULL DEFAULT 0,
	backup_content TEXT NOT NULL DEFAULT '',
	summary TEXT NOT NULL DEFAULT '',
	rolled_back INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_feishu_doc_tx_session ON feishu_doc_tx(session_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_feishu_doc_tx_doc ON feishu_doc_tx(doc_token, created_at DESC);

CREATE TABLE IF NOT EXISTS feishu_chat_sessions (
	chat_id TEXT PRIMARY KEY,
	active_session_id TEXT NOT NULL,
	updated_at DATETIME NOT NULL
);
`
	_, err := s.db.Exec(schema)
	if err != nil {
		return err
	}
	return s.migrateLegacySessionsTable()
}

// migrateLegacySessionsTable drops the obsolete NOT NULL workspace_id column from pre-refactor pagent.db files.
func (s *Store) migrateLegacySessionsTable() error {
	rows, err := s.db.Query(`PRAGMA table_info(sessions)`)
	if err != nil {
		return err
	}
	hasWorkspaceID := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil && name == "workspace_id" {
			hasWorkspaceID = true
		}
	}
	_ = rows.Close()
	if !hasWorkspaceID {
		return nil
	}

	stmts := []string{
		`PRAGMA foreign_keys = OFF;`,
		`CREATE TABLE sessions_new (
			id TEXT PRIMARY KEY,
			title TEXT NOT NULL,
			thinking_mode TEXT NOT NULL DEFAULT 'disabled',
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		);`,
		`INSERT INTO sessions_new (id, title, thinking_mode, created_at, updated_at)
		 SELECT id, title, thinking_mode, created_at, updated_at FROM sessions;`,
		`DROP TABLE sessions;`,
		`ALTER TABLE sessions_new RENAME TO sessions;`,
		`PRAGMA foreign_keys = ON;`,
	}
	for _, st := range stmts {
		if _, err := s.db.Exec(st); err != nil {
			return fmt.Errorf("migrate legacy sessions table (%s): %w", st, err)
		}
	}
	return nil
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
		`INSERT INTO sessions (id, title, thinking_mode, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		sess.ID, sess.Title, sess.ThinkingMode, sess.CreatedAt, sess.UpdatedAt,
	)
	return err
}

func (s *Store) GetSession(ctx context.Context, id string) (Session, error) {
	var sess Session
	err := s.db.QueryRowContext(ctx,
		`SELECT id, title, thinking_mode, created_at, updated_at FROM sessions WHERE id = ?`, id,
	).Scan(&sess.ID, &sess.Title, &sess.ThinkingMode, &sess.CreatedAt, &sess.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	return sess, err
}

func (s *Store) ListSessions(ctx context.Context) ([]Session, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, title, thinking_mode, created_at, updated_at
		 FROM sessions ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Session, 0)
	for rows.Next() {
		var sess Session
		if err := rows.Scan(&sess.ID, &sess.Title, &sess.ThinkingMode, &sess.CreatedAt, &sess.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

func (s *Store) DeleteSession(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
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

// ---------- Feishu Event Dedup & Doc Tx Snapshots ----------

// TryClaimFeishuEvent atomically records message_id; returns true if this is the first time seeing it.
func (s *Store) TryClaimFeishuEvent(ctx context.Context, messageID, chatID, senderID string) (bool, error) {
	if messageID == "" {
		return true, nil
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT OR IGNORE INTO feishu_events (message_id, chat_id, sender_id, created_at) VALUES (?, ?, ?, ?)`,
		messageID, chatID, senderID, time.Now().UTC(),
	)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *Store) RecordFeishuDocTx(ctx context.Context, tx FeishuDocTx) error {
	if tx.CreatedAt.IsZero() {
		tx.CreatedAt = time.Now().UTC()
	}
	rb := 0
	if tx.RolledBack {
		rb = 1
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO feishu_doc_tx (id, session_id, doc_token, action, pre_revision_id, backup_content, summary, rolled_back, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		tx.ID, tx.SessionID, tx.DocToken, tx.Action, tx.PreRevisionID, tx.BackupContent, tx.Summary, rb, tx.CreatedAt,
	)
	return err
}

func (s *Store) GetFeishuDocTx(ctx context.Context, txID string) (FeishuDocTx, error) {
	var tx FeishuDocTx
	var rb int
	err := s.db.QueryRowContext(ctx,
		`SELECT id, session_id, doc_token, action, pre_revision_id, backup_content, summary, rolled_back, created_at
		 FROM feishu_doc_tx WHERE id = ?`, txID,
	).Scan(&tx.ID, &tx.SessionID, &tx.DocToken, &tx.Action, &tx.PreRevisionID, &tx.BackupContent, &tx.Summary, &rb, &tx.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return FeishuDocTx{}, ErrNotFound
	}
	tx.RolledBack = rb != 0
	return tx, err
}

// GetLatestFeishuDocTx finds the most recent non-rolled-back transaction matching optional sessionID and/or docToken.
func (s *Store) GetLatestFeishuDocTx(ctx context.Context, sessionID, docToken string) (FeishuDocTx, error) {
	query := `SELECT id, session_id, doc_token, action, pre_revision_id, backup_content, summary, rolled_back, created_at
	          FROM feishu_doc_tx WHERE rolled_back = 0`
	args := make([]any, 0, 2)
	if sessionID != "" {
		query += ` AND session_id = ?`
		args = append(args, sessionID)
	}
	if docToken != "" {
		query += ` AND doc_token = ?`
		args = append(args, docToken)
	}
	query += ` ORDER BY created_at DESC, rowid DESC LIMIT 1`

	var tx FeishuDocTx
	var rb int
	err := s.db.QueryRowContext(ctx, query, args...).Scan(
		&tx.ID, &tx.SessionID, &tx.DocToken, &tx.Action, &tx.PreRevisionID, &tx.BackupContent, &tx.Summary, &rb, &tx.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return FeishuDocTx{}, ErrNotFound
	}
	tx.RolledBack = rb != 0
	return tx, err
}

func (s *Store) MarkFeishuDocTxRolledBack(ctx context.Context, txID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE feishu_doc_tx SET rolled_back = 1 WHERE id = ?`, txID)
	return err
}

// ---------- Feishu Active Chat Session Pointer (for clean context reset) ----------

func (s *Store) GetActiveFeishuSession(ctx context.Context, chatID string) (string, error) {
	var sid string
	err := s.db.QueryRowContext(ctx,
		`SELECT active_session_id FROM feishu_chat_sessions WHERE chat_id = ?`, chatID,
	).Scan(&sid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return sid, err
}

func (s *Store) SetActiveFeishuSession(ctx context.Context, chatID, sessionID string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO feishu_chat_sessions (chat_id, active_session_id, updated_at)
		 VALUES (?, ?, ?)
		 ON CONFLICT(chat_id) DO UPDATE SET active_session_id = excluded.active_session_id, updated_at = excluded.updated_at`,
		chatID, sessionID, time.Now().UTC(),
	)
	return err
}

// RotateActiveFeishuSessionByCurrent switches any chat currently pointing at currentSessionID to newSessionID.
func (s *Store) RotateActiveFeishuSessionByCurrent(ctx context.Context, currentSessionID, newSessionID string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE feishu_chat_sessions SET active_session_id = ?, updated_at = ? WHERE active_session_id = ?`,
		newSessionID, time.Now().UTC(), currentSessionID,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}
