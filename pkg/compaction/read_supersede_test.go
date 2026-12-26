package compaction

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

type fakeHandoffModel struct {
	fn func(ctx context.Context, input []*schema.Message) (*schema.Message, error)
}

func (f *fakeHandoffModel) Generate(ctx context.Context, input []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	return f.fn(ctx, input)
}

func TestCompactionCascadeLLMHandoffAndFallbacks(t *testing.T) {
	msgs := []*schema.Message{
		schema.UserMessage("Check DOI 10.1038/s41586-024-07123-4 and PMID: 38491234 for Cat# A12345 at 25 uM on plate_main_1."),
		schema.AssistantMessage("Reviewed blk_prep_01 and planned n = 6 replicates.", nil),
		schema.UserMessage("Also avoid 1:50 dilution; keep 4.5 mL total volume."),
		schema.AssistantMessage("Noted rejected option and exact volume.", nil),
		schema.UserMessage("Next step please."),
		schema.AssistantMessage("Ready.", nil),
	}
	pinned := []Invariant{
		{Kind: "rejected_option", Value: "1:50 dilution", Source: "workspace"},
	}

	t.Run("tier1_llm_handoff_success_preserves_identifiers", func(t *testing.T) {
		var seenPrompt string
		c := NewCompactor(Config{
			MaxMessages: 4,
			KeepRecent:  2,
			HandoffModel: &fakeHandoffModel{
				fn: func(_ context.Context, input []*schema.Message) (*schema.Message, error) {
					seenPrompt = input[0].Content
					return schema.AssistantMessage(strings.Join([]string{
						"## Active work",
						"Continue plate_main_1 and blk_prep_01 prep.",
						"## Constraints",
						"Keep n = 6 replicates, 25 uM concentration, 4.5 mL volume.",
						"## Decisions",
						"- ✗ 勿重试: 1:50 dilution",
						"## Context",
						"DOI 10.1038/s41586-024-07123-4, PMID: 38491234, Cat# A12345.",
					}, "\n"), nil), nil
				},
			},
		})
		res, err := c.Compact(context.Background(), msgs, pinned)
		if err != nil {
			t.Fatalf("Compact failed: %v", err)
		}
		if res.TierUsed != "handoff_llm" || res.FallbackReason != "" {
			t.Fatalf("expected tier=handoff_llm reason='', got tier=%q reason=%q", res.TierUsed, res.FallbackReason)
		}
		if !strings.Contains(seenPrompt, "## Active work") || !strings.Contains(seenPrompt, "✗ 勿重试") {
			t.Fatalf("BuildScientificHandoffPrompt not wired into LLM system prompt: %q", seenPrompt)
		}
		if !res.Report.Passed {
			t.Fatalf("fidelity failed: %+v", res.Report)
		}
	})

	t.Run("tier1_drops_identifier_falls_back_to_deterministic", func(t *testing.T) {
		c := NewCompactor(Config{
			MaxMessages: 4,
			KeepRecent:  2,
			HandoffModel: &fakeHandoffModel{
				fn: func(_ context.Context, _ []*schema.Message) (*schema.Message, error) {
					// Deliberately omits DOI, PMID, Cat#, 25 uM, plate_main_1!
					return schema.AssistantMessage("## Active work\nKeep working on the experiment.\n## Constraints\nNone\n## Decisions\nDone\n## Context\nSummary only.", nil), nil
				},
			},
		})
		res, err := c.Compact(context.Background(), msgs, pinned)
		if err != nil {
			t.Fatalf("Compact failed: %v", err)
		}
		if res.TierUsed != "deterministic_fallback" || !strings.Contains(res.FallbackReason, "identifier_fidelity_failed") {
			t.Fatalf("expected deterministic_fallback on missing identifier, got tier=%q reason=%q", res.TierUsed, res.FallbackReason)
		}
		if !res.Report.Passed {
			t.Fatalf("fallback report failed: %+v", res.Report)
		}
	})

	t.Run("tier1_error_falls_back_to_deterministic", func(t *testing.T) {
		c := NewCompactor(Config{
			MaxMessages: 4,
			KeepRecent:  2,
			HandoffModel: &fakeHandoffModel{
				fn: func(_ context.Context, _ []*schema.Message) (*schema.Message, error) {
					return nil, errors.New("upstream 503")
				},
			},
		})
		res, err := c.Compact(context.Background(), msgs, pinned)
		if err != nil {
			t.Fatalf("Compact should fall back instead of erroring: %v", err)
		}
		if res.TierUsed != "deterministic_fallback" || !strings.Contains(res.FallbackReason, "handoff_error") {
			t.Fatalf("expected deterministic_fallback on error, got tier=%q reason=%q", res.TierUsed, res.FallbackReason)
		}
	})

	t.Run("tier1_timeout_falls_back_to_deterministic", func(t *testing.T) {
		c := NewCompactor(Config{
			MaxMessages:    4,
			KeepRecent:     2,
			HandoffTimeout: 15 * time.Millisecond,
			HandoffModel: &fakeHandoffModel{
				fn: func(ctx context.Context, _ []*schema.Message) (*schema.Message, error) {
					<-ctx.Done()
					return nil, ctx.Err()
				},
			},
		})
		res, err := c.Compact(context.Background(), msgs, pinned)
		if err != nil {
			t.Fatalf("Compact should fall back on timeout: %v", err)
		}
		if res.TierUsed != "deterministic_fallback" || res.FallbackReason != "handoff_timeout" {
			t.Fatalf("expected handoff_timeout fallback, got tier=%q reason=%q", res.TierUsed, res.FallbackReason)
		}
	})
}

func TestSupersedeDuplicateReads(t *testing.T) {
	bodyA := `{"uri":"asterml://current","doc_hash":"h1","content":"` + strings.Repeat("row data line\n", 30) + `"}`
	bodyAEdited := `{"uri":"asterml://current","doc_hash":"h2","content":"` + strings.Repeat("edited row data\n", 30) + `"}`
	helpBody := `{"uri":"help://cards/vivarium","template":"` + strings.Repeat("help text ", 40) + `"}`

	msgs := []*schema.Message{
		schema.UserMessage("inspect doc twice"),
		// msg 1: assistant calls read(asterml://current) and read(help://cards/vivarium)
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "c1", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"asterml://current"}`}},
			{ID: "c2", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"help://cards/vivarium"}`}},
		}),
		// msg 2: first read of asterml://current (same doc state as msg 5 -> MUST be superseded)
		{Role: schema.Tool, ToolCallID: "c1", ToolName: "read", Content: bodyA},
		// msg 3: first read of help:// (EXEMPT -> MUST NOT be superseded)
		{Role: schema.Tool, ToolCallID: "c2", ToolName: "read", Content: helpBody},
		// msg 4: assistant reads both again under same doc state
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "c3", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"asterml://current"}`}},
			{ID: "c4", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"help://cards/vivarium"}`}},
		}),
		// msg 5: second read of asterml://current (latest in epoch 0 -> kept verbatim)
		{Role: schema.Tool, ToolCallID: "c3", ToolName: "read", Content: bodyA},
		// msg 6: second read of help:// (kept verbatim)
		{Role: schema.Tool, ToolCallID: "c4", ToolName: "read", Content: helpBody},
		// msg 7: edit mutates doc -> advances docEpoch!
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "c5", Function: schema.FunctionCall{Name: "edit", Arguments: `{"uri":"asterml://current"}`}},
		}),
		// msg 8: edit tool result
		{Role: schema.Tool, ToolCallID: "c5", ToolName: "edit", Content: `{"ok":true,"tx_committed":true,"doc_hash":"h2"}`},
		// msg 9: read after edit
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "c6", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"asterml://current"}`}},
		}),
		// msg 10: read result in epoch 1 (must NOT supersede msg 5 from epoch 0!)
		{Role: schema.Tool, ToolCallID: "c6", ToolName: "read", Content: bodyAEdited},
	}

	res := SupersedeDuplicateReads(msgs)
	if res.SupersededCount != 1 {
		t.Fatalf("SupersededCount=%d want 1 (uris=%v)", res.SupersededCount, res.SupersededURIs)
	}
	wantPtr := "[superseded by later read(asterml://current) at msg #5]"
	if res.Messages[2].Content != wantPtr {
		t.Fatalf("msg[2]=%q want %q", res.Messages[2].Content, wantPtr)
	}
	// Original input slice must not be mutated.
	if msgs[2].Content != bodyA {
		t.Fatal("SupersedeDuplicateReads mutated caller's message in place")
	}
	// help:// must stay verbatim at both msg 3 and msg 6.
	if res.Messages[3].Content != helpBody || res.Messages[6].Content != helpBody {
		t.Fatal("help:// tool results must be exempt from superseding")
	}
	// msg 5 (pre-edit latest) and msg 10 (post-edit) must both stay intact.
	if res.Messages[5].Content != bodyA || res.Messages[10].Content != bodyAEdited {
		t.Fatal("reads separated by edit mutation must not supersede each other")
	}
}

func TestReduceToolResultHeadTailLineCapAndHelpExempt(t *testing.T) {
	t.Run("help_uri_exempt_even_when_oversized", func(t *testing.T) {
		helpPayload := `{"uri":"help://cards/plate","template":"` + strings.Repeat("H", 4000) + `"}`
		called := false
		meta, err := ReduceToolResultWithMeta("read", helpPayload, 500, func(string) (string, error) {
			called = true
			return "vault://never", nil
		})
		if err != nil || meta.Spilled || called || meta.Reduced != helpPayload {
			t.Fatalf("help:// payload must be exempt: spilled=%v called=%v err=%v", meta.Spilled, called, err)
		}
	})

	t.Run("multiline_head_tail_elision_and_512b_line_cap", func(t *testing.T) {
		var lines []string
		lines = append(lines, "HEADER_START: well,group,od450")
		lines = append(lines, "HUGE_LINE: "+strings.Repeat("Z", 1200))
		for i := 3; i <= 98; i++ {
			lines = append(lines, fmt.Sprintf("ROW_%03d,treated,0.%03d", i, i))
		}
		lines = append(lines, "TAIL_SUMMARY: total_wells=96,R2=0.9987")
		lines = append(lines, "FOOTER_END: status=complete")
		content := strings.Join(lines, "\n")

		meta, err := ReduceToolResultWithMeta("read", content, 1600, func(raw string) (string, error) {
			if raw != content {
				t.Errorf("spillFn did not receive full verbatim content")
			}
			return "vault://.asterlab/sessions/s1.tool_archive/read-abc.txt", nil
		})
		if err != nil {
			t.Fatalf("ReduceToolResultWithMeta failed: %v", err)
		}
		if !meta.Spilled || len(meta.Reduced) > 1600 {
			t.Fatalf("spilled=%v len=%d want spilled=true len<=1600", meta.Spilled, len(meta.Reduced))
		}
		if !strings.Contains(meta.Reduced, "HEADER_START:") {
			t.Fatalf("missing head lines in reduced output:\n%s", meta.Reduced)
		}
		if !strings.Contains(meta.Reduced, "FOOTER_END: status=complete") {
			t.Fatalf("missing tail lines in reduced output:\n%s", meta.Reduced)
		}
		if meta.ElidedLines <= 0 || meta.ElidedBytes <= 0 || !strings.Contains(meta.RecoveryHint, "#lines=") {
			t.Fatalf("missing recovery metadata: %+v", meta)
		}
		if meta.CappedLines < 1 {
			t.Fatalf("expected huge 1200B line to be capped, meta=%+v", meta)
		}
		for idx, ln := range strings.Split(meta.Reduced, "\n") {
			if len(ln) > MaxToolLineBytes {
				t.Fatalf("reduced output line %d exceeded %dB cap (len=%d): %q", idx, MaxToolLineBytes, len(ln), ln[:80])
			}
		}
	})

	t.Run("single_minified_line_head_tail_and_cap", func(t *testing.T) {
		minified := `{"start_marker":true,"blob":"` + strings.Repeat("a", 5000) + `","end_marker":"DONE"}`
		meta, err := ReduceToolResultWithMeta("eval", minified, 900, func(string) (string, error) {
			return "vault://spill.json", nil
		})
		if err != nil {
			t.Fatalf("ReduceToolResultWithMeta single line failed: %v", err)
		}
		if !meta.Spilled || len(meta.Reduced) > 900 {
			t.Fatalf("spilled=%v len=%d", meta.Spilled, len(meta.Reduced))
		}
		if !strings.Contains(meta.Reduced, `"start_marker":true`) || !strings.Contains(meta.Reduced, `"end_marker":"DONE"`) {
			t.Fatalf("expected both head and tail markers preserved:\n%s", meta.Reduced)
		}
		for idx, ln := range strings.Split(meta.Reduced, "\n") {
			if len(ln) > MaxToolLineBytes {
				t.Fatalf("single-line spill produced line %d > %dB (len=%d)", idx, MaxToolLineBytes, len(ln))
			}
		}
	})
}

func TestCompactionGate690KCeiling(t *testing.T) {
	gate := NewCompactionGate()
	// 1M window at 0.80 would naively allow 800K, but 690K ceiling MUST trigger at 695K!
	if ok, reason := gate.ShouldCompact(695_000, 1_000_000, 0.80); !ok || reason != "threshold_exceeded" {
		t.Fatalf("expected 690K ceiling trigger at 695K, got (%v, %s)", ok, reason)
	}
	if ok, reason := gate.ShouldCompact(680_000, 1_000_000, 0.80); ok || reason != "below_threshold" {
		t.Fatalf("expected below_threshold at 680K, got (%v, %s)", ok, reason)
	}
}
