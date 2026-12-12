package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/2945979144/PersonalAgent/internal/config"
	"github.com/2945979144/PersonalAgent/internal/feishu"
	"github.com/2945979144/PersonalAgent/internal/llm"
	"github.com/2945979144/PersonalAgent/internal/storage"
)

// FeishuToolDeps bundles runtime dependencies for the Feishu private-domain ops toolset.
type FeishuToolDeps struct {
	Executor    feishu.DocExecutor
	Store       *storage.Store
	GetConfig   func() *config.Config
	GetProvider func() llm.Provider
}

// RegisterFeishuTools registers the Feishu private-domain ops tools into the Registry.
func RegisterFeishuTools(reg *Registry, deps FeishuToolDeps) {
	reg.Register(&feishuDocFetchTool{deps: deps})
	reg.Register(&feishuDocCreateTool{deps: deps})
	reg.Register(&opsDraftThreeVersionsTool{deps: deps})
	reg.Register(&feishuDocWriteTool{deps: deps})
	reg.Register(&feishuDocRollbackTool{deps: deps})
	reg.Register(&opsReformatDocTool{deps: deps})
	reg.Register(&feishuGroupNotifyTool{deps: deps})
	reg.Register(&opsResetContextTool{deps: deps})
}

// ---------- 1. feishu_doc_fetch ----------

type feishuDocFetchTool struct{ deps FeishuToolDeps }

func (t *feishuDocFetchTool) Name() string { return "feishu_doc_fetch" }
func (t *feishuDocFetchTool) Description() string {
	return "读取飞书云文档或知识库文档。支持按 outline（仅标题大纲，省 Token）、section（按标题读取片段）、keyword（按关键词检索行）或 full 读取，并返回 revision_id 供安全写入。"
}
func (t *feishuDocFetchTool) Risk() RiskLevel { return RiskReadOnly }
func (t *feishuDocFetchTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"doc_ref": {"type": "string", "description": "飞书文档 URL 或 document_id/wiki_token；留空则使用默认配置的文档。"},
			"mode": {"type": "string", "enum": ["outline", "section", "keyword", "full"], "description": "读取模式：默认 full（超长自动截断），大文档推荐先用 outline 或 section。"},
			"query": {"type": "string", "description": "当 mode 为 section 时填标题关键词；mode 为 keyword 时填搜索关键词。"}
		},
		"additionalProperties": false
	}`)
}

func (t *feishuDocFetchTool) Execute(ctx context.Context, _ ExecContext, rawArgs string) (ExecResult, error) {
	var args struct {
		DocRef string `json:"doc_ref"`
		Mode   string `json:"mode"`
		Query  string `json:"query"`
	}
	if err := DecodeStrictJSON(t.Name(), rawArgs, &args); err != nil {
		return ExecResult{}, err
	}
	docRef := strings.TrimSpace(args.DocRef)
	if docRef == "" && t.deps.GetConfig != nil {
		docRef = strings.TrimSpace(t.deps.GetConfig().Feishu.DefaultDocToken)
	}
	if docRef == "" {
		return ExecResult{}, &ValidationError{ToolName: t.Name(), Message: "doc_ref is required (no default_doc_token configured)"}
	}

	doc, err := t.deps.Executor.FetchDoc(ctx, docRef)
	if err != nil {
		return ExecResult{}, err
	}

	mode := strings.TrimSpace(args.Mode)
	if mode == "" {
		mode = "full"
	}

	var slice string
	switch mode {
	case "outline":
		slice = extractMarkdownOutline(doc.Markdown)
	case "section":
		slice = extractMarkdownSection(doc.Markdown, args.Query)
	case "keyword":
		slice = extractMarkdownKeyword(doc.Markdown, args.Query)
	default:
		slice = doc.Markdown
		if len([]rune(slice)) > 16000 {
			slice = string([]rune(slice)[:16000]) + "\n\n... [内容过长已截断，请改用 mode=outline 或 mode=section 按章节读取]"
		}
	}

	out, _ := json.MarshalIndent(map[string]any{
		"document_id": doc.DocumentID,
		"title":       doc.Title,
		"revision_id": doc.RevisionID,
		"url":         doc.URL,
		"mode":        mode,
		"content":     slice,
	}, "", "  ")
	return ExecResult{Output: string(out)}, nil
}

// ---------- 1b. feishu_doc_create ----------

type feishuDocCreateTool struct{ deps FeishuToolDeps }

func (t *feishuDocCreateTool) Name() string { return "feishu_doc_create" }
func (t *feishuDocCreateTool) Description() string {
	return "新建一篇飞书云文档并写入内容（支持 Markdown 或 DocxXML），默认开启互联网获链可读，返回文档链接和 document_id。"
}
func (t *feishuDocCreateTool) Risk() RiskLevel { return RiskMutating }
func (t *feishuDocCreateTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"title": {"type": "string", "description": "新文档标题。"},
			"content": {"type": "string", "description": "文档正文内容（Markdown 或 XML）。"},
			"doc_format": {"type": "string", "enum": ["markdown", "xml"], "description": "内容格式，默认 markdown。"},
			"public_readable": {"type": "boolean", "description": "是否设为互联网获链可读，默认 true。"}
		},
		"required": ["title", "content"],
		"additionalProperties": false
	}`)
}

func (t *feishuDocCreateTool) Execute(ctx context.Context, _ ExecContext, rawArgs string) (ExecResult, error) {
	var args struct {
		Title          string `json:"title"`
		Content        string `json:"content"`
		DocFormat      string `json:"doc_format"`
		PublicReadable *bool  `json:"public_readable"`
	}
	if err := DecodeStrictJSON(t.Name(), rawArgs, &args); err != nil {
		return ExecResult{}, err
	}
	docFormat := strings.TrimSpace(args.DocFormat)
	if docFormat == "" {
		docFormat = "markdown"
	}
	pub := true
	if args.PublicReadable != nil {
		pub = *args.PublicReadable
	}
	body := args.Content
	if docFormat == "markdown" && !strings.HasPrefix(strings.TrimSpace(body), "# ") {
		body = "# " + strings.TrimSpace(args.Title) + "\n\n" + body
	}
	res, err := t.deps.Executor.CreateDoc(ctx, body, docFormat, pub)
	if err != nil {
		return ExecResult{}, err
	}
	out, _ := json.MarshalIndent(map[string]any{
		"status":          "created",
		"document_id":     res.DocumentID,
		"revision_id":     res.RevisionID,
		"url":             res.URL,
		"public_readable": pub,
	}, "", "  ")
	return ExecResult{Output: string(out)}, nil
}

// ---------- 2. ops_draft_three_versions (Single DeepSeek Call + 0-Token Guardrail) ----------

// ActivityFactSpec holds objective activity facts extracted first in the single LLM call.
// Any nil pointer indicates the user did NOT provide that fact and MUST stay blank.
type ActivityFactSpec struct {
	Title      string   `json:"title"`
	Date       *string  `json:"date"`
	TimeRange  *string  `json:"time_range"`
	Location   *string  `json:"location"`
	Quota      *string  `json:"quota"`
	Price      *string  `json:"price"`
	Contact    *string  `json:"contact"`
	GuestName  string   `json:"guest_name"`
	GuestBio   []string `json:"guest_bio"`
	Highlights []string `json:"highlights"`
}

// ThreeVersionDraftResponse is returned in ONE single DeepSeek Structured JSON call.
type ThreeVersionDraftResponse struct {
	FactSpec   ActivityFactSpec `json:"fact_spec"`
	V1Official string           `json:"v1_official"`
	V2Casual   string           `json:"v2_casual"`
	V3Urgent   string           `json:"v3_urgent"`
}

type opsDraftThreeVersionsTool struct{ deps FeishuToolDeps }

func (t *opsDraftThreeVersionsTool) Name() string { return "ops_draft_three_versions" }
func (t *opsDraftThreeVersionsTool) Description() string {
	return "单次调用 DeepSeek API 结构化生成活动三版招募文（第一版官方版、第二版人味轻松版、第三版急迫版），并由 Go 代码硬校验未提供的客观字段（时间/地点/名额/费用等）严格留空不脑补。"
}
func (t *opsDraftThreeVersionsTool) Risk() RiskLevel { return RiskReadOnly }
func (t *opsDraftThreeVersionsTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"raw_material": {"type": "string", "description": "用户提供的活动大纲、嘉宾介绍、时间地点等原始纯文字素材。"},
			"style_hint": {"type": "string", "description": "可选的额外风格或修改要求（例如“语气再轻松一点”、“突出 AI 实操”）。"}
		},
		"required": ["raw_material"],
		"additionalProperties": false
	}`)
}

func (t *opsDraftThreeVersionsTool) Execute(ctx context.Context, _ ExecContext, rawArgs string) (ExecResult, error) {
	var args struct {
		RawMaterial string `json:"raw_material"`
		StyleHint   string `json:"style_hint"`
	}
	if err := DecodeStrictJSON(t.Name(), rawArgs, &args); err != nil {
		return ExecResult{}, err
	}
	if strings.TrimSpace(args.RawMaterial) == "" {
		return ExecResult{}, &ValidationError{ToolName: t.Name(), Message: "raw_material must not be empty"}
	}
	provider := t.deps.GetProvider()
	if provider == nil {
		return ExecResult{}, errors.New("LLM provider is not configured")
	}

	sysPrompt := `你是私域线下活动运营文案专家。请仅通过这一次回复，严格输出一个合法 JSON 对象，字段顺序固定为：
{
  "fact_spec": {
    "title": "活动主题",
    "date": null或原文明确给出的日期,
    "time_range": null或原文明确给出的具体时间段,
    "location": null或原文明确给出的具体地点,
    "quota": null或原文明确给出的名额,
    "price": null或原文明确给出的费用,
    "contact": null或原文明确给出的报名方式,
    "guest_name": "主理人/嘉宾称呼",
    "guest_bio": ["履历要点1", "履历要点2"],
    "highlights": ["活动亮点1", "活动亮点2"]
  },
  "v1_official": "第一版（官方正式版，300~500字，结构完整：主题、痛点引入、客观信息栏、嘉宾履历、编号亮点、适合人群、收尾）",
  "v2_casual": "第二版（人味·轻松版，严格基于 v1_official 改写，150~250字，去掉官腔，口语化共鸣 + ▪ 精简要点）",
  "v3_urgent": "第三版（急迫版·活动当天，严格基于 v1_official 浓缩，6~10行，🚨 今天｜开头 + ✅ 核心体验 + 精简信息栏 + 强行动催促）"
}

铁律（违反即不合格）：
1. 凡是原始素材里没有明确提到的客观信息（date / time_range / location / quota / price / contact），在 fact_spec 中必须填 null！
2. 在 v1_official / v2_casual / v3_urgent 的信息栏中，对应 null 字段必须严格留空（例如「⏰ 时间：」「📍 地点：」「👥 名额：」「💰 费用：」），绝不允许猜测、编造或填“待定/详见群内”以外的任何虚构地点或数字！
3. 三版事实必须完全一致，后两版严格从 v1_official 派生。`

	userMsg := "原始活动素材：\n" + args.RawMaterial
	if strings.TrimSpace(args.StyleHint) != "" {
		userMsg += "\n\n额外风格/修改要求：\n" + strings.TrimSpace(args.StyleHint)
	}

	resp, err := provider.Chat(ctx, llm.ChatRequest{
		Messages: []llm.Message{
			{Role: "system", Content: sysPrompt},
			{Role: "user", Content: userMsg},
		},
		ThinkingMode:   "disabled",
		ResponseFormat: "json_object",
	})
	if err != nil {
		return ExecResult{}, fmt.Errorf("single-call draft generation failed: %w", err)
	}

	var draft ThreeVersionDraftResponse
	if err := DecodeStrictJSON(t.Name(), resp.Message.Content, &draft); err != nil {
		// Retry lenient unmarshal in case extra whitespace/keys appeared.
		cleaned := stripCodeFence(resp.Message.Content)
		if err2 := json.Unmarshal([]byte(cleaned), &draft); err2 != nil {
			return ExecResult{}, fmt.Errorf("parse single-call JSON draft failed: %w (raw=%s)", err2, truncateStr(resp.Message.Content, 300))
		}
	}

	blankFields := EnforceBlankGuardrails(&draft)

	out, _ := json.MarshalIndent(map[string]any{
		"fact_spec":    draft.FactSpec,
		"blank_fields": blankFields,
		"v1_official":  draft.V1Official,
		"v2_casual":    draft.V2Casual,
		"v3_urgent":    draft.V3Urgent,
		"usage":        resp.Usage,
		"note":         "已通过单次 DeepSeek 调用生成三版，并由 Go 代码硬护栏确保未提供客观字段严格留空。",
	}, "", "  ")
	return ExecResult{Output: string(out)}, nil
}

var (
	reTimeLine     = regexp.MustCompile(`(?m)^([⏰🕒\s]*时间[：:]\s*).*$`)
	reLocationLine = regexp.MustCompile(`(?m)^([📍🏠\s]*地点[：:]\s*).*$`)
	reQuotaLine    = regexp.MustCompile(`(?m)^([👥🙋\s]*名额[：:]\s*).*$`)
	rePriceLine    = regexp.MustCompile(`(?m)^([💰💵\s]*费用[：:]\s*).*$`)
)

// EnforceBlankGuardrails is a 0-token Go guardrail that scrubs any accidentally fabricated values
// on objective metadata lines whenever the corresponding FactSpec pointer is nil/empty.
func EnforceBlankGuardrails(draft *ThreeVersionDraftResponse) []string {
	var blanks []string
	scrub := func(re *regexp.Regexp) {
		draft.V1Official = re.ReplaceAllString(draft.V1Official, "$1")
		draft.V2Casual = re.ReplaceAllString(draft.V2Casual, "$1")
		draft.V3Urgent = re.ReplaceAllString(draft.V3Urgent, "$1")
	}

	if isNilOrEmpty(draft.FactSpec.Date) {
		blanks = append(blanks, "日期(date)")
	}
	if isNilOrEmpty(draft.FactSpec.TimeRange) {
		blanks = append(blanks, "具体时间(time_range)")
		scrub(reTimeLine)
	}
	if isNilOrEmpty(draft.FactSpec.Location) {
		blanks = append(blanks, "地点(location)")
		scrub(reLocationLine)
	}
	if isNilOrEmpty(draft.FactSpec.Quota) {
		blanks = append(blanks, "名额(quota)")
		scrub(reQuotaLine)
	}
	if isNilOrEmpty(draft.FactSpec.Price) {
		blanks = append(blanks, "费用(price)")
		scrub(rePriceLine)
	}
	if isNilOrEmpty(draft.FactSpec.Contact) {
		blanks = append(blanks, "报名方式(contact)")
	}
	return blanks
}

// ---------- 3. feishu_doc_write (Optimistic Lock + Snapshot) ----------

type feishuDocWriteTool struct{ deps FeishuToolDeps }

func (t *feishuDocWriteTool) Name() string { return "feishu_doc_write" }
func (t *feishuDocWriteTool) Description() string {
	return "安全写入或更新飞书云文档。写入前自动抓取当前文档快照存入 SQLite（支持后续对话式一键回滚），并校验 revision_id 乐观锁防并发覆盖。"
}
func (t *feishuDocWriteTool) Risk() RiskLevel { return RiskMutating }
func (t *feishuDocWriteTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"doc_ref": {"type": "string", "description": "飞书文档 URL 或 document_id；留空则用默认文档。"},
			"command": {"type": "string", "enum": ["append", "overwrite", "insert_before", "insert_after", "replace_range", "delete_range"], "description": "更新指令，默认 append。"},
			"doc_format": {"type": "string", "enum": ["xml", "markdown"], "description": "内容格式，默认 markdown（简单文本）或 xml（复杂结构）。"},
			"content": {"type": "string", "description": "要写入的内容（delete_range 时可为空）。"},
			"selection_by_title": {"type": "string", "description": "按标题定位（用于 insert_before / insert_after / replace_range / delete_range）。"},
			"selection_with_ellipsis": {"type": "string", "description": "按首尾文本定位（如 开头...结尾）。"},
			"expected_revision_id": {"type": "integer", "description": "可选乐观锁版本号：若线上文档已被他人修改则返回冲突提示。"},
			"summary": {"type": "string", "description": "本次修改的简短说明，记录到回滚日志中。"}
		},
		"required": ["command"],
		"additionalProperties": false
	}`)
}

func (t *feishuDocWriteTool) Execute(ctx context.Context, execCtx ExecContext, rawArgs string) (ExecResult, error) {
	var args struct {
		DocRef                string `json:"doc_ref"`
		Command               string `json:"command"`
		DocFormat             string `json:"doc_format"`
		Content               string `json:"content"`
		SelectionByTitle      string `json:"selection_by_title"`
		SelectionWithEllipsis string `json:"selection_with_ellipsis"`
		ExpectedRevisionID    int    `json:"expected_revision_id"`
		Summary               string `json:"summary"`
	}
	if err := DecodeStrictJSON(t.Name(), rawArgs, &args); err != nil {
		return ExecResult{}, err
	}

	docRef := strings.TrimSpace(args.DocRef)
	if docRef == "" && t.deps.GetConfig != nil {
		docRef = strings.TrimSpace(t.deps.GetConfig().Feishu.DefaultDocToken)
	}
	if docRef == "" {
		return ExecResult{}, &ValidationError{ToolName: t.Name(), Message: "doc_ref is required"}
	}
	if args.Command != "delete_range" && strings.TrimSpace(args.Content) == "" {
		return ExecResult{}, &ValidationError{ToolName: t.Name(), Message: "content is required for command " + args.Command}
	}

	// 1. Fetch live doc for optimistic lock & pre-write rollback snapshot.
	preDoc, err := t.deps.Executor.FetchDoc(ctx, docRef)
	if err != nil {
		return ExecResult{}, fmt.Errorf("pre-write fetch failed: %w", err)
	}
	if args.ExpectedRevisionID > 0 && preDoc.RevisionID > 0 && preDoc.RevisionID != args.ExpectedRevisionID {
		return ExecResult{}, fmt.Errorf("CONFLICT: expected revision_id=%d, but live document is at revision_id=%d. Please re-fetch before writing.",
			args.ExpectedRevisionID, preDoc.RevisionID)
	}

	docFormat := strings.TrimSpace(args.DocFormat)
	if docFormat == "" {
		docFormat = "markdown"
	}

	// 2. Execute write.
	updRes, err := t.deps.Executor.UpdateDoc(ctx, feishu.UpdateDocRequest{
		DocRef:                docRef,
		Command:               args.Command,
		DocFormat:             docFormat,
		Content:               args.Content,
		SelectionByTitle:      args.SelectionByTitle,
		SelectionWithEllipsis: args.SelectionWithEllipsis,
	})
	if err != nil {
		return ExecResult{}, err
	}

	// 3. Persist rollback snapshot in SQLite.
	txID := "tx_" + uuid.NewString()[:8]
	targetToken := preDoc.DocumentID
	if targetToken == "" {
		targetToken = docRef
	}
	summary := strings.TrimSpace(args.Summary)
	if summary == "" {
		summary = fmt.Sprintf("%s on %s", args.Command, preDoc.Title)
	}
	if t.deps.Store != nil {
		_ = t.deps.Store.RecordFeishuDocTx(ctx, storage.FeishuDocTx{
			ID:            txID,
			SessionID:     execCtx.SessionID,
			DocToken:      targetToken,
			Action:        "write",
			PreRevisionID: preDoc.RevisionID,
			BackupContent: preDoc.Markdown,
			Summary:       summary,
		})
	}

	out, _ := json.MarshalIndent(map[string]any{
		"status":          "written",
		"tx_id":           txID,
		"document_id":     targetToken,
		"pre_revision_id": preDoc.RevisionID,
		"new_revision_id": updRes.RevisionID,
		"url":             updRes.URL,
		"warnings":        updRes.Warnings,
	}, "", "  ")
	return ExecResult{Output: string(out)}, nil
}

// ---------- 4. feishu_doc_rollback (Conversational Undo) ----------

type feishuDocRollbackTool struct{ deps FeishuToolDeps }

func (t *feishuDocRollbackTool) Name() string { return "feishu_doc_rollback" }
func (t *feishuDocRollbackTool) Description() string {
	return "按 SQLite 操作快照一键回滚最近一次对飞书文档的写入或重排（响应“@常工 回滚刚才的修改”）。"
}
func (t *feishuDocRollbackTool) Risk() RiskLevel { return RiskMutating }
func (t *feishuDocRollbackTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"tx_id": {"type": "string", "description": "可选指定回滚的事务 ID；留空则自动回滚当前会话最近一次未回滚的文档操作。"},
			"doc_ref": {"type": "string", "description": "可选指定文档 ID 过滤最近操作。"}
		},
		"additionalProperties": false
	}`)
}

func (t *feishuDocRollbackTool) Execute(ctx context.Context, execCtx ExecContext, rawArgs string) (ExecResult, error) {
	var args struct {
		TxID   string `json:"tx_id"`
		DocRef string `json:"doc_ref"`
	}
	if err := DecodeStrictJSON(t.Name(), rawArgs, &args); err != nil {
		return ExecResult{}, err
	}
	if t.deps.Store == nil {
		return ExecResult{}, errors.New("storage is not initialized")
	}

	var (
		tx  storage.FeishuDocTx
		err error
	)
	if strings.TrimSpace(args.TxID) != "" {
		tx, err = t.deps.Store.GetFeishuDocTx(ctx, strings.TrimSpace(args.TxID))
	} else {
		tx, err = t.deps.Store.GetLatestFeishuDocTx(ctx, execCtx.SessionID, strings.TrimSpace(args.DocRef))
		if errors.Is(err, storage.ErrNotFound) {
			// Fallback: search globally across sessions if user asks from a new thread.
			tx, err = t.deps.Store.GetLatestFeishuDocTx(ctx, "", strings.TrimSpace(args.DocRef))
		}
	}
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return ExecResult{}, errors.New("没有找到可回滚的文档修改记录")
		}
		return ExecResult{}, err
	}
	if tx.RolledBack {
		return ExecResult{}, fmt.Errorf("事务 %s 已经回滚过了，无需重复操作", tx.ID)
	}

	updRes, err := t.deps.Executor.UpdateDoc(ctx, feishu.UpdateDocRequest{
		DocRef:    tx.DocToken,
		Command:   "overwrite",
		DocFormat: "markdown",
		Content:   tx.BackupContent,
	})
	if err != nil {
		return ExecResult{}, fmt.Errorf("rollback overwrite failed: %w", err)
	}

	_ = t.deps.Store.MarkFeishuDocTxRolledBack(ctx, tx.ID)

	out, _ := json.MarshalIndent(map[string]any{
		"status":          "rolled_back",
		"tx_id":           tx.ID,
		"document_id":     tx.DocToken,
		"restored_from":   tx.PreRevisionID,
		"new_revision_id": updRes.RevisionID,
		"summary":         tx.Summary,
		"url":             updRes.URL,
	}, "", "  ")
	return ExecResult{Output: string(out)}, nil
}

// ---------- 5. ops_reformat_doc (Zero-Loss Audit + Snapshot) ----------

type opsReformatDocTool struct{ deps FeishuToolDeps }

func (t *opsReformatDocTool) Name() string { return "ops_reformat_doc" }
func (t *opsReformatDocTool) Description() string {
	return "按新排版内容覆盖重排飞书文档，内置 0 Token 零误伤审计（强制校验原文档所有报名/活动 URL 100% 保留，且保留写前快照支持回滚）。"
}
func (t *opsReformatDocTool) Risk() RiskLevel { return RiskMutating }
func (t *opsReformatDocTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"doc_ref": {"type": "string", "description": "要重排的飞书文档 URL 或 document_id。"},
			"doc_format": {"type": "string", "enum": ["xml", "markdown"], "description": "重排后内容格式，默认 markdown。"},
			"new_content": {"type": "string", "description": "重排后的完整文档内容。"},
			"allow_url_removal": {"type": "boolean", "description": "仅当用户明确要求删除某场活动时设为 true，否则默认 false 强制 100% 保留所有原 URL。"},
			"summary": {"type": "string", "description": "重排说明。"}
		},
		"required": ["doc_ref", "new_content"],
		"additionalProperties": false
	}`)
}

func (t *opsReformatDocTool) Execute(ctx context.Context, execCtx ExecContext, rawArgs string) (ExecResult, error) {
	var args struct {
		DocRef          string `json:"doc_ref"`
		DocFormat       string `json:"doc_format"`
		NewContent      string `json:"new_content"`
		AllowURLRemoval bool   `json:"allow_url_removal"`
		Summary         string `json:"summary"`
	}
	if err := DecodeStrictJSON(t.Name(), rawArgs, &args); err != nil {
		return ExecResult{}, err
	}

	preDoc, err := t.deps.Executor.FetchDoc(ctx, args.DocRef)
	if err != nil {
		return ExecResult{}, fmt.Errorf("fetch original doc failed: %w", err)
	}

	// Zero-loss URL audit before writing.
	missingURLs := AuditMissingURLs(preDoc.Markdown, args.NewContent)
	if len(missingURLs) > 0 && !args.AllowURLRemoval {
		return ExecResult{}, &ValidationError{
			ToolName: t.Name(),
			Message:  fmt.Sprintf("零误伤核验未通过：新排版遗漏了原文档中的 %d 个链接: %s。请补齐所有链接后重试（如用户明确要求删减活动请传 allow_url_removal=true）。", len(missingURLs), strings.Join(missingURLs, ", ")),
		}
	}

	docFormat := strings.TrimSpace(args.DocFormat)
	if docFormat == "" {
		docFormat = "markdown"
	}
	updRes, err := t.deps.Executor.UpdateDoc(ctx, feishu.UpdateDocRequest{
		DocRef:    args.DocRef,
		Command:   "overwrite",
		DocFormat: docFormat,
		Content:   args.NewContent,
	})
	if err != nil {
		return ExecResult{}, err
	}

	txID := "tx_" + uuid.NewString()[:8]
	targetToken := preDoc.DocumentID
	if targetToken == "" {
		targetToken = args.DocRef
	}
	summary := strings.TrimSpace(args.Summary)
	if summary == "" {
		summary = "reformat " + preDoc.Title
	}
	if t.deps.Store != nil {
		_ = t.deps.Store.RecordFeishuDocTx(ctx, storage.FeishuDocTx{
			ID:            txID,
			SessionID:     execCtx.SessionID,
			DocToken:      targetToken,
			Action:        "reformat",
			PreRevisionID: preDoc.RevisionID,
			BackupContent: preDoc.Markdown,
			Summary:       summary,
		})
	}

	out, _ := json.MarshalIndent(map[string]any{
		"status":          "reformatted",
		"tx_id":           txID,
		"document_id":     targetToken,
		"pre_revision_id": preDoc.RevisionID,
		"new_revision_id": updRes.RevisionID,
		"urls_preserved":  len(missingURLs) == 0,
		"url":             updRes.URL,
	}, "", "  ")
	return ExecResult{Output: string(out)}, nil
}

// ---------- 6. feishu_group_notify ----------

type feishuGroupNotifyTool struct{ deps FeishuToolDeps }

func (t *feishuGroupNotifyTool) Name() string { return "feishu_group_notify" }
func (t *feishuGroupNotifyTool) Description() string {
	return "通过飞书群机器人 Webhook 发送任务完成摘要，并支持精准 @ 指定协作者（严禁 @所有人）。"
}
func (t *feishuGroupNotifyTool) Risk() RiskLevel { return RiskInteractive }
func (t *feishuGroupNotifyTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"webhook_url": {"type": "string", "description": "可选群 Webhook 地址；留空则使用 AppConfig 中配置的默认 Webhook。"},
			"title": {"type": "string", "description": "消息标题。"},
			"body": {"type": "string", "description": "正文内容（改动摘要、留空提醒、文档链接等）。"},
			"mentions": {
				"type": "array",
				"items": {
					"type": "object",
					"properties": {
						"user_id": {"type": "string"},
						"user_name": {"type": "string"}
					},
					"required": ["user_id", "user_name"]
				},
				"description": "要精准 @ 的成员列表（不可填 all）。"
			}
		},
		"required": ["body"],
		"additionalProperties": false
	}`)
}

func (t *feishuGroupNotifyTool) Execute(ctx context.Context, _ ExecContext, rawArgs string) (ExecResult, error) {
	var args struct {
		WebhookURL string           `json:"webhook_url"`
		Title      string           `json:"title"`
		Body       string           `json:"body"`
		Mentions   []feishu.Mention `json:"mentions"`
	}
	if err := DecodeStrictJSON(t.Name(), rawArgs, &args); err != nil {
		return ExecResult{}, err
	}
	webhookURL := strings.TrimSpace(args.WebhookURL)
	if webhookURL == "" && t.deps.GetConfig != nil {
		webhookURL = strings.TrimSpace(t.deps.GetConfig().Feishu.DefaultWebhook)
	}
	if webhookURL == "" {
		return ExecResult{}, &ValidationError{ToolName: t.Name(), Message: "webhook_url is required (no default_webhook configured)"}
	}
	if err := t.deps.Executor.SendWebhook(ctx, webhookURL, args.Title, args.Body, args.Mentions); err != nil {
		return ExecResult{}, err
	}
	return ExecResult{Output: `{"status":"sent"}`}, nil
}

// ---------- 7. ops_reset_context (Model-Driven Fresh Restart) ----------

type opsResetContextTool struct{ deps FeishuToolDeps }

func (t *opsResetContextTool) Name() string { return "ops_reset_context" }
func (t *opsResetContextTool) Description() string {
	return "当用户明确表示「不想要之前的结果 / 重新开始 / 清空上下文 / 换一个新活动」时调用。会将当前飞书群聊切换到全新的干净会话，彻底隔绝历史旧稿干扰；若之前已将废弃内容写入文档，应先调 feishu_doc_rollback 再调本工具。"
}
func (t *opsResetContextTool) Risk() RiskLevel { return RiskInteractive }
func (t *opsResetContextTool) ParametersSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"reason": {"type": "string", "description": "重置原因（如“用户放弃第一版，重新开始写新活动”）。"}
		},
		"additionalProperties": false
	}`)
}

func (t *opsResetContextTool) Execute(ctx context.Context, execCtx ExecContext, rawArgs string) (ExecResult, error) {
	var args struct {
		Reason string `json:"reason"`
	}
	if err := DecodeStrictJSON(t.Name(), rawArgs, &args); err != nil {
		return ExecResult{}, err
	}
	newSessionID := "feishu-fresh-" + uuid.NewString()[:8]
	rotated := false
	if t.deps.Store != nil && execCtx.SessionID != "" {
		if ok, err := t.deps.Store.RotateActiveFeishuSessionByCurrent(ctx, execCtx.SessionID, newSessionID); err == nil {
			rotated = ok
		}
	}
	out, _ := json.MarshalIndent(map[string]any{
		"status":         "context_reset",
		"old_session_id": execCtx.SessionID,
		"new_session_id": newSessionID,
		"chat_rotated":   rotated,
		"reason":         strings.TrimSpace(args.Reason),
		"hint":           "已切换至全新上下文；如果本轮还需要基于新素材重新生成文案，请仅传入新素材调用 ops_draft_three_versions，不要携带已废弃的旧稿。",
	}, "", "  ")
	return ExecResult{Output: string(out)}, nil
}

// ---------- Helpers ----------

var urlRe = regexp.MustCompile(`https?://[^\s\)\]>\"'<>]+`)

// AuditMissingURLs returns any URLs present in orig that are missing from updated.
func AuditMissingURLs(orig, updated string) []string {
	origURLs := urlRe.FindAllString(orig, -1)
	if len(origURLs) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	var missing []string
	for _, u := range origURLs {
		u = strings.TrimRight(u, ".,;!?")
		if seen[u] {
			continue
		}
		seen[u] = true
		if !strings.Contains(updated, u) {
			missing = append(missing, u)
		}
	}
	return missing
}

func extractMarkdownOutline(md string) string {
	var lines []string
	for _, ln := range strings.Split(md, "\n") {
		tr := strings.TrimSpace(ln)
		if strings.HasPrefix(tr, "#") {
			lines = append(lines, tr)
		}
	}
	if len(lines) == 0 {
		return "(文档无 Markdown 标题)"
	}
	return strings.Join(lines, "\n")
}

func extractMarkdownSection(md, query string) string {
	query = strings.TrimSpace(query)
	if query == "" {
		return extractMarkdownOutline(md)
	}
	rawLines := strings.Split(md, "\n")
	var out []string
	capturing := false
	captureLevel := 0
	for _, ln := range rawLines {
		tr := strings.TrimSpace(ln)
		if strings.HasPrefix(tr, "#") {
			lvl := headingLevel(tr)
			if capturing && lvl <= captureLevel {
				break
			}
			if !capturing && strings.Contains(strings.ToLower(tr), strings.ToLower(query)) {
				capturing = true
				captureLevel = lvl
			}
		}
		if capturing {
			out = append(out, ln)
		}
	}
	if len(out) == 0 {
		return fmt.Sprintf("未找到包含 %q 的标题章节。", query)
	}
	return strings.Join(out, "\n")
}

func extractMarkdownKeyword(md, query string) string {
	query = strings.TrimSpace(query)
	if query == "" {
		return "请提供检索关键词 query。"
	}
	rawLines := strings.Split(md, "\n")
	lq := strings.ToLower(query)
	var matches []string
	for i, ln := range rawLines {
		if strings.Contains(strings.ToLower(ln), lq) {
			matches = append(matches, fmt.Sprintf("L%d: %s", i+1, ln))
			if len(matches) >= 50 {
				break
			}
		}
	}
	if len(matches) == 0 {
		return fmt.Sprintf("未找到包含 %q 的内容。", query)
	}
	return strings.Join(matches, "\n")
}

func headingLevel(line string) int {
	n := 0
	for _, ch := range line {
		if ch == '#' {
			n++
		} else {
			break
		}
	}
	return n
}

func isNilOrEmpty(s *string) bool {
	return s == nil || strings.TrimSpace(*s) == ""
}

func stripCodeFence(s string) string {
	cleaned := strings.TrimSpace(s)
	if strings.HasPrefix(cleaned, "```") {
		cleaned = strings.TrimPrefix(cleaned, "```json")
		cleaned = strings.TrimPrefix(cleaned, "```")
		cleaned = strings.TrimSuffix(cleaned, "```")
		cleaned = strings.TrimSpace(cleaned)
	}
	return cleaned
}

func truncateStr(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "..."
}
