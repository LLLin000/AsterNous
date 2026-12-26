package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LLLin000/AsterNous/pkg/model"
)

func TestCatalogCompletenessAndLoginGroups(t *testing.T) {
	cat := Catalog()
	if len(cat) != 23 {
		t.Fatalf("expected 23 provider specs (including opencode-go, no fake gemini-oauth), got %d", len(cat))
	}
	if cat[0].ID != "deepseek" {
		t.Fatalf("expected deepseek featured #1, got %q", cat[0].ID)
	}
	// Verify fake gemini-oauth is completely removed.
	if _, ok := LookupProvider("gemini-oauth"); ok {
		t.Fatal("fake gemini-oauth must be removed from Catalog()")
	}
	gem, ok := LookupProvider("gemini")
	if !ok || gem.AuthKind != AuthAPIKey || gem.ConsoleURL != "https://aistudio.google.com/apikey" {
		t.Fatalf("expected pure AuthAPIKey gemini with ConsoleURL, got %+v", gem)
	}
	mustHave := []string{
		"deepseek", "opencode-go", "openai-codex", "openai", "anthropic-oauth", "anthropic",
		"github-copilot", "gemini", "kimi-code", "kimi",
		"glm-coding", "glm", "alibaba-coding", "alibaba", "volcengine",
		"siliconflow", "minimax", "openrouter", "xai", "mistral",
		"ollama", "lmstudio", "custom",
	}
	for _, id := range mustHave {
		if _, ok := LookupProvider(id); !ok {
			t.Errorf("missing required provider %q in Catalog()", id)
		}
	}
	// Verify verified real-world endpoints & client IDs.
	if mm, _ := LookupProvider("minimax"); mm.DefaultBaseURL != "https://api.minimaxi.com/v1" {
		t.Fatalf("minimax base URL = %q, want https://api.minimaxi.com/v1", mm.DefaultBaseURL)
	}
	if gh, _ := LookupProvider("github-copilot"); gh.ClientID != "Ov23li8tweQw6odWQebz" || gh.UserAgent != "copilot-developer-action/0.0.1" {
		t.Fatalf("github-copilot spec mismatch: %+v", gh)
	}
	if kc, _ := LookupProvider("kimi-code"); kc.ClientID != "17e5f671-d194-4dfb-9706-5516cb48c098" {
		t.Fatalf("kimi-code client_id mismatch: %q", kc.ClientID)
	}
	if or, _ := LookupProvider("openrouter"); or.AuthKind != AuthOAuthPKCE || or.TokenFormat != "openrouter" || or.PreferredCallbackPort != 54549 {
		t.Fatalf("openrouter spec mismatch: %+v", or)
	}
	if cx, _ := LookupProvider("openai-codex"); cx.Dialect != model.DialectOpenAIResponses || cx.ClientID != "app_EMoamEEZ73f0CkXaXp7hrann" || cx.PreferredCallbackPort != 1455 || cx.FallbackCallbackPort != 1457 || cx.CallbackPath != "/auth/callback" {
		t.Fatalf("openai-codex spec mismatch: %+v", cx)
	}
	if an, _ := LookupProvider("anthropic-oauth"); an.ClientID != "9d1c250a-e61b-44d9-88ed-5944d1962f5e" || an.TokenURL != "https://api.anthropic.com/v1/oauth/token" || an.RefreshURL != "https://platform.claude.com/v1/oauth/token" || an.PreferredCallbackPort != 54545 || an.TokenFormat != "json" {
		t.Fatalf("anthropic-oauth spec mismatch: %+v", an)
	}
	for _, spec := range cat {
		if spec.AuthKind == AuthAPIKey && spec.ConsoleURL == "" {
			t.Errorf("API key provider %q missing ConsoleURL", spec.ID)
		}
	}

	groups := LoginGroups()
	groupMap := map[string]int{}
	for _, g := range groups {
		groupMap[g.ID] = len(g.Members)
	}
	for _, gid := range []string{"openai", "anthropic", "kimi", "glm", "alibaba"} {
		if groupMap[gid] < 2 {
			t.Errorf("expected login group %q to cluster >= 2 entries, got %d", gid, groupMap[gid])
		}
	}
	if groupMap["google"] != 1 {
		t.Errorf("expected google group to have 1 API-key-only entry, got %d", groupMap["google"])
	}
}

func TestStoreAES256GCMRoundtripAnd5TierPrecedence(t *testing.T) {
	ctx := context.Background()
	storePath := filepath.Join(t.TempDir(), "auth.enc.json")
	s, err := OpenStore(storePath)
	if err != nil {
		t.Fatal(err)
	}

	// Verify all 18+ provider env vars resolve properly at tier 4.
	envVars := map[string]string{
		"DEEPSEEK_API_KEY":    "ds-env",
		"OPENAI_API_KEY":      "oa-env",
		"ANTHROPIC_API_KEY":   "an-env",
		"GEMINI_API_KEY":      "gm-env",
		"GOOGLE_API_KEY":      "gg-env",
		"MOONSHOT_API_KEY":    "ms-env",
		"KIMI_API_KEY":        "km-env",
		"ZHIPU_API_KEY":       "zp-env",
		"GLM_API_KEY":         "gl-env",
		"DASHSCOPE_API_KEY":   "al-env",
		"VOLCENGINE_API_KEY":  "vc-env",
		"ARK_API_KEY":         "ak-env",
		"SILICONFLOW_API_KEY": "sf-env",
		"MINIMAX_API_KEY":     "mm-env",
		"OPENROUTER_API_KEY":  "or-env",
		"XAI_API_KEY":         "xa-env",
		"MISTRAL_API_KEY":     "mi-env",
		"EXA_API_KEY":         "ex-env",
		"GITHUB_TOKEN":        "gh-env",
		"GH_TOKEN":            "gh2-env",
	}
	s.getenv = func(k string) string { return envVars[k] }

	checks := map[string]string{
		"deepseek":       "DEEPSEEK_API_KEY",
		"openai":         "OPENAI_API_KEY",
		"anthropic":      "ANTHROPIC_API_KEY",
		"gemini":         "GEMINI_API_KEY",
		"kimi":           "MOONSHOT_API_KEY",
		"glm":            "ZHIPU_API_KEY",
		"alibaba":        "DASHSCOPE_API_KEY",
		"volcengine":     "VOLCENGINE_API_KEY",
		"siliconflow":    "SILICONFLOW_API_KEY",
		"minimax":        "MINIMAX_API_KEY",
		"openrouter":     "OPENROUTER_API_KEY",
		"xai":            "XAI_API_KEY",
		"mistral":        "MISTRAL_API_KEY",
		"exa":            "EXA_API_KEY",
		"github-copilot": "GITHUB_TOKEN",
	}
	for pid, wantEnv := range checks {
		c, ok := s.Resolve(ctx, pid)
		if !ok || c.Origin != OriginEnv || c.OriginDetail != "env: "+wantEnv {
			t.Fatalf("tier-4 env resolve %q: got ok=%v origin=%q detail=%q, want env: %s", pid, ok, c.Origin, c.OriginDetail, wantEnv)
		}
	}

	// Tier 5: local keyless runtime.
	localCred, ok := s.Resolve(ctx, "ollama")
	if !ok || localCred.Origin != OriginLocal {
		t.Fatalf("expected tier-5 local resolution for ollama, got ok=%v cred=%+v", ok, localCred)
	}

	// Tier 3: saved API key beats env var and persists encrypted across reload.
	secretKey := "sk-deepseek-super-secret-value-9876"
	if err := s.SaveAPIKey("deepseek", secretKey, "Lab Key"); err != nil {
		t.Fatal(err)
	}
	rawDisk, err := os.ReadFile(storePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawDisk), secretKey) {
		t.Fatal("plaintext secret leaked into encrypted auth.enc.json!")
	}
	if !strings.Contains(string(rawDisk), `"AES-256-GCM"`) || !strings.Contains(string(rawDisk), `"HKDF-SHA256"`) {
		t.Fatalf("unexpected envelope metadata:\n%s", string(rawDisk))
	}

	// Reload from disk.
	s2, err := OpenStore(storePath)
	if err != nil {
		t.Fatalf("OpenStore reload failed: %v", err)
	}
	s2.getenv = func(k string) string { return envVars[k] }
	c3, ok := s2.Resolve(ctx, "deepseek")
	if !ok || c3.Origin != OriginAPIKey || c3.Token() != secretKey {
		t.Fatalf("tier-3 reload mismatch: ok=%v origin=%q token=%q", ok, c3.Origin, c3.Token())
	}

	// Tier 2: stored OAuth beats stored API key & env var.
	if err := s2.SaveOAuth("deepseek", OAuthToken{
		AccessToken:  "oauth-tok-123",
		RefreshToken: "ref-tok-123",
		ExpiresAt:    time.Now().Add(2 * time.Hour),
		AccountLabel: "researcher@lab.org",
	}, "", model.DialectOpenAI, "deepseek-chat"); err != nil {
		t.Fatal(err)
	}
	c2, ok := s2.Resolve(ctx, "deepseek")
	if !ok || c2.Origin != OriginOAuth || c2.Token() != "oauth-tok-123" {
		t.Fatalf("tier-2 oauth mismatch: ok=%v origin=%q token=%q", ok, c2.Origin, c2.Token())
	}

	// Tier 1: runtime override beats everything.
	s2.SetRuntimeOverride(Credential{ProviderID: "deepseek", APIKey: "rt-override-key"})
	c1, ok := s2.Resolve(ctx, "deepseek")
	if !ok || c1.Origin != OriginRuntime || c1.Token() != "rt-override-key" {
		t.Fatalf("tier-1 runtime override mismatch: ok=%v origin=%q token=%q", ok, c1.Origin, c1.Token())
	}

	// ListConfigured must never expose raw secrets.
	list := s2.ListConfigured()
	if len(list) == 0 {
		t.Fatal("expected non-empty ListConfigured")
	}
	for _, item := range list {
		if strings.Contains(item.MaskedKey, "super-secret") || strings.Contains(item.MaskedKey, "override-key") {
			t.Fatalf("ListConfigured leaked raw secret: %+v", item)
		}
	}

	// Custom endpoint persistence roundtrip.
	if err := s2.SaveCustom("custom", "https://my-gateway.internal/v1", model.DialectOpenAI, "my-model", "gw-secret-key", "Hospital Gateway"); err != nil {
		t.Fatal(err)
	}
	s3, err := OpenStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	customCred, ok := s3.Resolve(ctx, "custom")
	if !ok || customCred.BaseURL != "https://my-gateway.internal/v1" || customCred.ModelID != "my-model" {
		t.Fatalf("custom credential reload mismatch: %+v", customCred)
	}
}

func TestStoreSingleFlightOAuthRefresh(t *testing.T) {
	ctx := context.Background()
	storePath := filepath.Join(t.TempDir(), "auth.enc.json")
	s, err := OpenStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	// Token expires in 2 minutes (inside 5-minute refreshLead window).
	if err := s.SaveOAuth("openai-codex", OAuthToken{
		AccessToken:  "old-access",
		RefreshToken: "old-refresh",
		ExpiresAt:    time.Now().Add(2 * time.Minute),
		AccountLabel: "alice@example.org",
	}, "", model.DialectOpenAI, "gpt-5"); err != nil {
		t.Fatal(err)
	}

	var calls atomic.Int32
	s.RefreshFunc = func(_ context.Context, _ ProviderSpec, tok OAuthToken) (*OAuthToken, error) {
		calls.Add(1)
		time.Sleep(40 * time.Millisecond)
		return &OAuthToken{
			AccessToken:  "new-access",
			RefreshToken: "new-refresh",
			ExpiresAt:    time.Now().Add(1 * time.Hour),
		}, nil
	}

	var wg sync.WaitGroup
	results := make([]string, 8)
	for i := 0; i < 8; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, ok := s.Resolve(ctx, "openai-codex")
			if ok {
				results[i] = c.Token()
			}
		}()
	}
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("expected single-flight refresh to execute exactly once, got %d", got)
	}
	for i, tok := range results {
		if tok != "new-access" {
			t.Fatalf("caller %d got token %q, want new-access", i, tok)
		}
	}

	// Verify rotated token persisted to encrypted store on disk.
	reloaded, err := OpenStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	reloaded.RefreshFunc = func(_ context.Context, _ ProviderSpec, _ OAuthToken) (*OAuthToken, error) {
		t.Fatal("reloaded token should not trigger refresh")
		return nil, nil
	}
	c, ok := reloaded.Resolve(ctx, "openai-codex")
	if !ok || c.Token() != "new-access" || c.OAuth.RefreshToken != "new-refresh" || c.OAuth.AccountLabel != "alice@example.org" {
		t.Fatalf("rotated token did not persist cleanly: %+v", c)
	}
}

func TestPKCEFlow_LoopbackAndManualRedirect(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("code_verifier") == "" {
			http.Error(w, "invalid pkce form", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "pkce-access-" + r.Form.Get("code"),
			"refresh_token": "pkce-refresh",
			"expires_in":    3600,
			"token_type":    "Bearer",
		})
	}))
	defer tokenSrv.Close()

	spec := ProviderSpec{
		ID:                     "test-oauth",
		Name:                   "Test OAuth",
		AuthKind:               AuthOAuthPKCE,
		AuthURL:                "https://auth.example.invalid/authorize",
		TokenURL:               tokenSrv.URL + "/token",
		ClientID:               "test-client",
		Scopes:                 []string{"openid", "offline_access"},
		SupportsManualRedirect: true,
		CallbackPath:           "/cb",
	}

	// 1. Loopback callback path.
	ctx1, cancel1 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel1()
	flow1, err := StartPKCEFlow(ctx1, spec, PKCECallbacks{HTTPClient: tokenSrv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(flow1.AuthURL)
	if err != nil || u.Query().Get("code_challenge_method") != "S256" || u.Query().Get("code_challenge") == "" {
		t.Fatalf("invalid PKCE auth URL: %s", flow1.AuthURL)
	}
	cbResp, err := http.Get(flow1.RedirectURI + "?code=loop123&state=" + url.QueryEscape(flow1.State))
	if err != nil {
		t.Fatalf("loopback callback GET failed: %v", err)
	}
	cbResp.Body.Close()
	if cbResp.StatusCode != http.StatusOK {
		t.Fatalf("loopback callback HTTP %d", cbResp.StatusCode)
	}
	tok1, err := flow1.Wait(ctx1)
	if err != nil || tok1.AccessToken != "pkce-access-loop123" {
		t.Fatalf("flow1 result mismatch: tok=%+v err=%v", tok1, err)
	}

	// 2. Manual redirect paste fallback.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	flow2, err := StartPKCEFlow(ctx2, spec, PKCECallbacks{HTTPClient: tokenSrv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	pasted := flow2.RedirectURI + "?code=manual456&state=" + url.QueryEscape(flow2.State)
	if err := flow2.SubmitManualRedirect(pasted); err != nil {
		t.Fatalf("SubmitManualRedirect failed: %v", err)
	}
	tok2, err := flow2.Wait(ctx2)
	if err != nil || tok2.AccessToken != "pkce-access-manual456" {
		t.Fatalf("flow2 result mismatch: tok=%+v err=%v", tok2, err)
	}
}

func TestDeviceCodeFlow_SlowDownAndSuccess(t *testing.T) {
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/device":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code":      "dev-code-xyz",
				"user_code":        "ABCD-1234",
				"verification_uri": "https://example.invalid/activate",
				"expires_in":       60,
				"interval":         0,
			})
		case "/token":
			n := polls.Add(1)
			if n == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "authorization_pending"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "device-tok-ok",
				"refresh_token": "device-ref-ok",
				"expires_in":    3600,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	spec := ProviderSpec{
		ID:            "test-dc",
		AuthKind:      AuthDeviceCode,
		DeviceCodeURL: srv.URL + "/device",
		TokenURL:      srv.URL + "/token",
		ClientID:      "dc-client",
		Scopes:        []string{"read:user"},
	}

	var gotCode string
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tok, err := StartDeviceCodeFlow(ctx, spec, DeviceCodeCallbacks{
		HTTPClient: srv.Client(),
		OnDeviceCode: func(info DeviceCodeInfo) {
			gotCode = info.UserCode
		},
	})
	if err != nil {
		t.Fatalf("StartDeviceCodeFlow failed: %v", err)
	}
	if gotCode != "ABCD-1234" {
		t.Fatalf("got user code %q, want ABCD-1234", gotCode)
	}
	if tok.AccessToken != "device-tok-ok" || polls.Load() < 2 {
		t.Fatalf("unexpected device code result: tok=%+v polls=%d", tok, polls.Load())
	}
}

func TestProbeLocalModels_OllamaAndLMStudioAndValidate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"name": "qwen2.5:14b"},
					{"name": "deepseek-r1:8b"},
				},
			})
		case "/v1/models":
			if got := r.Header.Get("Authorization"); got != "" && got != "Bearer valid-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"id": "lmstudio-llama-3.3-70b"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()
	ollamaModels, err := ProbeLocalModels(ctx, srv.URL, LocalOllama)
	if err != nil || len(ollamaModels) != 2 || ollamaModels[0].ID != "qwen2.5:14b" {
		t.Fatalf("ollama probe failed: models=%+v err=%v", ollamaModels, err)
	}
	lmModels, err := ProbeLocalModels(ctx, srv.URL+"/v1", LocalLMStudio)
	if err != nil || len(lmModels) != 1 || lmModels[0].ID != "lmstudio-llama-3.3-70b" {
		t.Fatalf("lmstudio probe failed: models=%+v err=%v", lmModels, err)
	}

	if err := ValidateCredential(ctx, Credential{
		ProviderID: "openai",
		Dialect:    model.DialectOpenAI,
		BaseURL:    srv.URL + "/v1",
		APIKey:     "valid-key",
	}); err != nil {
		t.Fatalf("expected valid credential check to pass: %v", err)
	}
	err = ValidateCredential(ctx, Credential{
		ProviderID: "openai",
		Dialect:    model.DialectOpenAI,
		BaseURL:    srv.URL + "/v1",
		APIKey:     "bad-secret-999",
	})
	if err == nil {
		t.Fatal("expected 401 validation error")
	}
	if strings.Contains(err.Error(), "bad-secret-999") {
		t.Fatalf("ValidateCredential leaked raw API key in error: %v", err)
	}
}

func TestModelRegistryContextWindowAndThinkingHelpers(t *testing.T) {
	if got := model.ContextWindowFor(model.DialectOpenAI, "gpt-5"); got != 400000 {
		t.Fatalf("gpt-5 context window = %d, want 400000", got)
	}
	if got := model.ContextWindowFor(model.DialectGemini, "gemini-2.5-pro"); got != 1000000 {
		t.Fatalf("gemini-2.5-pro context window = %d, want 1000000", got)
	}
	if got := model.ContextWindowFor(model.DialectAnthropic, "claude-sonnet-4-5"); got != 200000 {
		t.Fatalf("claude-sonnet-4-5 context window = %d, want 200000", got)
	}
	if got := model.ContextWindowFor(model.DialectOpenAI, "kimi-k2.5"); got != 256000 {
		t.Fatalf("kimi-k2.5 context window = %d, want 256000", got)
	}
	if !model.SupportsThinking("deepseek-reasoner") {
		t.Fatal("deepseek-reasoner should support thinking")
	}
	if model.SupportsThinking("gpt-4o-mini") {
		t.Fatal("gpt-4o-mini should not report SupportsThinking=true")
	}
}

func makeFakeJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	bodyBytes, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	body := base64.RawURLEncoding.EncodeToString(bodyBytes)
	return hdr + "." + body + ".sig"
}

func TestOpenAICodexPKCEParamsJWTAndHeaders(t *testing.T) {
	idJWT := makeFakeJWT(t, map[string]any{
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_account_id": "acct_codex_987",
		},
		"https://api.openai.com/profile": map[string]any{
			"email": "pi@asterlab.dev",
		},
	})
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if r.Form.Get("client_id") != "app_EMoamEEZ73f0CkXaXp7hrann" {
			t.Errorf("unexpected client_id: %q", r.Form.Get("client_id"))
		}
		if !strings.HasPrefix(r.Form.Get("redirect_uri"), "http://localhost:") || !strings.HasSuffix(r.Form.Get("redirect_uri"), "/auth/callback") {
			t.Errorf("unexpected redirect_uri: %q", r.Form.Get("redirect_uri"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  idJWT,
			"id_token":      idJWT,
			"refresh_token": "rt_codex",
			"expires_in":    3600,
			"token_type":    "Bearer",
		})
	}))
	defer tokenSrv.Close()

	spec, _ := LookupProvider("openai-codex")
	spec.TokenURL = tokenSrv.URL + "/oauth/token"
	spec.PreferredCallbackPort = 0
	spec.FallbackCallbackPort = 0

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	flow, err := StartPKCEFlow(ctx, spec, PKCECallbacks{HTTPClient: tokenSrv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(flow.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("client_id") != "app_EMoamEEZ73f0CkXaXp7hrann" {
		t.Fatalf("client_id=%q", q.Get("client_id"))
	}
	if q.Get("id_token_add_organizations") != "true" || q.Get("codex_cli_simplified_flow") != "true" || q.Get("originator") != "asterlab" {
		t.Fatalf("missing codex extra auth params: %s", u.RawQuery)
	}
	if !strings.Contains(q.Get("scope"), "api.connectors.read") || !strings.Contains(q.Get("scope"), "api.connectors.invoke") {
		t.Fatalf("missing codex connector scopes: %q", q.Get("scope"))
	}
	if err := flow.SubmitManualRedirect(flow.RedirectURI + "?code=c123&state=" + url.QueryEscape(flow.State)); err != nil {
		t.Fatalf("SubmitManualRedirect failed: %v", err)
	}
	tok, err := flow.Wait(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccountID != "acct_codex_987" || tok.Email != "pi@asterlab.dev" {
		t.Fatalf("JWT claims not extracted: %+v", tok)
	}

	s, err := OpenStore(filepath.Join(t.TempDir(), "auth.enc.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveOAuth("openai-codex", tok, "", "", ""); err != nil {
		t.Fatal(err)
	}
	cred, ok := s.Resolve(ctx, "openai-codex")
	if !ok {
		t.Fatal("expected resolved openai-codex cred")
	}
	if cred.Dialect != model.DialectOpenAIResponses || cred.BaseURL != "https://chatgpt.com/backend-api/codex" {
		t.Fatalf("unexpected codex cred endpoint/dialect: %+v", cred)
	}
	if cred.ExtraHeaders["chatgpt-account-id"] != "acct_codex_987" {
		t.Fatalf("missing chatgpt-account-id header: %+v", cred.ExtraHeaders)
	}
}

func TestOpenAICodexDeviceCodeFlow(t *testing.T) {
	idJWT := makeFakeJWT(t, map[string]any{
		"https://api.openai.com/auth":    map[string]any{"chatgpt_account_id": "acct_dc_1"},
		"https://api.openai.com/profile": map[string]any{"email": "dc@asterlab.dev"},
	})
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/usercode":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_auth_id": "da_123",
				"user_code":      "WXYZ-9999",
				"interval":       "0",
			})
		case "/token_poll":
			if polls.Add(1) == 1 {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"authorization_code": "authcode_1",
				"code_verifier":      "verifier_1",
			})
		case "/oauth/token":
			if err := r.ParseForm(); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if r.Form.Get("redirect_uri") != "https://auth.openai.com/deviceauth/callback" {
				t.Errorf("unexpected codex device redirect_uri: %q", r.Form.Get("redirect_uri"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  idJWT,
				"refresh_token": "rt_dc",
				"expires_in":    3600,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	spec, _ := LookupProvider("openai-codex")
	spec.DeviceCodeURL = srv.URL + "/usercode"
	spec.DeviceTokenURL = srv.URL + "/token_poll"
	spec.TokenURL = srv.URL + "/oauth/token"

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var gotURI, gotCode string
	tok, err := StartDeviceCodeFlow(ctx, spec, DeviceCodeCallbacks{
		HTTPClient: srv.Client(),
		OnDeviceCode: func(info DeviceCodeInfo) {
			gotCode = info.UserCode
			gotURI = info.VerificationURI
		},
	})
	if err != nil {
		t.Fatalf("codex device code failed: %v", err)
	}
	if gotCode != "WXYZ-9999" || gotURI != "https://auth.openai.com/codex/device" {
		t.Fatalf("unexpected device code info: code=%q uri=%q", gotCode, gotURI)
	}
	if tok.AccountID != "acct_dc_1" || tok.Email != "dc@asterlab.dev" {
		t.Fatalf("unexpected codex token claims: %+v", tok)
	}
}

func TestAnthropicOAuthJSONExchangeCodeHashStateAndSetupToken(t *testing.T) {
	var gotCT string
	var gotBody map[string]any
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCT = r.Header.Get("Content-Type")
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "sk-ant-oat01-exchanged",
			"refresh_token": "sk-ant-ort01-refresh",
			"expires_in":    3600,
			"token_type":    "Bearer",
		})
	}))
	defer tokenSrv.Close()

	spec, _ := LookupProvider("anthropic-oauth")
	spec.TokenURL = tokenSrv.URL + "/v1/oauth/token"
	spec.PreferredCallbackPort = 0

	// 1. code#state paste + JSON body token exchange.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	flow, err := StartPKCEFlow(ctx, spec, PKCECallbacks{HTTPClient: tokenSrv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(flow.AuthURL)
	if u.Query().Get("code") != "true" {
		t.Fatalf("expected code=true in anthropic authorize URL: %s", flow.AuthURL)
	}
	if err := flow.SubmitManualRedirect("anth_code_42#" + flow.State); err != nil {
		t.Fatalf("code#state paste failed: %v", err)
	}
	tok, err := flow.Wait(ctx)
	if err != nil || tok.AccessToken != "sk-ant-oat01-exchanged" {
		t.Fatalf("anthropic oauth token mismatch: tok=%+v err=%v", tok, err)
	}
	if !strings.Contains(gotCT, "application/json") || gotBody["code"] != "anth_code_42" || gotBody["state"] != flow.State || gotBody["client_id"] != spec.ClientID {
		t.Fatalf("expected JSON token exchange body, got ct=%q body=%#v", gotCT, gotBody)
	}

	// 2. Direct sk-ant-oat setup-token paste (no HTTP exchange needed).
	flow2, err := StartPKCEFlow(ctx, spec, PKCECallbacks{HTTPClient: tokenSrv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	const setupTok = "sk-ant-oat01-manual-setup-token"
	if err := flow2.SubmitManualRedirect(setupTok); err != nil {
		t.Fatalf("setup-token paste failed: %v", err)
	}
	tok2, err := flow2.Wait(ctx)
	if err != nil || tok2.AccessToken != setupTok || tok2.RefreshToken != "" {
		t.Fatalf("setup-token mismatch: tok=%+v err=%v", tok2, err)
	}

	// 3. Store.Resolve attaches X-Anthropic-Auth-Mode=bearer & anthropic-beta headers.
	s, _ := OpenStore(filepath.Join(t.TempDir(), "auth.enc.json"))
	if err := s.SaveOAuth("anthropic-oauth", tok2, "", "", ""); err != nil {
		t.Fatal(err)
	}
	cred, ok := s.Resolve(ctx, "anthropic-oauth")
	if !ok || cred.ExtraHeaders["X-Anthropic-Auth-Mode"] != "bearer" || !strings.Contains(cred.ExtraHeaders["anthropic-beta"], "oauth-2025-04-20") {
		t.Fatalf("unexpected anthropic-oauth resolved headers: %+v", cred.ExtraHeaders)
	}
}

func TestGitHubCopilotDeviceCodeAndSessionExchange(t *testing.T) {
	var gotUA string
	var gotCopilotUA string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/device":
			gotUA = r.Header.Get("User-Agent")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code":      "gh_dev_1",
				"user_code":        "1234-5678",
				"verification_uri": "https://github.com/login/device",
				"expires_in":       60,
				"interval":         0,
			})
		case "/oauth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "ghu_oauth_token_abc",
				"token_type":   "bearer",
			})
		case "/copilot_token":
			gotCopilotUA = r.Header.Get("User-Agent")
			if r.Header.Get("Authorization") != "token ghu_oauth_token_abc" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":      "tid=copilot_session_xyz",
				"expires_at": time.Now().Add(30 * time.Minute).Unix(),
				"endpoints":  map[string]any{"api": "https://api.individual.githubcopilot.com"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	spec, _ := LookupProvider("github-copilot")
	spec.DeviceCodeURL = srv.URL + "/device"
	spec.TokenURL = srv.URL + "/oauth/token"
	spec.CopilotTokenURL = srv.URL + "/copilot_token"

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	tok, err := StartDeviceCodeFlow(ctx, spec, DeviceCodeCallbacks{HTTPClient: srv.Client()})
	if err != nil {
		t.Fatalf("github-copilot device code failed: %v", err)
	}
	if gotUA != "copilot-developer-action/0.0.1" || gotCopilotUA != "copilot-developer-action/0.0.1" {
		t.Fatalf("unexpected user-agent: device=%q copilot=%q", gotUA, gotCopilotUA)
	}
	if tok.AccessToken != "tid=copilot_session_xyz" || tok.RefreshToken != "ghu_oauth_token_abc" || tok.Extra["api_endpoint"] != "https://api.individual.githubcopilot.com" {
		t.Fatalf("unexpected copilot session token: %+v", tok)
	}

	s, _ := OpenStore(filepath.Join(t.TempDir(), "auth.enc.json"))
	if err := s.SaveOAuth("github-copilot", tok, "", "", ""); err != nil {
		t.Fatal(err)
	}
	cred, ok := s.Resolve(ctx, "github-copilot")
	if !ok {
		t.Fatal("expected resolved github-copilot cred")
	}
	if cred.BaseURL != "https://api.individual.githubcopilot.com" {
		t.Fatalf("copilot endpoint mismatch: %q", cred.BaseURL)
	}
	if cred.ExtraHeaders["Editor-Version"] != "vscode/1.99.0" || cred.ExtraHeaders["Copilot-Integration-Id"] != "vscode-chat" || cred.ExtraHeaders["Openai-Intent"] != "conversation-panel" {
		t.Fatalf("unexpected copilot headers: %+v", cred.ExtraHeaders)
	}
}

func TestOpenRouterZeroClientIDPKCEAndDirectKey(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/auth/keys" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_ = json.NewEncoder(w).Encode(map[string]any{"key": "sk-or-v1-minted-durable-key"})
	}))
	defer srv.Close()

	spec, _ := LookupProvider("openrouter")
	spec.TokenURL = srv.URL + "/api/v1/auth/keys"
	spec.PreferredCallbackPort = 0

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	flow, err := StartPKCEFlow(ctx, spec, PKCECallbacks{HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(flow.AuthURL)
	q := u.Query()
	if q.Get("client_id") != "" || q.Get("callback_url") != flow.RedirectURI || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		t.Fatalf("invalid OpenRouter PKCE URL: %s", flow.AuthURL)
	}
	if err := flow.SubmitManualRedirect(flow.RedirectURI + "?code=or_code_99"); err != nil {
		t.Fatalf("OpenRouter callback submit failed: %v", err)
	}
	tok, err := flow.Wait(ctx)
	if err != nil || tok.AccessToken != "sk-or-v1-minted-durable-key" {
		t.Fatalf("OpenRouter PKCE result mismatch: tok=%+v err=%v", tok, err)
	}
	if gotBody["code"] != "or_code_99" || gotBody["code_verifier"] == "" || gotBody["code_challenge_method"] != "S256" {
		t.Fatalf("unexpected OpenRouter key exchange body: %#v", gotBody)
	}

	// Direct sk-or-... paste.
	flow2, err := StartPKCEFlow(ctx, spec, PKCECallbacks{HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if err := flow2.SubmitManualRedirect("sk-or-v1-direct-paste"); err != nil {
		t.Fatalf("direct sk-or paste failed: %v", err)
	}
	tok2, err := flow2.Wait(ctx)
	if err != nil || tok2.AccessToken != "sk-or-v1-direct-paste" {
		t.Fatalf("direct key mismatch: tok=%+v err=%v", tok2, err)
	}
}

func TestKimiCodeExtraHeadersOnResolve(t *testing.T) {
	s, err := OpenStore(filepath.Join(t.TempDir(), "auth.enc.json"))
	if err != nil {
		t.Fatal(err)
	}
	s.getenv = func(k string) string {
		if k == "KIMI_API_KEY" {
			return "kimi-test-key"
		}
		return ""
	}
	cred, ok := s.Resolve(context.Background(), "kimi-code")
	if !ok {
		t.Fatal("expected resolved kimi-code cred")
	}
	for _, h := range []string{"X-Msh-Platform", "X-Msh-Device-Id", "X-Msh-Device-Model"} {
		if strings.TrimSpace(cred.ExtraHeaders[h]) == "" {
			t.Fatalf("missing kimi-code fingerprint header %q in %+v", h, cred.ExtraHeaders)
		}
	}
}
