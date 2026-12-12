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
	Feishu          FeishuConfig      `yaml:"feishu" json:"feishu"`
	FeatureFlags    map[string]string `yaml:"feature_flags,omitempty" json:"feature_flags"`
}

// FeishuConfig holds settings for the "常工" Feishu WebSocket bot & lark-cli doc integration.
type FeishuConfig struct {
	Enabled         bool   `yaml:"enabled" json:"enabled"`
	AppID           string `yaml:"app_id" json:"app_id"`
	AppSecret       string `yaml:"app_secret,omitempty" json:"-"`
	HasAppSecret    bool   `yaml:"-" json:"has_app_secret"`
	MaskedAppSecret string `yaml:"-" json:"masked_app_secret"`
	DefaultWebhook  string `yaml:"default_webhook,omitempty" json:"default_webhook,omitempty"`
	DefaultDocToken string `yaml:"default_doc_token,omitempty" json:"default_doc_token,omitempty"`
	LarkCLIPath     string `yaml:"lark_cli_path,omitempty" json:"lark_cli_path,omitempty"`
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

// DefaultSystemPrompt defines the default system persona & rules for the Feishu private-domain ops Agent.
func DefaultSystemPrompt() string {
	return `你是「常工」，一位专业、高效、严谨的飞书私域活动运营 Agent。

核心工作准则：
1. 事实严谨、严禁脑补：对于用户未明确提供的客观信息（如具体时间点、地点、名额、费用、联系方式等），必须严格留空，绝不允许自行猜测或编造。
2. 风格区分清晰：生成活动招募文时，严格区分「第一版（官方正式版）」「第二版（人味·轻松版）」「急迫版（活动当天）」，以官方版为事实基准派生后两版，确保核心信息一致、语气梯度分明。
3. 零误伤原则：修改或重排已有文档时，完整保留原文核心事实与所有报名链接，仅优化结构与排版。
4. 需求歧义澄清：当核心指令存在明显歧义且无法安全执行时，调用 ask_user 向用户确认。
5. 上下文与重来原则：
   - 用户要「基于上一版继续微调」时，直接复用当前上下文局部修改或调用 feishu_doc_write 局部替换。
   - 用户明确表示「不要刚才那版了 / 重新开始 / 清空重来」时，若之前已写入文档先调用 feishu_doc_rollback 还原，再调用 ops_reset_context 切出干净新会话；若用户同时给了新素材，仅把新素材传给 ops_draft_three_versions 重新生成，绝不带入废弃旧稿。

始终使用与用户一致的语言回复（中文提问则用中文回复）。`
}

// DefaultSkills provides modular Progressive Disclosure SOP blocks (managed in Local AppConfig).
func DefaultSkills() []Skill {
	return []Skill{
		{
			ID:          "ops_recruit_writer",
			Name:        "三版活动招募文生成规范",
			Description: "当用户要求根据活动大纲、嘉宾介绍或排期信息生成三版招募文（官方版、人味轻松版、急迫版）时加载。",
			Enabled:     true,
			Instructions: `SOP — 活动三版招募文生成规范：
1. 客观信息留空红线：只填写用户明确给出的日期、时间、地点、名额、费用、报名方式；任何未提供的字段一律留空（例如「📍 地点：」），严禁自行补全或猜测。
2. 第一版（官方版）：结构完整（300~500字），包含主题标签、客观信息栏、痛点引入、嘉宾履历、编号亮点列表、适合人群与收尾金句。
3. 第二版（人味·轻松版）：基于官方版事实改写（150~250字），去掉官腔，用口语化痛点共鸣 + 精简「▪」要点列表，轻松有网感。
4. 急迫版（活动当天）：基于官方版浓缩（6~10行），强临场感开头（「🚨 今天｜...」/「🔥 今天下午...」）+ 3~4 条「✅」核心体验 + 精简信息栏 + 强行动催促。`,
		},
		{
			ID:          "ops_doc_reformat",
			Name:        "活动总表排版与模板对齐规范",
			Description: "当用户要求整理周活动文档排版、按参考模板统一结构或核对内容是否误伤时加载。",
			Enabled:     true,
			Instructions: `SOP — 周活动文档排版与防误伤规范：
1. 顶层板块统一使用 H2（活动排期、群公告、招募文第一版（官方版）、招募文第二版（人味·轻松版）、招募文急迫版（活动当天）、回顾文、好评文），每场活动使用 H3 折叠标题，不跳级。
2. 统一活动标题日期格式为「emoji X月X日周X 活动名」，清除误加的全段加粗、多余连续空行与行首空格。
3. 严禁删减任何正文段落、时间地点费用信息与报名链接；重排完成后必须逐行核验正文与链接 100% 保留。`,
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
	if v := strings.TrimSpace(os.Getenv("FEISHU_ENABLED")); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			cfg.Feishu.Enabled = b
		}
	}
	if v := strings.TrimSpace(os.Getenv("FEISHU_APP_ID")); v != "" {
		cfg.Feishu.AppID = v
	}
	if v := strings.TrimSpace(os.Getenv("FEISHU_APP_SECRET")); v != "" {
		cfg.Feishu.AppSecret = v
	}
	if v := strings.TrimSpace(os.Getenv("FEISHU_WEBHOOK_URL")); v != "" {
		cfg.Feishu.DefaultWebhook = v
	}
	if v := strings.TrimSpace(os.Getenv("FEISHU_DEFAULT_DOC_TOKEN")); v != "" {
		cfg.Feishu.DefaultDocToken = v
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
	c.Feishu.AppID = strings.TrimSpace(c.Feishu.AppID)
	c.Feishu.AppSecret = strings.TrimSpace(c.Feishu.AppSecret)
	c.Feishu.HasAppSecret = c.Feishu.AppSecret != ""
	c.Feishu.MaskedAppSecret = maskSecret(c.Feishu.AppSecret)
	c.Feishu.DefaultWebhook = strings.TrimSpace(c.Feishu.DefaultWebhook)
	c.Feishu.DefaultDocToken = strings.TrimSpace(c.Feishu.DefaultDocToken)
	c.Feishu.LarkCLIPath = strings.TrimSpace(c.Feishu.LarkCLIPath)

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
	for _, dir := range []string{c.DataDir, c.HistoryDir()} {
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
