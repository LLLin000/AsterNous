// Package auth provides pure-Go encrypted credential storage, a 5-tier
// resolution cascade, OAuth PKCE / RFC 8628 Device-Code flows, local model
// probing, and the canonical provider catalog for AsterNous.
package auth

import (
	"sort"
	"strings"

	"github.com/LLLin000/AsterNous/pkg/model"
)

// AuthKind identifies the authentication mechanism used by a ProviderSpec.
type AuthKind string

const (
	AuthOAuthPKCE  AuthKind = "oauth_pkce"
	AuthDeviceCode AuthKind = "device_code"
	AuthAPIKey     AuthKind = "api_key"
	AuthLocal      AuthKind = "local"
	AuthCustom     AuthKind = "custom"
)

// ExaEnvVars declares environment variables checked for the Exa web search key.
var ExaEnvVars = []string{"EXA_API_KEY"}

// ProviderSpec describes a supported model provider, its authentication method,
// optional vendor login grouping, and curated model catalog entries.
type ProviderSpec struct {
	ID                     string               `json:"id"`
	Name                   string               `json:"name"`
	LoginGroup             string               `json:"login_group,omitempty"`
	GroupTitle             string               `json:"group_title,omitempty"`
	AuthKind               AuthKind             `json:"auth_kind"`
	Dialect                model.Dialect        `json:"dialect"`
	DefaultBaseURL         string               `json:"default_base_url,omitempty"`
	DefaultModel           string               `json:"default_model,omitempty"`
	EnvVars                []string             `json:"env_vars,omitempty"`
	Models                 []model.CatalogEntry `json:"models,omitempty"`
	Subtitle               string               `json:"subtitle,omitempty"`
	Order                  int                  `json:"order"`
	AuthURL                string               `json:"auth_url,omitempty"`
	TokenURL               string               `json:"token_url,omitempty"`
	RefreshURL             string               `json:"refresh_url,omitempty"`
	DeviceCodeURL          string               `json:"device_code_url,omitempty"`
	DeviceVerifyURL        string               `json:"device_verify_url,omitempty"`
	DeviceTokenURL         string               `json:"device_token_url,omitempty"`
	CopilotTokenURL        string               `json:"copilot_token_url,omitempty"`
	ConsoleURL             string               `json:"console_url,omitempty"`
	ClientID               string               `json:"client_id,omitempty"`
	Scopes                 []string             `json:"scopes,omitempty"`
	SupportsManualRedirect bool                 `json:"supports_manual_redirect,omitempty"`
	PreferredCallbackPort  int                  `json:"preferred_callback_port,omitempty"`
	FallbackCallbackPort   int                  `json:"fallback_callback_port,omitempty"`
	CallbackPath           string               `json:"callback_path,omitempty"`
	UseLocalhostRedirect   bool                 `json:"use_localhost_redirect,omitempty"`
	TokenFormat            string               `json:"token_format,omitempty"`
	AuthParams             map[string]string    `json:"auth_params,omitempty"`
	UserAgent              string               `json:"user_agent,omitempty"`
	RefreshLeadSeconds     int                  `json:"refresh_lead_seconds,omitempty"`
	LoginRiskWarning       string               `json:"login_risk_warning,omitempty"`
}

// ProviderGroup clusters one or more ProviderSpecs sharing a vendor LoginGroup
// (matching omp's login-group pattern so /login stays compact and scannable).
type ProviderGroup struct {
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	Order   int            `json:"order"`
	Members []ProviderSpec `json:"members"`
}

func cloneModels(in []model.CatalogEntry) []model.CatalogEntry {
	if len(in) == 0 {
		return nil
	}
	out := make([]model.CatalogEntry, len(in))
	copy(out, in)
	return out
}

func modelsByProvider(reg *model.Registry, providerID string) []model.CatalogEntry {
	return cloneModels(reg.ModelsForProvider(providerID))
}

// Catalog returns the ordered omp-style provider catalog (23 entries covering
// featured Chinese & global providers, OpenCode Go, verified subscription
// OAuth/Device-Code flows, honest API-Key-only providers, local runtimes, and
// custom endpoints).
func Catalog() []ProviderSpec {
	reg := model.NewDefaultRegistry()
	openaiModels := modelsByProvider(reg, "openai")
	codexModels := cloneModels(openaiModels)
	for i := range codexModels {
		codexModels[i].ProviderID = "openai-codex"
		codexModels[i].Dialect = model.DialectOpenAIResponses
		codexModels[i].BaseURL = "https://chatgpt.com/backend-api/codex"
	}
	anthropicModels := modelsByProvider(reg, "anthropic")
	geminiModels := modelsByProvider(reg, "gemini")
	kimiModels := modelsByProvider(reg, "kimi")
	glmModels := modelsByProvider(reg, "glm")
	alibabaModels := modelsByProvider(reg, "alibaba")

	copilotModels := []model.CatalogEntry{
		{ID: "gpt-4o", Label: "GPT-4o (Copilot)", Provider: "GitHub Copilot", ProviderID: "github-copilot", Dialect: model.DialectOpenAI, BaseURL: "https://api.githubcopilot.com", ContextWindow: 128000, SupportsVision: true, SupportsTools: true, Roles: []model.ModelRole{model.RoleDefault, model.RoleResearch}},
		{ID: "claude-sonnet-4-5", Label: "Claude 4.5 Sonnet (Copilot)", Provider: "GitHub Copilot", ProviderID: "github-copilot", Dialect: model.DialectOpenAI, BaseURL: "https://api.githubcopilot.com", ContextWindow: 200000, SupportsVision: true, SupportsThinking: true, SupportsTools: true, Roles: []model.ModelRole{model.RoleDeep}},
		{ID: "gpt-4.1", Label: "GPT-4.1 (Copilot)", Provider: "GitHub Copilot", ProviderID: "github-copilot", Dialect: model.DialectOpenAI, BaseURL: "https://api.githubcopilot.com", ContextWindow: 1000000, SupportsVision: true, SupportsTools: true, Roles: []model.ModelRole{model.RoleResearch}},
	}

	specs := []ProviderSpec{
		{
			ID:             "deepseek",
			Name:           "DeepSeek",
			AuthKind:       AuthAPIKey,
			Dialect:        model.DialectOpenAI,
			DefaultBaseURL: "https://api.deepseek.com/v1",
			DefaultModel:   "deepseek-chat",
			ConsoleURL:     "https://platform.deepseek.com/api_keys",
			EnvVars:        []string{"DEEPSEEK_API_KEY"},
			Models:         modelsByProvider(reg, "deepseek"),
			Subtitle:       "高性价比中文与推理旗舰（推荐）",
			Order:          1,
		},
		{
			ID:             model.OpenCodeGoProviderID,
			Name:           "OpenCode Go",
			AuthKind:       AuthAPIKey,
			Dialect:        model.DialectOpenAI,
			DefaultBaseURL: model.OpenCodeGoDefaultBaseURL,
			DefaultModel:   "deepseek-v4.1-flash",
			ConsoleURL:     "https://opencode.ai/go",
			EnvVars:        []string{"OPENCODE_API_KEY"},
			Models:         modelsByProvider(reg, model.OpenCodeGoProviderID),
			Subtitle:       "DeepSeek V4.1 Flash 1214 / Muse Ember 1.1",
			Order:          2,
		},
		{
			ID:                     "openai-codex",
			Name:                   "ChatGPT / Codex 订阅登录",
			LoginGroup:             "openai",
			GroupTitle:             "OpenAI",
			AuthKind:               AuthOAuthPKCE,
			Dialect:                model.DialectOpenAIResponses,
			DefaultBaseURL:         "https://chatgpt.com/backend-api/codex",
			DefaultModel:           "gpt-5",
			Models:                 codexModels,
			Subtitle:               "OAuth PKCE / Device Code（Responses 协议）",
			Order:                  2,
			AuthURL:                "https://auth.openai.com/oauth/authorize",
			TokenURL:               "https://auth.openai.com/oauth/token",
			DeviceCodeURL:          "https://auth.openai.com/api/accounts/deviceauth/usercode",
			DeviceVerifyURL:        "https://auth.openai.com/codex/device",
			DeviceTokenURL:         "https://auth.openai.com/api/accounts/deviceauth/token",
			ClientID:               "app_EMoamEEZ73f0CkXaXp7hrann",
			Scopes:                 []string{"openid", "profile", "email", "offline_access", "api.connectors.read", "api.connectors.invoke"},
			SupportsManualRedirect: true,
			PreferredCallbackPort:  1455,
			FallbackCallbackPort:   1457,
			CallbackPath:           "/auth/callback",
			UseLocalhostRedirect:   true,
			TokenFormat:            "form",
			AuthParams: map[string]string{
				"id_token_add_organizations": "true",
				"codex_cli_simplified_flow":  "true",
				"originator":                 "asterlab",
			},
			RefreshLeadSeconds: 300,
			LoginRiskWarning:   "订阅登录受服务商条款约束，仅限个人授权账号使用。",
		},
		{
			ID:             "openai",
			Name:           "OpenAI API Key",
			LoginGroup:     "openai",
			GroupTitle:     "OpenAI",
			AuthKind:       AuthAPIKey,
			Dialect:        model.DialectOpenAI,
			DefaultBaseURL: "https://api.openai.com/v1",
			DefaultModel:   "gpt-4o",
			ConsoleURL:     "https://platform.openai.com/api-keys",
			EnvVars:        []string{"OPENAI_API_KEY"},
			Models:         cloneModels(openaiModels),
			Subtitle:       "GPT-5 / GPT-4.1 / GPT-4o / o3",
			Order:          3,
		},
		{
			ID:                     "anthropic-oauth",
			Name:                   "Claude 订阅登录",
			LoginGroup:             "anthropic",
			GroupTitle:             "Anthropic",
			AuthKind:               AuthOAuthPKCE,
			Dialect:                model.DialectAnthropic,
			DefaultBaseURL:         "https://api.anthropic.com",
			DefaultModel:           "claude-sonnet-4-5",
			Models:                 cloneModels(anthropicModels),
			Subtitle:               "OAuth PKCE / 粘贴 code#state 或 sk-ant-oat",
			Order:                  4,
			AuthURL:                "https://claude.ai/oauth/authorize",
			TokenURL:               "https://api.anthropic.com/v1/oauth/token",
			RefreshURL:             "https://platform.claude.com/v1/oauth/token",
			ClientID:               "9d1c250a-e61b-44d9-88ed-5944d1962f5e",
			Scopes:                 []string{"org:create_api_key", "user:profile", "user:inference", "user:sessions:claude_code"},
			SupportsManualRedirect: true,
			PreferredCallbackPort:  54545,
			CallbackPath:           "/callback",
			UseLocalhostRedirect:   true,
			TokenFormat:            "json",
			AuthParams: map[string]string{
				"code": "true",
			},
			RefreshLeadSeconds: 300,
			LoginRiskWarning:   "订阅登录受服务商条款约束，仅限个人授权账号使用。",
		},
		{
			ID:             "anthropic",
			Name:           "Anthropic API Key",
			LoginGroup:     "anthropic",
			GroupTitle:     "Anthropic",
			AuthKind:       AuthAPIKey,
			Dialect:        model.DialectAnthropic,
			DefaultBaseURL: "https://api.anthropic.com",
			DefaultModel:   "claude-sonnet-4-5",
			ConsoleURL:     "https://console.anthropic.com/settings/keys",
			EnvVars:        []string{"ANTHROPIC_API_KEY"},
			Models:         cloneModels(anthropicModels),
			Subtitle:       "Claude 4.5 Opus / Sonnet / Haiku",
			Order:          5,
		},
		{
			ID:                 "github-copilot",
			Name:               "GitHub Copilot",
			AuthKind:           AuthDeviceCode,
			Dialect:            model.DialectOpenAI,
			DefaultBaseURL:     "https://api.githubcopilot.com",
			DefaultModel:       "gpt-4o",
			EnvVars:            []string{"GITHUB_TOKEN", "GH_TOKEN"},
			Models:             copilotModels,
			Subtitle:           "RFC 8628 Device Code 登录",
			Order:              6,
			DeviceCodeURL:      "https://github.com/login/device/code",
			TokenURL:           "https://github.com/login/oauth/access_token",
			CopilotTokenURL:    "https://api.github.com/copilot_internal/v2/token",
			ClientID:           "Ov23li8tweQw6odWQebz",
			Scopes:             []string{"read:user"},
			UserAgent:          "copilot-developer-action/0.0.1",
			RefreshLeadSeconds: 300,
		},
		{
			ID:             "gemini",
			Name:           "Gemini API Key",
			LoginGroup:     "google",
			GroupTitle:     "Google Gemini",
			AuthKind:       AuthAPIKey,
			Dialect:        model.DialectGemini,
			DefaultBaseURL: "https://generativelanguage.googleapis.com/v1beta",
			DefaultModel:   "gemini-2.5-pro",
			ConsoleURL:     "https://aistudio.google.com/apikey",
			EnvVars:        []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"},
			Models:         cloneModels(geminiModels),
			Subtitle:       "Gemini 2.5 Pro / Flash · 1M 上下文（仅 API Key）",
			Order:          7,
		},
		{
			ID:                     "kimi-code",
			Name:                   "Kimi Code 订阅 / OAuth",
			LoginGroup:             "kimi",
			GroupTitle:             "Kimi / Moonshot",
			AuthKind:               AuthDeviceCode,
			Dialect:                model.DialectOpenAI,
			DefaultBaseURL:         "https://api.kimi.com/coding/v1",
			DefaultModel:           "kimi-k2.5",
			EnvVars:                []string{"KIMI_API_KEY"},
			Models:                 cloneModels(kimiModels),
			Subtitle:               "Device Code / 订阅密钥",
			Order:                  8,
			DeviceCodeURL:          "https://auth.kimi.com/api/oauth/device_authorization",
			TokenURL:               "https://auth.kimi.com/api/oauth/token",
			ClientID:               "17e5f671-d194-4dfb-9706-5516cb48c098",
			SupportsManualRedirect: true,
			RefreshLeadSeconds:     300,
		},
		{
			ID:             "kimi",
			Name:           "Moonshot / Kimi API Key",
			LoginGroup:     "kimi",
			GroupTitle:     "Kimi / Moonshot",
			AuthKind:       AuthAPIKey,
			Dialect:        model.DialectOpenAI,
			DefaultBaseURL: "https://api.moonshot.cn/v1",
			DefaultModel:   "kimi-k2.5",
			ConsoleURL:     "https://platform.moonshot.cn/console/api-keys",
			EnvVars:        []string{"MOONSHOT_API_KEY", "KIMI_API_KEY"},
			Models:         cloneModels(kimiModels),
			Subtitle:       "Kimi K2.5 / K2 Thinking",
			Order:          9,
		},
		{
			ID:             "glm-coding",
			Name:           "GLM Coding Plan",
			LoginGroup:     "glm",
			GroupTitle:     "智谱 GLM / Z.ai",
			AuthKind:       AuthAPIKey,
			Dialect:        model.DialectOpenAI,
			DefaultBaseURL: "https://open.bigmodel.cn/api/coding/paas/v4",
			DefaultModel:   "glm-4.5",
			ConsoleURL:     "https://open.bigmodel.cn/usercenter/apikeys",
			EnvVars:        []string{"GLM_API_KEY", "ZHIPU_API_KEY"},
			Models:         cloneModels(glmModels),
			Subtitle:       "智谱编码订阅端点（API Key）",
			Order:          10,
		},
		{
			ID:             "glm",
			Name:           "智谱 API Key",
			LoginGroup:     "glm",
			GroupTitle:     "智谱 GLM / Z.ai",
			AuthKind:       AuthAPIKey,
			Dialect:        model.DialectOpenAI,
			DefaultBaseURL: "https://open.bigmodel.cn/api/paas/v4",
			DefaultModel:   "glm-4.5",
			ConsoleURL:     "https://open.bigmodel.cn/usercenter/apikeys",
			EnvVars:        []string{"ZHIPU_API_KEY", "GLM_API_KEY"},
			Models:         cloneModels(glmModels),
			Subtitle:       "GLM-4.5 / GLM-4.5-Air",
			Order:          11,
		},
		{
			ID:             "alibaba-coding",
			Name:           "阿里云 Coding Plan",
			LoginGroup:     "alibaba",
			GroupTitle:     "阿里云百炼 / Qwen",
			AuthKind:       AuthAPIKey,
			Dialect:        model.DialectOpenAI,
			DefaultBaseURL: "https://coding.dashscope.aliyuncs.com/v1",
			DefaultModel:   "qwen3-max",
			ConsoleURL:     "https://bailian.console.aliyun.com/?apiKey=1",
			EnvVars:        []string{"DASHSCOPE_API_KEY"},
			Models:         cloneModels(alibabaModels),
			Subtitle:       "阿里云编码订阅端点（API Key）",
			Order:          12,
		},
		{
			ID:             "alibaba",
			Name:           "阿里云百炼 API Key",
			LoginGroup:     "alibaba",
			GroupTitle:     "阿里云百炼 / Qwen",
			AuthKind:       AuthAPIKey,
			Dialect:        model.DialectOpenAI,
			DefaultBaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1",
			DefaultModel:   "qwen3-max",
			ConsoleURL:     "https://bailian.console.aliyun.com/?apiKey=1",
			EnvVars:        []string{"DASHSCOPE_API_KEY"},
			Models:         cloneModels(alibabaModels),
			Subtitle:       "Qwen3 Max / Qwen-Plus / Coder",
			Order:          13,
		},
		{
			ID:             "volcengine",
			Name:           "火山引擎 / 豆包 Ark",
			AuthKind:       AuthAPIKey,
			Dialect:        model.DialectOpenAI,
			DefaultBaseURL: "https://ark.cn-beijing.volces.com/api/v3",
			DefaultModel:   "doubao-seed-1-6",
			ConsoleURL:     "https://console.volcengine.com/ark/region:ark+cn-beijing/apiKey",
			EnvVars:        []string{"VOLCENGINE_API_KEY", "ARK_API_KEY"},
			Models:         modelsByProvider(reg, "volcengine"),
			Subtitle:       "豆包 Seed 1.6 / DeepSeek-R1",
			Order:          14,
		},
		{
			ID:             "siliconflow",
			Name:           "硅基流动 SiliconFlow",
			AuthKind:       AuthAPIKey,
			Dialect:        model.DialectOpenAI,
			DefaultBaseURL: "https://api.siliconflow.cn/v1",
			DefaultModel:   "deepseek-ai/DeepSeek-V3",
			ConsoleURL:     "https://cloud.siliconflow.cn/account/ak",
			EnvVars:        []string{"SILICONFLOW_API_KEY"},
			Models:         modelsByProvider(reg, "siliconflow"),
			Subtitle:       "DeepSeek V3 / R1 国内高速节点",
			Order:          15,
		},
		{
			ID:             "minimax",
			Name:           "MiniMax",
			AuthKind:       AuthAPIKey,
			Dialect:        model.DialectOpenAI,
			DefaultBaseURL: "https://api.minimaxi.com/v1",
			DefaultModel:   "MiniMax-M1",
			ConsoleURL:     "https://platform.minimaxi.com/user-center/basic-information/interface-key",
			EnvVars:        []string{"MINIMAX_API_KEY"},
			Models:         modelsByProvider(reg, "minimax"),
			Subtitle:       "MiniMax-M1 / Text-01 · 1M 上下文",
			Order:          16,
		},
		{
			ID:                     "openrouter",
			Name:                   "OpenRouter",
			AuthKind:               AuthOAuthPKCE,
			Dialect:                model.DialectOpenAI,
			DefaultBaseURL:         "https://openrouter.ai/api/v1",
			DefaultModel:           "anthropic/claude-sonnet-4-5",
			ConsoleURL:             "https://openrouter.ai/settings/keys",
			EnvVars:                []string{"OPENROUTER_API_KEY"},
			Models:                 modelsByProvider(reg, "openrouter"),
			Subtitle:               "PKCE 一键授权或粘贴 sk-or-... 密钥",
			Order:                  17,
			AuthURL:                "https://openrouter.ai/auth",
			TokenURL:               "https://openrouter.ai/api/v1/auth/keys",
			SupportsManualRedirect: true,
			PreferredCallbackPort:  54549,
			CallbackPath:           "/callback",
			UseLocalhostRedirect:   true,
			TokenFormat:            "openrouter",
		},
		{
			ID:             "xai",
			Name:           "xAI (Grok)",
			AuthKind:       AuthAPIKey,
			Dialect:        model.DialectOpenAI,
			DefaultBaseURL: "https://api.x.ai/v1",
			DefaultModel:   "grok-3",
			ConsoleURL:     "https://console.x.ai/",
			EnvVars:        []string{"XAI_API_KEY"},
			Models:         modelsByProvider(reg, "xai"),
			Subtitle:       "Grok 3 / Grok 3 Mini",
			Order:          18,
		},
		{
			ID:             "mistral",
			Name:           "Mistral",
			AuthKind:       AuthAPIKey,
			Dialect:        model.DialectOpenAI,
			DefaultBaseURL: "https://api.mistral.ai/v1",
			DefaultModel:   "mistral-large-latest",
			ConsoleURL:     "https://console.mistral.ai/api-keys/",
			EnvVars:        []string{"MISTRAL_API_KEY"},
			Models:         modelsByProvider(reg, "mistral"),
			Subtitle:       "Mistral Large",
			Order:          19,
		},
		{
			ID:             "ollama",
			Name:           "本地 Ollama",
			AuthKind:       AuthLocal,
			Dialect:        model.DialectOpenAI,
			DefaultBaseURL: "http://127.0.0.1:11434/v1",
			DefaultModel:   "qwen2.5:14b",
			Models:         modelsByProvider(reg, "ollama"),
			Subtitle:       "免密离线运行 · 自动探测 /api/tags",
			Order:          20,
		},
		{
			ID:             "lmstudio",
			Name:           "本地 LM Studio",
			AuthKind:       AuthLocal,
			Dialect:        model.DialectOpenAI,
			DefaultBaseURL: "http://127.0.0.1:1234/v1",
			DefaultModel:   "local-model",
			Subtitle:       "免密离线运行 · 自动探测 /v1/models",
			Order:          21,
		},
		{
			ID:       "custom",
			Name:     "自定义兼容端点",
			AuthKind: AuthCustom,
			Dialect:  model.DialectOpenAI,
			Subtitle: "任意 OpenAI / Anthropic / Gemini 兼容服务",
			Order:    22,
		},
	}

	sort.SliceStable(specs, func(i, j int) bool {
		return specs[i].Order < specs[j].Order
	})
	return specs
}

// LookupProvider finds a ProviderSpec by ID (case-insensitive).
func LookupProvider(id string) (ProviderSpec, bool) {
	q := strings.TrimSpace(id)
	if q == "" {
		return ProviderSpec{}, false
	}
	for _, spec := range Catalog() {
		if strings.EqualFold(spec.ID, q) {
			return spec, true
		}
	}
	return ProviderSpec{}, false
}

// EnvVarsForProvider returns all declared env var names for providerID.
// Supports "exa" in addition to every catalog provider.
func EnvVarsForProvider(providerID string) []string {
	q := strings.ToLower(strings.TrimSpace(providerID))
	if q == "exa" {
		out := make([]string, len(ExaEnvVars))
		copy(out, ExaEnvVars)
		return out
	}
	if spec, ok := LookupProvider(q); ok && len(spec.EnvVars) > 0 {
		out := make([]string, len(spec.EnvVars))
		copy(out, spec.EnvVars)
		return out
	}
	return nil
}

// AllEnvVars returns a map of providerID -> declared environment variable names
// covering all catalog providers plus Exa web search.
func AllEnvVars() map[string][]string {
	out := make(map[string][]string)
	for _, spec := range Catalog() {
		if len(spec.EnvVars) > 0 {
			cp := make([]string, len(spec.EnvVars))
			copy(cp, spec.EnvVars)
			out[spec.ID] = cp
		}
	}
	out["exa"] = append([]string(nil), ExaEnvVars...)
	return out
}

// LoginGroups groups Catalog() entries by LoginGroup while keeping ungrouped
// providers as single-member groups, preserving Order.
func LoginGroups() []ProviderGroup {
	specs := Catalog()
	var groups []ProviderGroup
	index := make(map[string]int)
	for _, s := range specs {
		gid := s.LoginGroup
		title := s.GroupTitle
		if gid == "" {
			gid = s.ID
			title = s.Name
		}
		if idx, exists := index[gid]; exists {
			groups[idx].Members = append(groups[idx].Members, s)
			continue
		}
		index[gid] = len(groups)
		groups = append(groups, ProviderGroup{
			ID:      gid,
			Title:   title,
			Order:   s.Order,
			Members: []ProviderSpec{s},
		})
	}
	return groups
}

// DefaultModelCatalog returns the unified model catalog from pkg/model.
func DefaultModelCatalog() []model.CatalogEntry {
	return model.NewDefaultRegistry().ListModels()
}
