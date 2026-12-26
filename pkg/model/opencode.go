package model

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	// OpenCodeGoProviderID is the canonical provider preset ID for OpenCode Go.
	OpenCodeGoProviderID = "opencode-go"
	// OpenCodeGoDefaultBaseURL is the authoritative OpenAI-compatible base URL for OpenCode Go.
	OpenCodeGoDefaultBaseURL = "https://opencode.ai/inference/go/openai/v1"
	// OpenCodeUserAgent identifies AsterNous cleanly per OpenCode Go client docs
	// (never generic Go-http-client).
	OpenCodeUserAgent = "asterlab-nous/1.0"
)

// isOpenCodeHost reports whether rawURL targets opencode.ai or a subdomain.
func isOpenCodeHost(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return host == "opencode.ai" || strings.HasSuffix(host, ".opencode.ai")
}

// newOpenCodeSessionID generates a stable per-session identifier for the
// x-opencode-session header so prompt caching and routing stay pinned.
func newOpenCodeSessionID(promptCacheKey string) string {
	if k := strings.TrimSpace(promptCacheKey); k != "" {
		return k
	}
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return "asterlab-" + hex.EncodeToString(buf[:])
	}
	return fmt.Sprintf("asterlab-%d", time.Now().UnixNano())
}

// OpenCodeGoConfigFromEnv constructs a model.Config for OpenCode Go using
// OPENCODE_API_KEY, optional OPENCODE_BASE_URL, optional OPENCODE_MODEL, and
// optional OPENCODE_DIALECT (defaulting from registry: deepseek-v4.1-flash ->
// DialectOpenAI, muse-ember-1.1 -> DialectOpenAIResponses).
func OpenCodeGoConfigFromEnv(sessionKey string) (Config, bool) {
	apiKey := strings.TrimSpace(os.Getenv("OPENCODE_API_KEY"))
	if apiKey == "" {
		return Config{}, false
	}
	baseURL := strings.TrimSpace(os.Getenv("OPENCODE_BASE_URL"))
	if baseURL == "" {
		baseURL = OpenCodeGoDefaultBaseURL
	}
	modelID := strings.TrimSpace(os.Getenv("OPENCODE_MODEL"))
	if modelID == "" {
		modelID = "deepseek-v4.1-flash"
	}
	dialect := resolveOpenCodeDialect(modelID, os.Getenv("OPENCODE_DIALECT"))
	return Config{
		Dialect:            dialect,
		BaseURL:            baseURL,
		APIKey:             apiKey,
		Model:              modelID,
		PromptCacheKey:     sessionKey,
		StreamIncludeUsage: true,
	}, true
}

func resolveOpenCodeDialect(modelID, envOverride string) Dialect {
	switch strings.ToLower(strings.TrimSpace(envOverride)) {
	case "openai", "chat", "chat-completions":
		return DialectOpenAI
	case "openai-responses", "responses":
		return DialectOpenAIResponses
	case "anthropic":
		return DialectAnthropic
	case "gemini":
		return DialectGemini
	}
	if m, ok := defaultRegistry.GetModel(modelID); ok && m.Dialect != "" {
		return m.Dialect
	}
	if strings.Contains(strings.ToLower(modelID), "muse-ember") {
		return DialectOpenAIResponses
	}
	return DialectOpenAI
}

// DiscoverOpenCodeGoModels queries GET <baseURL>/models on an OpenCode Go
// endpoint with clean User-Agent and Bearer auth to discover live model IDs.
func DiscoverOpenCodeGoModels(ctx context.Context, baseURL, apiKey string, client *http.Client) ([]ModelEntry, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = OpenCodeGoDefaultBaseURL
	}
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", OpenCodeUserAgent)
	if k := strings.TrimSpace(apiKey); k != "" {
		req.Header.Set("Authorization", "Bearer "+k)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, apiError(resp, body)
	}
	var payload struct {
		Data []struct {
			ID            string `json:"id"`
			ContextWindow int    `json:"context_window,omitempty"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode opencode-go /models response: %w", err)
	}
	out := make([]ModelEntry, 0, len(payload.Data))
	for _, item := range payload.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		cw := item.ContextWindow
		if cw <= 0 {
			cw = ContextWindowFor(DialectOpenAI, id)
		}
		out = append(out, ModelEntry{
			ID:               id,
			Label:            id,
			Provider:         "OpenCode Go",
			ProviderID:       OpenCodeGoProviderID,
			Dialect:          DialectOpenAI,
			BaseURL:          base,
			ContextWindow:    cw,
			SupportsVision:   SupportsVision(id),
			SupportsThinking: SupportsThinking(id),
			SupportsTools:    true,
			Roles:            []ModelRole{RoleDefault},
		})
	}
	return out, nil
}
