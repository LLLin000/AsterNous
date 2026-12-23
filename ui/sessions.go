package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/LLLin000/AsterUI/agent"
	asternous "github.com/LLLin000/AsterNous"
)

// SessionMeta summarizes a conversation session for the session switcher strip.
type SessionMeta struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	DocID     string    `json:"doc_id,omitempty"`
	TurnCount int       `json:"turn_count"`
	UpdatedAt time.Time `json:"updated_at"`
}

// PendingAttachment holds a staged file or image attachment before Send.
type PendingAttachment struct {
	ID       string
	Name     string
	Kind     string // "image" | "pdf" | "file"
	MIMEType string
	Data     []byte
}

// DefaultModelCatalog returns curated scientific-harness model options.
func DefaultModelCatalog() []agent.ModelOption {
	return []agent.ModelOption{
		{ID: "deepseek-chat", Label: "DeepSeek V3", Provider: "DeepSeek", SupportsThinking: false},
		{ID: "deepseek-reasoner", Label: "DeepSeek R1", Provider: "DeepSeek", SupportsThinking: true},
		{ID: "gpt-4o", Label: "GPT-4o", Provider: "OpenAI", SupportsVision: true},
		{ID: "gpt-4o-mini", Label: "GPT-4o mini", Provider: "OpenAI", SupportsVision: true},
		{ID: "claude-sonnet-4-5", Label: "Claude 4.5 Sonnet", Provider: "Anthropic", SupportsVision: true, SupportsThinking: true},
		{ID: "gemini-2.5-pro", Label: "Gemini 2.5 Pro", Provider: "Google", SupportsVision: true, SupportsThinking: true},
		{ID: "qwen2.5:14b", Label: "Ollama 本地模型", Provider: "Local", SupportsThinking: false},
	}
}

// ProviderPreset describes a one-click provider configuration preset.
type ProviderPreset struct {
	Name    string
	Dialect asternous.ModelDialect
	BaseURL string
	ModelID string
}

// ProviderPresets returns quick-fill presets for SectionModels, covering
// major hosted and local providers.
func ProviderPresets() []ProviderPreset {
	return []ProviderPreset{
		{Name: "DeepSeek", Dialect: asternous.DialectOpenAI, BaseURL: "https://api.deepseek.com/v1", ModelID: "deepseek-chat"},
		{Name: "OpenAI", Dialect: asternous.DialectOpenAI, BaseURL: "https://api.openai.com/v1", ModelID: "gpt-4o"},
		{Name: "Anthropic", Dialect: asternous.DialectAnthropic, BaseURL: "https://api.anthropic.com", ModelID: "claude-sonnet-4-5"},
		{Name: "Gemini", Dialect: asternous.DialectGemini, BaseURL: "https://generativelanguage.googleapis.com/v1beta", ModelID: "gemini-2.5-pro"},
		{Name: "Kimi Code", Dialect: asternous.DialectOpenAI, BaseURL: "https://api.moonshot.cn/v1", ModelID: "kimi-k2-thinking"},
		{Name: "GLM", Dialect: asternous.DialectOpenAI, BaseURL: "https://open.bigmodel.cn/api/paas/v4", ModelID: "glm-4.5"},
		{Name: "OpenRouter", Dialect: asternous.DialectOpenAI, BaseURL: "https://openrouter.ai/api/v1", ModelID: "anthropic/claude-sonnet-4-5"},
		{Name: "Ollama", Dialect: asternous.DialectOpenAI, BaseURL: "http://localhost:11434/v1", ModelID: "qwen2.5:14b"},
		{Name: "自定义", Dialect: asternous.DialectOpenAI, BaseURL: "", ModelID: ""},
	}
}

// ApplyModelPreset updates st's Dialect/BaseURL/ModelID when modelID matches a known catalog entry.
func ApplyModelPreset(st SettingsState, modelID string) SettingsState {
	st.ModelID = modelID
	switch {
	case strings.HasPrefix(modelID, "deepseek-"):
		st.Dialect = asternous.DialectOpenAI
		if st.BaseURL == "" || strings.Contains(st.BaseURL, "openai.com") || strings.Contains(st.BaseURL, "anthropic.com") || strings.Contains(st.BaseURL, "googleapis.com") || isLocalModelEndpoint(st.BaseURL) {
			st.BaseURL = "https://api.deepseek.com/v1"
		}
	case strings.HasPrefix(modelID, "gpt-"):
		st.Dialect = asternous.DialectOpenAI
		if st.BaseURL == "" || strings.Contains(st.BaseURL, "deepseek.com") || strings.Contains(st.BaseURL, "anthropic.com") || strings.Contains(st.BaseURL, "googleapis.com") || isLocalModelEndpoint(st.BaseURL) {
			st.BaseURL = "https://api.openai.com/v1"
		}
	case strings.HasPrefix(modelID, "claude-"):
		st.Dialect = asternous.DialectAnthropic
		st.BaseURL = "https://api.anthropic.com"
	case strings.HasPrefix(modelID, "gemini-"):
		st.Dialect = asternous.DialectGemini
		st.BaseURL = "https://generativelanguage.googleapis.com/v1beta"
	case strings.Contains(modelID, ":"):
		st.Dialect = asternous.DialectOpenAI
		if st.BaseURL == "" || !isLocalModelEndpoint(st.BaseURL) {
			st.BaseURL = "http://localhost:11434/v1"
		}
	}
	return st
}

// SettingsConfigPath returns <vaultRoot>/.asterlab/asternous-config.json.
func SettingsConfigPath(vaultRoot string) string {
	if strings.TrimSpace(vaultRoot) == "" {
		vaultRoot = "."
	}
	return filepath.Join(vaultRoot, ".asterlab", "asternous-config.json")
}

// SaveSettingsFile persists non-secret harness configuration to disk.
// Raw API keys are NEVER written; masked flags are cleared from the JSON payload.
func SaveSettingsFile(vaultRoot string, st SettingsState) error {
	sanitized := st
	sanitized.APIKeySet = false
	sanitized.APIKeyMasked = ""
	sanitized.ExaKeySet = false
	sanitized.ExaKeyMasked = ""

	p := SettingsConfigPath(vaultRoot)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(sanitized, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o600)
}

// LoadSettingsFile reads persisted non-secret settings from disk, falling back to DefaultSettings.
func LoadSettingsFile(vaultRoot string) (SettingsState, error) {
	p := SettingsConfigPath(vaultRoot)
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return DefaultSettings(), nil
		}
		return DefaultSettings(), err
	}
	st := DefaultSettings()
	if err := json.Unmarshal(b, &st); err != nil {
		return DefaultSettings(), err
	}
	st.APIKeySet = false
	st.APIKeyMasked = ""
	st.ExaKeySet = false
	st.ExaKeyMasked = ""
	st.MaskSecrets = true // security invariant: always enabled
	return st, nil
}
