package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/LLLin000/AsterNous/pkg/model"
)

func TestOpenCodeGoAuthCatalogAndResolution(t *testing.T) {
	spec, ok := LookupProvider("opencode-go")
	if !ok {
		t.Fatal("expected opencode-go in auth.Catalog()")
	}
	if spec.Name != "OpenCode Go" {
		t.Errorf("Name = %q, want OpenCode Go", spec.Name)
	}
	if spec.AuthKind != AuthAPIKey {
		t.Errorf("AuthKind = %q, want %q", spec.AuthKind, AuthAPIKey)
	}
	if spec.DefaultBaseURL != model.OpenCodeGoDefaultBaseURL {
		t.Errorf("DefaultBaseURL = %q, want %q", spec.DefaultBaseURL, model.OpenCodeGoDefaultBaseURL)
	}
	if spec.ConsoleURL == "" {
		t.Error("expected non-empty ConsoleURL for opencode-go")
	}

	envVars := EnvVarsForProvider("opencode-go")
	if len(envVars) != 1 || envVars[0] != "OPENCODE_API_KEY" {
		t.Fatalf("EnvVarsForProvider(opencode-go) = %v, want [OPENCODE_API_KEY]", envVars)
	}

	foundDS, foundME := false, false
	for _, m := range spec.Models {
		if m.ID == "deepseek-v4.1-flash" {
			foundDS = true
		}
		if m.ID == "muse-ember-1.1" {
			foundME = true
		}
	}
	if !foundDS || !foundME {
		t.Fatalf("expected opencode-go models deepseek-v4.1-flash and muse-ember-1.1, got %+v", spec.Models)
	}

	// Verify env-var resolution via Store.Resolve.
	t.Setenv("OPENCODE_API_KEY", "oc-test-env-key")
	st, err := OpenStore(filepath.Join(t.TempDir(), "auth.enc.json"))
	if err != nil {
		t.Fatalf("OpenStore failed: %v", err)
	}
	cred, ok := st.Resolve(context.Background(), "opencode-go")
	if !ok || cred.Token() != "oc-test-env-key" {
		t.Fatalf("expected Resolve(opencode-go) from OPENCODE_API_KEY, got ok=%v cred=%+v", ok, cred)
	}

	// Verify saved credential resolution even when env var is unset.
	t.Setenv("OPENCODE_API_KEY", "")
	if err := st.SaveAPIKey("opencode-go", "oc-saved-key", "OpenCode Go"); err != nil {
		t.Fatalf("SaveAPIKey failed: %v", err)
	}
	cred2, ok := st.Resolve(context.Background(), "opencode-go")
	if !ok || cred2.Token() != "oc-saved-key" {
		t.Fatalf("expected Resolve(opencode-go) from saved store, got ok=%v cred=%+v", ok, cred2)
	}
}

func TestValidateCredential_OpenCodeGoSetsUserAgent(t *testing.T) {
	var mu sync.Mutex
	var seenUAs []string
	var seenAuths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seenUAs = append(seenUAs, r.Header.Get("User-Agent"))
		seenAuths = append(seenAuths, r.Header.Get("Authorization"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()

	// 1. ProviderID == "opencode-go" sets OpenCodeUserAgent.
	if err := ValidateCredential(context.Background(), Credential{
		ProviderID: model.OpenCodeGoProviderID,
		Kind:       "api_key",
		Origin:     OriginAPIKey,
		APIKey:     "oc-probe-key",
		BaseURL:    srv.URL,
		Dialect:    model.DialectOpenAI,
	}); err != nil {
		t.Fatalf("ValidateCredential(opencode-go) failed: %v", err)
	}

	// 2. Any BaseURL containing opencode.ai also sets OpenCodeUserAgent.
	if err := ValidateCredential(context.Background(), Credential{
		ProviderID: "custom",
		Kind:       "api_key",
		Origin:     OriginAPIKey,
		APIKey:     "oc-probe-key-2",
		BaseURL:    srv.URL + "/opencode.ai/v1",
		Dialect:    model.DialectOpenAI,
	}); err != nil {
		t.Fatalf("ValidateCredential(opencode.ai url) failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seenUAs) != 2 {
		t.Fatalf("expected 2 probe requests, got %d", len(seenUAs))
	}
	for i, ua := range seenUAs {
		if ua != model.OpenCodeUserAgent {
			t.Errorf("request[%d] User-Agent = %q, want %q", i, ua, model.OpenCodeUserAgent)
		}
	}
	if seenAuths[0] != "Bearer oc-probe-key" || seenAuths[1] != "Bearer oc-probe-key-2" {
		t.Errorf("unexpected Authorization headers: %v", seenAuths)
	}
}
