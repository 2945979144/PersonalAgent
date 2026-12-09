package indexer

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/2945979144/PersonalAgent/internal/storage"
)

func TestParseMarkdown_FrontmatterHeadingsAndLinks(t *testing.T) {
	content := `---
title: Go Channel Deep Dive
tags:
  - golang
  - concurrency
---

# Ignored Because Frontmatter Wins

## Buffered Channels

See [GC Notes](../gc.md#overview) and [[scheduler|Go Scheduler]].

` + "```go\n# not a heading\n```" + `

### Select Statement
`
	parsed := ParseMarkdown("tech/go/channel.md", content)
	if parsed.Title != "Go Channel Deep Dive" {
		t.Fatalf("unexpected title: %q", parsed.Title)
	}
	if len(parsed.Tags) != 2 || parsed.Tags[0] != "golang" {
		t.Fatalf("unexpected tags: %+v", parsed.Tags)
	}
	if len(parsed.Headings) != 3 {
		t.Fatalf("expected 3 headings (ignoring code block), got %+v", parsed.Headings)
	}
	if len(parsed.Links) != 2 {
		t.Fatalf("expected 2 internal links, got %+v", parsed.Links)
	}
}

func TestIndexer_SyncSearchAndBacklinks(t *testing.T) {
	wsDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(wsDir, "tech"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "tech", "chan.md"), []byte("---\ntags: [go]\n---\n# Channel\nGo channels sync goroutines."), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "index.md"), []byte("# Home\nRead [Channel](tech/chan.md) and [[chan]]."), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := storage.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	ctx := context.Background()
	if err := st.CreateWorkspace(ctx, storage.Workspace{ID: "ws-1", Name: "Notes", RootPath: wsDir}); err != nil {
		t.Fatal(err)
	}

	idx := New(st)
	stats, err := idx.SyncWorkspace(ctx, "ws-1", wsDir)
	if err != nil {
		t.Fatalf("SyncWorkspace failed: %v", err)
	}
	if stats.TotalFiles != 2 || stats.IndexedFiles != 2 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	// Second sync should skip unchanged files
	stats2, err := idx.SyncWorkspace(ctx, "ws-1", wsDir)
	if err != nil {
		t.Fatal(err)
	}
	if stats2.SkippedFiles != 2 || stats2.IndexedFiles != 0 {
		t.Fatalf("expected incremental skip, got %+v", stats2)
	}

	// Backlinks check
	refs, err := idx.FindBacklinks(ctx, "ws-1", "tech/chan.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 1 || refs[0] != "index.md" {
		t.Fatalf("expected index.md backlink, got %+v", refs)
	}
}
