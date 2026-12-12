package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/2945979144/PersonalAgent/internal/agent"
	"github.com/2945979144/PersonalAgent/internal/config"
	"github.com/2945979144/PersonalAgent/internal/feishu"
	"github.com/2945979144/PersonalAgent/internal/llm"
	"github.com/2945979144/PersonalAgent/internal/server"
	"github.com/2945979144/PersonalAgent/internal/storage"
	"github.com/2945979144/PersonalAgent/internal/tool"
)

func main() {
	addrFlag := flag.String("addr", "", "HTTP listen address (overrides config, default 127.0.0.1:8080)")
	openApp := flag.Bool("app", false, "Open the workbench in a standalone borderless browser app window")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	if *addrFlag != "" {
		cfg.Server.Addr = *addrFlag
	}

	cfgMgr := config.NewManager(cfg)

	store, err := storage.Open(cfg.DBPath())
	if err != nil {
		log.Fatalf("open sqlite store: %v", err)
	}
	defer store.Close()

	buildProvider := func(c *config.Config) llm.Provider {
		return llm.NewDeepSeekClient(
			c.LLM.BaseURL,
			c.LLM.APIKey,
			c.LLM.Model,
			c.LLM.StrictTools,
			c.LLM.TimeoutSec,
			c.LLM.MaxRetries,
		)
	}

	var providerMu sync.RWMutex
	activeProvider := buildProvider(cfg)
	getProvider := func() llm.Provider {
		providerMu.RLock()
		defer providerMu.RUnlock()
		return activeProvider
	}

	feishuExec := feishu.NewCLIExecutor(cfg.Feishu.LarkCLIPath)

	registry := tool.NewRegistry()
	tool.RegisterBuiltins(registry, func() []config.Skill {
		return cfgMgr.Get().Skills
	})
	tool.RegisterFeishuTools(registry, tool.FeishuToolDeps{
		Executor:    feishuExec,
		Store:       store,
		GetConfig:   cfgMgr.Get,
		GetProvider: getProvider,
	})

	orch := agent.NewOrchestrator(cfg, store, registry, activeProvider)
	wsBot := feishu.NewWSBot(store, &orchRunnerAdapter{orch: orch, store: store})
	wsBot.Start(cfg.Feishu)

	cfgMgr.OnChange(func(next *config.Config) {
		p := buildProvider(next)
		providerMu.Lock()
		activeProvider = p
		providerMu.Unlock()

		feishuExec.BinPath = next.Feishu.LarkCLIPath
		orch.UpdateConfig(next, p)
		wsBot.Start(next.Feishu)
		log.Printf("[AppConfig] Hot-reloaded v%d -> profile=%s model=%s (%s) feishu_ws=%v",
			next.Version, next.ActiveProfileID, next.LLM.Model, next.LLM.BaseURL, next.Feishu.Enabled)
	})

	srv := server.New(cfgMgr, store, orch)

	httpServer := &http.Server{
		Addr:              cfg.Server.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	url := "http://" + cfg.Server.Addr
	fmt.Printf("===================================================\n")
	fmt.Printf("  PersonalAgent Runtime (常工 · 私域运营 Agent)\n")
	fmt.Printf("  URL      : %s\n", url)
	fmt.Printf("  Model    : %s (%s)\n", cfg.LLM.Model, cfg.LLM.BaseURL)
	fmt.Printf("  Data Dir : %s\n", cfg.DataDir)
	if !cfg.HasAPIKey() {
		fmt.Printf("  Notice   : DEEPSEEK_API_KEY not set yet (configure via UI Settings or env)\n")
	}
	fmt.Printf("===================================================\n")

	if *openApp {
		go func() {
			time.Sleep(500 * time.Millisecond)
			launchStandaloneWindow(url)
		}()
	}

	go func() {
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server error: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	log.Println("Shutting down PersonalAgent gracefully...")
	wsBot.Stop()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
}

func launchStandaloneWindow(url string) {
	if runtime.GOOS == "windows" {
		for _, browser := range []string{"msedge", "chrome"} {
			if path, err := exec.LookPath(browser); err == nil {
				_ = exec.Command(path, "--app="+url).Start()
				return
			}
		}
		_ = exec.Command("cmd", "/c", "start", url).Start()
		return
	}
	if runtime.GOOS == "darwin" {
		_ = exec.Command("open", url).Start()
		return
	}
	_ = exec.Command("xdg-open", url).Start()
}

type orchRunnerAdapter struct {
	orch  *agent.Orchestrator
	store *storage.Store
}

func (a *orchRunnerAdapter) RunSync(ctx context.Context, sessionID, userText string) (string, error) {
	run, err := a.orch.StartRun(ctx, sessionID, userText, "disabled")
	if err != nil {
		return "", err
	}
	replay, ch, closed, unsub := a.orch.EventBus().Subscribe(run.ID)
	defer unsub()

	var contentBuf strings.Builder
	var pendingQ, runErr string

	consume := func(ev agent.Event) bool {
		switch ev.Type {
		case agent.EventContentDelta:
			if m, ok := ev.Payload.(map[string]any); ok {
				if d, ok := m["delta"].(string); ok {
					contentBuf.WriteString(d)
				}
			}
		case agent.EventUserInputRequired:
			if m, ok := ev.Payload.(map[string]any); ok {
				switch v := m["question"].(type) {
				case string:
					pendingQ = v
				case json.RawMessage:
					pendingQ = string(v)
				case []byte:
					pendingQ = string(v)
				}
			}
		case agent.EventRunError:
			if m, ok := ev.Payload.(map[string]any); ok {
				if e, ok := m["error"].(string); ok {
					runErr = e
				}
			}
			return true
		case agent.EventRunDone:
			return true
		}
		return false
	}

	finished := false
	for _, ev := range replay {
		if consume(ev) {
			finished = true
			break
		}
	}
	for !finished && !closed {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case ev, ok := <-ch:
			if !ok {
				finished = true
				break
			}
			if consume(ev) {
				finished = true
			}
		}
	}

	if runErr != "" {
		return "", errors.New(runErr)
	}
	var parts []string
	if out := strings.TrimSpace(contentBuf.String()); out != "" {
		parts = append(parts, out)
	}
	if pendingQ != "" {
		var q struct {
			Question string   `json:"question"`
			Options  []string `json:"options"`
		}
		if err := json.Unmarshal([]byte(pendingQ), &q); err == nil && q.Question != "" {
			var b strings.Builder
			b.WriteString(q.Question)
			for i, opt := range q.Options {
				b.WriteString(fmt.Sprintf("\n%d. %s", i+1, opt))
			}
			parts = append(parts, b.String())
		} else {
			parts = append(parts, pendingQ)
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "\n\n"), nil
	}
	if msgs, err := a.store.ListMessages(ctx, sessionID); err == nil {
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == "assistant" && strings.TrimSpace(msgs[i].Content) != "" {
				return strings.TrimSpace(msgs[i].Content), nil
			}
		}
	}
	return "已处理完成。", nil
}
