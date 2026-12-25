package model

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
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
	// cache_control blocks; for OpenAI it is a no-op without PromptCacheKey).
	EnablePromptCache bool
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
	e := &APIError{StatusCode: resp.StatusCode, Body: string(body)}
	if v := strings.TrimSpace(resp.Header.Get("Retry-After")); v != "" {
		if secs, err := strconv.Atoi(v); err == nil && secs >= 0 {
			e.RetryAfter = time.Duration(secs) * time.Second
		}
	}
	return e
}

type Adapter struct {
	config               Config
	tools                []*schema.ToolInfo
	cacheControlDisabled bool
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
	return &Adapter{config: config}, nil
}

func (a *Adapter) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	copy := *a
	copy.tools = append([]*schema.ToolInfo(nil), tools...)
	return &copy, nil
}

// isCacheControlRejection detects strict relay/proxy rejections of Anthropic
// cache_control blocks (either HTTP 4xx bodies or HTTP 200 SSE error frames).
func isCacheControlRejection(body string) bool {
	l := strings.ToLower(body)
	if strings.Contains(l, "cache_control") || strings.Contains(l, "prompt_cache") || strings.Contains(l, "ephemeral") {
		return true
	}
	return strings.Contains(l, "extra_forbidden") || (strings.Contains(l, "unknown field") && strings.Contains(l, "cache"))
}

func (a *Adapter) effectiveConfig() Config {
	cfg := a.config
	if a.cacheControlDisabled {
		cfg.EnablePromptCache = false
	}
	return cfg
}

func (a *Adapter) Generate(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	body, endpoint, err := a.requestWithConfig(a.effectiveConfig(), input, opts, false)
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
	if resp.StatusCode >= 400 && resp.StatusCode < 500 && a.config.EnablePromptCache && !a.cacheControlDisabled && isCacheControlRejection(string(data)) {
		a.cacheControlDisabled = true
		body2, ep2, err2 := a.requestWithConfig(a.effectiveConfig(), input, opts, false)
		if err2 != nil {
			return nil, err2
		}
		resp2, err2 := a.do(ctx, ep2, body2)
		if err2 != nil {
			return nil, err2
		}
		data, err = io.ReadAll(resp2.Body)
		resp2.Body.Close()
		if err != nil {
			return nil, err
		}
		resp = resp2
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, apiError(resp, data)
	}
	return a.decode(data)
}

func (a *Adapter) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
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
		if resp.StatusCode >= 400 && resp.StatusCode < 500 && a.config.EnablePromptCache && !a.cacheControlDisabled && isCacheControlRejection(string(data)) {
			a.cacheControlDisabled = true
			return a.Stream(ctx, input, opts...)
		}
		return nil, apiError(resp, data)
	}

	// Peek initial SSE frame for strict proxies that return HTTP 200 with a
	// first-frame JSON/SSE error rejecting cache_control before any real delta.
	br := bufio.NewReaderSize(resp.Body, 4096)
	if a.config.EnablePromptCache && !a.cacheControlDisabled {
		if peek, perr := br.Peek(512); (perr == nil || perr == io.EOF) && len(peek) > 0 {
			head := string(peek)
			if strings.Contains(strings.ToLower(head), `"error"`) && isCacheControlRejection(head) {
				resp.Body.Close()
				a.cacheControlDisabled = true
				return a.Stream(ctx, input, opts...)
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
	return a.config.HTTPClient.Do(req)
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
		if len(tools) > 0 {
			defs, err := openAITools(tools)
			if err != nil {
				return nil, "", err
			}
			p["tools"] = defs
		}
		if config.PromptCacheKey != "" {
			p["prompt_cache_key"] = config.PromptCacheKey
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
		if len(tools) > 0 {
			defs, err := openAIResponsesTools(tools)
			if err != nil {
				return nil, "", err
			}
			p["tools"] = defs
		}
		if config.PromptCacheKey != "" {
			p["prompt_cache_key"] = config.PromptCacheKey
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
		if system != "" {
			if config.EnablePromptCache {
				p["system"] = []any{map[string]any{"type": "text", "text": system, "cache_control": map[string]any{"type": "ephemeral"}}}
			} else {
				p["system"] = system
			}
		}
		if config.Temperature != 0 {
			p["temperature"] = config.Temperature
		}
		if len(tools) > 0 {
			defs, err := anthropicTools(tools)
			if err != nil {
				return nil, "", err
			}
			if config.EnablePromptCache && len(defs) > 0 {
				if last, ok := defs[len(defs)-1].(map[string]any); ok {
					last["cache_control"] = map[string]any{"type": "ephemeral"}
				}
			}
			p["tools"] = defs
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
		if len(tools) > 0 {
			defs, err := geminiTools(tools)
			if err != nil {
				return nil, "", err
			}
			p["tools"] = defs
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

func openAITools(tools []*schema.ToolInfo) ([]any, error) {
	out := make([]any, 0, len(tools))
	for _, t := range tools {
		if t == nil {
			continue
		}
		params, err := toolSchema(t)
		if err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"type": "function", "function": map[string]any{"name": t.Name, "description": t.Desc, "parameters": params}})
	}
	return out, nil
}
func openAIResponsesInput(input []*schema.Message) ([]any, string, error) {
	items := make([]any, 0, len(input))
	var instructions []string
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
			items = append(items, map[string]any{
				"type":    "function_call_output",
				"call_id": m.ToolCallID,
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
				args := tc.Function.Arguments
				if strings.TrimSpace(args) == "" {
					args = "{}"
				}
				items = append(items, map[string]any{
					"type":      "function_call",
					"call_id":   tc.ID,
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
	out := make([]any, 0, len(tools))
	for _, t := range tools {
		if t == nil {
			continue
		}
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
	out := make([]any, 0, len(tools))
	for _, t := range tools {
		if t == nil {
			continue
		}
		p, e := toolSchema(t)
		if e != nil {
			return nil, e
		}
		out = append(out, map[string]any{"name": t.Name, "description": t.Desc, "input_schema": p})
	}
	return out, nil
}
func geminiTools(tools []*schema.ToolInfo) ([]any, error) {
	defs := make([]any, 0, len(tools))
	for _, t := range tools {
		if t == nil {
			continue
		}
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
		e = json.Unmarshal(b, &v)
		return v, e
	}
	return map[string]any{"type": "object", "properties": map[string]any{}}, nil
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
				InputDetails struct {
					Cached int `json:"cached_tokens"`
				} `json:"input_tokens_details"`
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
		total := r.Usage.Total
		if total == 0 {
			total = r.Usage.Input + r.Usage.Output
		}
		finish := r.Status
		if finish == "" && len(m.ToolCalls) > 0 {
			finish = "tool_calls"
		}
		m.ResponseMeta = &schema.ResponseMeta{
			FinishReason: finish,
			Usage: &schema.TokenUsage{
				PromptTokens:       r.Usage.Input,
				CompletionTokens:   r.Usage.Output,
				TotalTokens:        total,
				PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: r.Usage.InputDetails.Cached},
			},
		}
		setOpenAIExtra(&m, 0, "", r.Model)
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
		m.ResponseMeta = &schema.ResponseMeta{FinishReason: r.Stop, Usage: &schema.TokenUsage{PromptTokens: r.Usage.Input, CompletionTokens: r.Usage.Output, TotalTokens: r.Usage.Input + r.Usage.Output, PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: r.Usage.CacheRead, CacheWriteTokens: r.Usage.CacheCreation}}}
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
		var e struct {
			Type        string `json:"type"`
			OutputIndex int    `json:"output_index"`
			ItemID      string `json:"item_id"`
			CallID      string `json:"call_id"`
			Name        string `json:"name"`
			Delta       string `json:"delta"`
			Arguments   string `json:"arguments"`
			Item        *struct {
				Type      string `json:"type"`
				ID        string `json:"id"`
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"item"`
			Response *struct {
				Model  string `json:"model"`
				Status string `json:"status"`
				Usage  *struct {
					Input        int `json:"input_tokens"`
					Output       int `json:"output_tokens"`
					Total        int `json:"total_tokens"`
					InputDetails struct {
						Cached int `json:"cached_tokens"`
					} `json:"input_tokens_details"`
				} `json:"usage"`
			} `json:"response"`
		}
		if err := json.Unmarshal(raw, &e); err != nil {
			return nil, err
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
		case "response.completed":
			if e.Response != nil {
				m.ResponseMeta = &schema.ResponseMeta{FinishReason: e.Response.Status}
				if e.Response.Usage != nil {
					total := e.Response.Usage.Total
					if total == 0 {
						total = e.Response.Usage.Input + e.Response.Usage.Output
					}
					m.ResponseMeta.Usage = &schema.TokenUsage{
						PromptTokens:       e.Response.Usage.Input,
						CompletionTokens:   e.Response.Usage.Output,
						TotalTokens:        total,
						PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: e.Response.Usage.InputDetails.Cached},
					}
				}
				setOpenAIExtra(&m, 0, "", e.Response.Model)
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
			m.ResponseMeta = &schema.ResponseMeta{Usage: &schema.TokenUsage{PromptTokens: u.Input, CompletionTokens: u.Output, TotalTokens: u.Input + u.Output, PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: u.CacheRead, CacheWriteTokens: u.CacheCreation}}}
		case "message_delta":
			m.ResponseMeta = &schema.ResponseMeta{FinishReason: e.Delta.Stop, Usage: &schema.TokenUsage{PromptTokens: e.Usage.Input, CompletionTokens: e.Usage.Output, TotalTokens: e.Usage.Input + e.Usage.Output, PromptTokenDetails: schema.PromptTokenDetails{CachedTokens: e.Usage.CacheRead, CacheWriteTokens: e.Usage.CacheCreation}}}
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
