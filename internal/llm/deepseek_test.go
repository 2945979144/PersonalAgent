package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestDeepSeekClient_StreamToolCallsAndRetry(t *testing.T) {
	var attempts atomic.Int32
	var capturedThinkingType string
	var capturedReasoningPresent bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":"rate limited"}`))
			return
		}

		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if th, ok := body["thinking"].(map[string]any); ok {
			capturedThinkingType, _ = th["type"].(string)
		}
		if msgs, ok := body["messages"].([]any); ok {
			for _, m := range msgs {
				mm := m.(map[string]any)
				if mm["role"] == "assistant" {
					if _, exists := mm["reasoning_content"]; exists {
						capturedReasoningPresent = true
					}
				}
			}
		}

		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		chunks := []string{
			`{"choices":[{"delta":{"reasoning_content":"step 1 "}}]}`,
			`{"choices":[{"delta":{"content":"Checking "}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"md_search","arguments":"{\"query\":"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"go\",\"limit\":5}"}}]},"finish_reason":"tool_calls"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":100,"prompt_cache_hit_tokens":40,"completion_tokens":20,"total_tokens":120}}`,
		}
		for _, c := range chunks {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", c)
			flusher.Flush()
		}
		_, _ = fmt.Fprintf(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	client := NewDeepSeekClient(srv.URL, "sk-test", "deepseek-flash", true, 10, 2)
	var streamedThinking, streamedContent string

	resp, err := client.Chat(context.Background(), ChatRequest{
		ThinkingMode: "enabled",
		Messages: []Message{
			{Role: "user", Content: "find go notes"},
			{Role: "assistant", Content: "", ReasoningContent: "prior thought"},
		},
		Callbacks: StreamCallbacks{
			OnThinkingDelta: func(d string) { streamedThinking += d },
			OnContentDelta:  func(d string) { streamedContent += d },
		},
	})
	if err != nil {
		t.Fatalf("Chat failed: %v", err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 attempts (1 retry on 429), got %d", attempts.Load())
	}
	if capturedThinkingType != "enabled" || !capturedReasoningPresent {
		t.Fatalf("expected thinking=enabled and reasoning_content forwarded")
	}
	if streamedThinking != "step 1 " || streamedContent != "Checking " {
		t.Fatalf("stream mismatch: thinking=%q content=%q", streamedThinking, streamedContent)
	}
	if len(resp.Message.ToolCalls) != 1 || resp.Message.ToolCalls[0].Function.Name != "md_search" {
		t.Fatalf("unexpected tool calls: %+v", resp.Message.ToolCalls)
	}
	if resp.Message.ToolCalls[0].Function.Arguments != `{"query":"go","limit":5}` {
		t.Fatalf("reassembled tool arguments mismatch: %q", resp.Message.ToolCalls[0].Function.Arguments)
	}
	if resp.Usage.CachedTokens != 40 || resp.Usage.PromptTokens != 100 {
		t.Fatalf("usage mismatch: %+v", resp.Usage)
	}
}
