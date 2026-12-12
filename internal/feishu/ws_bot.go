package feishu

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkdispatcher "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"

	"github.com/2945979144/PersonalAgent/internal/config"
	"github.com/2945979144/PersonalAgent/internal/storage"
)

var mentionPlaceholderRe = regexp.MustCompile(`@_user_\d+\s*`)

// AgentRunner decouples WSBot from internal/agent to avoid circular imports.
type AgentRunner interface {
	RunSync(ctx context.Context, sessionID, userText string) (string, error)
}

// WSBot manages a local Feishu WebSocket long connection (oapi-sdk-go/v3) that routes
// group @常工 and P2P messages directly into the PersonalAgent Orchestrator.
type WSBot struct {
	store  *storage.Store
	runner AgentRunner

	mu      sync.Mutex
	cancel  context.CancelFunc
	running bool
	appID   string
}

func NewWSBot(store *storage.Store, runner AgentRunner) *WSBot {
	return &WSBot{
		store:  store,
		runner: runner,
	}
}

// Start launches the WebSocket client in a background goroutine if Feishu is enabled and configured.
func (b *WSBot) Start(cfg config.FeishuConfig) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.stopLocked()

	if !cfg.Enabled || strings.TrimSpace(cfg.AppID) == "" || strings.TrimSpace(cfg.AppSecret) == "" {
		log.Printf("[FeishuWS] Disabled or missing app_id/app_secret (configure in AppConfig UI or FEISHU_APP_ID/FEISHU_APP_SECRET env)")
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.running = true
	b.appID = cfg.AppID

	apiClient := lark.NewClient(cfg.AppID, cfg.AppSecret)

	eventHandler := larkdispatcher.NewEventDispatcher("", "").
		OnP2MessageReceiveV1(func(evCtx context.Context, event *larkim.P2MessageReceiveV1) error {
			return b.handleMessageEvent(evCtx, apiClient, event)
		}).
		OnP2MessageReadV1(func(_ context.Context, _ *larkim.P2MessageReadV1) error {
			// Ignore read receipts cleanly without SDK "not found handler" noise.
			return nil
		})

	wsClient := larkws.NewClient(
		cfg.AppID,
		cfg.AppSecret,
		larkws.WithEventHandler(eventHandler),
		larkws.WithLogLevel(larkcore.LogLevelInfo),
	)

	go func() {
		log.Printf("[FeishuWS] Connecting long-lived WebSocket for AppID=%s ...", cfg.AppID)
		if err := wsClient.Start(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("[FeishuWS] WebSocket stopped with error: %v", err)
		} else {
			log.Printf("[FeishuWS] WebSocket stopped cleanly.")
		}
	}()
}

// Stop gracefully closes the active WebSocket connection.
func (b *WSBot) Stop() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopLocked()
}

func (b *WSBot) stopLocked() {
	if b.cancel != nil {
		b.cancel()
		b.cancel = nil
	}
	b.running = false
}

func (b *WSBot) handleMessageEvent(ctx context.Context, apiClient *lark.Client, event *larkim.P2MessageReceiveV1) error {
	if event == nil || event.Event == nil || event.Event.Message == nil {
		return nil
	}

	// Ignore messages from bots/apps to prevent self-reply loops.
	if event.Event.Sender != nil && event.Event.Sender.SenderType != nil && *event.Event.Sender.SenderType == "app" {
		return nil
	}

	msg := event.Event.Message
	messageID := deref(msg.MessageId)
	chatID := deref(msg.ChatId)
	chatType := deref(msg.ChatType)
	msgType := deref(msg.MessageType)
	rootID := deref(msg.RootId)
	rawContent := deref(msg.Content)

	var senderOpenID string
	if event.Event.Sender != nil && event.Event.Sender.SenderId != nil {
		senderOpenID = deref(event.Event.Sender.SenderId.OpenId)
	}

	// In group chats, only respond when explicitly mentioned.
	if chatType == "group" && len(msg.Mentions) == 0 {
		return nil
	}

	// Idempotent deduplication via SQLite (guards against Feishu event redeliveries).
	claimed, err := b.store.TryClaimFeishuEvent(ctx, messageID, chatID, senderOpenID)
	if err != nil {
		log.Printf("[FeishuWS] Dedup check error for %s: %v", messageID, err)
		return nil
	}
	if !claimed {
		log.Printf("[FeishuWS] Duplicate event ignored: %s", messageID)
		return nil
	}

	if msgType != "text" {
		go b.replyText(apiClient, messageID, "当前 Phase 1 仅支持纯文字指令哦～请把活动素材或修改需求以文字形式发给我。")
		return nil
	}

	userText := extractCleanText(rawContent)
	if userText == "" {
		return nil
	}

	// Dispatch asynchronously so the WebSocket ACK returns immediately (<100ms).
	go b.processMessageAsync(apiClient, messageID, chatID, chatType, rootID, senderOpenID, userText)
	return nil
}

func (b *WSBot) processMessageAsync(apiClient *lark.Client, messageID, chatID, chatType, rootID, senderOpenID, userText string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// 1. Immediate 👀 reaction acknowledgement.
	b.addEyesReaction(ctx, apiClient, messageID)

	// 2. Route to the chat's active session pointer (rotatable via ops_reset_context).
	//    Always keep P2P and replies to existing chat messages in the same active session
	//    so clicking "Reply" in Feishu never causes a split-brain empty session.
	sessionID, err := b.store.GetActiveFeishuSession(ctx, chatID)
	if errors.Is(err, storage.ErrNotFound) || sessionID == "" {
		sessionID = "feishu-chat-" + chatID + "-" + uuid.NewString()[:6]
		_ = b.store.SetActiveFeishuSession(ctx, chatID, sessionID)
	}
	log.Printf("[FeishuWS] Recv chat_type=%s chat=%s msg=%s root=%s -> session=%s text=%q",
		chatType, chatID, messageID, rootID, sessionID, userText)
	if _, err := b.store.GetSession(ctx, sessionID); errors.Is(err, storage.ErrNotFound) {
		title := "飞书群聊 · " + chatID
		if len(title) > 36 {
			title = title[:36]
		}
		if createErr := b.store.CreateSession(ctx, storage.Session{
			ID:           sessionID,
			Title:        title,
			ThinkingMode: "disabled",
		}); createErr != nil {
			log.Printf("[FeishuWS] CreateSession failed for %s: %v", sessionID, createErr)
			b.replyText(apiClient, messageID, fmt.Sprintf("创建会话失败：%v", createErr))
			return
		}
	}

	// 3. Execute Agent FSM run and reply in-thread.
	start := time.Now()
	reply, err := b.runner.RunSync(ctx, sessionID, userText)
	if err != nil {
		log.Printf("[FeishuWS] Run failed session=%s dur=%s err=%v", sessionID, time.Since(start).Round(time.Millisecond), err)
		b.replyText(apiClient, messageID, fmt.Sprintf("执行遇到错误：%v", err))
		return
	}
	reply = strings.TrimSpace(reply)
	if reply == "" {
		reply = "已处理完成。"
	}
	log.Printf("[FeishuWS] Reply session=%s dur=%s len=%d", sessionID, time.Since(start).Round(time.Millisecond), len([]rune(reply)))
	b.replyText(apiClient, messageID, reply)
}

func (b *WSBot) addEyesReaction(ctx context.Context, apiClient *lark.Client, messageID string) {
	req := larkim.NewCreateMessageReactionReqBuilder().
		MessageId(messageID).
		Body(larkim.NewCreateMessageReactionReqBodyBuilder().
			ReactionType(larkim.NewEmojiBuilder().EmojiType("EYES").Build()).
			Build()).
		Build()
	resp, err := apiClient.Im.V1.MessageReaction.Create(ctx, req)
	if err != nil || !resp.Success() {
		log.Printf("[FeishuWS] Eyes reaction skipped for %s (err=%v)", messageID, err)
	}
}

func (b *WSBot) replyText(apiClient *lark.Client, messageID, text string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	payload, _ := json.Marshal(map[string]string{"text": text})
	req := larkim.NewReplyMessageReqBuilder().
		MessageId(messageID).
		Body(larkim.NewReplyMessageReqBodyBuilder().
			MsgType("text").
			Content(string(payload)).
			Build()).
		Build()

	resp, err := apiClient.Im.V1.Message.Reply(ctx, req)
	if err != nil {
		log.Printf("[FeishuWS] Reply error for %s: %v", messageID, err)
		return
	}
	if !resp.Success() {
		log.Printf("[FeishuWS] Reply failed code=%d msg=%s", resp.Code, resp.Msg)
	}
}

func extractCleanText(rawJSON string) string {
	var body struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &body); err != nil {
		return strings.TrimSpace(rawJSON)
	}
	cleaned := mentionPlaceholderRe.ReplaceAllString(body.Text, "")
	return strings.TrimSpace(cleaned)
}

func formatAskUserReply(raw string) string {
	var q struct {
		Question string   `json:"question"`
		Options  []string `json:"options"`
	}
	if err := json.Unmarshal([]byte(raw), &q); err != nil || q.Question == "" {
		return raw
	}
	var b strings.Builder
	b.WriteString("需要跟你确认一下：\n")
	b.WriteString(q.Question)
	if len(q.Options) > 0 {
		b.WriteString("\n")
		for i, opt := range q.Options {
			b.WriteString(fmt.Sprintf("%d. %s\n", i+1, opt))
		}
	}
	return strings.TrimSpace(b.String())
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
