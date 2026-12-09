package storage

import (
	"context"
	"path/filepath"
	"testing"
)

func TestStore_EndToEndCRUDAndFTS(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	ws := Workspace{ID: "ws-1", Name: "MyNotes", RootPath: "/tmp/notes"}
	if err := st.CreateWorkspace(ctx, ws); err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}

	sess := Session{ID: "sess-1", WorkspaceID: "ws-1", Title: "Test Chat", ThinkingMode: "disabled"}
	if err := st.CreateSession(ctx, sess); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	if err := st.AppendMessage(ctx, Message{
		ID:               "msg-1",
		SessionID:        "sess-1",
		Role:             "assistant",
		Content:          "done",
		ReasoningContent: "thought chain",
	}); err != nil {
		t.Fatalf("AppendMessage: %v", err)
	}

	msgs, err := st.ListMessages(ctx, "sess-1")
	if err != nil || len(msgs) != 1 || msgs[0].ReasoningContent != "thought chain" {
		t.Fatalf("ListMessages unexpected: %+v, err=%v", msgs, err)
	}

	if err := st.UpsertMdDocument(ctx, MdDocument{
		ID:              "doc-1",
		WorkspaceID:     "ws-1",
		RelPath:         "tech/concurrency.md",
		Title:           "Go Concurrency Patterns",
		Tags:            "golang,concurrency",
		Body:            "Goroutines and channels are core primitives in Go. 并发编程模型解析。",
		ContentSHA256:   "abc123",
		MTimeUnix:       1000,
		FrontmatterJSON: `{"tags":["golang"]}`,
		HeadingsJSON:    `["# Go Concurrency Patterns"]`,
		LinksJSON:       `[]`,
	}); err != nil {
		t.Fatalf("UpsertMdDocument: %v", err)
	}

	hits, err := st.SearchMdFTS(ctx, "ws-1", "Goroutines", 5)
	if err != nil || len(hits) != 1 || hits[0].RelPath != "tech/concurrency.md" {
		t.Fatalf("SearchMdFTS English failed: hits=%+v err=%v", hits, err)
	}

	hitsCN, err := st.SearchMdFTS(ctx, "ws-1", "并发编程", 5)
	if err != nil || len(hitsCN) != 1 || hitsCN[0].RelPath != "tech/concurrency.md" {
		t.Fatalf("SearchMdFTS Chinese fallback failed: hits=%+v err=%v", hitsCN, err)
	}
}
