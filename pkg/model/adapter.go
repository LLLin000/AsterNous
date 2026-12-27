package model

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type Dialect string

const (
	DialectOpenAI          Dialect = "openai"
	DialectOpenAIResponses Dialect = "openai-responses"
	DialectAnthropic       Dialect = "anthropic"
	DialectGemini          Dialect = "gemini"
)

type Config struct {
	Dialect     Dialect
	BaseURL     string
	APIKey      string
	Model       string
	MaxTokens   int
	Temperature float32
	HTTPClient  *http.Client
	Headers     map[string]string
	// EnablePromptCache turns on provider prompt caching (Anthropic
	// cache_control blocks; OpenAI Responses retention when opted in).
	EnablePromptCache bool
	// PromptCacheTTL optionally requests extended Anthropic cache TTL (e.g. "1h"),
	// automatically degrading "1h" -> bare "ephemeral" -> disabled on 4xx/SSE rejection.
	PromptCacheTTL string
	// PromptCacheRetention optionally sets OpenAI Responses prompt_cache_retention
	// (e.g. "24h") when cache retention is enabled.
	PromptCacheRetention string
	// PromptCacheKey, when non-empty, is sent as OpenAI prompt_cache_key
	// for stable cache routing (e.g. per-session).
	PromptCacheKey string
	// StreamIncludeUsage sends stream_options={"include_usage":true} for OpenAI streaming.
	StreamIncludeUsage bool
	// ReasoningEffort configures provider-native thinking/reasoning depth:
	// "" (provider default) | "off" | "low" | "medium" | "high".
	ReasoningEffort string
	// ExtraBody merges additional top-level JSON fields (e.g. OpenRouter "provider": {"sort":"price"})
	// into OpenAI-dialect requests without overriding core fields.
	ExtraBody map[string]any
}

// APIError is returned on non-2xx HTTP responses.
type APIError struct {
	StatusCode int
	RetryAfter time.Duration
	Body       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("model API status %d: %s", e.StatusCode, e.Body)
}

func (e *APIError) Retryable() bool {
	switch e.StatusCode {
	case 429, 500, 502, 503, 504:
		return true
	}
	return false
}

func apiError(resp *http.Response, body []byte) *APIError {
	return &APIError{
		StatusCode: resp.StatusCode,
		RetryAfter: ParseRetryAfterHeader(resp.Header, time.Now()),
		Body:       string(body),
	}
}

const (
	cacheStageFull          int32 = 0 // full cache_control (with optional TTL) / retention
	cacheStageBareEphemeral int32 = 1 // degraded: bare {"type":"ephemeral"} (TTL dropped)
	cacheStageDisabled      int32 = 2 // degraded: cache_control / retention completely disabled

	maxAnthropicCacheBreakpoints = 4
	anthropicDecimationInterval  = 15
)

type cacheDegradeState struct {
	stage atomic.Int32
}

type Adapter struct {
	config          Config
	tools           []*schema.ToolInfo
	cacheState      *cacheDegradeState
	openCodeSession string
}

var _ einomodel.ToolCallingChatModel = (*Adapter)(nil)

func NewAdapter(config Config) (*Adapter, error) {
	if config.Dialect != DialectOpenAI && config.Dialect != DialectOpenAIResponses && config.Dialect != DialectAnthropic && config.Dialect != DialectGemini {
		return nil, fmt.Errorf("unsupported dialect %q", config.Dialect)
	}
	if config.BaseURL == "" || config.Model == "" {
		return nil, fmt.Errorf("BaseURL and Model are required")
	}
	if config.HTTPClient == nil {
		config.HTTPClient = http.DefaultClient
	}
	return &Adapter{
		config:          config,
		cacheState:      &cacheDegradeState{},
		openCodeSession: newOpenCodeSessionID(config.PromptCacheKey),
	}, nil
}

func (a *Adapter) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	copy := *a
	copy.tools = append([]*schema.ToolInfo(nil), tools...)
	return &copy, nil
}

// isCacheControlRejection detects strict relay/proxy rejections of Anthropic
// cache_control / TTL blocks or OpenAI prompt_cache_retention (either HTTP 4xx
// bodies or HTTP 200 SSE error frames).
func isCacheControlRejection(body string) bool {
	l := strings.ToLower(body)
	if strings.Contains(l, "cache_control") || strings.Contains(l, "prompt_cache") || strings.Contains(l, "ephemeral") {
		return true
	}
	if strings.Contains(l, "ttl") && (strings.Contains(l, "cache") || strings.Contains(l, "invalid") || strings.Contains(l, "unsupported") || strings.Contains(l, "unexpected") || strings.Contains(l, "extra")) {
		return true
	}
	return strings.Contains(l, "extra_forbidden") || (strings.Contains(l, "unknown field") && strings.Contains(l, "cache"))
}

func (a *Adapter) currentCacheStage() int32 {
	if a.cacheState == nil {
		return cacheStageFull
	}
	return a.cacheState.stage.Load()
}

func (a *Adapter) hasActiveCacheFeature(cfg Config) bool {
	switch cfg.Dialect {
	case DialectAnthropic:
		return cfg.EnablePromptCache
	case DialectOpenAIResponses:
		return effectiveResponsesRetention(cfg) != ""
	default:
		return false
	}
}

// degradeCacheControl steps down one cache feature level:
// Anthropic with TTL: stage 0 (ttl) -> stage 1 (bare ephemeral) -> stage 2 (disabled).
// Anthropic without TTL / OpenAI Responses: stage 0 -> stage 2 (disabled).
func (a *Adapter) degradeCacheControl() bool {
	if a.cacheState == nil {
		a.cacheState = &cacheDegradeState{}
	}
	for {
		cur := a.cacheState.stage.Load()
		if cur >= cacheStageDisabled {
			return false
		}
		var next int32
		if a.config.Dialect == DialectAnthropic && cur == cacheStageFull && strings.TrimSpace(a.config.PromptCacheTTL) != "" {
			next = cacheStageBareEphemeral
		} else {
			next = cacheStageDisabled
		}
		if a.cacheState.stage.CompareAndSwap(cur, next) {
			return true
		}
	}
}

func (a *Adapter) effectiveConfig() Config {
	cfg := a.config
	stage := a.currentCacheStage()
	switch stage {
	case cacheStageBareEphemeral:
		cfg.PromptCacheTTL = ""
	case cacheStageDisabled:
		cfg.EnablePromptCache = false
		cfg.PromptCacheTTL = ""
		cfg.PromptCacheRetention = ""
	}
	return cfg
}

func (a *Adapter) Generate(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	for attempt := 0; attempt < 3; attempt++ {
		cfg := a.effectiveConfig()
		body, endpoint, err := a.requestWithConfig(cfg, input, opts, false)
		if err != nil {
			return nil, err
		}
		resp, err := a.do(ctx, endpoint, body)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if resp.StatusCode >= 400 && resp.StatusCode < 500 && a.hasActiveCacheFeature(cfg) && isCacheControlRejection(string(data)) && a.degradeCacheControl() {
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, apiError(resp, data)
		}
		return a.decode(data)
	}
	return nil, fmt.Errorf("model Generate exceeded cache degradation retries")
}

func (a *Adapter) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	for attempt := 0; attempt < 3; attempt++ {
		cfg := a.effectiveConfig()
		body, endpoint, err := a.requestWithConfig(cfg, input, opts, true)
		if err != nil {
			return nil, err
		}
		resp, err := a.do(ctx, endpoint, body)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			data, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode >= 400 && resp.StatusCode < 500 && a.hasActiveCacheFeature(cfg) && isCacheControlRejection(string(data)) && a.degradeCacheControl() {
				continue
			}
			return nil, apiError(resp, data)
		}

		// Peek initial SSE frame for strict proxies that return HTTP 200 with a
		// first-frame JSON/SSE error rejecting cache_control/ttl before any real delta.
		br := bufio.NewReaderSize(resp.Body, 4096)
		if a.hasActiveCacheFeature(cfg) {
			if peek, perr := br.Peek(512); (perr == nil || perr == io.EOF) && len(peek) > 0 {
				head := string(peek)
				if strings.Contains(strings.ToLower(head), `"error"`) && isCacheControlRejection(head) && a.degradeCacheControl() {
					resp.Body.Close()
					continue
				}
			}
		}

		reader, writer := schema.Pipe[*schema.Message](16)
		go func() {
			defer writer.Close()
			defer resp.Body.Close()
			if err := a.readStream(ctx, br, writer); err != nil {
				writer.Send(nil, err)
			}
		}()
		return reader, nil
	}
	return nil, fmt.Errorf("model Stream exceeded cache degradation retries")
}

func (a *Adapter) do(ctx context.Context, endpoint string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	useAnthropicBearer := strings.HasPrefix(strings.TrimSpace(a.config.APIKey), "sk-ant-oat") ||
		strings.EqualFold(strings.TrimSpace(a.config.Headers["X-Anthropic-Auth-Mode"]), "bearer")
	for k, v := range a.config.Headers {
		if strings.EqualFold(k, "X-Anthropic-Auth-Mode") {
			continue
		}
		req.Header.Set(k, v)
	}
	switch a.config.Dialect {
	case DialectOpenAI, DialectOpenAIResponses:
		if a.config.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+a.config.APIKey)
		}
	case DialectAnthropic:
		if useAnthropicBearer {
			req.Header.Del("x-api-key")
			if a.config.APIKey != "" {
				req.Header.Set("Authorization", "Bearer "+a.config.APIKey)
			}
			const oauthBeta = "oauth-2025-04-20,claude-code-20250219"
			if existing := strings.TrimSpace(req.Header.Get("anthropic-beta")); existing == "" {
				req.Header.Set("anthropic-beta", oauthBeta)
			} else if !strings.Contains(existing, "oauth-2025-04-20") {
				req.Header.Set("anthropic-beta", existing+","+oauthBeta)
			}
		} else if a.config.APIKey != "" {
			req.Header.Set("x-api-key", a.config.APIKey)
		}
		req.Header.Set("anthropic-version", "2023-06-01")
	}
	if isOpenCodeHost(endpoint) || isOpenCodeHost(a.config.BaseURL) {
		if strings.TrimSpace(req.Header.Get("User-Agent")) == "" {
			req.Header.Set("User-Agent", OpenCodeUserAgent)
		}
		if strings.TrimSpace(req.Header.Get("x-opencode-session")) == "" {
			sessID := a.openCodeSession
			if sessID == "" {
				sessID = newOpenCodeSessionID(a.config.PromptCacheKey)
			}
			req.Header.Set("x-opencode-session", sessID)
		}
	}
	return a.config.HTTPClient.Do(req)
}

// BuildRequestBody renders the exact deterministic wire JSON request body and
// endpoint URL for input without issuing an HTTP request.
func (a *Adapter) BuildRequestBody(input []*schema.Message, stream bool) ([]byte, string, error) {
	return a.requestWithConfig(a.effectiveConfig(), input, nil, stream)
}

// BuildRequestBodyWithOpts renders the exact deterministic wire JSON request body
// and endpoint URL with explicit einomodel options (such as WithToolChoice).
func (a *Adapter) BuildRequestBodyWithOpts(input []*schema.Message, opts []einomodel.Option, stream bool) ([]byte, string, error) {
	return a.requestWithConfig(a.effectiveConfig(), input, opts, stream)
}

func inputHasToolHistory(input []*schema.Message) bool {
	for _, m := range input {
		if m == nil {
			continue
		}
		if m.Role == schema.Tool || len(m.ToolCalls) > 0 {
			return true
		}
	}
	return false
}

func (a *Adapter) request(input []*schema.Message, opts []einomodel.Option, stream bool) ([]byte, string, error) {
	return a.requestWithConfig(a.effectiveConfig(), input, opts, stream)
}

func (a *Adapter) requestWithConfig(config Config, input []*schema.Message, opts []einomodel.Option, stream bool) ([]byte, string, error) {
	common := einomodel.GetCommonOptions(nil, opts...)
	if common.Model != nil {
		config.Model = *common.Model
	}
	if common.Temperature != nil {
		config.Temperature = *common.Temperature
	}
	if common.MaxTokens != nil {
		config.MaxTokens = *common.MaxTokens
	}
	tools := a.tools
	if common.Tools != nil {
		tools = common.Tools
	}
	disableTools := common.ToolChoice != nil && *common.ToolChoice == schema.ToolChoiceForbidden
	hasToolHist := disableTools && inputHasToolHistory(input)

	var value any
	var endpoint string
	switch config.Dialect {
	case DialectOpenAI:
		messages, err := openAIMessages(input)
		if err != nil {
			return nil, "", err
		}
		p := map[string]any{"model": config.Model, "messages": messages, "stream": stream}
		if config.MaxTokens > 0 {
			p["max_tokens"] = config.MaxTokens
		}
		if config.Temperature != 0 {
			p["temperature"] = config.Temperature
		}
		// Portable wrap-up: omit tools & tool_choice completely when ToolChoiceForbidden
		// so endpoints with supportsNoneToolChoice=false never reject with HTTP 400.
		if !disableTools && len(tools) > 0 {
			defs, err := openAITools(tools)
			if err != nil {
				return nil, "", err
			}
			p["tools"] = defs
		}
		if key := strings.TrimSpace(config.PromptCacheKey); key != "" {
			p["prompt_cache_key"] = key
		}
		if stream && config.StreamIncludeUsage {
			p["stream_options"] = map[string]any{"include_usage": true}
		}
		if eff := NormalizeReasoningEffort(config.ReasoningEffort); eff != "" && eff != "off" {
			p["reasoning_effort"] = eff
		}
		for k, v := range config.ExtraBody {
			if _, exists := p[k]; !exists {
				p[k] = v
			}
		}
		value, endpoint = p, strings.TrimRight(config.BaseURL, "/")+"/chat/completions"
	case DialectOpenAIResponses:
		items, instructions, err := openAIResponsesInput(input)
		if err != nil {
			return nil, "", err
		}
		p := map[string]any{
			"model":  config.Model,
			"input":  items,
			"store":  false,
			"stream": stream,
		}
		if instructions != "" {
			p["instructions"] = instructions
		}
		if config.MaxTokens > 0 {
			p["max_output_tokens"] = config.MaxTokens
		}
		if config.Temperature != 0 {
			p["temperature"] = config.Temperature
		}
		// Portable wrap-up (OMP tool-choice.ts rule): omit both tools and tool_choice
		// under ToolChoiceForbidden so Responses-compatible endpoints that only accept
		// tool_choice:"auto" (e.g. OpenCode Go / muse-ember-1.1) never reject with HTTP 400.
		if !disableTools && len(tools) > 0 {
			defs, err := openAIResponsesTools(tools)
			if err != nil {
				return nil, "", err
			}
			p["tools"] = defs
		}
		if key := strings.TrimSpace(config.PromptCacheKey); key != "" {
			p["prompt_cache_key"] = key
		}
		if ret := effectiveResponsesRetention(config); ret != "" {
			p["prompt_cache_retention"] = ret
		}
		if eff := NormalizeReasoningEffort(config.ReasoningEffort); eff != "" && eff != "off" {
			p["reasoning"] = map[string]any{"effort": eff}
		}
		for k, v := range config.ExtraBody {
			if _, exists := p[k]; !exists {
				p[k] = v
			}
		}
		value, endpoint = p, strings.TrimRight(config.BaseURL, "/")+"/responses"
	case DialectAnthropic:
		messages, system, err := anthropicMessages(input)
		if err != nil {
			return nil, "", err
		}
		p := map[string]any{"model": config.Model, "messages": messages, "max_tokens": config.MaxTokens, "stream": stream}
		if p["max_tokens"] == 0 {
			p["max_tokens"] = 1024
		}
		if eff := NormalizeReasoningEffort(config.ReasoningEffort); eff != "" && eff != "off" {
			var budget int
			switch eff {
			case "low":
				budget = 2048
			case "medium":
				budget = 8192
			case "high":
				budget = 16384
			}
			if budget > 0 {
				if mt, ok := p["max_tokens"].(int); ok && mt <= budget {
					p["max_tokens"] = budget + 4096
				}
				p["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget}
			}
		}
		var defs []any
		// Anthropic requires `tools` whenever `tool_use`/`tool_result` appear in `messages`;
		// in that case enforce disabling via `tool_choice: {"type":"none"}` (also preserves cache).
		// When no tool history exists, omit `tools` completely.
		if (!disableTools || hasToolHist) && len(tools) > 0 {
			defs, err = anthropicTools(tools)
			if err != nil {
				return nil, "", err
			}
			p["tools"] = defs
			if disableTools {
				p["tool_choice"] = map[string]any{"type": "none"}
			}
		}
		if config.Temperature != 0 {
			p["temperature"] = config.Temperature
		}
		if config.EnablePromptCache {
			applyAnthropicCacheBreakpoints(p, system, defs, messages, config.PromptCacheTTL)
		} else if system != "" {
			p["system"] = system
		}
		value, endpoint = p, strings.TrimRight(config.BaseURL, "/")+"/messages"
	case DialectGemini:
		contents, system, err := geminiContents(input)
		if err != nil {
			return nil, "", err
		}
		p := map[string]any{"contents": contents}
		gen := map[string]any{}
		if config.MaxTokens > 0 {
			gen["maxOutputTokens"] = config.MaxTokens
		}
		if config.Temperature != 0 {
			gen["temperature"] = config.Temperature
		}
		if eff := NormalizeReasoningEffort(config.ReasoningEffort); eff != "" {
			var budget int
			switch eff {
			case "off":
				budget = 0
			case "low":
				budget = 1024
			case "medium":
				budget = 4096
			case "high":
				budget = 16384
			}
			gen["thinkingConfig"] = map[string]any{"thinkingBudget": budget}
		}
		if len(gen) != 0 {
			p["generationConfig"] = gen
		}
		if system != "" {
			p["systemInstruction"] = map[string]any{"parts": []any{map[string]any{"text": system}}}
		}
		if (!disableTools || hasToolHist) && len(tools) > 0 {
			defs, err := geminiTools(tools)
			if err != nil {
				return nil, "", err
			}
			p["tools"] = defs
			if disableTools {
				p["toolConfig"] = map[string]any{
					"functionCallingConfig": map[string]any{"mode": "NONE"},
				}
			}
		}
		action := "generateContent"
		if stream {
			action = "streamGenerateContent"
		}
		endpoint = strings.TrimRight(config.BaseURL, "/") + "/models/" + config.Model + ":" + action
		if stream {
			endpoint += "?alt=sse"
		}
		value = p
	}
	data, err := json.Marshal(value)
	return data, endpoint, err
}

func effectiveResponsesRetention(cfg Config) string {
	if r := strings.TrimSpace(cfg.PromptCacheRetention); r != "" {
		return r
	}
	if cfg.EnablePromptCache && strings.EqualFold(strings.TrimSpace(cfg.PromptCacheTTL), "24h") {
		return "24h"
	}
	return ""
}

func anthropicCacheControl(ttl string) map[string]any {
	cc := map[string]any{"type": "ephemeral"}
	if t := strings.TrimSpace(ttl); t != "" {
		cc["ttl"] = t
	}
	return cc
}

func attachAnthropicMessageBreakpoint(msg any, ttl string) bool {
	m, ok := msg.(map[string]any)
	if !ok {
		return false
	}
	blocks, ok := m["content"].([]any)
	if !ok || len(blocks) == 0 {
		return false
	}
	lastBlock, ok := blocks[len(blocks)-1].(map[string]any)
	if !ok {
		return false
	}
	lastBlock["cache_control"] = anthropicCacheControl(ttl)
	return true
}

// applyAnthropicCacheBreakpoints allocates up to 4 Anthropic cache_control
// breakpoints deterministically (OMP pattern):
//  1. system block (1 slot)
//  2. last tool definition (1 slot)
//  3. rolling message slots (remaining slots, up to 2):
//     - messages[last] (newest turn)
//     - latest 15-turn decimation anchor (largest i < last with i % 15 == 0)
func applyAnthropicCacheBreakpoints(p map[string]any, system string, defs []any, messages []any, ttl string) {
	used := 0
	if system != "" && used < maxAnthropicCacheBreakpoints {
		p["system"] = []any{map[string]any{
			"type":          "text",
			"text":          system,
			"cache_control": anthropicCacheControl(ttl),
		}}
		used++
	}
	if len(defs) > 0 && used < maxAnthropicCacheBreakpoints {
		if last, ok := defs[len(defs)-1].(map[string]any); ok {
			last["cache_control"] = anthropicCacheControl(ttl)
			used++
		}
	}
	rem := maxAnthropicCacheBreakpoints - used
	if rem <= 0 || len(messages) == 0 {
		return
	}
	lastIdx := len(messages) - 1
	targets := make([]int, 0, 2)
	// Latest 15-turn decimation anchor strictly before lastIdx (i % 15 == 0).
	if rem >= 2 && lastIdx > 0 {
		anchor := ((lastIdx - 1) / anthropicDecimationInterval) * anthropicDecimationInterval
		if anchor >= 0 && anchor < lastIdx {
			targets = append(targets, anchor)
		}
	}
	targets = append(targets, lastIdx)
	for _, idx := range targets {
		if used >= maxAnthropicCacheBreakpoints {
			break
		}
		if attachAnthropicMessageBreakpoint(messages[idx], ttl) {
			used++
		}
	}
}

func openAIMessages(input []*schema.Message) ([]any, error) {
	out := make([]any, 0, len(input))
	for _, m := range input {
		if m == nil {
			continue
		}
		role := string(m.Role)
		p := map[string]any{"role": role}
		if m.Role == schema.Tool {
			p["tool_call_id"] = m.ToolCallID
			if m.ToolName != "" {
				p["name"] = m.ToolName
			}
			p["content"] = m.Content
		} else {
			parts := []any{}
			for _, part := range m.UserInputMultiContent {
				if part.Type == schema.ChatMessagePartTypeText {
					parts = append(parts, map[string]any{"type": "text", "text": part.Text})
				}
				if part.Type == schema.ChatMessagePartTypeImageURL && part.Image != nil {
					url := ""
					if part.Image.URL != nil {
						url = *part.Image.URL
					}
					if part.Image.Base64Data != nil {
						url = "data:" + part.Image.MIMEType + ";base64," + *part.Image.Base64Data
					}
					parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": url}})
				}
			}
			if len(parts) > 0 {
				p["content"] = parts
			} else {
				p["content"] = m.Content
			}
			if len(m.ToolCalls) > 0 {
				p["tool_calls"] = m.ToolCalls
			}
		}
		out = append(out, p)
	}
	return out, nil
}

func sortedToolInfos(tools []*schema.ToolInfo) []*schema.ToolInfo {
	out := make([]*schema.ToolInfo, 0, len(tools))
	for _, t := range tools {
		if t != nil {
			out = append(out, t)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

func openAITools(tools []*schema.ToolInfo) ([]any, error) {
	ordered := sortedToolInfos(tools)
	out := make([]any, 0, len(ordered))
	for _, t := range ordered {
		params, err := toolSchema(t)
		if err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Desc, "parameters": params}})
	}
	return out, nil
}
func openAIResponsesInput(input []*schema.Message) ([]any, string, error) {
	// Pre-scan for valid paired call_ids that appear in an earlier assistant.ToolCalls
	// AND a later schema.Tool message so OpenAI Responses API never rejects the request
	// with HTTP 400 on rewind/cancel/compacted histories.
	seenCalls := make(map[string]struct{})
	pairedCalls := make(map[string]struct{})
	for _, m := range input {
		if m == nil {
			continue
		}
		switch m.Role {
		case schema.Assistant:
			for _, tc := range m.ToolCalls {
				if id := strings.TrimSpace(tc.ID); id != "" {
					seenCalls[id] = struct{}{}
				}
			}
		case schema.Tool:
			if id := strings.TrimSpace(m.ToolCallID); id != "" {
				if _, ok := seenCalls[id]; ok {
					pairedCalls[id] = struct{}{}
				}
			}
		}
	}

	items := make([]any, 0, len(input))
	var instructions []string
	emittedCalls := make(map[string]struct{}, len(pairedCalls))
	emittedOutputs := make(map[string]struct{}, len(pairedCalls))
	for _, m := range input {
		if m == nil {
			continue
		}
		switch m.Role {
		case schema.System:
			if strings.TrimSpace(m.Content) != "" {
				instructions = append(instructions, m.Content)
			}
		case schema.Tool:
			callID := strings.TrimSpace(m.ToolCallID)
			if callID == "" {
				continue
			}
			if _, ok := emittedCalls[callID]; !ok {
				continue
			}
			if _, dup := emittedOutputs[callID]; dup {
				continue
			}
			emittedOutputs[callID] = struct{}{}
			items = append(items, map[string]any{
				"type":    "function_call_output",
				"call_id": callID,
				"output":  m.Content,
			})
		case schema.Assistant:
			if m.Content != "" {
				items = append(items, map[string]any{
					"role":    "assistant",
					"content": []any{map[string]any{"type": "output_text", "text": m.Content}},
				})
			}
			for _, tc := range m.ToolCalls {
				callID := strings.TrimSpace(tc.ID)
				if callID == "" {
					continue
				}
				if _, ok := pairedCalls[callID]; !ok {
					continue
				}
				if _, dup := emittedCalls[callID]; dup {
					continue
				}
				emittedCalls[callID] = struct{}{}
				args := tc.Function.Arguments
				if strings.TrimSpace(args) == "" {
					args = "{}"
				}
				items = append(items, map[string]any{
					"type":      "function_call",
					"call_id":   callID,
					"name":      tc.Function.Name,
					"arguments": args,
				})
			}
		default:
			if len(m.UserInputMultiContent) > 0 {
				parts := make([]any, 0, len(m.UserInputMultiContent)+1)
				if m.Content != "" {
					parts = append(parts, map[string]any{"type": "input_text", "text": m.Content})
				}
				for _, part := range m.UserInputMultiContent {
					if part.Type == schema.ChatMessagePartTypeText {
						parts = append(parts, map[string]any{"type": "input_text", "text": part.Text})
					}
					if part.Type == schema.ChatMessagePartTypeImageURL && part.Image != nil {
						u := ""
						if part.Image.URL != nil {
							u = *part.Image.URL
						}
						if part.Image.Base64Data != nil {
							u = "data:" + part.Image.MIMEType + ";base64," + *part.Image.Base64Data
						}
						parts = append(parts, map[string]any{"type": "input_image", "image_url": u})
					}
				}
				items = append(items, map[string]any{"role": "user", "content": parts})
			} else {
				items = append(items, map[string]any{"role": "user", "content": m.Content})
			}
		}
	}
	return items, strings.Join(instructions, "\n"), nil
}
func openAIResponsesTools(tools []*schema.ToolInfo) ([]any, error) {
	ordered := sortedToolInfos(tools)
	out := make([]any, 0, len(ordered))
	for _, t := range ordered {
		params, err := toolSchema(t)
		if err != nil {
			return nil, err
		}
		out = append(out, map[string]any{
			"type":        "function",
			"name":        t.Name,
			"description": t.Desc,
			"parameters":  params,
		})
	}
	return out, nil
}
func anthropicTools(tools []*schema.ToolInfo) ([]any, error) {
	ordered := sortedToolInfos(tools)
	out := make([]any, 0, len(ordered))
	for _, t := range ordered {
		p, e := toolSchema(t)
		if e != nil {
			return nil, e
		}
		out = append(out, map[string]any{"name": t.Name, "description": t.Desc, "input_schema": p})
	}
	return out, nil
}
func geminiTools(tools []*schema.ToolInfo) ([]any, error) {
	ordered := sortedToolInfos(tools)
	defs := make([]any, 0, len(ordered))
	for _, t := range ordered {
		p, e := toolSchema(t)
		if e != nil {
			return nil, e
		}
		defs = append(defs, map[string]any{"name": t.Name, "description": t.Desc, "parameters": p})
	}
	if len(defs) == 0 {
		return nil, nil
	}
	return []any{map[string]any{"functionDeclarations": defs}}, nil
}
func toolSchema(t *schema.ToolInfo) (any, error) {
	if t.ParamsOneOf != nil {
		s, e := t.ParamsOneOf.ToJSONSchema()
		if e != nil {
			return nil, e
		}
		b, e := json.Marshal(s)
		if e != nil {
			return nil, e
		}
		var v any
		if e = json.Unmarshal(b, &v); e != nil {
			return nil, e
		}
		return canonicalizeSchemaValue(v), nil
	}
	return map[string]any{"type": "object", "properties": map[string]any{}}, nil
}

// canonicalizeSchemaValue normalizes unordered slices inside JSON Schema objects
// (notably `required`, which eino's ToJSONSchema populates by iterating a Go map)
// so wire JSON serialization is 100% byte-deterministic for KV-cache prefix hits.
func canonicalizeSchemaValue(v any) any {
	switch tv := v.(type) {
	case map[string]any:
		for k, child := range tv {
			if k == "required" {
				if arr, ok := child.([]any); ok {
					strs := make([]string, 0, len(arr))
					allStr := true
					for _, elem := range arr {
						if s, ok := elem.(string); ok {
							strs = append(strs, s)
						} else {
							allStr = false
							break
						}
					}
					if allStr {
						sort.Strings(strs)
						sorted := make([]any, len(strs))
						for i, s := range strs {
							sorted[i] = s
						}
						tv[k] = sorted
						continue
					}
				}
			}
			tv[k] = canonicalizeSchemaValue(child)
		}
		return tv
	case []any:
		for i, elem := range tv {
			tv[i] = canonicalizeSchemaValue(elem)
		}
		return tv
	default:
		return v
	}
}

func anthropicMessages(input []*schema.Message) ([]any, string, error) {
	out := []any{}
	system := []string{}
	for _, m := range input {
		if m == nil {
			continue
		}
		if m.Role == schema.System {
			system = append(system, m.Content)
			continue
		}
		role := "user"
		blocks := []any{}
		switch m.Role {
		case schema.Assistant:
			role = "assistant"
			if m.Content != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": m.Content})
			}
			for _, tc := range m.ToolCalls {
				var args any
				if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
					args = map[string]any{}
				}
				blocks = append(blocks, map[string]any{"type": "tool_use", "id": tc.ID, "name": tc.Function.Name, "input": args})
			}
		case schema.Tool:
			var result any
			if json.Unmarshal([]byte(m.Content), &result) != nil {
				result = m.Content
			}
			blocks = append(blocks, map[string]any{"type": "tool_result", "tool_use_id": m.ToolCallID, "content": result})
		default:
			if m.Content != "" {
				blocks = append(blocks, map[string]any{"type": "text", "text": m.Content})
			}
			for _, part := range m.UserInputMultiContent {
				if part.Type == schema.ChatMessagePartTypeText {
					blocks = append(blocks, map[string]any{"type": "text", "text": part.Text})
				}
				if part.Type == schema.ChatMessagePartTypeImageURL && part.Image != nil {
					if part.Image.URL != nil {
						blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": *part.Image.URL}})
					} else if part.Image.Base64Data != nil {
						blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": part.Image.MIMEType, "data": *part.Image.Base64Data}})
					}
				}
			}
		}
		if role == "user" && len(out) > 0 {
			if prev, ok := out[len(out)-1].(map[string]any); ok && prev["role"] == "user" {
				if prevBlocks, ok := prev["content"].([]any); ok {
					if len(blocks) > 0 {
						prev["content"] = append(prevBlocks, blocks...)
					}
					continue
				}
			}
		}
		if len(blocks) == 0 {
			blocks = append(blocks, map[string]any{"type": "text", "text": ""})
		}
		out = append(out, map[string]any{"role": role, "content": blocks})
	}
	return out, strings.Join(system, "\n"), nil
}
func geminiContents(input []*schema.Message) ([]any, string, error) {
	out := []any{}
	system := []string{}
	for _, m := range input {
		if m == nil {
			continue
		}
		if m.Role == schema.System {
			system = append(system, m.Content)
			continue
		}
		role := "user"
		if m.Role == schema.Assistant {
			role = "model"
		}
		parts := []any{}
		if m.Content != "" {
			parts = append(parts, map[string]any{"text": m.Content})
		}
		if m.Role == schema.Assistant {
			var sigMap map[string]string
			if m.Extra != nil {
				if rawMap, ok := m.Extra["gemini_thought_signatures"].(map[string]string); ok {
					sigMap = rawMap
				} else if anyMap, ok := m.Extra["gemini_thought_signatures"].(map[string]any); ok {
					sigMap = make(map[string]string, len(anyMap))
					for k, v := range anyMap {
						if sv, ok := v.(string); ok {
							sigMap[k] = sv
						}
					}
				}
			}
			for i, tc := range m.ToolCalls {
				var args any
				if json.Unmarshal([]byte(tc.Function.Arguments), &args) != nil {
					args = map[string]any{}
				}
				part := map[string]any{"functionCall": map[string]any{"name": tc.Function.Name, "args": args}}
				if sigMap != nil {
					if sig := sigMap[tc.ID]; sig != "" {
						part["thoughtSignature"] = sig
					} else if sig := sigMap[fmt.Sprintf("#%d", i)]; sig != "" {
						part["thoughtSignature"] = sig
					} else if sig := sigMap[tc.Function.Name]; sig != "" {
						part["thoughtSignature"] = sig
					}
				}
				parts = append(parts, part)
			}
		} else if m.Role == schema.Tool {
			var result any
			if json.Unmarshal([]byte(m.Content), &result) != nil {
				result = m.Content
			}
			parts = append(parts, map[string]any{"functionResponse": map[string]any{"name": m.ToolName, "response": result}})
		} else {
			for _, p := range m.UserInputMultiContent {
				if p.Type == schema.ChatMessagePartTypeText {
					parts = append(parts, map[string]any{"text": p.Text})
				}
				if p.Type == schema.ChatMessagePartTypeImageURL && p.Image != nil {
					if p.Image.URL != nil {
						parts = append(parts, map[string]any{"fileData": map[string]any{"mimeType": p.Image.MIMEType, "fileUri": *p.Image.URL}})
					} else if p.Image.Base64Data != nil {
						parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": p.Image.MIMEType, "data": *p.Image.Base64Data}})
					}
				}
			}
		}
		if role == "user" && len(out) > 0 {
			if prev, ok := out[len(out)-1].(map[string]any); ok && prev["role"] == "user" {
				if prevParts, ok := prev["parts"].([]any); ok {
					if len(parts) > 0 {
						prev["parts"] = append(prevParts, parts...)
					}
					continue
				}
			}
		}
		if len(parts) == 0 {
			parts = append(parts, map[string]any{"text": ""})
		}
		out = append(out, map[string]any{"role": role, "parts": parts})
	}
	return out, strings.Join(system, "\n"), nil
}

func (a *Adapter) decode(data []byte) (*schema.Message, error) {
	var m schema.Message
	switch a.config.Dialect {
	case DialectOpenAI:
		var r struct {
			Model    string `json:"model"`
			Provider string `json:"provider"`
			Choices  []struct {
				Message struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					ToolCalls        []struct {
						ID, Type string
						Function schema.FunctionCall `json:"function"`
					} `json:"tool_calls"`
				} `json:"message"`
				Finish string `json:"finish_reason"`
			} `json:"choices"`
			Usage struct {
				Prompt     int     `json:"prompt_tokens"`
				Completion int     `json:"completion_tokens"`
				Total      int     `json:"total_tokens"`
				Cost       float64 `json:"cost"`
				Details    struct {
					Cached int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(data, &r); err != nil {
			return nil, err
		}
		if len(r.Choices) == 0 {
			return nil, fmt.Errorf("empty choices")
		}
		c := r.Choices[0]
		m.Role = schema.Assistant
		m.Content = c.Message.Content
		m.ReasoningContent = c.Message.ReasoningContent
		if m.ReasoningContent == "" {
			m.ReasoningContent = c.Message.Reasoning
		}
		for i, t := range c.Message.ToolCalls {
			idx := i
			m.ToolCalls = append(m.ToolCalls, schema.ToolCall{Index: &idx, ID: t.ID, Type: t.Type, Function: t.Function})
		}
		m.ResponseMeta = &schema.ResponseMeta{FinishReason: c.Finish, Usage: &schema.TokenUsage{PromptTokens: r.Usage.Prompt, CompletionTokens: r.Usage.Completion, TotalTokens: r.Usage.Total, PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: r.Usage.Details.Cached}}}
		setOpenAIExtra(&m, r.Usage.Cost, r.Provider, r.Model)
	case DialectOpenAIResponses:
		var r struct {
			Model      string `json:"model"`
			Status     string `json:"status"`
			OutputText string `json:"output_text"`
			Output     []struct {
				Type      string `json:"type"`
				ID        string `json:"id"`
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
				Content   []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
				Summary []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"summary"`
			} `json:"output"`
			Usage struct {
				Input        int `json:"input_tokens"`
				Output       int `json:"output_tokens"`
				Total        int `json:"total_tokens"`
				Prompt       int `json:"prompt_tokens"`
				Completion   int `json:"completion_tokens"`
				InputDetails struct {
					Cached int `json:"cached_tokens"`
				} `json:"input_tokens_details"`
				PromptDetails struct {
					Cached int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
				Cost float64 `json:"cost"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(data, &r); err != nil {
			return nil, err
		}
		m.Role = schema.Assistant
		toolIdx := 0
		for _, item := range r.Output {
			switch item.Type {
			case "reasoning":
				for _, s := range item.Summary {
					m.ReasoningContent += s.Text
				}
			case "message":
				for _, c := range item.Content {
					if c.Type == "output_text" || c.Type == "text" {
						m.Content += c.Text
					}
				}
			case "function_call":
				idx := toolIdx
				toolIdx++
				callID := item.CallID
				if callID == "" {
					callID = item.ID
				}
				m.ToolCalls = append(m.ToolCalls, schema.ToolCall{
					Index:    &idx,
					ID:       callID,
					Type:     "function",
					Function: schema.FunctionCall{Name: item.Name, Arguments: item.Arguments},
				})
			}
		}
		if m.Content == "" && r.OutputText != "" {
			m.Content = r.OutputText
		}
		inTok := r.Usage.Input
		if inTok == 0 {
			inTok = r.Usage.Prompt
		}
		outTok := r.Usage.Output
		if outTok == 0 {
			outTok = r.Usage.Completion
		}
		cachedTok := r.Usage.InputDetails.Cached
		if cachedTok == 0 {
			cachedTok = r.Usage.PromptDetails.Cached
		}
		total := r.Usage.Total
		if total == 0 {
			total = inTok + outTok
		}
		finish := r.Status
		if finish == "" && len(m.ToolCalls) > 0 {
			finish = "tool_calls"
		}
		m.ResponseMeta = &schema.ResponseMeta{
			FinishReason: finish,
			Usage: &schema.TokenUsage{
				PromptTokens:       inTok,
				CompletionTokens:   outTok,
				TotalTokens:        total,
				PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: cachedTok},
			},
		}
		setOpenAIExtra(&m, r.Usage.Cost, "", r.Model)
	case DialectAnthropic:
		var r struct {
			Content []struct {
				Type, Text, ID, Name string
				Thinking             string          `json:"thinking"`
				Input                json.RawMessage `json:"input"`
			} `json:"content"`
			Stop  string `json:"stop_reason"`
			Usage struct {
				Input         int `json:"input_tokens"`
				Output        int `json:"output_tokens"`
				CacheRead     int `json:"cache_read_input_tokens"`
				CacheCreation int `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(data, &r); err != nil {
			return nil, err
		}
		m.Role = schema.Assistant
		for _, b := range r.Content {
			if b.Type == "text" {
				m.Content += b.Text
			}
			if b.Type == "thinking" {
				m.ReasoningContent += b.Thinking
			}
			if b.Type == "tool_use" {
				m.ToolCalls = append(m.ToolCalls, schema.ToolCall{ID: b.ID, Type: "function", Function: schema.FunctionCall{Name: b.Name, Arguments: string(b.Input)}})
			}
		}
		totalPrompt := r.Usage.Input + r.Usage.CacheRead + r.Usage.CacheCreation
		m.ResponseMeta = &schema.ResponseMeta{FinishReason: r.Stop, Usage: &schema.TokenUsage{PromptTokens: totalPrompt, CompletionTokens: r.Usage.Output, TotalTokens: totalPrompt + r.Usage.Output, PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: r.Usage.CacheRead, CacheWriteTokens: r.Usage.CacheCreation}}}
	case DialectGemini:
		var r struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text             string `json:"text"`
						Thought          bool   `json:"thought"`
						ThoughtSignature string `json:"thoughtSignature"`
						Call             struct {
							Name string `json:"name"`
							Args any    `json:"args"`
						} `json:"functionCall"`
					} `json:"parts"`
				}
				Finish string `json:"finishReason"`
			} `json:"candidates"`
			Usage struct {
				Prompt     int `json:"promptTokenCount"`
				Candidates int `json:"candidatesTokenCount"`
				Total      int `json:"totalTokenCount"`
			} `json:"usageMetadata"`
		}
		if err := json.Unmarshal(data, &r); err != nil {
			return nil, err
		}
		if len(r.Candidates) == 0 {
			return nil, fmt.Errorf("empty candidates")
		}
		c := r.Candidates[0]
		m.Role = schema.Assistant
		var sigs map[string]string
		for _, p := range c.Content.Parts {
			if p.Thought {
				m.ReasoningContent += p.Text
			} else {
				m.Content += p.Text
			}
			if p.Call.Name != "" {
				idx := len(m.ToolCalls)
				args, _ := json.Marshal(p.Call.Args)
				m.ToolCalls = append(m.ToolCalls, schema.ToolCall{Index: &idx, ID: p.Call.Name, Type: "function", Function: schema.FunctionCall{Name: p.Call.Name, Arguments: string(args)}})
				if p.ThoughtSignature != "" {
					if sigs == nil {
						sigs = map[string]string{}
					}
					sigs[fmt.Sprintf("#%d", idx)] = p.ThoughtSignature
					sigs[p.Call.Name] = p.ThoughtSignature
				}
			}
		}
		if len(sigs) > 0 {
			if m.Extra == nil {
				m.Extra = map[string]any{}
			}
			m.Extra["gemini_thought_signatures"] = sigs
		}
		m.ResponseMeta = &schema.ResponseMeta{FinishReason: c.Finish, Usage: &schema.TokenUsage{PromptTokens: r.Usage.Prompt, CompletionTokens: r.Usage.Candidates, TotalTokens: r.Usage.Total}}
	}
	return &m, nil
}

type responsesStreamState struct {
	sawArgsDelta map[int]bool
	callIndex    map[string]int
}

func newResponsesStreamState() *responsesStreamState {
	return &responsesStreamState{
		sawArgsDelta: make(map[int]bool),
		callIndex:    make(map[string]int),
	}
}

func (a *Adapter) readStream(ctx context.Context, body io.Reader, writer *schema.StreamWriter[*schema.Message]) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	data := []string{}
	eventName := ""
	var respState *responsesStreamState
	if a.config.Dialect == DialectOpenAIResponses {
		respState = newResponsesStreamState()
	}
	dispatch := func() error {
		if len(data) == 0 {
			eventName = ""
			return nil
		}
		payload := strings.Join(data, "\n")
		ev := eventName
		data = data[:0]
		eventName = ""
		if payload == "[DONE]" {
			return nil
		}
		chunks, err := a.streamEventWithState([]byte(payload), ev, respState)
		if err != nil {
			return err
		}
		for _, c := range chunks {
			if writer.Send(c, nil) {
				return context.Canceled
			}
		}
		return nil
	}
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := scanner.Text()
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			continue
		}
		if line == "" && len(data) > 0 {
			if err := dispatch(); err != nil {
				if err == context.Canceled && ctx.Err() == nil {
					return nil
				}
				return err
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if len(data) > 0 {
		if err := dispatch(); err != nil && !(err == context.Canceled && ctx.Err() == nil) {
			return err
		}
	}
	return nil
}
func (a *Adapter) streamEvent(raw []byte) ([]*schema.Message, error) {
	return a.streamEventWithState(raw, "", nil)
}
func (a *Adapter) streamEventWithState(raw []byte, eventName string, respState *responsesStreamState) ([]*schema.Message, error) {
	// Parse the dialect's event payload while retaining tool-call fragments.
	var m schema.Message
	m.Role = schema.Assistant
	switch a.config.Dialect {
	case DialectOpenAI:
		var r struct {
			Model    string `json:"model"`
			Provider string `json:"provider"`
			Choices  []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					Tools            []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				Finish *string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				Prompt     int     `json:"prompt_tokens"`
				Completion int     `json:"completion_tokens"`
				Total      int     `json:"total_tokens"`
				Cost       float64 `json:"cost"`
				Details    struct {
					Cached int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		if len(r.Choices) > 0 {
			c := r.Choices[0]
			m.Content = c.Delta.Content
			m.ReasoningContent = c.Delta.ReasoningContent
			if m.ReasoningContent == "" {
				m.ReasoningContent = c.Delta.Reasoning
			}
			for _, t := range c.Delta.Tools {
				i := t.Index
				m.ToolCalls = append(m.ToolCalls, schema.ToolCall{Index: &i, ID: t.ID, Type: t.Type, Function: schema.FunctionCall{Name: t.Function.Name, Arguments: t.Function.Arguments}})
			}
			if c.Finish != nil {
				m.ResponseMeta = &schema.ResponseMeta{FinishReason: *c.Finish}
			}
		}
		if r.Usage != nil {
			if m.ResponseMeta == nil {
				m.ResponseMeta = &schema.ResponseMeta{}
			}
			m.ResponseMeta.Usage = &schema.TokenUsage{PromptTokens: r.Usage.Prompt, CompletionTokens: r.Usage.Completion, TotalTokens: r.Usage.Total, PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: r.Usage.Details.Cached}}
			setOpenAIExtra(&m, r.Usage.Cost, r.Provider, r.Model)
		} else if r.Provider != "" || r.Model != "" {
			setOpenAIExtra(&m, 0, r.Provider, r.Model)
		}
	case DialectOpenAIResponses:
		type responsesUsage struct {
			Input        int `json:"input_tokens"`
			Output       int `json:"output_tokens"`
			Total        int `json:"total_tokens"`
			Prompt       int `json:"prompt_tokens"`
			Completion   int `json:"completion_tokens"`
			InputDetails struct {
				Cached int `json:"cached_tokens"`
			} `json:"input_tokens_details"`
			PromptDetails struct {
				Cached int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			Cost float64 `json:"cost"`
		}
		var e struct {
			Type        string          `json:"type"`
			OutputIndex int             `json:"output_index"`
			ItemID      string          `json:"item_id"`
			CallID      string          `json:"call_id"`
			Name        string          `json:"name"`
			Delta       string          `json:"delta"`
			Arguments   string          `json:"arguments"`
			Usage       *responsesUsage `json:"usage"`
			Item        *struct {
				Type      string `json:"type"`
				ID        string `json:"id"`
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"item"`
			Response *struct {
				Model  string          `json:"model"`
				Status string          `json:"status"`
				Usage  *responsesUsage `json:"usage"`
			} `json:"response"`
		}
		if err := json.Unmarshal(raw, &e); err != nil {
			return nil, err
		}
		extractRespUsage := func(u *responsesUsage) (*schema.TokenUsage, float64) {
			if u == nil {
				return nil, 0
			}
			in := u.Input
			if in == 0 {
				in = u.Prompt
			}
			out := u.Output
			if out == 0 {
				out = u.Completion
			}
			total := u.Total
			if total == 0 {
				total = in + out
			}
			cached := u.InputDetails.Cached
			if cached == 0 {
				cached = u.PromptDetails.Cached
			}
			if in == 0 && out == 0 && total == 0 && cached == 0 {
				return nil, u.Cost
			}
			return &schema.TokenUsage{
				PromptTokens:       in,
				CompletionTokens:   out,
				TotalTokens:        total,
				PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: cached},
			}, u.Cost
		}
		evType := e.Type
		if evType == "" {
			evType = eventName
		}
		switch evType {
		case "response.output_text.delta":
			m.Content = e.Delta
		case "response.reasoning_summary_text.delta":
			m.ReasoningContent = e.Delta
		case "response.output_item.added":
			if e.Item != nil && e.Item.Type == "function_call" {
				idx := e.OutputIndex
				callID := e.Item.CallID
				if callID == "" {
					callID = e.Item.ID
				}
				if respState != nil {
					if e.Item.ID != "" {
						respState.callIndex[e.Item.ID] = idx
					}
					if callID != "" {
						respState.callIndex[callID] = idx
					}
					if e.Item.Arguments != "" {
						respState.sawArgsDelta[idx] = true
					}
				}
				m.ToolCalls = append(m.ToolCalls, schema.ToolCall{
					Index:    &idx,
					ID:       callID,
					Type:     "function",
					Function: schema.FunctionCall{Name: e.Item.Name, Arguments: e.Item.Arguments},
				})
			}
		case "response.function_call_arguments.delta":
			idx := e.OutputIndex
			if respState != nil {
				if e.ItemID != "" {
					if known, ok := respState.callIndex[e.ItemID]; ok {
						idx = known
					}
				}
				respState.sawArgsDelta[idx] = true
			}
			m.ToolCalls = append(m.ToolCalls, schema.ToolCall{
				Index:    &idx,
				Function: schema.FunctionCall{Arguments: e.Delta},
			})
		case "response.function_call_arguments.done":
			idx := e.OutputIndex
			sawDelta := false
			if respState != nil {
				if e.ItemID != "" {
					if known, ok := respState.callIndex[e.ItemID]; ok {
						idx = known
					}
				}
				sawDelta = respState.sawArgsDelta[idx]
			}
			if !sawDelta && e.Arguments != "" {
				callID := e.CallID
				if callID == "" {
					callID = e.ItemID
				}
				m.ToolCalls = append(m.ToolCalls, schema.ToolCall{
					Index:    &idx,
					ID:       callID,
					Type:     "function",
					Function: schema.FunctionCall{Name: e.Name, Arguments: e.Arguments},
				})
			}
		case "response.completed", "response.done", "response.incomplete":
			status := ""
			modelName := ""
			var usageSrc *responsesUsage
			if e.Response != nil {
				status = e.Response.Status
				modelName = e.Response.Model
				usageSrc = e.Response.Usage
			}
			if usageSrc == nil {
				usageSrc = e.Usage
			}
			if status != "" || usageSrc != nil || modelName != "" {
				m.ResponseMeta = &schema.ResponseMeta{FinishReason: status}
				var costUSD float64
				if tu, c := extractRespUsage(usageSrc); tu != nil {
					m.ResponseMeta.Usage = tu
					costUSD = c
				}
				setOpenAIExtra(&m, costUSD, "", modelName)
			}
		default:
			usageSrc := e.Usage
			if usageSrc == nil && e.Response != nil {
				usageSrc = e.Response.Usage
			}
			if tu, costUSD := extractRespUsage(usageSrc); tu != nil {
				m.ResponseMeta = &schema.ResponseMeta{Usage: tu}
				modelName := ""
				if e.Response != nil {
					modelName = e.Response.Model
				}
				setOpenAIExtra(&m, costUSD, "", modelName)
			}
		}
	case DialectAnthropic:
		var e struct {
			Type         string                          `json:"type"`
			Index        int                             `json:"index"`
			ContentBlock struct{ Type, ID, Name string } `json:"content_block"`
			Delta        struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Thinking string `json:"thinking"`
				Partial  string `json:"partial_json"`
				Stop     string `json:"stop_reason"`
			} `json:"delta"`
			Message struct {
				Usage struct {
					Input         int `json:"input_tokens"`
					Output        int `json:"output_tokens"`
					CacheRead     int `json:"cache_read_input_tokens"`
					CacheCreation int `json:"cache_creation_input_tokens"`
				} `json:"usage"`
			} `json:"message"`
			Usage struct {
				Input         int `json:"input_tokens"`
				Output        int `json:"output_tokens"`
				CacheRead     int `json:"cache_read_input_tokens"`
				CacheCreation int `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		}
		if err := json.Unmarshal(raw, &e); err != nil {
			return nil, err
		}
		switch e.Type {
		case "content_block_start":
			if e.ContentBlock.Type == "tool_use" {
				i := e.Index
				m.ToolCalls = append(m.ToolCalls, schema.ToolCall{Index: &i, ID: e.ContentBlock.ID, Type: "function", Function: schema.FunctionCall{Name: e.ContentBlock.Name}})
			}
		case "content_block_delta":
			if e.Delta.Type == "text_delta" {
				m.Content = e.Delta.Text
			}
			if e.Delta.Type == "thinking_delta" {
				m.ReasoningContent = e.Delta.Thinking
			}
			if e.Delta.Type == "input_json_delta" {
				i := e.Index
				m.ToolCalls = append(m.ToolCalls, schema.ToolCall{Index: &i, Function: schema.FunctionCall{Arguments: e.Delta.Partial}})
			}
		case "message_start":
			u := e.Message.Usage
			totalPrompt := u.Input + u.CacheRead + u.CacheCreation
			m.ResponseMeta = &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: totalPrompt, CompletionTokens: u.Output, TotalTokens: totalPrompt + u.Output, PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: u.CacheRead, CacheWriteTokens: u.CacheCreation}}}
		case "message_delta":
			u := e.Usage
			totalPrompt := u.Input + u.CacheRead + u.CacheCreation
			m.ResponseMeta = &schema.ResponseMeta{FinishReason: e.Delta.Stop, Usage: &schema.TokenUsage{PromptTokens: totalPrompt, CompletionTokens: u.Output, TotalTokens: totalPrompt + u.Output, PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: u.CacheRead, CacheWriteTokens: u.CacheCreation}}}
		}
	case DialectGemini:
		var r struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text             string `json:"text"`
						Thought          bool   `json:"thought"`
						ThoughtSignature string `json:"thoughtSignature"`
						Call             struct {
							Name string `json:"name"`
							Args any    `json:"args"`
						} `json:"functionCall"`
					} `json:"parts"`
				}
				Finish string `json:"finishReason"`
			} `json:"candidates"`
			Usage struct {
				Prompt int `json:"promptTokenCount"`
				Output int `json:"candidatesTokenCount"`
				Total  int `json:"totalTokenCount"`
			} `json:"usageMetadata"`
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		if len(r.Candidates) > 0 {
			c := r.Candidates[0]
			m.Content = ""
			var sigs map[string]string
			for _, p := range c.Content.Parts {
				if p.Thought {
					m.ReasoningContent += p.Text
				} else {
					m.Content += p.Text
				}
				if p.Call.Name != "" {
					i := len(m.ToolCalls)
					args, _ := json.Marshal(p.Call.Args)
					m.ToolCalls = append(m.ToolCalls, schema.ToolCall{Index: &i, ID: p.Call.Name, Type: "function", Function: schema.FunctionCall{Name: p.Call.Name, Arguments: string(args)}})
					if p.ThoughtSignature != "" {
						if sigs == nil {
							sigs = map[string]string{}
						}
						sigs[fmt.Sprintf("#%d", i)] = p.ThoughtSignature
						sigs[p.Call.Name] = p.ThoughtSignature
					}
				}
			}
			if len(sigs) > 0 {
				if m.Extra == nil {
					m.Extra = map[string]any{}
				}
				m.Extra["gemini_thought_signatures"] = sigs
			}
			if c.Finish != "" {
				m.ResponseMeta = &schema.ResponseMeta{FinishReason: c.Finish}
			}
		}
		if r.Usage.Total > 0 {
			if m.ResponseMeta == nil {
				m.ResponseMeta = &schema.ResponseMeta{}
			}
			m.ResponseMeta.Usage = &schema.TokenUsage{PromptTokens: r.Usage.Prompt, CompletionTokens: r.Usage.Output, TotalTokens: r.Usage.Total}
		}
	}
	if m.Content == "" && m.ReasoningContent == "" && len(m.ToolCalls) == 0 && m.ResponseMeta == nil && len(m.Extra) == 0 {
		return nil, nil
	}
	return []*schema.Message{&m}, nil
}

func setOpenAIExtra(m *schema.Message, costUSD float64, provider, model string) {
	if m == nil || (costUSD == 0 && provider == "" && model == "") {
		return
	}
	if m.Extra == nil {
		m.Extra = map[string]any{}
	}
	if costUSD > 0 {
		m.Extra["cost_usd"] = costUSD
	}
	if provider != "" {
		m.Extra["provider"] = provider
	}
	if model != "" {
		m.Extra["resolved_model"] = model
	}
}
