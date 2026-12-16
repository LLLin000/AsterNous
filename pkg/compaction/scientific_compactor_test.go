package compaction

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
)

func testMessagesBytes(msgs []*schema.Message) int {
	b, _ := json.Marshal(msgs)
	return len(b)
}

func TestDefaultScientificSummarizerCompactsAndShrinksBytes(t *testing.T) {
	c := NewCompactor(Config{
		MaxMessages: 6,
		KeepRecent:  2,
		// Summarizer intentionally nil -> wires DefaultScientificSummarizer
	})

	verboseTrace1Bytes, _ := json.Marshal(map[string]any{
		"action":             "calculate_seeding",
		"status":             "draft",
		"draft_id":           "draft-seed-42",
		"doc_hash":           "sha256:abc123def456",
		"object_refs":        []string{"plate_mcf7", "grp_treated"},
		"stock_cells_per_ml": 1500000,
		"target_well_count":  24,
		"notes":              strings.Repeat("Intermediate hemocytometer microscope grid observation details and cell counting notes. ", 6),
	})
	verboseTrace1 := string(verboseTrace1Bytes)
	verboseTrace2Bytes, _ := json.Marshal(map[string]any{
		"action":          "serial_dilution",
		"status":          "draft",
		"draft_id":        "draft-dil-99",
		"doc_hash":        "sha256:def789012345",
		"object_refs":     []string{"calc_serial_1"},
		"dilution_factor": 5,
		"steps":           8,
		"notes":           strings.Repeat("Additional serial dilution intermediate buffer calculation logs and reagent provenance. ", 6),
	})
	verboseTrace2 := string(verboseTrace2Bytes)

	msgs := []*schema.Message{
		schema.SystemMessage("You are AsterNous."),
		schema.UserMessage("Seed MCF7 cells at 1.5e6 cells/mL into plate_mcf7 (grp_treated, 24 wells) and prepare a 5x serial dilution."),
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "tc1", Function: schema.FunctionCall{Name: "calculate_seeding", Arguments: `{"target_well_count":24,"volume_per_well_ul":200}`}},
		}),
		schema.ToolMessage(verboseTrace1, "tc1"),
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "tc2", Function: schema.FunctionCall{Name: "serial_dilution", Arguments: `{"dilution_factor":5,"steps":8}`}},
		}),
		schema.ToolMessage(verboseTrace2, "tc2"),
		schema.UserMessage("Now fit the standard curve."),
		schema.AssistantMessage("Proceeding with standard curve.", nil),
	}

	invariants := ExtractInvariants(msgs[:len(msgs)-2], nil)
	preBytes := testMessagesBytes(msgs)
	res, err := c.Compact(context.Background(), msgs, invariants)
	if err != nil {
		t.Fatalf("Compact failed: %v", err)
	}
	postBytes := testMessagesBytes(res.Messages)
	if res.SummarizedCount == 0 {
		t.Fatalf("expected SummarizedCount > 0")
	}
	if postBytes >= preBytes {
		t.Fatalf("expected strict byte reduction: pre=%d post=%d", preBytes, postBytes)
	}
	if !res.Report.Passed {
		t.Fatalf("expected invariant fidelity report Passed=true, got %+v", res.Report)
	}

	var digestText string
	for _, m := range res.Messages {
		if m != nil && strings.Contains(m.Content, "[Compacted Scientific State Digest]") {
			digestText = m.Content
			break
		}
	}
	if digestText == "" {
		t.Fatalf("expected [Compacted Scientific State Digest] message in compacted output")
	}
	for _, needle := range []string{"draft-seed-42", "draft-dil-99", "sha256:def78", "plate_mcf7", "calc_serial_1"} {
		if !strings.Contains(digestText, needle) {
			t.Fatalf("digest missing %q:\n%s", needle, digestText)
		}
	}
}

func TestDefaultScientificSummarizerStrictlyShrinksEvenTinyTurns(t *testing.T) {
	c := NewCompactor(Config{
		MaxMessages: 4,
		KeepRecent:  1,
	})
	msgs := []*schema.Message{
		schema.UserMessage("alpha 123"),
		schema.AssistantMessage("ok", nil),
		schema.UserMessage("beta 456"),
		schema.AssistantMessage("done", nil),
		schema.UserMessage("latest"),
	}
	preBytes := testMessagesBytes(msgs)
	res, err := c.Compact(context.Background(), msgs, nil)
	if err != nil {
		t.Fatalf("Compact tiny turns failed: %v", err)
	}
	postBytes := testMessagesBytes(res.Messages)
	if res.SummarizedCount == 0 {
		t.Fatalf("expected SummarizedCount > 0")
	}
	if postBytes >= preBytes {
		t.Fatalf("expected strict shrinkage even on tiny turns: pre=%d post=%d (msgs=%d)", preBytes, postBytes, len(res.Messages))
	}
}
