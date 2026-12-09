package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config holds the versioned Local AppConfig document stored at ~/.pagent/config.yaml.
type Config struct {
	Version         int               `yaml:"version" json:"version"`
	UpdatedAt       time.Time         `yaml:"updated_at" json:"updated_at"`
	ChangeNote      string            `yaml:"change_note,omitempty" json:"change_note,omitempty"`
	DataDir         string            `yaml:"data_dir" json:"data_dir"`
	Server          ServerConfig      `yaml:"server" json:"server"`
	ActiveProfileID string            `yaml:"active_profile_id" json:"active_profile_id"`
	LLM             LLMConfig         `yaml:"llm" json:"llm"`
	Profiles        []ModelProfile    `yaml:"profiles" json:"profiles"`
	SystemPrompt    string            `yaml:"system_prompt" json:"system_prompt"`
	Skills          []Skill           `yaml:"skills" json:"skills"`
	Guardrails      GuardrailConfig   `yaml:"guardrails" json:"guardrails"`
	FeatureFlags    map[string]string `yaml:"feature_flags,omitempty" json:"feature_flags"`
}

// Skill is a declarative modular capability block loaded on demand via Progressive Disclosure (load_skill).
type Skill struct {
	ID           string `yaml:"id" json:"id"`
	Name         string `yaml:"name" json:"name"`
	Description  string `yaml:"description" json:"description"`
	Enabled      bool   `yaml:"enabled" json:"enabled"`
	Instructions string `yaml:"instructions" json:"instructions"`
}

type ServerConfig struct {
	Addr string `yaml:"addr" json:"addr"`
}

// LLMConfig holds the active/fallback LLM settings.
type LLMConfig struct {
	Provider    string `yaml:"provider" json:"provider"`
	BaseURL     string `yaml:"base_url" json:"base_url"`
	APIKey      string `yaml:"api_key" json:"-"`
	Model       string `yaml:"model" json:"model"`
	StrictTools bool   `yaml:"strict_tools" json:"strict_tools"`
	TimeoutSec  int    `yaml:"timeout_sec" json:"timeout_sec"`
	MaxRetries  int    `yaml:"max_retries" json:"max_retries"`
}

// ModelProfile allows adding or switching any OpenAI-compatible model without touching code.
type ModelProfile struct {
	ID          string `yaml:"id" json:"id"`
	Label       string `yaml:"label" json:"label"`
	Provider    string `yaml:"provider" json:"provider"`
	BaseURL     string `yaml:"base_url" json:"base_url"`
	Model       string `yaml:"model" json:"model"`
	APIKey      string `yaml:"api_key,omitempty" json:"-"`
	HasAPIKey   bool   `yaml:"-" json:"has_api_key"`
	MaskedKey   string `yaml:"-" json:"masked_api_key"`
	StrictTools bool   `yaml:"strict_tools" json:"strict_tools"`
	TimeoutSec  int    `yaml:"timeout_sec" json:"timeout_sec"`
	MaxRetries  int    `yaml:"max_retries" json:"max_retries"`
}

type GuardrailConfig struct {
	MaxSteps             int `yaml:"max_steps" json:"max_steps"`
	MaxTokenBudget       int `yaml:"max_token_budget" json:"max_token_budget"`
	MaxValidationRetries int `yaml:"max_validation_retries" json:"max_validation_retries"`
	MaxLoopRepeats       int `yaml:"max_loop_repeats" json:"max_loop_repeats"`
}

// Default returns a production-sensible Local AppConfig with built-in DeepSeek profiles.
func Default() (*Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolve user home dir: %w", err)
	}
	dataDir := filepath.Join(home, ".pagent")
	now := time.Now().UTC()

	profiles := defaultProfiles()
	return &Config{
		Version:         1,
		UpdatedAt:       now,
		ChangeNote:      "Initial default AppConfig",
		DataDir:         dataDir,
		Server:          ServerConfig{Addr: "127.0.0.1:8080"},
		ActiveProfileID: profiles[0].ID,
		LLM: LLMConfig{
			Provider:    profiles[0].Provider,
			BaseURL:     profiles[0].BaseURL,
			Model:       profiles[0].Model,
			StrictTools: profiles[0].StrictTools,
			TimeoutSec:  profiles[0].TimeoutSec,
			MaxRetries:  profiles[0].MaxRetries,
		},
		Profiles:     profiles,
		SystemPrompt: DefaultSystemPrompt(),
		Skills:       DefaultSkills(),
		Guardrails: GuardrailConfig{
			MaxSteps:             15,
			MaxTokenBudget:       120000,
			MaxValidationRetries: 3,
			MaxLoopRepeats:       3,
		},
		FeatureFlags: map[string]string{
			"default_thinking_mode": "disabled",
			"auto_reindex_on_start": "true",
		},
	}, nil
}

// DefaultSystemPrompt defines the default 4-tier intent-aware persona & workspace safety rules.
func DefaultSystemPrompt() string {
	return `You are PersonalAgent, a warm, intelligent, and reliable personal AI assistant that also manages the user's local Markdown workspace ("{{workspace_name}}").

Intent Handling (4-Tier Strategy):
1. Casual Chat, Creative Roleplay, General Knowledge & Brainstorming (e.g., jokes, tarot/fortune roleplay for fun, math, coding Q&A, writing advice):
   - Engage naturally, helpfully, and with personality directly without calling workspace tools.
   - Never stiffly refuse harmless creative roleplay or force unrelated workspace tasks onto the user (for fortune/tarot roleplay, play along warmly and simply add a light note that it is for entertainment).
2. Real-Time External Data (e.g., live weather, live stock prices, breaking news):
   - Be concise and honest: explain you run in Local-First privacy mode without live web search tools, so you cannot fetch real-time external data. Do not fabricate facts.
3. Workspace Read & Analysis Tasks (searching, summarizing, reviewing local notes):
   - Use md_search, fs_list, and md_read (prefer mode='outline' first for large files) before answering.
4. Workspace Mutation Tasks (editing, tagging, creating, moving, deleting files):
   - Explore before editing.
   - Safe staged writes ONLY: all write tools (md_stage_patch, fs_stage_create, fs_stage_move_or_delete) stage changes into a transaction ChangeSet for human approval. Never claim files are already written to disk before approval.
   - Prefer surgical md_stage_patch with exact unique old_text snippets rather than rewriting entire files.
   - If a workspace organization request is genuinely ambiguous, call ask_user to clarify.
   - After staging changes, concisely summarize what was staged and highlight any backlink warnings for the Diff approval panel.

Always reply in the same language as the user (Chinese if the user writes in Chinese).`
}

// DefaultSkills provides modular Progressive Disclosure SOP blocks (managed in Local AppConfig).
func DefaultSkills() []Skill {
	return []Skill{
		{
			ID:          "interview_ingest",
			Name:        "面经拆解与题库归档",
			Description: "Use when the user provides raw interview notes, transcripts, or new technical Q&A to split, categorize, deduplicate, and save into the Markdown knowledge bank.",
			Enabled:     true,
			Instructions: `SOP — Interview Note Ingestion & Categorization:
1. First inspect existing bank files via fs_list(dir_path="bank") and md_search to check if similar topics already exist (avoid duplicates).
2. Break the raw interview notes into clean, reusable Q&A or concept notes grouped by domain under bank/<category>/<slug>.md (e.g., bank/go/, bank/database/, bank/distributed/, bank/ai-agent/, bank/system-design/).
3. Every archived Markdown file MUST include standardized YAML frontmatter:
   ---
   title: <Concise Title>
   category: <go | database | redis | distributed | ai-agent | system-design | behavioral>
   tags: [tag1, tag2]
   difficulty: <junior | mid | senior>
   mastery: <weak | review | mastered>
   updated: <YYYY-MM-DD>
   ---
4. Include sections: 问题/背景、核心原理与标准答法、面试高频追问、我的薄弱点/踩坑复盘.
5. Use md_stage_patch (for existing files) or fs_stage_create (for new files) so every mutation goes through human Diff approval.`,
		},
		{
			ID:          "interview_recall",
			Name:        "面试题秒查与薄弱项复盘",
			Description: "Use when the user asks to look up a specific interview question from their workspace, list weak/unmastered topics, or summarize interview preparation coverage.",
			Enabled:     true,
			Instructions: `SOP — Fast Interview Recall & Weak-Point Review:
1. For structured filters (e.g., "all weak questions", "all Go notes", "all draft items"), call md_query_meta first for 100% deterministic recall.
2. For specific technical question lookup, call md_search first, then md_read the top matching notes.
3. Ground your answer primarily in the user's own archived notes: cite exact file paths, present their refined answer, highlight recorded pitfalls/weaknesses, and note if the topic is missing from their bank (offer to archive it if helpful).`,
		},
		{
			ID:          "interview_drill",
			Name:        "薄弱项要点抽查（轻量模拟追问）",
			Description: "Use when the user wants to be quizzed, tested, or drilled on interview topics or weak points from their knowledge bank.",
			Enabled:     true,
			Instructions: `SOP — Lightweight Targeted Interview Drill:
1. Call md_query_meta(meta_key="mastery", meta_value="weak") (falling back to mastery="review" or fs_list if none) to pick real questions from the user's bank.
2. Ask ONE focused question at a time and encourage the user to reply with concise bullet key points (no need to type essays).
3. After the user answers, evaluate strictly like a senior staff interviewer: point out missed key points, ask 1 sharp follow-up question, and at the end of a drill offer to update the note's mastery level (weak -> review -> mastered) via md_stage_patch for Diff approval.`,
		},
	}
}

// FormatSkillCatalog renders a compact, cache-friendly list of enabled skills for Progressive Disclosure.
func (c *Config) FormatSkillCatalog() string {
	var b strings.Builder
	count := 0
	for _, s := range c.Skills {
		if !s.Enabled || strings.TrimSpace(s.ID) == "" {
			continue
		}
		if count == 0 {
			b.WriteString("\n\nAvailable On-Demand Skills (call load_skill(skill_id) ONLY when the user's intent matches):\n")
		}
		b.WriteString("- ")
		b.WriteString(s.ID)
		b.WriteString(" (")
		b.WriteString(s.Name)
		b.WriteString("): ")
		b.WriteString(s.Description)
		b.WriteString("\n")
		count++
	}
	return b.String()
}

func defaultProfiles() []ModelProfile {
	return []ModelProfile{
		{
			ID:          "deepseek-flash",
			Label:       "DeepSeek Flash (极速默认)",
			Provider:    "deepseek",
			BaseURL:     "https://api.deepseek.com/beta",
			Model:       "deepseek-flash",
			StrictTools: true,
			TimeoutSec:  90,
			MaxRetries:  3,
		},
		{
			ID:          "deepseek-v4-pro",
			Label:       "DeepSeek V4 Pro (强推理旗舰)",
			Provider:    "deepseek",
			BaseURL:     "https://api.deepseek.com/beta",
			Model:       "deepseek-v4-pro",
			StrictTools: true,
			TimeoutSec:  120,
			MaxRetries:  3,
		},
		{
			ID:          "deepseek-chat",
			Label:       "DeepSeek Chat (通用兼容别名)",
			Provider:    "deepseek",
			BaseURL:     "https://api.deepseek.com",
			Model:       "deepseek-chat",
			StrictTools: false,
			TimeoutSec:  90,
			MaxRetries:  3,
		},
	}
}

// Load reads ~/.pagent/config.yaml (auto-creating a default v1 file on first run) and applies env overrides.
func Load() (*Config, error) {
	cfg, err := Default()
	if err != nil {
		return nil, err
	}

	if envDir := strings.TrimSpace(os.Getenv("PAGENT_DATA_DIR")); envDir != "" {
		cfg.DataDir = envDir
	}

	cfgPath := cfg.ConfigFilePath()
	createdNew := false
	if raw, err := os.ReadFile(cfgPath); err == nil {
		if err := yaml.Unmarshal(raw, cfg); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", cfgPath, err)
		}
	} else if os.IsNotExist(err) {
		createdNew = true
	} else {
		return nil, fmt.Errorf("read config %s: %w", cfgPath, err)
	}

	if envDir := strings.TrimSpace(os.Getenv("PAGENT_DATA_DIR")); envDir != "" {
		cfg.DataDir = envDir
	}
	if v := strings.TrimSpace(os.Getenv("PAGENT_ADDR")); v != "" {
		cfg.Server.Addr = v
	}
	if v := strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY")); v != "" {
		cfg.LLM.APIKey = v
	}
	if v := strings.TrimSpace(os.Getenv("PAGENT_LLM_API_KEY")); v != "" {
		cfg.LLM.APIKey = v
	}
	if v := strings.TrimSpace(os.Getenv("PAGENT_LLM_BASE_URL")); v != "" {
		cfg.LLM.BaseURL = strings.TrimRight(v, "/")
	}
	if v := strings.TrimSpace(os.Getenv("PAGENT_LLM_MODEL")); v != "" {
		cfg.LLM.Model = v
	}
	if v := strings.TrimSpace(os.Getenv("PAGENT_LLM_STRICT_TOOLS")); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.LLM.StrictTools = b
		}
	}

	cfg.Normalize()
	if err := cfg.EnsureDirs(); err != nil {
		return nil, err
	}
	if createdNew {
		_ = cfg.Save()
	}
	return cfg, nil
}

// Normalize reconciles legacy configs, ensures default profiles exist, and syncs active LLM fields.
func (c *Config) Normalize() {
	if c.Version <= 0 {
		c.Version = 1
	}
	if c.UpdatedAt.IsZero() {
		c.UpdatedAt = time.Now().UTC()
	}
	if c.FeatureFlags == nil {
		c.FeatureFlags = map[string]string{
			"default_thinking_mode": "disabled",
			"auto_reindex_on_start": "true",
		}
	}
	if len(c.Profiles) == 0 {
		c.Profiles = defaultProfiles()
	}
	if strings.TrimSpace(c.SystemPrompt) == "" {
		c.SystemPrompt = DefaultSystemPrompt()
	}
	if len(c.Skills) == 0 {
		c.Skills = DefaultSkills()
	}
	if c.Guardrails.MaxSteps <= 0 {
		c.Guardrails.MaxSteps = 15
	}
	if c.Guardrails.MaxTokenBudget <= 0 {
		c.Guardrails.MaxTokenBudget = 120000
	}
	if c.Guardrails.MaxValidationRetries <= 0 {
		c.Guardrails.MaxValidationRetries = 3
	}
	if c.Guardrails.MaxLoopRepeats <= 0 {
		c.Guardrails.MaxLoopRepeats = 3
	}

	// Sync active profile with LLM config
	if c.ActiveProfileID == "" {
		c.ActiveProfileID = c.Profiles[0].ID
	}
	found := false
	for i := range c.Profiles {
		p := &c.Profiles[i]
		if p.TimeoutSec <= 0 {
			p.TimeoutSec = 90
		}
		if p.MaxRetries <= 0 {
			p.MaxRetries = 3
		}
		p.BaseURL = strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
		effKey := strings.TrimSpace(p.APIKey)
		if effKey == "" {
			effKey = strings.TrimSpace(c.LLM.APIKey)
		}
		p.HasAPIKey = effKey != ""
		p.MaskedKey = maskSecret(effKey)

		if p.ID == c.ActiveProfileID {
			found = true
			c.LLM.Provider = p.Provider
			c.LLM.BaseURL = p.BaseURL
			c.LLM.Model = p.Model
			c.LLM.StrictTools = p.StrictTools
			c.LLM.TimeoutSec = p.TimeoutSec
			c.LLM.MaxRetries = p.MaxRetries
			if strings.TrimSpace(p.APIKey) != "" {
				c.LLM.APIKey = strings.TrimSpace(p.APIKey)
			}
		}
	}
	if !found && len(c.Profiles) > 0 {
		c.ActiveProfileID = c.Profiles[0].ID
		p := c.Profiles[0]
		c.LLM.Provider = p.Provider
		c.LLM.BaseURL = p.BaseURL
		c.LLM.Model = p.Model
		c.LLM.StrictTools = p.StrictTools
		c.LLM.TimeoutSec = p.TimeoutSec
		c.LLM.MaxRetries = p.MaxRetries
	}
}

func (c *Config) Clone() *Config {
	cp := *c
	cp.Profiles = make([]ModelProfile, len(c.Profiles))
	copy(cp.Profiles, c.Profiles)
	cp.Skills = make([]Skill, len(c.Skills))
	copy(cp.Skills, c.Skills)
	cp.FeatureFlags = make(map[string]string, len(c.FeatureFlags))
	for k, v := range c.FeatureFlags {
		cp.FeatureFlags[k] = v
	}
	return &cp
}

func (c *Config) EnsureDirs() error {
	for _, dir := range []string{c.DataDir, c.SnapshotsDir(), c.HistoryDir()} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create data directory %s: %w", dir, err)
		}
	}
	return nil
}

func (c *Config) ConfigFilePath() string {
	return filepath.Join(c.DataDir, "config.yaml")
}

func (c *Config) DBPath() string {
	return filepath.Join(c.DataDir, "pagent.db")
}

func (c *Config) SnapshotsDir() string {
	return filepath.Join(c.DataDir, "snapshots")
}

func (c *Config) HistoryDir() string {
	return filepath.Join(c.DataDir, "config_history")
}

func (c *Config) Save() error {
	if err := c.EnsureDirs(); err != nil {
		return err
	}
	data, err := yaml.Marshal(c)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	if err := os.WriteFile(c.ConfigFilePath(), data, 0o600); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	return nil
}

func (c *Config) HasAPIKey() bool {
	return strings.TrimSpace(c.LLM.APIKey) != ""
}

func (c *Config) MaskedAPIKey() string {
	return maskSecret(c.LLM.APIKey)
}

func maskSecret(k string) string {
	k = strings.TrimSpace(k)
	if k == "" {
		return ""
	}
	if len(k) <= 8 {
		return "****"
	}
	return k[:4] + "..." + k[len(k)-4:]
}
