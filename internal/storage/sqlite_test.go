package storage

import (
	"context"
	"path/filepath"
	"testing"
)

func TestStore_SessionMessageRunLifecycle(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	sess := Session{ID: "sess-1", Title: "周四招募文生成", ThinkingMode: "disabled"}
	if err := st.CreateSession(ctx, sess); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	gotSess, err := st.GetSession(ctx, "sess-1")
	if err != nil || gotSess.Title != sess.Title {
		t.Fatalf("GetSession: got=%+v err=%v", gotSess, err)
	}

	run := Run{ID: "run-1", SessionID: "sess-1", Status: RunStatusRunning, Model: "deepseek-flash"}
	if err := st.CreateRun(ctx, run); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	if err := st.AppendMessage(ctx, Message{
		ID:        "msg-1",
		SessionID: "sess-1",
		RunID:     "run-1",
		Role:      "user",
		Content:   "帮我生成三版招募文",
	}); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}

	if err := st.AppendRunStep(ctx, RunStep{
		ID:         "step-1",
		RunID:      "run-1",
		StepIndex:  1,
		StepType:   "llm_call",
		Status:     "ok",
		OutputText: "done",
	}); err != nil {
		t.Fatalf("AppendRunStep: %v", err)
	}

	msgs, err := st.ListMessages(ctx, "sess-1")
	if err != nil || len(msgs) != 1 {
		t.Fatalf("ListMessages: len=%d err=%v", len(msgs), err)
	}
	steps, err := st.ListRunSteps(ctx, "run-1")
	if err != nil || len(steps) != 1 {
		t.Fatalf("ListRunSteps: len=%d err=%v", len(steps), err)
	}

	if err := st.DeleteSession(ctx, "sess-1"); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, err := st.GetSession(ctx, "sess-1"); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}
