package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

type HistoryEntry struct {
	Version         int       `json:"version"`
	UpdatedAt       time.Time `json:"updated_at"`
	ChangeNote      string    `json:"change_note"`
	ActiveProfileID string    `json:"active_profile_id"`
	ActiveModel     string    `json:"active_model"`
	ProfileCount    int       `json:"profile_count"`
}

// PublishInput represents a new AppConfig revision submitted from the AppConfig UI or API.
type PublishInput struct {
	ChangeNote      string               `json:"change_note"`
	ActiveProfileID string               `json:"active_profile_id"`
	GlobalAPIKey    string               `json:"global_api_key,omitempty"`
	Profiles        []ProfilePublishItem `json:"profiles"`
	SystemPrompt    string               `json:"system_prompt"`
	Skills          []Skill              `json:"skills"`
	Guardrails      GuardrailConfig      `json:"guardrails"`
	Feishu          *FeishuPublishInput  `json:"feishu,omitempty"`
	FeatureFlags    map[string]string    `json:"feature_flags"`
}

type FeishuPublishInput struct {
	Enabled         bool   `json:"enabled"`
	AppID           string `json:"app_id"`
	AppSecret       string `json:"app_secret,omitempty"` // empty keeps existing secret
	DefaultWebhook  string `json:"default_webhook,omitempty"`
	DefaultDocToken string `json:"default_doc_token,omitempty"`
	LarkCLIPath     string `json:"lark_cli_path,omitempty"`
}

type ProfilePublishItem struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Provider    string `json:"provider"`
	BaseURL     string `json:"base_url"`
	Model       string `json:"model"`
	APIKey      string `json:"api_key,omitempty"` // empty keeps existing profile key
	StrictTools bool   `json:"strict_tools"`
	TimeoutSec  int    `json:"timeout_sec"`
	MaxRetries  int    `json:"max_retries"`
}

// Manager provides AWS-AppConfig-like local dynamic configuration management:
// startup auto-load, versioned publishing, on-disk snapshots, rollback, manual reload, and hot-swap hooks.
type Manager struct {
	mu       sync.RWMutex
	current  *Config
	onChange []func(*Config)
}

func NewManager(initial *Config) *Manager {
	initial.Normalize()
	m := &Manager{current: initial.Clone()}
	// Ensure initial version snapshot exists on disk
	_ = m.writeHistorySnapshot(m.current)
	return m
}

func (m *Manager) OnChange(fn func(*Config)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onChange = append(m.onChange, fn)
}

// Get returns a concurrency-safe snapshot of the currently active AppConfig.
func (m *Manager) Get() *Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.current.Clone()
}

// Publish validates, increments Version, archives a YAML snapshot, writes ~/.pagent/config.yaml, and notifies subscribers.
func (m *Manager) Publish(in PublishInput) (*Config, error) {
	m.mu.Lock()

	next := m.current.Clone()
	oldProfileKeys := make(map[string]string, len(m.current.Profiles))
	for _, p := range m.current.Profiles {
		oldProfileKeys[p.ID] = p.APIKey
	}

	if strings.TrimSpace(in.GlobalAPIKey) != "" {
		next.LLM.APIKey = strings.TrimSpace(in.GlobalAPIKey)
	}

	if len(in.Profiles) > 0 {
		seen := make(map[string]bool)
		profiles := make([]ModelProfile, 0, len(in.Profiles))
		for _, pi := range in.Profiles {
			id := strings.TrimSpace(pi.ID)
			model := strings.TrimSpace(pi.Model)
			baseURL := strings.TrimRight(strings.TrimSpace(pi.BaseURL), "/")
			if id == "" || model == "" || baseURL == "" {
				m.mu.Unlock()
				return nil, fmt.Errorf("profile id, model, and base_url are required")
			}
			if seen[id] {
				m.mu.Unlock()
				return nil, fmt.Errorf("duplicate profile id: %s", id)
			}
			seen[id] = true

			key := strings.TrimSpace(pi.APIKey)
			if key == "" {
				key = oldProfileKeys[id]
			}
			label := strings.TrimSpace(pi.Label)
			if label == "" {
				label = model
			}
			provider := strings.TrimSpace(pi.Provider)
			if provider == "" {
				provider = "openai-compatible"
			}
			profiles = append(profiles, ModelProfile{
				ID:          id,
				Label:       label,
				Provider:    provider,
				BaseURL:     baseURL,
				Model:       model,
				APIKey:      key,
				StrictTools: pi.StrictTools,
				TimeoutSec:  pi.TimeoutSec,
				MaxRetries:  pi.MaxRetries,
			})
		}
		next.Profiles = profiles
	}

	if strings.TrimSpace(in.ActiveProfileID) != "" {
		next.ActiveProfileID = strings.TrimSpace(in.ActiveProfileID)
	}
	if strings.TrimSpace(in.SystemPrompt) != "" {
		next.SystemPrompt = in.SystemPrompt
	}
	if in.Skills != nil {
		seenSkill := make(map[string]bool)
		skills := make([]Skill, 0, len(in.Skills))
		for _, sk := range in.Skills {
			id := strings.TrimSpace(sk.ID)
			if id == "" {
				m.mu.Unlock()
				return nil, fmt.Errorf("skill id must not be empty")
			}
			if seenSkill[id] {
				m.mu.Unlock()
				return nil, fmt.Errorf("duplicate skill id: %s", id)
			}
			seenSkill[id] = true
			name := strings.TrimSpace(sk.Name)
			if name == "" {
				name = id
			}
			skills = append(skills, Skill{
				ID:           id,
				Name:         name,
				Description:  strings.TrimSpace(sk.Description),
				Enabled:      sk.Enabled,
				Instructions: strings.TrimSpace(sk.Instructions),
			})
		}
		next.Skills = skills
	}
	if in.Guardrails.MaxSteps > 0 {
		next.Guardrails.MaxSteps = in.Guardrails.MaxSteps
	}
	if in.Guardrails.MaxTokenBudget > 0 {
		next.Guardrails.MaxTokenBudget = in.Guardrails.MaxTokenBudget
	}
	if in.Guardrails.MaxValidationRetries > 0 {
		next.Guardrails.MaxValidationRetries = in.Guardrails.MaxValidationRetries
	}
	if in.Guardrails.MaxLoopRepeats > 0 {
		next.Guardrails.MaxLoopRepeats = in.Guardrails.MaxLoopRepeats
	}
	if in.Feishu != nil {
		next.Feishu.Enabled = in.Feishu.Enabled
		next.Feishu.AppID = strings.TrimSpace(in.Feishu.AppID)
		if sec := strings.TrimSpace(in.Feishu.AppSecret); sec != "" {
			next.Feishu.AppSecret = sec
		}
		next.Feishu.DefaultWebhook = strings.TrimSpace(in.Feishu.DefaultWebhook)
		next.Feishu.DefaultDocToken = strings.TrimSpace(in.Feishu.DefaultDocToken)
		next.Feishu.LarkCLIPath = strings.TrimSpace(in.Feishu.LarkCLIPath)
	}
	if in.FeatureFlags != nil {
		next.FeatureFlags = make(map[string]string, len(in.FeatureFlags))
		for k, v := range in.FeatureFlags {
			if tk := strings.TrimSpace(k); tk != "" {
				next.FeatureFlags[tk] = strings.TrimSpace(v)
			}
		}
	}

	next.Version = m.current.Version + 1
	next.UpdatedAt = time.Now().UTC()
	next.ChangeNote = strings.TrimSpace(in.ChangeNote)
	if next.ChangeNote == "" {
		next.ChangeNote = fmt.Sprintf("Published v%d (%s)", next.Version, next.ActiveProfileID)
	}
	next.Normalize()

	if err := next.Save(); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	_ = m.writeHistorySnapshot(next)

	m.current = next
	snap := next.Clone()
	hooks := append([]func(*Config){}, m.onChange...)
	m.mu.Unlock()

	for _, fn := range hooks {
		fn(snap.Clone())
	}
	return snap, nil
}

// Reload actively re-reads ~/.pagent/config.yaml from disk and hot-applies it.
func (m *Manager) Reload() (*Config, error) {
	m.mu.Lock()
	dataDir := m.current.DataDir
	cfgPath := m.current.ConfigFilePath()
	prevKey := m.current.LLM.APIKey
	m.mu.Unlock()

	fresh, err := Default()
	if err != nil {
		return nil, err
	}
	fresh.DataDir = dataDir
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return nil, fmt.Errorf("reload %s: %w", cfgPath, err)
	}
	if err := yaml.Unmarshal(raw, fresh); err != nil {
		return nil, fmt.Errorf("parse %s: %w", cfgPath, err)
	}
	fresh.DataDir = dataDir
	if fresh.LLM.APIKey == "" {
		if envKey := strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY")); envKey != "" {
			fresh.LLM.APIKey = envKey
		} else {
			fresh.LLM.APIKey = prevKey
		}
	}
	fresh.Normalize()

	m.mu.Lock()
	m.current = fresh
	snap := fresh.Clone()
	hooks := append([]func(*Config){}, m.onChange...)
	m.mu.Unlock()

	for _, fn := range hooks {
		fn(snap.Clone())
	}
	return snap, nil
}

// ListHistory returns archived AppConfig snapshots ordered newest first.
func (m *Manager) ListHistory() ([]HistoryEntry, error) {
	cfg := m.Get()
	entries, err := os.ReadDir(cfg.HistoryDir())
	if err != nil {
		if os.IsNotExist(err) {
			return []HistoryEntry{}, nil
		}
		return nil, err
	}
	out := make([]HistoryEntry, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(cfg.HistoryDir(), e.Name()))
		if readErr != nil {
			continue
		}
		var snap Config
		if yaml.Unmarshal(raw, &snap) != nil {
			continue
		}
		snap.Normalize()
		out = append(out, HistoryEntry{
			Version:         snap.Version,
			UpdatedAt:       snap.UpdatedAt,
			ChangeNote:      snap.ChangeNote,
			ActiveProfileID: snap.ActiveProfileID,
			ActiveModel:     snap.LLM.Model,
			ProfileCount:    len(snap.Profiles),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Version > out[j].Version
	})
	return out, nil
}

// Rollback restores a historical AppConfig version as a new deployed revision (preserving audit trail).
func (m *Manager) Rollback(targetVersion int) (*Config, error) {
	cur := m.Get()
	snapPath := filepath.Join(cur.HistoryDir(), fmt.Sprintf("v%d.yaml", targetVersion))
	raw, err := os.ReadFile(snapPath)
	if err != nil {
		return nil, fmt.Errorf("config snapshot v%d not found: %w", targetVersion, err)
	}
	var restored Config
	if err := yaml.Unmarshal(raw, &restored); err != nil {
		return nil, fmt.Errorf("parse snapshot v%d: %w", targetVersion, err)
	}

	m.mu.Lock()
	restored.DataDir = m.current.DataDir
	restored.Version = m.current.Version + 1
	restored.UpdatedAt = time.Now().UTC()
	restored.ChangeNote = fmt.Sprintf("Rolled back to v%d", targetVersion)
	restored.Normalize()
	if err := restored.Save(); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	_ = m.writeHistorySnapshot(&restored)
	m.current = &restored
	snap := restored.Clone()
	hooks := append([]func(*Config){}, m.onChange...)
	m.mu.Unlock()

	for _, fn := range hooks {
		fn(snap.Clone())
	}
	return snap, nil
}

func (m *Manager) writeHistorySnapshot(c *Config) error {
	if err := c.EnsureDirs(); err != nil {
		return err
	}
	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	snapPath := filepath.Join(c.HistoryDir(), fmt.Sprintf("v%d.yaml", c.Version))
	return os.WriteFile(snapPath, data, 0o600)
}
