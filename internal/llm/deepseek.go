package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"sort"
	"strings"
	"time"
)

// DeepSeekClient implements OpenAI-compatible streaming Chat Completions
// with DeepSeek-specific thinking toggle, reasoning_content preservation, strict tool schemas,
// and exponential backoff retries for transient errors.
type DeepSeekClient struct {
	BaseURL     string
	APIKey      string
	Model       string
	StrictTools bool
	MaxRetries  int
	HTTPClient  *http.Client
}

func NewDeepSeekClient(baseURL, apiKey, model string, strictTools bool, timeoutSec, maxRetries int) *DeepSeekClient {
	if baseURL == "" {
		baseURL = "https://api.deepseek.com/beta"
	}
	if model == "" {
		model = "deepseek-flash"
	}
	if timeoutSec <= 0 {
		timeoutSec = 90
	}
	if maxRetries <= 0 {
		maxRetries = 3
	}
	return &DeepSeekClient{
		BaseURL:     strings.TrimRight(baseURL, "/"),
		APIKey:      strings.TrimSpace(apiKey),
		Model:       model,
		StrictTools: strictTools,
		MaxRetries:  maxRetries,
		HTTPClient:  &http.Client{Timeout: time.Duration(timeoutSec) * time.Second},
	}
}

type apiError struct {
	StatusCode int
	Body       string
	Retryable  bool
}

func (e *apiError) Error() string {
	return fmt.Sprintf("deepseek api error (status %d): %s", e.StatusCode, e.Body)
}

type wireRequest struct {
	Model          string              `json:"model"`
	Messages       []wireMessage       `json:"messages"`
	Tools          []ToolDefinition    `json:"tools,omitempty"`
	ToolChoice     string              `json:"tool_choice,omitempty"`
	Thinking       *wireThinking       `json:"thinking,omitempty"`
	ResponseFormat *wireResponseFormat `json:"response_format,omitempty"`
	Stream         bool                `json:"stream"`
	StreamOptions  *streamOptions      `json:"stream_options,omitempty"`
	Temperature    *float64            `json:"temperature,omitempty"`
}

type wireResponseFormat struct {
	Type string `json:"type"` // "json_object"
}

type wireThinking struct {
	Type string `json:"type"` // "disabled" | "enabled"
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type wireMessage struct {
	Role             string     `json:"role"`
	Content          any        `json:"content"`
	ReasoningContent *string    `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string     `json:"tool_call_id,omitempty"`
}

type streamChunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		TotalTokens         int `json:"total_tokens"`
		PromptCacheHitTokens int `json:"prompt_cache_hit_tokens"`
		PromptTokensDetails *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

type nonStreamResp struct {
	Choices []struct {
		Message      Message `json:"message"`
		FinishReason string  `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens         int `json:"prompt_tokens"`
		CompletionTokens     int `json:"completion_tokens"`
		TotalTokens          int `json:"total_tokens"`
		PromptCacheHitTokens int `json:"prompt_cache_hit_tokens"`
		PromptTokensDetails  *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
}

func (c *DeepSeekClient) Chat(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	if c.APIKey == "" {
		return ChatResponse{}, errors.New("DEEPSEEK_API_KEY is not configured")
	}

	model := req.Model
	if model == "" {
		model = c.Model
	}
	thinkingMode := req.ThinkingMode
	if thinkingMode != "enabled" {
		thinkingMode = "disabled"
	}

	wireMsgs := make([]wireMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		wm := wireMessage{
			Role:       m.Role,
			Content:    m.Content,
			ToolCalls:  m.ToolCalls,
			ToolCallID: m.ToolCallID,
		}
		// Preserve reasoning_content for multi-turn tool calls when thinking mode is enabled.
		if m.Role == "assistant" && (thinkingMode == "enabled" || m.ReasoningContent != "") {
			rc := m.ReasoningContent
			wm.ReasoningContent = &rc
		}
		wireMsgs = append(wireMsgs, wm)
	}

	tools := make([]ToolDefinition, len(req.Tools))
	for i, t := range req.Tools {
		t.Function.Strict = c.StrictTools
		tools[i] = t
	}

	payload := wireRequest{
		Model:         model,
		Messages:      wireMsgs,
		Tools:         tools,
		Thinking:      &wireThinking{Type: thinkingMode},
		Stream:        true,
		StreamOptions: &streamOptions{IncludeUsage: true},
		Temperature:   req.Temperature,
	}
	if len(tools) > 0 {
		payload.ToolChoice = "auto"
	}
	if strings.TrimSpace(req.ResponseFormat) != "" {
		payload.ResponseFormat = &wireResponseFormat{Type: strings.TrimSpace(req.ResponseFormat)}
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return ChatResponse{}, fmt.Errorf("marshal chat request: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt <= c.MaxRetries; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(1<<(attempt-1))*time.Second + time.Duration(rand.Intn(400))*time.Millisecond
			select {
			case <-ctx.Done():
				return ChatResponse{}, ctx.Err()
			case <-time.After(backoff):
			}
		}

		resp, err := c.doOnce(ctx, bodyBytes, req.Callbacks)
		if err == nil {
			return resp, nil
		}
		lastErr = err

		var ae *apiError
		if errors.As(err, &ae) && !ae.Retryable {
			return ChatResponse{}, err
		}
		if ctx.Err() != nil {
			return ChatResponse{}, ctx.Err()
		}
	}
	return ChatResponse{}, lastErr
}

func (c *DeepSeekClient) doOnce(ctx context.Context, bodyBytes []byte, cb StreamCallbacks) (ChatResponse, error) {
	url := c.BaseURL + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return ChatResponse{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
	httpReq.Header.Set("Accept", "text/event-stream")

	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return ChatResponse{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return ChatResponse{}, &apiError{
			StatusCode: resp.StatusCode,
			Body:       strings.TrimSpace(string(raw)),
			Retryable:  retryable,
		}
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		return parseNonStreamResponse(resp.Body, cb)
	}
	return parseStreamResponse(resp.Body, cb)
}

func parseNonStreamResponse(r io.Reader, cb StreamCallbacks) (ChatResponse, error) {
	var nr nonStreamResp
	if err := json.NewDecoder(r).Decode(&nr); err != nil {
		return ChatResponse{}, fmt.Errorf("decode non-stream response: %w", err)
	}
	if len(nr.Choices) == 0 {
		return ChatResponse{}, errors.New("empty choices in llm response")
	}
	msg := nr.Choices[0].Message
	if msg.ReasoningContent != "" && cb.OnThinkingDelta != nil {
		cb.OnThinkingDelta(msg.ReasoningContent)
	}
	if msg.Content != "" && cb.OnContentDelta != nil {
		cb.OnContentDelta(msg.Content)
	}
	cached := nr.Usage.PromptCacheHitTokens
	if cached == 0 && nr.Usage.PromptTokensDetails != nil {
		cached = nr.Usage.PromptTokensDetails.CachedTokens
	}
	return ChatResponse{
		Message:      msg,
		FinishReason: nr.Choices[0].FinishReason,
		Usage: Usage{
			PromptTokens:     nr.Usage.PromptTokens,
			CachedTokens:     cached,
			CompletionTokens: nr.Usage.CompletionTokens,
			TotalTokens:      nr.Usage.TotalTokens,
		},
	}, nil
}

func parseStreamResponse(r io.Reader, cb StreamCallbacks) (ChatResponse, error) {
	scanner := bufio.NewScanner(r)
	// Allow large SSE data frames up to 2MB
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)

	var contentBuf strings.Builder
	var reasoningBuf strings.Builder
	var finishReason string
	var usage Usage
	tcMap := make(map[int]*ToolCall)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}

		var chunk streamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}

		if chunk.Usage != nil {
			cached := chunk.Usage.PromptCacheHitTokens
			if cached == 0 && chunk.Usage.PromptTokensDetails != nil {
				cached = chunk.Usage.PromptTokensDetails.CachedTokens
			}
			usage = Usage{
				PromptTokens:     chunk.Usage.PromptTokens,
				CachedTokens:     cached,
				CompletionTokens: chunk.Usage.CompletionTokens,
				TotalTokens:      chunk.Usage.TotalTokens,
			}
		}

		for _, ch := range chunk.Choices {
			if ch.FinishReason != "" {
				finishReason = ch.FinishReason
			}
			if ch.Delta.ReasoningContent != "" {
				reasoningBuf.WriteString(ch.Delta.ReasoningContent)
				if cb.OnThinkingDelta != nil {
					cb.OnThinkingDelta(ch.Delta.ReasoningContent)
				}
			}
			if ch.Delta.Content != "" {
				contentBuf.WriteString(ch.Delta.Content)
				if cb.OnContentDelta != nil {
					cb.OnContentDelta(ch.Delta.Content)
				}
			}
			for _, tc := range ch.Delta.ToolCalls {
				acc, ok := tcMap[tc.Index]
				if !ok {
					acc = &ToolCall{Type: "function"}
					tcMap[tc.Index] = acc
				}
				if tc.ID != "" {
					acc.ID = tc.ID
				}
				if tc.Type != "" {
					acc.Type = tc.Type
				}
				if tc.Function.Name != "" {
					acc.Function.Name += tc.Function.Name
				}
				if tc.Function.Arguments != "" {
					acc.Function.Arguments += tc.Function.Arguments
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return ChatResponse{}, fmt.Errorf("read stream: %w", err)
	}

	indices := make([]int, 0, len(tcMap))
	for idx := range tcMap {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	toolCalls := make([]ToolCall, 0, len(indices))
	for _, idx := range indices {
		toolCalls = append(toolCalls, *tcMap[idx])
	}

	return ChatResponse{
		Message: Message{
			Role:             "assistant",
			Content:          contentBuf.String(),
			ReasoningContent: reasoningBuf.String(),
			ToolCalls:        toolCalls,
		},
		FinishReason: finishReason,
		Usage:        usage,
	}, nil
}

// RemoteModel represents a model item returned by an OpenAI-compatible GET /models endpoint.
type RemoteModel struct {
	ID      string `json:"id"`
	OwnedBy string `json:"owned_by,omitempty"`
}

// FetchAvailableModels queries GET {baseURL}/models (falling back to root if baseURL ends with /beta).
func FetchAvailableModels(ctx context.Context, baseURL, apiKey string) ([]RemoteModel, error) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil, errors.New("api_key is required to query upstream /models")
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "https://api.deepseek.com"
	}

	candidates := []string{base + "/models"}
	if strings.HasSuffix(base, "/beta") {
		candidates = append(candidates, strings.TrimSuffix(base, "/beta")+"/models")
	}

	httpClient := &http.Client{Timeout: 15 * time.Second}
	var lastErr error

	for _, endpoint := range candidates {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("Authorization", "Bearer "+apiKey)
		resp, err := httpClient.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		_ = resp.Body.Close()

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			lastErr = fmt.Errorf("GET %s returned %d: %s", endpoint, resp.StatusCode, strings.TrimSpace(string(raw)))
			continue
		}
		var parsed struct {
			Data []RemoteModel `json:"data"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			lastErr = fmt.Errorf("decode models from %s: %w", endpoint, err)
			continue
		}
		sort.Slice(parsed.Data, func(i, j int) bool {
			return parsed.Data[i].ID < parsed.Data[j].ID
		})
		return parsed.Data, nil
	}
	if lastErr == nil {
		lastErr = errors.New("failed to query upstream /models")
	}
	return nil, lastErr
}

