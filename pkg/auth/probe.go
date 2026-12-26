package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/LLLin000/AsterNous/pkg/model"
)

const (
	LocalOllama   = "ollama"
	LocalLMStudio = "lmstudio"
)

// ProbeLocalModels discovers models from a local keyless runtime (Ollama via
// /api/tags or LM Studio / OpenAI-compatible server via /v1/models) using a
// short timeout so startup checks never stall.
func ProbeLocalModels(ctx context.Context, baseURL, kind string) ([]model.CatalogEntry, error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
	}

	kind = strings.ToLower(strings.TrimSpace(kind))
	root := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if root == "" {
		if kind == LocalLMStudio {
			root = "http://127.0.0.1:1234"
		} else {
			root = "http://127.0.0.1:11434"
		}
	}
	// Strip trailing /v1 so Ollama /api/tags and LM Studio /v1/models normalize cleanly.
	apiRoot := strings.TrimSuffix(root, "/v1")
	openAIBase := apiRoot + "/v1"

	client := &http.Client{Timeout: 2 * time.Second}

	if kind == LocalLMStudio {
		return probeOpenAIModels(ctx, client, openAIBase+"/models", openAIBase, "LM Studio", LocalLMStudio)
	}

	// Default / Ollama: probe /api/tags first.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiRoot+"/api/tags", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接本地 Ollama (%s): %w", apiRoot, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Ollama /api/tags 返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var payload struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("解析 Ollama 模型列表失败: %w", err)
	}
	out := make([]model.CatalogEntry, 0, len(payload.Models))
	for _, m := range payload.Models {
		id := strings.TrimSpace(m.Name)
		if id == "" {
			continue
		}
		out = append(out, model.CatalogEntry{
			ID:               id,
			Label:            id,
			Provider:         "Ollama",
			ProviderID:       LocalOllama,
			Dialect:          model.DialectOpenAI,
			BaseURL:          openAIBase,
			ContextWindow:    model.ContextWindowFor(model.DialectOpenAI, id),
			SupportsThinking: model.SupportsThinking(id),
			SupportsVision:   model.SupportsVision(id),
			SupportsTools:    true,
			IsLocal:          true,
			Roles:            []model.ModelRole{model.RoleDefault, model.RoleFast},
		})
	}
	return out, nil
}

func probeOpenAIModels(ctx context.Context, client *http.Client, endpoint, baseURL, providerLabel, providerID string) ([]model.CatalogEntry, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接本地 %s (%s): %w", providerLabel, baseURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s /models 返回 HTTP %d", providerLabel, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("解析 %s 模型列表失败: %w", providerLabel, err)
	}
	out := make([]model.CatalogEntry, 0, len(payload.Data))
	for _, m := range payload.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		out = append(out, model.CatalogEntry{
			ID:               id,
			Label:            id,
			Provider:         providerLabel,
			ProviderID:       providerID,
			Dialect:          model.DialectOpenAI,
			BaseURL:          baseURL,
			ContextWindow:    model.ContextWindowFor(model.DialectOpenAI, id),
			SupportsThinking: model.SupportsThinking(id),
			SupportsVision:   model.SupportsVision(id),
			SupportsTools:    true,
			IsLocal:          true,
			Roles:            []model.ModelRole{model.RoleDefault, model.RoleFast},
		})
	}
	return out, nil
}

// ValidateCredential runs a lightweight, non-destructive connectivity check
// against the provider endpoint without leaking the credential secret in errors.
func ValidateCredential(ctx context.Context, cred Credential) error {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
	}

	if cred.Origin == OriginLocal || cred.Kind == "local" || cred.ProviderID == LocalOllama || cred.ProviderID == LocalLMStudio {
		kind := cred.ProviderID
		if kind != LocalLMStudio {
			kind = LocalOllama
		}
		_, err := ProbeLocalModels(ctx, cred.BaseURL, kind)
		return err
	}

	token := cred.Token()
	if token == "" {
		return errors.New("未提供 API 密钥或 OAuth 令牌")
	}

	base := strings.TrimRight(strings.TrimSpace(cred.BaseURL), "/")
	if base == "" {
		if spec, ok := LookupProvider(cred.ProviderID); ok {
			base = strings.TrimRight(spec.DefaultBaseURL, "/")
		}
	}
	if base == "" {
		return errors.New("未配置服务端点 BaseURL")
	}

	var req *http.Request
	var err error
	switch cred.Dialect {
	case model.DialectAnthropic:
		endpoint := base + "/v1/models"
		if strings.HasSuffix(base, "/v1") {
			endpoint = base + "/models"
		}
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err == nil {
			useBearer := strings.HasPrefix(token, "sk-ant-oat") ||
				strings.EqualFold(strings.TrimSpace(cred.ExtraHeaders["X-Anthropic-Auth-Mode"]), "bearer")
			if useBearer {
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("anthropic-beta", "oauth-2025-04-20,claude-code-20250219")
			} else {
				req.Header.Set("x-api-key", token)
			}
			req.Header.Set("anthropic-version", "2023-06-01")
		}
	case model.DialectGemini:
		endpoint := base + "/models"
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err == nil {
			req.Header.Set("x-goog-api-key", token)
		}
	default:
		endpoint := base + "/models"
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err == nil {
			req.Header.Set("Authorization", "Bearer "+token)
		}
	}
	if err != nil {
		return fmt.Errorf("构造校验请求失败: %w", err)
	}
	for k, v := range cred.ExtraHeaders {
		if strings.EqualFold(k, "X-Anthropic-Auth-Mode") {
			continue
		}
		if strings.TrimSpace(req.Header.Get(k)) == "" {
			req.Header.Set(k, v)
		}
	}
	if strings.EqualFold(strings.TrimSpace(cred.ProviderID), model.OpenCodeGoProviderID) ||
		strings.Contains(strings.ToLower(base), "opencode.ai") {
		if strings.TrimSpace(req.Header.Get("User-Agent")) == "" {
			req.Header.Set("User-Agent", model.OpenCodeUserAgent)
		}
	}
	req.Header.Set("Accept", "application/json")

	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("连接失败 (%s): %w", base, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("鉴权失败 (HTTP %d)：请检查密钥或重新登录", resp.StatusCode)
	case resp.StatusCode == http.StatusTooManyRequests:
		return fmt.Errorf("请求受限 (HTTP 429)：配额已满或触发限流，请稍后再试")
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("端点返回 HTTP 404 (%s)：请确认 BaseURL 是否包含正确路径", base)
	default:
		return fmt.Errorf("服务校验返回 HTTP %d", resp.StatusCode)
	}
}
