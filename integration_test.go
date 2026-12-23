package asternous_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func TestFullStack_E2E_RetryCacheReasoningFourPrimitivesWALBranchTrace(t *testing.T) {
	vault := t.TempDir()
	docPath := filepath.Join(vault, "if-assay.asterml")
	initialDoc := "# 免疫荧光实验\n\n```calculator\nid: calc-1\nreplicates: 3\nvol_per_well: 100 uL\n```\n"
	if err := os.WriteFile(docPath, []byte(initialDoc), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := asternous.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}

	editArgs := fmt.Sprintf(
		`{"uri":"vault://if-assay.asterml","expected_hash":%q,"idempotency_key":"e2e-edit-1","ops":[{"TargetBlockID":"calc-1","Field":"replicates","Value":"4"}]}`,
		doc.DiskHash,
	)
	vizArgs := `{"action":"compose","scene_id":"dose","spec":{"ID":"dose","Title":"用量","Groups":["Control","Low"],"Inputs":[{"ID":"groups","Value":2,"Unit":"group"},{"ID":"replicates","Value":4,"Unit":"well"},{"ID":"vol","Value":100,"Unit":"uL"}],"Derived":[{"ID":"total","Expr":"groups * replicates * vol","DisplayUnit":"uL"}]}}`

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		// 1st attempt: simulate transient 429 rate limit -> RetryingModel must retry automatically.
		if n == 1 {
			w.Header().Set("Retry-After", "0")
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 2:
			// Inspect asterml, skill, mcp, calc, viz
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message": map[string]any{
						"role":              "assistant",
						"reasoning_content": "先检查文档与量纲计算，再提出编辑。",
						"tool_calls": []any{
							map[string]any{"id": "t1", "type": "function", "function": map[string]any{"name": "read", "arguments": `{"uri":"asterml://current/raw"}`}},
							map[string]any{"id": "t2", "type": "function", "function": map[string]any{"name": "read", "arguments": `{"uri":"skill://experimental-design"}`}},
							map[string]any{"id": "t3", "type": "function", "function": map[string]any{"name": "read", "arguments": `{"uri":"mcp://servers"}`}},
							map[string]any{"id": "t4", "type": "function", "function": map[string]any{"name": "calc", "arguments": `{"expr":"4 * 3 * 100 uL * 1.2","display_unit":"mL"}`}},
							map[string]any{"id": "t5", "type": "function", "function": map[string]any{"name": "viz", "arguments": vizArgs}},
						},
					},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]any{"prompt_tokens": 1000, "completion_tokens": 60, "total_tokens": 1060, "prompt_tokens_details": map[string]any{"cached_tokens": 800}},
			})
		case 3:
			// Propose gated edit
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []any{
							map[string]any{"id": "t6", "type": "function", "function": map[string]any{"name": "edit", "arguments": editArgs}},
						},
					},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]any{"prompt_tokens": 1200, "completion_tokens": 40, "total_tokens": 1240, "prompt_tokens_details": map[string]any{"cached_tokens": 1000}},
			})
		default:
			// Final response after user approval
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"已通过 Intent WAL 将 replicates 更新为 4。"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1300,"completion_tokens":20,"total_tokens":1320,"prompt_tokens_details":{"cached_tokens":1100}}}`)
		}
	}))
	defer srv.Close()

	rawModel, err := asternous.NewModel(asternous.ModelConfig{
		Dialect:        asternous.DialectOpenAI,
		BaseURL:        srv.URL + "/v1",
		Model:          "mock-gpt",
		PromptCacheKey: "e2e-session-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	retrying := asternous.NewRetryingModel(rawModel, asternous.RetryConfig{
		MaxAttempts:    3,
		InitialBackoff: 5 * time.Millisecond,
		MaxBackoff:     10 * time.Millisecond,
	})

	mcpReg := asternous.NewMCPRegistry()
	_ = mcpReg.Register(asternous.MCPServerCfg{Name: "benchling", Endpoint: "https://example.invalid/mcp"})

	ctx := context.Background()
	sess, err := asternous.OpenSession(ctx, asternous.SessionConfig{
		VaultRoot:     vault,
		SessionID:     "e2e-1",
		DocID:         "if-assay",
		Goal:          "免疫荧光 4 复孔规划",
		Model:         retrying,
		Doc:           doc,
		Gate:          asternous.NewHarnessGate(vault, nil),
		Router:        asternous.NewSourceRouter(asternous.SourceConfig{VaultRoot: vault, SpillDir: filepath.Join(vault, ".asterlab", "cache", "spill")}),
		MCP:           mcpReg,
		AlwaysAskEdit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	res1, err := sess.Send(ctx, "请把复孔数调整为 4 并更新文档", "calc-1")
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if res1.PendingApproval == nil || !strings.Contains(res1.PendingApproval.DiffPreview, "replicates: 4") {
		t.Fatalf("expected PendingApproval with DiffPreview, got %+v", res1.PendingApproval)
	}
	if !strings.Contains(res1.Reasoning, "先检查文档与量纲计算") {
		t.Fatalf("expected Reasoning extracted, got %q", res1.Reasoning)
	}

	res2, err := sess.RespondApproval(ctx, res1.PendingApproval.InterruptID, true)
	if err != nil {
		t.Fatalf("RespondApproval: %v", err)
	}
	if !strings.Contains(res2.Text, "Intent WAL") {
		t.Fatalf("unexpected final response: %q", res2.Text)
	}

	gotDoc, _ := os.ReadFile(docPath)
	if !strings.Contains(string(gotDoc), "replicates: 4") {
		t.Fatalf("expected disk .asterml updated, got:\n%s", string(gotDoc))
	}

	// Verify SessionTree Branch + Rewind works cleanly on live session.
	hist, err := sess.History()
	if err != nil || len(hist) < 2 {
		t.Fatalf("unexpected history: len=%d err=%v", len(hist), err)
	}
	bID, err := sess.Branch(hist[0].ID, "plan-B")
	if err != nil || bID == "" {
		t.Fatalf("Branch failed: %v", err)
	}
	if err := sess.Rewind(hist[len(hist)-1].ID); err != nil {
		t.Fatalf("Rewind failed: %v", err)
	}

	// Verify TraceSummary reports positive CacheHitRate and tool calls.
	sum, err := sess.TraceSummary()
	if err != nil || sum.CacheHitRate <= 0 || sum.ToolCalls < 6 {
		t.Fatalf("unexpected TraceSummary: %+v err=%v", sum, err)
	}
	// Verify WAL lives in .asterlab/tx/wal.jsonl (not cache).
	if _, err := os.Stat(filepath.Join(vault, ".asterlab", "tx", "wal.jsonl")); err != nil {
		t.Fatalf("missing durable WAL: %v", err)
	}
	_ = tx.ErrConflict
}
