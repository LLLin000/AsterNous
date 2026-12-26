package model

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOpenCodeGoPresetAndModels(t *testing.T) {
	reg := NewDefaultRegistry()
	preset, ok := reg.GetPreset("opencode-go")
	if !ok {
		t.Fatal("missing opencode-go preset in default registry")
	}
	if preset.BaseURL != "https://opencode.ai/inference/go/openai/v1" || preset.Dialect != DialectOpenAI || preset.DefaultModel != "deepseek-v4.1-flash" {
		t.Fatalf("unexpected opencode-go preset: %+v", preset)
	}
	if len(preset.EnvKeys) != 1 || preset.EnvKeys[0] != "OPENCODE_API_KEY" {
		t.Fatalf("unexpected EnvKeys: %+v", preset.EnvKeys)
	}

	models := reg.ModelsForProvider("opencode-go")
	if len(models) < 2 {
		t.Fatalf("expected >=2 opencode-go models, got %d", len(models))
	}
	ds, ok := reg.GetModel("deepseek-v4.1-flash")
	if !ok || ds.ProviderID != "opencode-go" || ds.Dialect != DialectOpenAI || !ds.SupportsTools || !ds.SupportsThinking {
		t.Fatalf("unexpected deepseek-v4.1-flash entry: ok=%v entry=%+v", ok, ds)
	}
	me, ok := reg.GetModel("muse-ember-1.1")
	if !ok || me.ProviderID != "opencode-go" || me.Dialect != DialectOpenAIResponses || !me.SupportsTools || !me.SupportsThinking {
		t.Fatalf("unexpected muse-ember-1.1 entry: ok=%v entry=%+v", ok, me)
	}
}

func TestOpenCodeGoHeadersAndStableSession(t *testing.T) {
	var seenUA []string
	var seenSession []string
	var seenAuth []string

	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seenUA = append(seenUA, r.Header.Get("User-Agent"))
			seenSession = append(seenSession, r.Header.Get("x-opencode-session"))
			seenAuth = append(seenAuth, r.Header.Get("Authorization"))
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`)),
			}, nil
		}),
	}

	// 1. Without explicit PromptCacheKey: auto-generates stable session preserved across WithTools & calls.
	a, err := NewAdapter(Config{
		Dialect:    DialectOpenAI,
		BaseURL:    OpenCodeGoDefaultBaseURL,
		APIKey:     "oc-test-key",
		Model:      "deepseek-v4.1-flash",
		HTTPClient: client,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Generate(context.Background(), []*schema.Message{schema.UserMessage("turn 1")}); err != nil {
		t.Fatal(err)
	}
	a2, err := a.WithTools([]*schema.ToolInfo{{Name: "read", Desc: "read uri"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a2.Generate(context.Background(), []*schema.Message{schema.UserMessage("turn 2")}); err != nil {
		t.Fatal(err)
	}

	if len(seenUA) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(seenUA))
	}
	for i := range seenUA {
		if seenUA[i] != OpenCodeUserAgent {
			t.Errorf("req %d User-Agent = %q, want %q", i, seenUA[i], OpenCodeUserAgent)
		}
		if seenAuth[i] != "Bearer oc-test-key" {
			t.Errorf("req %d Authorization = %q, want Bearer oc-test-key", i, seenAuth[i])
		}
		if seenSession[i] == "" {
			t.Errorf("req %d missing x-opencode-session", i)
		}
	}
	if seenSession[0] != seenSession[1] {
		t.Fatalf("x-opencode-session drifted across WithTools: %q != %q", seenSession[0], seenSession[1])
	}

	// 2. With explicit PromptCacheKey: uses exact PromptCacheKey as x-opencode-session.
	seenSession = nil
	aKey, err := NewAdapter(Config{
		Dialect:        DialectOpenAI,
		BaseURL:        OpenCodeGoDefaultBaseURL,
		APIKey:         "oc-test-key",
		Model:          "deepseek-v4.1-flash",
		PromptCacheKey: "sess-eval-01",
		HTTPClient:     client,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := aKey.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err != nil {
		t.Fatal(err)
	}
	if len(seenSession) != 1 || seenSession[0] != "sess-eval-01" {
		t.Fatalf("expected x-opencode-session=sess-eval-01, got %v", seenSession)
	}
}

func TestOpenCodeGoEnvAndLiveModelDiscovery(t *testing.T) {
	// Default deepseek-v4.1-flash resolves to DialectOpenAI + authoritative base URL.
	t.Setenv("OPENCODE_API_KEY", "oc-env-key")
	t.Setenv("OPENCODE_MODEL", "")
	t.Setenv("OPENCODE_BASE_URL", "")
	t.Setenv("OPENCODE_DIALECT", "")

	cfgDef, ok := OpenCodeGoConfigFromEnv("live-sess-def")
	if !ok || cfgDef.Model != "deepseek-v4.1-flash" || cfgDef.Dialect != DialectOpenAI || cfgDef.BaseURL != "https://opencode.ai/inference/go/openai/v1" {
		t.Fatalf("unexpected default OpenCodeGoConfigFromEnv: ok=%v cfg=%+v", ok, cfgDef)
	}

	// muse-ember-1.1 auto-resolves to DialectOpenAIResponses.
	t.Setenv("OPENCODE_MODEL", "muse-ember-1.1")
	cfgMuse, ok := OpenCodeGoConfigFromEnv("live-sess-muse")
	if !ok || cfgMuse.Model != "muse-ember-1.1" || cfgMuse.Dialect != DialectOpenAIResponses {
		t.Fatalf("expected muse-ember-1.1 -> DialectOpenAIResponses, got ok=%v cfg=%+v", ok, cfgMuse)
	}

	// OPENCODE_DIALECT explicitly overrides to DialectOpenAI when desired.
	t.Setenv("OPENCODE_DIALECT", "openai")
	cfgOverride, ok := OpenCodeGoConfigFromEnv("live-sess-ov")
	if !ok || cfgOverride.Dialect != DialectOpenAI {
		t.Fatalf("expected OPENCODE_DIALECT=openai override, got ok=%v cfg=%+v", ok, cfgOverride)
	}

	// Mock /models endpoint for live discovery.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("User-Agent") != OpenCodeUserAgent {
			t.Errorf("discovery User-Agent = %q, want %q", r.Header.Get("User-Agent"), OpenCodeUserAgent)
		}
		if r.Header.Get("Authorization") != "Bearer oc-env-key" {
			t.Errorf("discovery Authorization = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"id":"deepseek-v4.1-flash"},{"id":"muse-ember-1.1"}]}`)
	}))
	defer srv.Close()

	discovered, err := DiscoverOpenCodeGoModels(context.Background(), srv.URL+"/v1", "oc-env-key", srv.Client())
	if err != nil {
		t.Fatalf("DiscoverOpenCodeGoModels failed: %v", err)
	}
	if len(discovered) != 2 || discovered[0].ID != "deepseek-v4.1-flash" || discovered[1].ID != "muse-ember-1.1" {
		t.Fatalf("unexpected discovered models: %+v", discovered)
	}
}
