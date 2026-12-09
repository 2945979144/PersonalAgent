package config

import (
	"os"
	"testing"
)

func TestManager_PublishReloadAndRollback(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PAGENT_DATA_DIR", dir)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, err := os.Stat(cfg.ConfigFilePath()); err != nil {
		t.Fatalf("expected auto-created config.yaml on first startup: %v", err)
	}

	mgr := NewManager(cfg)
	var notifiedVersion int
	mgr.OnChange(func(c *Config) {
		notifiedVersion = c.Version
	})

	// Publish v2 with a custom model profile and updated guardrails
	v2, err := mgr.Publish(PublishInput{
		ChangeNote:      "Add custom model profile",
		ActiveProfileID: "my-custom",
		GlobalAPIKey:    "sk-test-1234567890",
		Profiles: []ProfilePublishItem{
			{
				ID:          "deepseek-flash",
				Label:       "DeepSeek Flash",
				Provider:    "deepseek",
				BaseURL:     "https://api.deepseek.com/beta",
				Model:       "deepseek-flash",
				StrictTools: true,
			},
			{
				ID:          "my-custom",
				Label:       "My Custom Model",
				Provider:    "openai-compatible",
				BaseURL:     "https://api.deepseek.com",
				Model:       "deepseek-chat",
				StrictTools: false,
			},
		},
		Guardrails: GuardrailConfig{
			MaxSteps:             20,
			MaxTokenBudget:       200000,
			MaxValidationRetries: 4,
			MaxLoopRepeats:       3,
		},
		FeatureFlags: map[string]string{"default_thinking_mode": "enabled"},
	})
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if v2.Version != 2 || notifiedVersion != 2 || v2.LLM.Model != "deepseek-chat" || v2.Guardrails.MaxSteps != 20 {
		t.Fatalf("unexpected v2: %+v notified=%d", v2, notifiedVersion)
	}

	// Reload from disk
	reloaded, err := mgr.Reload()
	if err != nil || reloaded.LLM.Model != "deepseek-chat" || !reloaded.HasAPIKey() {
		t.Fatalf("Reload failed: %+v err=%v", reloaded, err)
	}

	// History should contain v2 and v1
	hist, err := mgr.ListHistory()
	if err != nil || len(hist) < 2 {
		t.Fatalf("expected >=2 history snapshots, got %+v err=%v", hist, err)
	}

	// Rollback to v1 creates v3 with v1 settings
	v3, err := mgr.Rollback(1)
	if err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if v3.Version != 3 || v3.LLM.Model != "deepseek-flash" {
		t.Fatalf("expected v3 restored to deepseek-flash, got %+v", v3)
	}
}
