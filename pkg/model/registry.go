package model

import "strings"

// ModelRole expresses semantic intent for model selection decoupled from
// specific vendor IDs or Harness loop logic.
type ModelRole string

const (
	RoleDefault  ModelRole = "default"
	RoleFast     ModelRole = "fast"
	RoleDeep     ModelRole = "deep"
	RoleResearch ModelRole = "research"
)

// ProviderPreset describes a supported provider endpoint and default model.
type ProviderPreset struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Dialect       Dialect  `json:"dialect"`
	BaseURL       string   `json:"base_url"`
	DefaultModel  string   `json:"default_model"`
	EnvKeys       []string `json:"env_keys,omitempty"`
	SupportsLocal bool     `json:"supports_local,omitempty"`
}

// ModelEntry captures model capabilities for the built-in registry.
type ModelEntry struct {
	ID               string      `json:"id"`
	Label            string      `json:"label"`
	Provider         string      `json:"provider"`
	Dialect          Dialect     `json:"dialect"`
	BaseURL          string      `json:"base_url"`
	ContextWindow    int         `json:"context_window"`
	SupportsVision   bool        `json:"supports_vision,omitempty"`
	SupportsThinking bool        `json:"supports_thinking,omitempty"`
	SupportsTools    bool        `json:"supports_tools,omitempty"`
	Roles            []ModelRole `json:"roles,omitempty"`
}

// Registry is a lightweight decoupled catalog mapping provider presets and
// semantic roles to concrete model entries and profiles.
type Registry struct {
	presets []ProviderPreset
	models  []ModelEntry
}

// NewDefaultRegistry constructs AsterNous's curated preset and model catalog.
func NewDefaultRegistry() *Registry {
	return &Registry{
		presets: DefaultProviderPresets(),
		models:  DefaultModelEntries(),
	}
}

// DefaultProviderPresets returns the expanded provider preset catalog.
func DefaultProviderPresets() []ProviderPreset {
	return []ProviderPreset{
		{
			ID:           "deepseek",
			Name:         "DeepSeek",
			Dialect:      DialectOpenAI,
			BaseURL:      "https://api.deepseek.com/v1",
			DefaultModel: "deepseek-chat",
			EnvKeys:      []string{"DEEPSEEK_API_KEY"},
		},
		{
			ID:           "openai",
			Name:         "OpenAI",
			Dialect:      DialectOpenAI,
			BaseURL:      "https://api.openai.com/v1",
			DefaultModel: "gpt-4o",
			EnvKeys:      []string{"OPENAI_API_KEY"},
		},
		{
			ID:           "anthropic",
			Name:         "Anthropic",
			Dialect:      DialectAnthropic,
			BaseURL:      "https://api.anthropic.com",
			DefaultModel: "claude-sonnet-4-5",
			EnvKeys:      []string{"ANTHROPIC_API_KEY"},
		},
		{
			ID:           "gemini",
			Name:         "Gemini",
			Dialect:      DialectGemini,
			BaseURL:      "https://generativelanguage.googleapis.com/v1beta",
			DefaultModel: "gemini-2.5-pro",
			EnvKeys:      []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"},
		},
		{
			ID:           "kimi",
			Name:         "Kimi Code",
			Dialect:      DialectOpenAI,
			BaseURL:      "https://api.moonshot.cn/v1",
			DefaultModel: "kimi-k2-thinking",
			EnvKeys:      []string{"MOONSHOT_API_KEY", "KIMI_API_KEY"},
		},
		{
			ID:           "glm",
			Name:         "GLM",
			Dialect:      DialectOpenAI,
			BaseURL:      "https://open.bigmodel.cn/api/paas/v4",
			DefaultModel: "glm-4.5",
			EnvKeys:      []string{"ZHIPU_API_KEY", "GLM_API_KEY"},
		},
		{
			ID:           "openrouter",
			Name:         "OpenRouter",
			Dialect:      DialectOpenAI,
			BaseURL:      "https://openrouter.ai/api/v1",
			DefaultModel: "anthropic/claude-sonnet-4-5",
			EnvKeys:      []string{"OPENROUTER_API_KEY"},
		},
		{
			ID:            "ollama",
			Name:          "Ollama",
			Dialect:       DialectOpenAI,
			BaseURL:       "http://localhost:11434/v1",
			DefaultModel:  "qwen2.5:14b",
			SupportsLocal: true,
		},
		{
			ID:           "custom",
			Name:         "自定义",
			Dialect:      DialectOpenAI,
			BaseURL:      "",
			DefaultModel: "",
		},
	}
}

// DefaultModelEntries returns curated model capability entries.
func DefaultModelEntries() []ModelEntry {
	return []ModelEntry{
		{ID: "deepseek-chat", Label: "DeepSeek V3", Provider: "DeepSeek", Dialect: DialectOpenAI, BaseURL: "https://api.deepseek.com/v1", ContextWindow: 128000, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleFast}},
		{ID: "deepseek-reasoner", Label: "DeepSeek R1", Provider: "DeepSeek", Dialect: DialectOpenAI, BaseURL: "https://api.deepseek.com/v1", ContextWindow: 128000, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDeep}},
		{ID: "gpt-4o", Label: "GPT-4o", Provider: "OpenAI", Dialect: DialectOpenAI, BaseURL: "https://api.openai.com/v1", ContextWindow: 128000, SupportsVision: true, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleResearch}},
		{ID: "gpt-4o-mini", Label: "GPT-4o mini", Provider: "OpenAI", Dialect: DialectOpenAI, BaseURL: "https://api.openai.com/v1", ContextWindow: 128000, SupportsVision: true, SupportsTools: true, Roles: []ModelRole{RoleFast}},
		{ID: "gpt-5", Label: "GPT-5", Provider: "OpenAI", Dialect: DialectOpenAI, BaseURL: "https://api.openai.com/v1", ContextWindow: 400000, SupportsVision: true, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDeep}},
		{ID: "claude-sonnet-4-5", Label: "Claude 4.5 Sonnet", Provider: "Anthropic", Dialect: DialectAnthropic, BaseURL: "https://api.anthropic.com", ContextWindow: 200000, SupportsVision: true, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleDeep, RoleResearch}},
		{ID: "claude-haiku-3-5", Label: "Claude 3.5 Haiku", Provider: "Anthropic", Dialect: DialectAnthropic, BaseURL: "https://api.anthropic.com", ContextWindow: 200000, SupportsVision: true, SupportsTools: true, Roles: []ModelRole{RoleFast}},
		{ID: "gemini-2.5-pro", Label: "Gemini 2.5 Pro", Provider: "Google", Dialect: DialectGemini, BaseURL: "https://generativelanguage.googleapis.com/v1beta", ContextWindow: 1000000, SupportsVision: true, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleDeep, RoleResearch}},
		{ID: "gemini-2.5-flash", Label: "Gemini 2.5 Flash", Provider: "Google", Dialect: DialectGemini, BaseURL: "https://generativelanguage.googleapis.com/v1beta", ContextWindow: 1000000, SupportsVision: true, SupportsTools: true, Roles: []ModelRole{RoleFast}},
		{ID: "kimi-k2-thinking", Label: "Kimi K2 Thinking", Provider: "Kimi Code", Dialect: DialectOpenAI, BaseURL: "https://api.moonshot.cn/v1", ContextWindow: 256000, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDeep}},
		{ID: "glm-4.5", Label: "GLM-4.5", Provider: "GLM", Dialect: DialectOpenAI, BaseURL: "https://open.bigmodel.cn/api/paas/v4", ContextWindow: 128000, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleDeep}},
		{ID: "qwen2.5:14b", Label: "Ollama 本地模型", Provider: "Local", Dialect: DialectOpenAI, BaseURL: "http://localhost:11434/v1", ContextWindow: 128000, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleFast}},
	}
}

func (r *Registry) ListPresets() []ProviderPreset {
	out := make([]ProviderPreset, len(r.presets))
	copy(out, r.presets)
	return out
}

func (r *Registry) ListModels() []ModelEntry {
	out := make([]ModelEntry, len(r.models))
	copy(out, r.models)
	return out
}

func (r *Registry) GetModel(id string) (ModelEntry, bool) {
	id = strings.TrimSpace(id)
	for _, m := range r.models {
		if strings.EqualFold(m.ID, id) {
			return m, true
		}
	}
	return ModelEntry{}, false
}

func (r *Registry) GetPreset(idOrName string) (ProviderPreset, bool) {
	q := strings.TrimSpace(idOrName)
	for _, p := range r.presets {
		if strings.EqualFold(p.ID, q) || strings.EqualFold(p.Name, q) {
			return p, true
		}
	}
	return ProviderPreset{}, false
}

// ResolveRole resolves a semantic role (default/fast/deep/research) to a concrete
// ModelEntry, preferring the caller's configured provider/model family when available.
func (r *Registry) ResolveRole(role ModelRole, preferredModelID string) ModelEntry {
	pref, hasPref := r.GetModel(preferredModelID)
	if hasPref {
		for _, mr := range pref.Roles {
			if mr == role {
				return pref
			}
		}
		// Match same provider first when switching roles (e.g. default -> fast/deep).
		for _, m := range r.models {
			if m.Provider == pref.Provider {
				for _, mr := range m.Roles {
					if mr == role {
						return m
					}
				}
			}
		}
		if role == RoleDefault || role == RoleResearch {
			return pref
		}
	}
	for _, m := range r.models {
		for _, mr := range m.Roles {
			if mr == role {
				return m
			}
		}
	}
	if hasPref {
		return pref
	}
	if len(r.models) > 0 {
		return r.models[0]
	}
	return ModelEntry{ID: preferredModelID, Dialect: DialectOpenAI, ContextWindow: 128000, SupportsTools: true}
}

// ProfileFor returns the ModelProfile enriched by registry context-window data.
func (r *Registry) ProfileFor(dialect Dialect, modelID string) ModelProfile {
	prof := DefaultProfile(dialect, modelID)
	if m, ok := r.GetModel(modelID); ok {
		if m.ContextWindow > 0 {
			prof.ContextWindow = m.ContextWindow
		}
		if m.SupportsThinking && prof.ThinkingEffort == "off" {
			prof.ThinkingEffort = "medium"
		}
	}
	return prof
}
