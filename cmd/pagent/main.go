package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/2945979144/PersonalAgent/internal/agent"
	"github.com/2945979144/PersonalAgent/internal/config"
	"github.com/2945979144/PersonalAgent/internal/indexer"
	"github.com/2945979144/PersonalAgent/internal/llm"
	"github.com/2945979144/PersonalAgent/internal/server"
	"github.com/2945979144/PersonalAgent/internal/storage"
	"github.com/2945979144/PersonalAgent/internal/tool"
	"github.com/2945979144/PersonalAgent/internal/tx"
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

	idx := indexer.New(store)
	txEngine := tx.NewEngine(store, idx, cfg.SnapshotsDir())
	registry := tool.NewRegistry()
	tool.RegisterBuiltins(registry, store, idx, txEngine, func() []config.Skill {
		return cfgMgr.Get().Skills
	})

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

	orch := agent.NewOrchestrator(cfg, store, idx, txEngine, registry, buildProvider(cfg))
	cfgMgr.OnChange(func(next *config.Config) {
		orch.UpdateConfig(next, buildProvider(next))
		log.Printf("[AppConfig] Hot-reloaded v%d -> profile=%s model=%s (%s)", next.Version, next.ActiveProfileID, next.LLM.Model, next.LLM.BaseURL)
	})

	srv := server.New(cfgMgr, store, idx, orch)

	httpServer := &http.Server{
		Addr:              cfg.Server.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	url := "http://" + cfg.Server.Addr
	fmt.Printf("===================================================\n")
	fmt.Printf("  PersonalAgent Workbench (Local-First Go Runtime)\n")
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
