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
	LoginGroup    string   `json:"login_group,omitempty"`
	GroupTitle    string   `json:"group_title,omitempty"`
	AuthKind      string   `json:"auth_kind,omitempty"`
	Dialect       Dialect  `json:"dialect"`
	BaseURL       string   `json:"base_url"`
	DefaultModel  string   `json:"default_model"`
	EnvKeys       []string `json:"env_keys,omitempty"`
	SupportsLocal bool     `json:"supports_local,omitempty"`
	Subtitle      string   `json:"subtitle,omitempty"`
	Order         int      `json:"order,omitempty"`
}

// ModelEntry captures model capabilities for the built-in registry.
type ModelEntry struct {
	ID                    string      `json:"id"`
	Label                 string      `json:"label"`
	Provider              string      `json:"provider"`
	ProviderID            string      `json:"provider_id,omitempty"`
	Dialect               Dialect     `json:"dialect"`
	BaseURL               string      `json:"base_url"`
	ContextWindow         int         `json:"context_window"`
	InputPricePer1M       float64     `json:"input_price_per_1m,omitempty"`
	CachedInputPricePer1M float64     `json:"cached_input_price_per_1m,omitempty"`
	OutputPricePer1M      float64     `json:"output_price_per_1m,omitempty"`
	SupportsVision        bool        `json:"supports_vision,omitempty"`
	SupportsThinking      bool        `json:"supports_thinking,omitempty"`
	SupportsTools         bool        `json:"supports_tools,omitempty"`
	IsLocal               bool        `json:"is_local,omitempty"`
	Roles                 []ModelRole `json:"roles,omitempty"`
}

// CatalogEntry is an alias for ModelEntry used by pkg/auth and UI pickers so
// the entire application shares one canonical catalog type.
type CatalogEntry = ModelEntry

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

// DefaultProviderPresets returns the expanded provider preset catalog (single
// source of truth aligned with pkg/auth.Catalog).
func DefaultProviderPresets() []ProviderPreset {
	return []ProviderPreset{
		{
			ID:           "deepseek",
			Name:         "DeepSeek",
			AuthKind:     "api_key",
			Dialect:      DialectOpenAI,
			BaseURL:      "https://api.deepseek.com/v1",
			DefaultModel: "deepseek-chat",
			EnvKeys:      []string{"DEEPSEEK_API_KEY"},
			Subtitle:     "高性价比中文与推理旗舰",
			Order:        1,
		},
		{
			ID:           "opencode-go",
			Name:         "OpenCode Go",
			AuthKind:     "api_key",
			Dialect:      DialectOpenAI,
			BaseURL:      OpenCodeGoDefaultBaseURL,
			DefaultModel: "deepseek-v4.1-flash",
			EnvKeys:      []string{"OPENCODE_API_KEY"},
			Subtitle:     "DeepSeek V4.1 Flash 1214 / Muse Ember 1.1",
			Order:        2,
		},
		{
			ID:           "openai",
			Name:         "OpenAI",
			LoginGroup:   "openai",
			GroupTitle:   "OpenAI",
			AuthKind:     "api_key",
			Dialect:      DialectOpenAI,
			BaseURL:      "https://api.openai.com/v1",
			DefaultModel: "gpt-4o",
			EnvKeys:      []string{"OPENAI_API_KEY"},
			Subtitle:     "GPT-5 / GPT-4.1 / o3",
			Order:        3,
		},
		{
			ID:           "anthropic",
			Name:         "Anthropic",
			LoginGroup:   "anthropic",
			GroupTitle:   "Anthropic",
			AuthKind:     "api_key",
			Dialect:      DialectAnthropic,
			BaseURL:      "https://api.anthropic.com",
			DefaultModel: "claude-sonnet-4-5",
			EnvKeys:      []string{"ANTHROPIC_API_KEY"},
			Subtitle:     "Claude 4.5 Opus / Sonnet",
			Order:        5,
		},
		{
			ID:           "github-copilot",
			Name:         "GitHub Copilot",
			AuthKind:     "device_code",
			Dialect:      DialectOpenAI,
			BaseURL:      "https://api.githubcopilot.com",
			DefaultModel: "gpt-4o",
			EnvKeys:      []string{"GITHUB_TOKEN", "GH_TOKEN"},
			Subtitle:     "GitHub Device Code 订阅登录",
			Order:        6,
		},
		{
			ID:           "gemini",
			Name:         "Gemini",
			LoginGroup:   "google",
			GroupTitle:   "Google Gemini",
			AuthKind:     "api_key",
			Dialect:      DialectGemini,
			BaseURL:      "https://generativelanguage.googleapis.com/v1beta",
			DefaultModel: "gemini-2.5-pro",
			EnvKeys:      []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"},
			Subtitle:     "1M 超长上下文 · 多模态",
			Order:        8,
		},
		{
			ID:           "kimi",
			Name:         "Kimi Code",
			LoginGroup:   "kimi",
			GroupTitle:   "Kimi / Moonshot",
			AuthKind:     "api_key",
			Dialect:      DialectOpenAI,
			BaseURL:      "https://api.moonshot.cn/v1",
			DefaultModel: "kimi-k2.5",
			EnvKeys:      []string{"MOONSHOT_API_KEY", "KIMI_API_KEY"},
			Subtitle:     "Kimi K2.5 / K2 Thinking",
			Order:        10,
		},
		{
			ID:           "glm",
			Name:         "GLM",
			LoginGroup:   "glm",
			GroupTitle:   "智谱 GLM / Z.ai",
			AuthKind:     "api_key",
			Dialect:      DialectOpenAI,
			BaseURL:      "https://open.bigmodel.cn/api/paas/v4",
			DefaultModel: "glm-4.5",
			EnvKeys:      []string{"ZHIPU_API_KEY", "GLM_API_KEY"},
			Subtitle:     "GLM-4.5 / GLM-4.5-Air",
			Order:        12,
		},
		{
			ID:           "alibaba",
			Name:         "阿里云百炼 / Qwen",
			LoginGroup:   "alibaba",
			GroupTitle:   "阿里云百炼 / Qwen",
			AuthKind:     "api_key",
			Dialect:      DialectOpenAI,
			BaseURL:      "https://dashscope.aliyuncs.com/compatible-mode/v1",
			DefaultModel: "qwen3-max",
			EnvKeys:      []string{"DASHSCOPE_API_KEY"},
			Subtitle:     "Qwen3 Max / Qwen-Plus",
			Order:        14,
		},
		{
			ID:           "volcengine",
			Name:         "火山引擎 / 豆包 Ark",
			AuthKind:     "api_key",
			Dialect:      DialectOpenAI,
			BaseURL:      "https://ark.cn-beijing.volces.com/api/v3",
			DefaultModel: "doubao-seed-1-6",
			EnvKeys:      []string{"VOLCENGINE_API_KEY", "ARK_API_KEY"},
			Subtitle:     "豆包 Seed 1.6 / DeepSeek-R1",
			Order:        15,
		},
		{
			ID:           "siliconflow",
			Name:         "硅基流动 SiliconFlow",
			AuthKind:     "api_key",
			Dialect:      DialectOpenAI,
			BaseURL:      "https://api.siliconflow.cn/v1",
			DefaultModel: "deepseek-ai/DeepSeek-V3",
			EnvKeys:      []string{"SILICONFLOW_API_KEY"},
			Subtitle:     "DeepSeek V3 / R1 托管",
			Order:        16,
		},
		{
			ID:           "minimax",
			Name:         "MiniMax",
			AuthKind:     "api_key",
			Dialect:      DialectOpenAI,
			BaseURL:      "https://api.minimaxi.com/v1",
			DefaultModel: "MiniMax-M1",
			EnvKeys:      []string{"MINIMAX_API_KEY"},
			Subtitle:     "MiniMax-M1 / Text-01",
			Order:        17,
		},
		{
			ID:           "openrouter",
			Name:         "OpenRouter",
			AuthKind:     "api_key",
			Dialect:      DialectOpenAI,
			BaseURL:      "https://openrouter.ai/api/v1",
			DefaultModel: "anthropic/claude-sonnet-4-5",
			EnvKeys:      []string{"OPENROUTER_API_KEY"},
			Subtitle:     "统一聚合全球主流模型",
			Order:        18,
		},
		{
			ID:           "xai",
			Name:         "xAI (Grok)",
			AuthKind:     "api_key",
			Dialect:      DialectOpenAI,
			BaseURL:      "https://api.x.ai/v1",
			DefaultModel: "grok-3",
			EnvKeys:      []string{"XAI_API_KEY"},
			Subtitle:     "Grok 3 / Grok 3 Mini",
			Order:        19,
		},
		{
			ID:           "mistral",
			Name:         "Mistral",
			AuthKind:     "api_key",
			Dialect:      DialectOpenAI,
			BaseURL:      "https://api.mistral.ai/v1",
			DefaultModel: "mistral-large-latest",
			EnvKeys:      []string{"MISTRAL_API_KEY"},
			Subtitle:     "Mistral Large",
			Order:        20,
		},
		{
			ID:            "ollama",
			Name:          "Ollama",
			AuthKind:      "local",
			Dialect:       DialectOpenAI,
			BaseURL:       "http://127.0.0.1:11434/v1",
			DefaultModel:  "qwen2.5:14b",
			SupportsLocal: true,
			Subtitle:      "本地免密 · 自动探测 /api/tags",
			Order:         21,
		},
		{
			ID:            "lmstudio",
			Name:          "LM Studio",
			AuthKind:      "local",
			Dialect:       DialectOpenAI,
			BaseURL:       "http://127.0.0.1:1234/v1",
			DefaultModel:  "local-model",
			SupportsLocal: true,
			Subtitle:      "本地免密 · 自动探测 /v1/models",
			Order:         22,
		},
		{
			ID:           "custom",
			Name:         "自定义",
			AuthKind:     "custom",
			Dialect:      DialectOpenAI,
			BaseURL:      "",
			DefaultModel: "",
			Subtitle:     "任意 OpenAI / Anthropic / Gemini 兼容端点",
			Order:        23,
		},
	}
}

// DefaultModelEntries returns curated model capability entries (single source
// of truth across AsterNous runtime, pkg/auth, and UI model pickers).
func DefaultModelEntries() []ModelEntry {
	return []ModelEntry{
		// DeepSeek
		{ID: "deepseek-chat", Label: "DeepSeek V3", Provider: "DeepSeek", ProviderID: "deepseek", Dialect: DialectOpenAI, BaseURL: "https://api.deepseek.com/v1", ContextWindow: 128000, InputPricePer1M: 0.27, CachedInputPricePer1M: 0.07, OutputPricePer1M: 1.10, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleFast}},
		{ID: "deepseek-reasoner", Label: "DeepSeek R1", Provider: "DeepSeek", ProviderID: "deepseek", Dialect: DialectOpenAI, BaseURL: "https://api.deepseek.com/v1", ContextWindow: 128000, InputPricePer1M: 0.55, CachedInputPricePer1M: 0.14, OutputPricePer1M: 2.19, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDeep}},
		// OpenCode Go (subscription-included; keep 0 unless API returns usage.cost)
		{ID: "deepseek-v4.1-flash", Label: "DeepSeek V4.1 Flash 1214", Provider: "OpenCode Go", ProviderID: "opencode-go", Dialect: DialectOpenAI, BaseURL: OpenCodeGoDefaultBaseURL, ContextWindow: 1000000, SupportsVision: true, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleFast, RoleDeep}},
		{ID: "muse-ember-1.1", Label: "Muse Ember 1.1", Provider: "OpenCode Go", ProviderID: "opencode-go", Dialect: DialectOpenAIResponses, BaseURL: OpenCodeGoDefaultBaseURL, ContextWindow: 1048576, SupportsVision: true, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleFast, RoleDefault}},
		// OpenAI
		{ID: "gpt-5", Label: "GPT-5", Provider: "OpenAI", ProviderID: "openai", Dialect: DialectOpenAI, BaseURL: "https://api.openai.com/v1", ContextWindow: 400000, InputPricePer1M: 1.25, CachedInputPricePer1M: 0.125, OutputPricePer1M: 10.00, SupportsVision: true, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleDeep}},
		{ID: "gpt-4.1", Label: "GPT-4.1", Provider: "OpenAI", ProviderID: "openai", Dialect: DialectOpenAI, BaseURL: "https://api.openai.com/v1", ContextWindow: 1000000, InputPricePer1M: 2.00, CachedInputPricePer1M: 0.50, OutputPricePer1M: 8.00, SupportsVision: true, SupportsTools: true, Roles: []ModelRole{RoleResearch}},
		{ID: "gpt-4o", Label: "GPT-4o", Provider: "OpenAI", ProviderID: "openai", Dialect: DialectOpenAI, BaseURL: "https://api.openai.com/v1", ContextWindow: 128000, InputPricePer1M: 2.50, CachedInputPricePer1M: 1.25, OutputPricePer1M: 10.00, SupportsVision: true, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleResearch}},
		{ID: "gpt-4o-mini", Label: "GPT-4o mini", Provider: "OpenAI", ProviderID: "openai", Dialect: DialectOpenAI, BaseURL: "https://api.openai.com/v1", ContextWindow: 128000, InputPricePer1M: 0.15, CachedInputPricePer1M: 0.075, OutputPricePer1M: 0.60, SupportsVision: true, SupportsTools: true, Roles: []ModelRole{RoleFast}},
		{ID: "o3", Label: "o3", Provider: "OpenAI", ProviderID: "openai", Dialect: DialectOpenAI, BaseURL: "https://api.openai.com/v1", ContextWindow: 200000, InputPricePer1M: 2.00, CachedInputPricePer1M: 0.50, OutputPricePer1M: 8.00, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDeep}},
		// Anthropic
		{ID: "claude-opus-4-5", Label: "Claude 4.5 Opus", Provider: "Anthropic", ProviderID: "anthropic", Dialect: DialectAnthropic, BaseURL: "https://api.anthropic.com", ContextWindow: 200000, InputPricePer1M: 5.00, CachedInputPricePer1M: 0.50, OutputPricePer1M: 25.00, SupportsVision: true, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDeep, RoleResearch}},
		{ID: "claude-sonnet-4-5", Label: "Claude 4.5 Sonnet", Provider: "Anthropic", ProviderID: "anthropic", Dialect: DialectAnthropic, BaseURL: "https://api.anthropic.com", ContextWindow: 200000, InputPricePer1M: 3.00, CachedInputPricePer1M: 0.30, OutputPricePer1M: 15.00, SupportsVision: true, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleDeep, RoleResearch}},
		{ID: "claude-haiku-3-5", Label: "Claude 3.5 Haiku", Provider: "Anthropic", ProviderID: "anthropic", Dialect: DialectAnthropic, BaseURL: "https://api.anthropic.com", ContextWindow: 200000, InputPricePer1M: 0.80, CachedInputPricePer1M: 0.08, OutputPricePer1M: 4.00, SupportsVision: true, SupportsTools: true, Roles: []ModelRole{RoleFast}},
		// Google Gemini
		{ID: "gemini-2.5-pro", Label: "Gemini 2.5 Pro", Provider: "Google", ProviderID: "gemini", Dialect: DialectGemini, BaseURL: "https://generativelanguage.googleapis.com/v1beta", ContextWindow: 1000000, InputPricePer1M: 1.25, CachedInputPricePer1M: 0.3125, OutputPricePer1M: 10.00, SupportsVision: true, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleDeep, RoleResearch}},
		{ID: "gemini-2.5-flash", Label: "Gemini 2.5 Flash", Provider: "Google", ProviderID: "gemini", Dialect: DialectGemini, BaseURL: "https://generativelanguage.googleapis.com/v1beta", ContextWindow: 1000000, InputPricePer1M: 0.15, CachedInputPricePer1M: 0.0375, OutputPricePer1M: 0.60, SupportsVision: true, SupportsTools: true, Roles: []ModelRole{RoleFast}},
		// Kimi / Moonshot
		{ID: "kimi-k2.5", Label: "Kimi K2.5", Provider: "Kimi / Moonshot", ProviderID: "kimi", Dialect: DialectOpenAI, BaseURL: "https://api.moonshot.cn/v1", ContextWindow: 256000, SupportsVision: true, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleResearch}},
		{ID: "kimi-k2-thinking", Label: "Kimi K2 Thinking", Provider: "Kimi / Moonshot", ProviderID: "kimi", Dialect: DialectOpenAI, BaseURL: "https://api.moonshot.cn/v1", ContextWindow: 256000, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDeep}},
		// 智谱 GLM / Z.ai
		{ID: "glm-4.5", Label: "GLM-4.5", Provider: "智谱 GLM", ProviderID: "glm", Dialect: DialectOpenAI, BaseURL: "https://open.bigmodel.cn/api/paas/v4", ContextWindow: 128000, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleDeep}},
		{ID: "glm-4.5-air", Label: "GLM-4.5 Air", Provider: "智谱 GLM", ProviderID: "glm", Dialect: DialectOpenAI, BaseURL: "https://open.bigmodel.cn/api/paas/v4", ContextWindow: 128000, SupportsTools: true, Roles: []ModelRole{RoleFast}},
		// 阿里云百炼 / Qwen
		{ID: "qwen3-max", Label: "Qwen3 Max", Provider: "阿里云百炼", ProviderID: "alibaba", Dialect: DialectOpenAI, BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", ContextWindow: 128000, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleDeep}},
		{ID: "qwen-plus", Label: "Qwen Plus", Provider: "阿里云百炼", ProviderID: "alibaba", Dialect: DialectOpenAI, BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", ContextWindow: 128000, SupportsTools: true, Roles: []ModelRole{RoleFast}},
		{ID: "qwen-coder-plus", Label: "Qwen Coder Plus", Provider: "阿里云百炼", ProviderID: "alibaba", Dialect: DialectOpenAI, BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", ContextWindow: 128000, SupportsTools: true, Roles: []ModelRole{RoleDefault}},
		// 火山引擎 / 豆包 Ark
		{ID: "doubao-seed-1-6", Label: "豆包 Seed 1.6", Provider: "火山引擎", ProviderID: "volcengine", Dialect: DialectOpenAI, BaseURL: "https://ark.cn-beijing.volces.com/api/v3", ContextWindow: 256000, SupportsVision: true, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleDeep}},
		{ID: "deepseek-r1", Label: "DeepSeek-R1 (Ark)", Provider: "火山引擎", ProviderID: "volcengine", Dialect: DialectOpenAI, BaseURL: "https://ark.cn-beijing.volces.com/api/v3", ContextWindow: 128000, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDeep}},
		// 硅基流动 SiliconFlow
		{ID: "deepseek-ai/DeepSeek-V3", Label: "DeepSeek V3 (SF)", Provider: "SiliconFlow", ProviderID: "siliconflow", Dialect: DialectOpenAI, BaseURL: "https://api.siliconflow.cn/v1", ContextWindow: 128000, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleFast}},
		{ID: "deepseek-ai/DeepSeek-R1", Label: "DeepSeek R1 (SF)", Provider: "SiliconFlow", ProviderID: "siliconflow", Dialect: DialectOpenAI, BaseURL: "https://api.siliconflow.cn/v1", ContextWindow: 128000, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDeep}},
		// MiniMax
		{ID: "MiniMax-M1", Label: "MiniMax-M1", Provider: "MiniMax", ProviderID: "minimax", Dialect: DialectOpenAI, BaseURL: "https://api.minimaxi.com/v1", ContextWindow: 1000000, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDeep, RoleResearch}},
		{ID: "MiniMax-Text-01", Label: "MiniMax-Text-01", Provider: "MiniMax", ProviderID: "minimax", Dialect: DialectOpenAI, BaseURL: "https://api.minimaxi.com/v1", ContextWindow: 1000000, SupportsTools: true, Roles: []ModelRole{RoleResearch}},
		// OpenRouter
		{ID: "anthropic/claude-sonnet-4-5", Label: "Claude 4.5 Sonnet (OR)", Provider: "OpenRouter", ProviderID: "openrouter", Dialect: DialectOpenAI, BaseURL: "https://openrouter.ai/api/v1", ContextWindow: 200000, InputPricePer1M: 3.00, CachedInputPricePer1M: 0.30, OutputPricePer1M: 15.00, SupportsVision: true, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDefault, RoleDeep}},
		{ID: "openai/gpt-5", Label: "GPT-5 (OR)", Provider: "OpenRouter", ProviderID: "openrouter", Dialect: DialectOpenAI, BaseURL: "https://openrouter.ai/api/v1", ContextWindow: 400000, InputPricePer1M: 1.25, CachedInputPricePer1M: 0.125, OutputPricePer1M: 10.00, SupportsVision: true, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDeep}},
		{ID: "deepseek/deepseek-r1", Label: "DeepSeek R1 (OR)", Provider: "OpenRouter", ProviderID: "openrouter", Dialect: DialectOpenAI, BaseURL: "https://openrouter.ai/api/v1", ContextWindow: 128000, InputPricePer1M: 0.55, CachedInputPricePer1M: 0.14, OutputPricePer1M: 2.19, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleDeep}},
		// xAI (Grok)
		{ID: "grok-3", Label: "Grok 3", Provider: "xAI", ProviderID: "xai", Dialect: DialectOpenAI, BaseURL: "https://api.x.ai/v1", ContextWindow: 131072, SupportsTools: true, Roles: []ModelRole{RoleDefault}},
		{ID: "grok-3-mini", Label: "Grok 3 Mini", Provider: "xAI", ProviderID: "xai", Dialect: DialectOpenAI, BaseURL: "https://api.x.ai/v1", ContextWindow: 131072, SupportsThinking: true, SupportsTools: true, Roles: []ModelRole{RoleFast, RoleDeep}},
		// Mistral
		{ID: "mistral-large-latest", Label: "Mistral Large", Provider: "Mistral", ProviderID: "mistral", Dialect: DialectOpenAI, BaseURL: "https://api.mistral.ai/v1", ContextWindow: 128000, SupportsTools: true, Roles: []ModelRole{RoleDefault}},
		// Local
		{ID: "qwen2.5:14b", Label: "Ollama 本地模型", Provider: "Local", ProviderID: "ollama", Dialect: DialectOpenAI, BaseURL: "http://127.0.0.1:11434/v1", ContextWindow: 128000, SupportsTools: true, IsLocal: true, Roles: []ModelRole{RoleDefault, RoleFast}},
	}
}

var defaultRegistry = NewDefaultRegistry()

// EstimateCostUSD estimates USD cost for (modelID, in, cached, out) using
// standard published per-1M token pricing in the built-in registry.
// Returns 0 for unknown, local, or subscription-included models (such as
// OpenCode Go) that have no public USD rate unless the upstream API reports cost.
func EstimateCostUSD(modelID string, in, cached, out int) float64 {
	id := strings.TrimSpace(modelID)
	if id == "" || (in <= 0 && out <= 0) {
		return 0
	}
	entry, ok := defaultRegistry.GetModel(id)
	if !ok {
		// Handle provider-prefixed IDs (e.g. "anthropic/claude-sonnet-4-5") or
		// dated snapshots (e.g. "claude-sonnet-4-5-20250929", "gpt-4o-2024-11-20").
		base := id
		if slash := strings.LastIndex(base, "/"); slash >= 0 && slash+1 < len(base) {
			base = base[slash+1:]
		}
		if m, found := defaultRegistry.GetModel(base); found {
			entry, ok = m, true
		} else {
			low := strings.ToLower(base)
			bestLen := 0
			for _, m := range defaultRegistry.models {
				if m.InputPricePer1M <= 0 && m.OutputPricePer1M <= 0 {
					continue
				}
				mid := strings.ToLower(m.ID)
				if strings.HasPrefix(low, mid+"-") && len(mid) > bestLen {
					entry = m
					ok = true
					bestLen = len(mid)
				}
			}
		}
	}
	if !ok || (entry.InputPricePer1M <= 0 && entry.CachedInputPricePer1M <= 0 && entry.OutputPricePer1M <= 0) {
		return 0
	}
	if in < 0 {
		in = 0
	}
	if cached < 0 {
		cached = 0
	}
	if cached > in {
		cached = in
	}
	if out < 0 {
		out = 0
	}
	uncached := in - cached
	cachedRate := entry.CachedInputPricePer1M
	if cachedRate <= 0 {
		cachedRate = entry.InputPricePer1M
	}
	return (float64(uncached)*entry.InputPricePer1M + float64(cached)*cachedRate + float64(out)*entry.OutputPricePer1M) / 1e6
}

// ContextWindowFor returns the canonical context window token count for a
// (dialect, modelID) pair, consulting the unified registry first and falling
// back to DefaultProfile heuristics.
func ContextWindowFor(dialect Dialect, modelID string) int {
	if m, ok := defaultRegistry.GetModel(modelID); ok && m.ContextWindow > 0 {
		return m.ContextWindow
	}
	if cw := DefaultProfile(dialect, modelID).ContextWindow; cw > 0 {
		return cw
	}
	return 128000
}

// SupportsThinking reports whether modelID supports adjustable thinking/reasoning.
func SupportsThinking(modelID string) bool {
	if m, ok := defaultRegistry.GetModel(modelID); ok {
		return m.SupportsThinking
	}
	low := strings.ToLower(strings.TrimSpace(modelID))
	for _, sub := range []string{"reasoner", "thinking", "-r1", "opus", "sonnet", "gpt-5", "o3", "o4", "gemini-2.5-pro", "grok-3-mini", "qwen3", "minimax-m1", "glm-4.5"} {
		if strings.Contains(low, sub) {
			return true
		}
	}
	return false
}

// SupportsVision reports whether modelID supports image/multimodal inputs.
func SupportsVision(modelID string) bool {
	if m, ok := defaultRegistry.GetModel(modelID); ok {
		return m.SupportsVision
	}
	low := strings.ToLower(strings.TrimSpace(modelID))
	for _, sub := range []string{"gpt-4o", "gpt-4.1", "gpt-5", "claude", "gemini", "vision", "-vl", "kimi-k2.5", "doubao-seed"} {
		if strings.Contains(low, sub) {
			return true
		}
	}
	return false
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

// ModelsForProvider returns all catalog entries belonging to providerID.
func (r *Registry) ModelsForProvider(providerID string) []ModelEntry {
	pid := strings.TrimSpace(providerID)
	var out []ModelEntry
	for _, m := range r.models {
		if strings.EqualFold(m.ProviderID, pid) || strings.EqualFold(m.Provider, pid) {
			out = append(out, m)
		}
	}
	return out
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
			prof.CompactThresholdTokens = 0
			if prof.ContextWindow >= 1_000_000 {
				if prof.CompactThresholdRatio > 0.69 {
					prof.CompactThresholdRatio = 0.69
				}
				prof.CompactThresholdTokens = prof.EffectiveCompactionThreshold()
			} else {
				prof.CompactThresholdTokens = int(float64(prof.ContextWindow) * prof.CompactThresholdRatio)
			}
		}
		if m.SupportsThinking && prof.ThinkingEffort == "off" {
			prof.ThinkingEffort = "medium"
		}
	}
	return prof
}
