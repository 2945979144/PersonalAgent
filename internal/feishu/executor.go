package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Mention specifies a single collaborator to @-mention in a Feishu group webhook message.
type Mention struct {
	UserID   string `json:"user_id"`
	UserName string `json:"user_name"`
}

// FetchDocResult holds the normalized output from `lark-cli docs +fetch`.
type FetchDocResult struct {
	DocumentID string `json:"document_id"`
	Title      string `json:"title"`
	RevisionID int    `json:"revision_id"`
	Markdown   string `json:"markdown"`
	URL        string `json:"url"`
}

// UpdateDocRequest describes a write/update operation against a Feishu Cloud Document.
type UpdateDocRequest struct {
	DocRef                string
	Command               string // "append" | "overwrite" | "insert_before" | "insert_after" | "replace_range" | "delete_range"
	DocFormat             string // "xml" | "markdown" (default "xml")
	Content               string
	SelectionByTitle      string
	SelectionWithEllipsis string
}

// UpdateDocResult holds the result of `lark-cli docs +update`.
type UpdateDocResult struct {
	DocumentID string   `json:"document_id"`
	RevisionID int      `json:"revision_id"`
	URL        string   `json:"url"`
	Warnings   []string `json:"warnings,omitempty"`
}

// CreateDocResult holds the result of `lark-cli docs +create`.
type CreateDocResult struct {
	DocumentID string `json:"document_id"`
	RevisionID int    `json:"revision_id"`
	URL        string `json:"url"`
}

// DocExecutor abstracts Feishu Cloud Document & Webhook operations so tools are easily testable.
type DocExecutor interface {
	FetchDoc(ctx context.Context, docRef string) (FetchDocResult, error)
	UpdateDoc(ctx context.Context, req UpdateDocRequest) (UpdateDocResult, error)
	CreateDoc(ctx context.Context, content, docFormat string, publicReadable bool) (CreateDocResult, error)
	SendWebhook(ctx context.Context, webhookURL, title, body string, mentions []Mention) error
}

// CLIExecutor implements DocExecutor using the local `lark-cli` binary (UTF-8 stdin, no shell quoting issues)
// and direct HTTP POST for Feishu custom bot webhooks.
type CLIExecutor struct {
	BinPath    string
	HTTPClient *http.Client
}

func NewCLIExecutor(binPath string) *CLIExecutor {
	return &CLIExecutor{
		BinPath: strings.TrimSpace(binPath),
		HTTPClient: &http.Client{
			Timeout: 20 * time.Second,
		},
	}
}

func (e *CLIExecutor) resolveBin() string {
	if e.BinPath != "" {
		return e.BinPath
	}
	if runtime.GOOS == "windows" {
		if p, err := exec.LookPath("lark-cli.cmd"); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath("lark-cli"); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		return "lark-cli.cmd"
	}
	return "lark-cli"
}

func (e *CLIExecutor) runCLI(ctx context.Context, stdinData string, args ...string) ([]byte, error) {
	bin := e.resolveBin()
	cmd := exec.CommandContext(ctx, bin, args...)
	if stdinData != "" {
		cmd.Stdin = strings.NewReader(stdinData)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg == "" {
			errMsg = strings.TrimSpace(stdout.String())
		}
		return nil, fmt.Errorf("lark-cli %s failed: %w: %s", strings.Join(args[:min(2, len(args))], " "), err, errMsg)
	}
	return stdout.Bytes(), nil
}

type cliEnvelope struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Hint    string `json:"hint"`
	} `json:"error,omitempty"`
}

func (e *CLIExecutor) FetchDoc(ctx context.Context, docRef string) (FetchDocResult, error) {
	docRef = strings.TrimSpace(docRef)
	if docRef == "" {
		return FetchDocResult{}, errors.New("docRef is required")
	}
	raw, err := e.runCLI(ctx, "", "docs", "+fetch", "--as", "user", "--doc", docRef)
	if err != nil {
		return FetchDocResult{}, err
	}
	var env cliEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return FetchDocResult{}, fmt.Errorf("parse lark-cli fetch output: %w", err)
	}
	if !env.OK {
		if env.Error != nil {
			return FetchDocResult{}, fmt.Errorf("lark-cli fetch error: %s (%s)", env.Error.Message, env.Error.Hint)
		}
		return FetchDocResult{}, errors.New("lark-cli fetch returned ok=false")
	}

	var parsed struct {
		DocumentID string `json:"document_id"`
		Title      string `json:"title"`
		RevisionID int    `json:"revision_id"`
		Markdown   string `json:"markdown"`
		URL        string `json:"url"`
		Document   *struct {
			DocumentID string `json:"document_id"`
			Title      string `json:"title"`
			RevisionID int    `json:"revision_id"`
			URL        string `json:"url"`
		} `json:"document,omitempty"`
	}
	if err := json.Unmarshal(env.Data, &parsed); err != nil {
		return FetchDocResult{}, fmt.Errorf("parse fetch data: %w", err)
	}
	res := FetchDocResult{
		DocumentID: parsed.DocumentID,
		Title:      parsed.Title,
		RevisionID: parsed.RevisionID,
		Markdown:   parsed.Markdown,
		URL:        parsed.URL,
	}
	if parsed.Document != nil {
		if res.DocumentID == "" {
			res.DocumentID = parsed.Document.DocumentID
		}
		if res.Title == "" {
			res.Title = parsed.Document.Title
		}
		if res.RevisionID == 0 {
			res.RevisionID = parsed.Document.RevisionID
		}
		if res.URL == "" {
			res.URL = parsed.Document.URL
		}
	}
	return res, nil
}

func (e *CLIExecutor) UpdateDoc(ctx context.Context, req UpdateDocRequest) (UpdateDocResult, error) {
	docRef := strings.TrimSpace(req.DocRef)
	if docRef == "" {
		return UpdateDocResult{}, errors.New("doc_ref is required")
	}
	cmd := strings.TrimSpace(req.Command)
	if cmd == "" {
		cmd = "append"
	}
	docFormat := strings.TrimSpace(req.DocFormat)
	if docFormat == "" {
		docFormat = "xml"
	}

	args := []string{
		"docs", "+update", "--as", "user",
		"--doc", docRef,
		"--command", cmd,
		"--doc-format", docFormat,
	}
	if sel := strings.TrimSpace(req.SelectionByTitle); sel != "" {
		args = append(args, "--selection-by-title", sel)
	}
	if ell := strings.TrimSpace(req.SelectionWithEllipsis); ell != "" {
		args = append(args, "--selection-with-ellipsis", ell)
	}
	if cmd != "delete_range" {
		args = append(args, "--content", "-")
	}

	raw, err := e.runCLI(ctx, req.Content, args...)
	if err != nil {
		return UpdateDocResult{}, err
	}
	var env cliEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return UpdateDocResult{}, fmt.Errorf("parse lark-cli update output: %w", err)
	}
	if !env.OK {
		if env.Error != nil {
			return UpdateDocResult{}, fmt.Errorf("lark-cli update error: %s (%s)", env.Error.Message, env.Error.Hint)
		}
		return UpdateDocResult{}, errors.New("lark-cli update returned ok=false")
	}

	var parsed struct {
		Document struct {
			DocumentID string `json:"document_id"`
			RevisionID int    `json:"revision_id"`
			URL        string `json:"url"`
		} `json:"document"`
		Warnings []string `json:"warnings"`
	}
	_ = json.Unmarshal(env.Data, &parsed)
	return UpdateDocResult{
		DocumentID: parsed.Document.DocumentID,
		RevisionID: parsed.Document.RevisionID,
		URL:        parsed.Document.URL,
		Warnings:   parsed.Warnings,
	}, nil
}

func (e *CLIExecutor) CreateDoc(ctx context.Context, content, docFormat string, publicReadable bool) (CreateDocResult, error) {
	if strings.TrimSpace(docFormat) == "" {
		docFormat = "xml"
	}
	raw, err := e.runCLI(ctx, content, "docs", "+create", "--as", "user", "--doc-format", docFormat, "--content", "-")
	if err != nil {
		return CreateDocResult{}, err
	}
	var env cliEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return CreateDocResult{}, fmt.Errorf("parse lark-cli create output: %w", err)
	}
	if !env.OK {
		if env.Error != nil {
			return CreateDocResult{}, fmt.Errorf("lark-cli create error: %s", env.Error.Message)
		}
		return CreateDocResult{}, errors.New("lark-cli create returned ok=false")
	}

	var parsed struct {
		Document struct {
			DocumentID string `json:"document_id"`
			RevisionID int    `json:"revision_id"`
			URL        string `json:"url"`
		} `json:"document"`
	}
	if err := json.Unmarshal(env.Data, &parsed); err != nil {
		return CreateDocResult{}, fmt.Errorf("parse create data: %w", err)
	}

	if publicReadable && parsed.Document.DocumentID != "" {
		permPayload := `{"external_access":true,"link_share_entity":"anyone_readable"}`
		_, _ = e.runCLI(ctx, permPayload, "drive", "permission.public", "patch", "--as", "user",
			"--token", parsed.Document.DocumentID, "--type", "docx", "--data", "-", "--yes")
	}

	return CreateDocResult{
		DocumentID: parsed.Document.DocumentID,
		RevisionID: parsed.Document.RevisionID,
		URL:        parsed.Document.URL,
	}, nil
}

func (e *CLIExecutor) SendWebhook(ctx context.Context, webhookURL, title, body string, mentions []Mention) error {
	webhookURL = strings.TrimSpace(webhookURL)
	if webhookURL == "" {
		return errors.New("webhook_url is required")
	}

	// Build Feishu rich-text `post` payload; explicitly forbid @all.
	var lines [][]map[string]any
	if len(mentions) > 0 {
		atRow := make([]map[string]any, 0, len(mentions)*2)
		for _, m := range mentions {
			uid := strings.TrimSpace(m.UserID)
			if uid == "" || strings.EqualFold(uid, "all") {
				continue
			}
			atRow = append(atRow, map[string]any{
				"tag":       "at",
				"user_id":   uid,
				"user_name": strings.TrimSpace(m.UserName),
			})
			atRow = append(atRow, map[string]any{
				"tag":  "text",
				"text": " ",
			})
		}
		if len(atRow) > 0 {
			lines = append(lines, atRow)
		}
	}

	for _, ln := range strings.Split(body, "\n") {
		lines = append(lines, []map[string]any{
			{"tag": "text", "text": ln},
		})
	}

	payload := map[string]any{
		"msg_type": "post",
		"content": map[string]any{
			"post": map[string]any{
				"zh_cn": map[string]any{
					"title":   title,
					"content": lines,
				},
			},
		},
	}

	buf, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(buf))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := e.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("post webhook: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook status %d: %s", resp.StatusCode, string(respBody))
	}
	var hookResp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(respBody, &hookResp); err == nil && hookResp.Code != 0 {
		return fmt.Errorf("webhook error code=%d: %s", hookResp.Code, hookResp.Msg)
	}
	return nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
