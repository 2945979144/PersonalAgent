package tool

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/2945979144/PersonalAgent/internal/feishu"
	"github.com/2945979144/PersonalAgent/internal/llm"
	"github.com/2945979144/PersonalAgent/internal/storage"
)

type mockDocExecutor struct {
	doc         feishu.FetchDocResult
	lastUpdate  feishu.UpdateDocRequest
	updateCount int
}

func (m *mockDocExecutor) FetchDoc(_ context.Context, _ string) (feishu.FetchDocResult, error) {
	return m.doc, nil
}

func (m *mockDocExecutor) UpdateDoc(_ context.Context, req feishu.UpdateDocRequest) (feishu.UpdateDocResult, error) {
	m.lastUpdate = req
	m.updateCount++
	m.doc.RevisionID++
	if req.Command == "overwrite" {
		m.doc.Markdown = req.Content
	} else if req.Command == "append" {
		m.doc.Markdown += "\n" + req.Content
	}
	return feishu.UpdateDocResult{
		DocumentID: m.doc.DocumentID,
		RevisionID: m.doc.RevisionID,
		URL:        m.doc.URL,
	}, nil
}

func (m *mockDocExecutor) CreateDoc(_ context.Context, _, _ string, _ bool) (feishu.CreateDocResult, error) {
	return feishu.CreateDocResult{DocumentID: "new_doc", RevisionID: 1, URL: "https://example.feishu.cn/docx/new_doc"}, nil
}

func (m *mockDocExecutor) SendWebhook(_ context.Context, _, _, _ string, _ []feishu.Mention) error {
	return nil
}

type mockSingleCallProvider struct {
	calls          int
	lastRespFormat string
	replyJSON      string
}

func (p *mockSingleCallProvider) Chat(_ context.Context, req llm.ChatRequest) (llm.ChatResponse, error) {
	p.calls++
	p.lastRespFormat = req.ResponseFormat
	return llm.ChatResponse{
		Message: llm.Message{Role: "assistant", Content: p.replyJSON},
		Usage:   llm.Usage{PromptTokens: 200, CompletionTokens: 350, TotalTokens: 550},
	}, nil
}

func TestOpsDraftThreeVersionsSingleCallAndBlankGuardrail(t *testing.T) {
	// Simulate LLM accidentally guessing a venue & price even though fact_spec has them as null.
	mockLLM := &mockSingleCallProvider{
		replyJSON: `{
			"fact_spec": {
				"title": "用AI搭自己的短视频工作台",
				"date": "12月18日 周四",
				"time_range": null,
				"location": null,
				"quota": null,
				"price": null,
				"contact": null,
				"guest_name": "墨屿",
				"guest_bio": ["5年IP操盘经验"],
				"highlights": ["现场拆解AI改稿"]
			},
			"v1_official": "主题：用AI搭自己的短视频工作台\n⏰ 时间：14:00-17:00\n📍 地点：延中大楼3楼\n💰 费用：99元\n主理人：墨屿",
			"v2_casual": "周四来聊AI拍视频！\n📍 地点：延中大楼\n▪ 现场拆解AI改稿",
			"v3_urgent": "🚨 今天｜AI短视频工作台\n📍 地点：延中大楼\n✅ 现场拆解AI改稿"
		}`,
	}

	reg := NewRegistry()
	RegisterFeishuTools(reg, FeishuToolDeps{
		GetProvider: func() llm.Provider { return mockLLM },
	})

	tl, ok := reg.Get("ops_draft_three_versions")
	if !ok {
		t.Fatal("ops_draft_three_versions not registered")
	}

	res, err := tl.Execute(context.Background(), ExecContext{SessionID: "s1"}, `{"raw_material":"12月18日周四 墨屿 AI短视频工作台"}`)
	if err != nil {
		t.Fatalf("execute failed: %v", err)
	}

	if mockLLM.calls != 1 {
		t.Fatalf("expected exactly 1 LLM call, got %d", mockLLM.calls)
	}
	if mockLLM.lastRespFormat != "json_object" {
		t.Fatalf("expected response_format=json_object, got %q", mockLLM.lastRespFormat)
	}
	if strings.Contains(res.Output, "延中大楼") || strings.Contains(res.Output, "99元") || strings.Contains(res.Output, "14:00-17:00") {
		t.Fatalf("blank guardrail failed to scrub guessed objective fields:\n%s", res.Output)
	}
	if !strings.Contains(res.Output, "墨屿") {
		t.Fatalf("expected valid guest name preserved:\n%s", res.Output)
	}
}

func TestFeishuWriteOptimisticLockAndRollback(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	// Verify event dedup
	first, err := store.TryClaimFeishuEvent(context.Background(), "om_123", "oc_1", "ou_1")
	if err != nil || !first {
		t.Fatalf("first event claim should succeed, got first=%v err=%v", first, err)
	}
	second, err := store.TryClaimFeishuEvent(context.Background(), "om_123", "oc_1", "ou_1")
	if err != nil || second {
		t.Fatalf("duplicate event claim should return false, got second=%v err=%v", second, err)
	}

	execMock := &mockDocExecutor{
		doc: feishu.FetchDocResult{
			DocumentID: "doc_abc",
			Title:      "12月第三周活动",
			RevisionID: 5,
			Markdown:   "## 活动排期\n原有内容 https://example.com/signup",
			URL:        "https://example.feishu.cn/docx/doc_abc",
		},
	}

	reg := NewRegistry()
	RegisterFeishuTools(reg, FeishuToolDeps{Executor: execMock, Store: store})

	writeTool, _ := reg.Get("feishu_doc_write")
	rollbackTool, _ := reg.Get("feishu_doc_rollback")
	reformatTool, _ := reg.Get("ops_reformat_doc")

	// 1. Optimistic lock conflict check
	_, err = writeTool.Execute(context.Background(), ExecContext{SessionID: "sess_1"},
		`{"doc_ref":"doc_abc","command":"append","content":"新段落","expected_revision_id":4}`)
	if err == nil || !strings.Contains(err.Error(), "CONFLICT") {
		t.Fatalf("expected revision conflict error, got: %v", err)
	}

	// 2. Valid write records snapshot
	res, err := writeTool.Execute(context.Background(), ExecContext{SessionID: "sess_1"},
		`{"doc_ref":"doc_abc","command":"append","content":"新招募文","expected_revision_id":5,"summary":"追加周四三版"}`)
	if err != nil {
		t.Fatalf("write failed: %v", err)
	}
	var writeOut map[string]any
	_ = json.Unmarshal([]byte(res.Output), &writeOut)
	if writeOut["status"] != "written" || !strings.Contains(execMock.doc.Markdown, "新招募文") {
		t.Fatalf("unexpected write output: %s", res.Output)
	}

	// 3. Conversational rollback restores original Markdown
	rbRes, err := rollbackTool.Execute(context.Background(), ExecContext{SessionID: "sess_1"}, `{}`)
	if err != nil {
		t.Fatalf("rollback failed: %v", err)
	}
	if !strings.Contains(rbRes.Output, `"rolled_back"`) {
		t.Fatalf("unexpected rollback output: %s", rbRes.Output)
	}
	if execMock.doc.Markdown != "## 活动排期\n原有内容 https://example.com/signup" {
		t.Fatalf("rollback did not restore original content, got: %q", execMock.doc.Markdown)
	}

	// 4. Zero-loss reformat audit rejects missing URL
	_, err = reformatTool.Execute(context.Background(), ExecContext{SessionID: "sess_1"},
		`{"doc_ref":"doc_abc","new_content":"## 活动排期\n丢了链接的内容"}`)
	if err == nil || !IsValidationError(err) {
		t.Fatalf("expected ValidationError for missing URL, got: %v", err)
	}

	// 5. Model-driven context reset rotates chat's active session pointer
	if err := store.SetActiveFeishuSession(context.Background(), "oc_group_1", "sess_1"); err != nil {
		t.Fatalf("set active session: %v", err)
	}
	resetTool, _ := reg.Get("ops_reset_context")
	resetRes, err := resetTool.Execute(context.Background(), ExecContext{SessionID: "sess_1"}, `{"reason":"用户放弃旧稿，重新开始"}`)
	if err != nil {
		t.Fatalf("ops_reset_context failed: %v", err)
	}
	if !strings.Contains(resetRes.Output, `"chat_rotated": true`) {
		t.Fatalf("expected chat_rotated=true, got: %s", resetRes.Output)
	}
	newSID, err := store.GetActiveFeishuSession(context.Background(), "oc_group_1")
	if err != nil || newSID == "sess_1" || !strings.HasPrefix(newSID, "feishu-fresh-") {
		t.Fatalf("expected rotated fresh session id, got %q (err=%v)", newSID, err)
	}
}
