package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	asternous "github.com/LLLin000/AsterNous"
)

func TestResolveModelRoleHonestGatingAndTranslate(t *testing.T) {
	t.Setenv("ASTERNOUS_API_KEY", "")
	store := NewChatStore()

	// Unconfigured store must honestly return empty for both translate and ocr (zero fake-green).
	if got := store.ResolveModelRole("translate"); got != "" {
		t.Fatalf("expected empty translate role when unconfigured, got %q", got)
	}
	if got := store.ResolveModelRole("ocr"); got != "" {
		t.Fatalf("expected empty ocr role when unconfigured, got %q", got)
	}
	if _, err := store.TranslateText(context.Background(), "hello"); err == nil {
		t.Fatalf("expected error from TranslateText when unconfigured")
	}

	// Text-only DeepSeek model configured: translate succeeds, ocr stays honestly empty.
	store.SetAPIKey("sk-test-deepseek")
	if got := store.ResolveModelRole("translate"); got != "deepseek-chat" {
		t.Fatalf("expected translate role=deepseek-chat, got %q", got)
	}
	if got := store.ResolveModelRole("ocr"); got != "" {
		t.Fatalf("expected ocr role empty for text-only deepseek-chat, got %q", got)
	}

	// Vision-capable model configured on mock OpenAI server: both ocr & translate resolve + TranslateText works end-to-end.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-1",
			"choices": []map[string]any{{
				"index": 0,
				"message": map[string]any{
					"role":    "assistant",
					"content": "快速松弛水凝胶促进 YAP/TAZ 核转位。",
				},
				"finish_reason": "stop",
			}},
		})
	}))
	defer srv.Close()

	st := store.Settings.Peek()
	st.Dialect = asternous.DialectOpenAI
	st.BaseURL = srv.URL + "/v1"
	st.ModelID = "gpt-4o"
	store.Settings.Set(st)

	if got := store.ResolveModelRole("ocr"); got != "gpt-4o" {
		t.Fatalf("expected vision model gpt-4o for ocr role, got %q", got)
	}
	translated, err := store.TranslateText(context.Background(), "Fast-relaxing hydrogels promote nuclear YAP/TAZ translocation.")
	if err != nil {
		t.Fatalf("TranslateText failed: %v", err)
	}
	if translated != "快速松弛水凝胶促进 YAP/TAZ 核转位。" {
		t.Fatalf("unexpected translation: %q", translated)
	}
}
