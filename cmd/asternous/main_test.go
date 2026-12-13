package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newMockOpenAIServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-mock",
			"choices": []map[string]any{
				{
					"index": 0,
					"message": map[string]any{
						"role":    "assistant",
						"content": "17 samples; 22.5 uL; 4477.5 uL; night-2 imaging",
					},
					"finish_reason": "stop",
				},
			},
			"usage": map[string]any{
				"prompt_tokens":     100,
				"completion_tokens": 20,
				"total_tokens":      120,
			},
		})
	}))
}

func TestCLI_InspectCalcSkillsBench(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "exp.asterml")
	if err := os.WriteFile(docPath, []byte("# Assay\n\n```calculator\nid: calc-1\nreplicates: 3\n```\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := runCLI([]string{"inspect", docPath, "assess"}, strings.NewReader(""), &buf); err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if !strings.Contains(buf.String(), `"ready":true`) {
		t.Fatalf("unexpected inspect output:\n%s", buf.String())
	}

	buf.Reset()
	if err := runCLI([]string{"calc", "--unit", "uL", "4.5 mL - 22.5 uL"}, strings.NewReader(""), &buf); err != nil {
		t.Fatalf("calc: %v", err)
	}
	if strings.TrimSpace(buf.String()) != "4477.5 uL" {
		t.Fatalf("calc got %q, want 4477.5 uL", buf.String())
	}

	buf.Reset()
	if err := runCLI([]string{"skills", "list"}, strings.NewReader(""), &buf); err != nil {
		t.Fatalf("skills list: %v", err)
	}
	if !strings.Contains(buf.String(), "scientific-principles") || !strings.Contains(buf.String(), "experimental-design") {
		t.Fatalf("unexpected skills output:\n%s", buf.String())
	}

	buf.Reset()
	if err := runCLI([]string{"bench"}, strings.NewReader(""), &buf); err != nil {
		t.Fatalf("bench: %v", err)
	}
	if !strings.Contains(buf.String(), "scientific_harness") {
		t.Fatalf("unexpected bench output:\n%s", buf.String())
	}
}

func TestCLI_LiveBenchAgainstMockServer(t *testing.T) {
	srv := newMockOpenAIServer(t)
	defer srv.Close()
	t.Setenv("TEST_LIVE_BENCH_KEY", "dummy-local-key")

	var buf bytes.Buffer
	err := runCLI([]string{
		"bench", "--live",
		"--dialect", "openai",
		"--base-url", srv.URL,
		"--model", "mock-model",
		"--api-key-env", "TEST_LIVE_BENCH_KEY",
	}, strings.NewReader(""), &buf)
	if err != nil {
		t.Fatalf("bench --live: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "[REAL-LLM EVALUATION]") || !strings.Contains(out, "scientific_harness") {
		t.Fatalf("unexpected live bench output:\n%s", out)
	}
}
