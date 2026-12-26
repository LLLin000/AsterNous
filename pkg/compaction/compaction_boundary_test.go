package compaction

import (
	"context"
	"fmt"
	"testing"

	"github.com/cloudwego/eino/schema"
)

func assertNoOrphanedToolPairs(t *testing.T, label string, msgs []*schema.Message) {
	t.Helper()
	var nonSystem []*schema.Message
	for _, m := range msgs {
		if m == nil || m.Role == schema.System {
			continue
		}
		nonSystem = append(nonSystem, m)
	}
	if len(nonSystem) > 0 && nonSystem[0].Role == schema.Tool {
		t.Fatalf("[%s] recent slice starts with orphaned tool message (call_id=%q)", label, nonSystem[0].ToolCallID)
	}
	seenCalls := map[string]bool{}
	seenTools := map[string]bool{}
	for idx, m := range nonSystem {
		switch m.Role {
		case schema.Assistant:
			for _, tc := range m.ToolCalls {
				if tc.ID != "" {
					seenCalls[tc.ID] = true
				}
			}
		case schema.Tool:
			if !seenCalls[m.ToolCallID] {
				t.Fatalf("[%s] message[%d] is orphaned tool output with call_id=%q (no preceding assistant.ToolCalls)", label, idx, m.ToolCallID)
			}
			seenTools[m.ToolCallID] = true
		}
	}
	for id := range seenCalls {
		if !seenTools[id] {
			t.Fatalf("[%s] assistant tool call %q was split from its tool output", label, id)
		}
	}
}

func TestCompactor_NeverSplitsToolGroupsAcrossAllBoundaries(t *testing.T) {
	// Realistic multi-turn conversation including single tool call and a 3-way
	// parallel tool batch (the exact pattern that triggered KeepRecent=4 split HTTP 400).
	history := []*schema.Message{
		schema.UserMessage("Design a 7-day macrophage polarization assay with 50 ug/mL LPS"),
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "call-1", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"vault://exp.asterml"}`}},
		}),
		{Role: schema.Tool, ToolCallID: "call-1", ToolName: "read", Content: "doc contents 1"},
		schema.AssistantMessage("Checked doc, now inspecting pantry, vivarium, and calendar in parallel.", []schema.ToolCall{
			{ID: "call-2a", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"pantry://items"}`}},
			{ID: "call-2b", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"vivarium://cages"}`}},
			{ID: "call-2c", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: `{"uri":"calendar://events"}`}},
		}),
		{Role: schema.Tool, ToolCallID: "call-2a", ToolName: "read", Content: "pantry items ok"},
		{Role: schema.Tool, ToolCallID: "call-2b", ToolName: "read", Content: "vivarium cages ok"},
		{Role: schema.Tool, ToolCallID: "call-2c", ToolName: "read", Content: "calendar events ok"},
		schema.AssistantMessage("All resources checked.", nil),
		schema.UserMessage("Now run a second parallel batch of 4 tool calls"),
		schema.AssistantMessage("", []schema.ToolCall{
			{ID: "call-3a", Type: "function", Function: schema.FunctionCall{Name: "calc", Arguments: `{}`}},
			{ID: "call-3b", Type: "function", Function: schema.FunctionCall{Name: "calc", Arguments: `{}`}},
			{ID: "call-3c", Type: "function", Function: schema.FunctionCall{Name: "calc", Arguments: `{}`}},
			{ID: "call-3d", Type: "function", Function: schema.FunctionCall{Name: "calc", Arguments: `{}`}},
		}),
		{Role: schema.Tool, ToolCallID: "call-3a", ToolName: "calc", Content: "result 3a"},
		{Role: schema.Tool, ToolCallID: "call-3b", ToolName: "calc", Content: "result 3b"},
		{Role: schema.Tool, ToolCallID: "call-3c", ToolName: "calc", Content: "result 3c"},
		{Role: schema.Tool, ToolCallID: "call-3d", ToolName: "calc", Content: "result 3d"},
		schema.AssistantMessage("Calculations finished cleanly.", nil),
	}

	for keep := 1; keep <= len(history); keep++ {
		comp := NewCompactor(Config{
			MaxMessages: 2,
			KeepRecent:  keep,
			Summarizer:  DefaultScientificSummarizer,
		})
		res, err := comp.Compact(context.Background(), history, nil)
		if err != nil {
			t.Fatalf("Compact(keep=%d) error: %v", keep, err)
		}
		assertNoOrphanedToolPairs(t, fmt.Sprintf("keep=%d", keep), res.Messages)
	}
}

func TestCompactor_WalksForwardWhenBackEmptiesOldOrOrphanedLeadingTools(t *testing.T) {
	ctx := context.Background()

	t.Run("assistant at index 0 with 5 tool outputs and trailing user (KeepRecent=4)", func(t *testing.T) {
		msgs := []*schema.Message{
			schema.AssistantMessage("", []schema.ToolCall{
				{ID: "c1", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: "{}"}},
				{ID: "c2", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: "{}"}},
				{ID: "c3", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: "{}"}},
				{ID: "c4", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: "{}"}},
				{ID: "c5", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: "{}"}},
			}),
			{Role: schema.Tool, ToolCallID: "c1", ToolName: "read", Content: "o1"},
			{Role: schema.Tool, ToolCallID: "c2", ToolName: "read", Content: "o2"},
			{Role: schema.Tool, ToolCallID: "c3", ToolName: "read", Content: "o3"},
			{Role: schema.Tool, ToolCallID: "c4", ToolName: "read", Content: "o4"},
			{Role: schema.Tool, ToolCallID: "c5", ToolName: "read", Content: "o5"},
			schema.UserMessage("continue with 10 mM PBS"),
		}
		comp := NewCompactor(Config{MaxMessages: 3, KeepRecent: 4})
		res, err := comp.Compact(ctx, msgs, nil)
		if err != nil {
			t.Fatalf("Compact: %v", err)
		}
		if res.SummarizedCount != 6 {
			t.Fatalf("expected entire leading tool group (6 msgs) summarized, got %d", res.SummarizedCount)
		}
		assertNoOrphanedToolPairs(t, "back==0 with trailing user", res.Messages)
		// Last message must be the trailing user message.
		last := res.Messages[len(res.Messages)-1]
		if last.Role != schema.User || last.Content != "continue with 10 mM PBS" {
			t.Fatalf("expected trailing user preserved, got %+v", last)
		}
	})

	t.Run("entire history is one giant tool group at index 0 (KeepRecent=4)", func(t *testing.T) {
		msgs := []*schema.Message{
			schema.AssistantMessage("", []schema.ToolCall{
				{ID: "c1", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: "{}"}},
				{ID: "c2", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: "{}"}},
				{ID: "c3", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: "{}"}},
				{ID: "c4", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: "{}"}},
				{ID: "c5", Type: "function", Function: schema.FunctionCall{Name: "read", Arguments: "{}"}},
			}),
			{Role: schema.Tool, ToolCallID: "c1", ToolName: "read", Content: "o1"},
			{Role: schema.Tool, ToolCallID: "c2", ToolName: "read", Content: "o2"},
			{Role: schema.Tool, ToolCallID: "c3", ToolName: "read", Content: "o3"},
			{Role: schema.Tool, ToolCallID: "c4", ToolName: "read", Content: "o4"},
			{Role: schema.Tool, ToolCallID: "c5", ToolName: "read", Content: "o5"},
		}
		comp := NewCompactor(Config{MaxMessages: 3, KeepRecent: 4})
		res, err := comp.Compact(ctx, msgs, nil)
		if err != nil {
			t.Fatalf("Compact: %v", err)
		}
		if res.SummarizedCount != len(msgs) {
			t.Fatalf("expected all %d msgs summarized when walking forward past tool group, got %d", len(msgs), res.SummarizedCount)
		}
		assertNoOrphanedToolPairs(t, "entire history tool group", res.Messages)
	})

	t.Run("no owning assistant before tool messages + nil slot", func(t *testing.T) {
		msgs := []*schema.Message{
			schema.UserMessage("turn 1"),
			nil,
			{Role: schema.Tool, ToolCallID: "orphan-1", ToolName: "read", Content: "stale 1"},
			{Role: schema.Tool, ToolCallID: "orphan-2", ToolName: "read", Content: "stale 2"},
			schema.UserMessage("turn 2"),
			schema.AssistantMessage("answer 2", nil),
		}
		for keep := 1; keep < len(msgs); keep++ {
			comp := NewCompactor(Config{MaxMessages: 2, KeepRecent: keep})
			res, err := comp.Compact(ctx, msgs, nil)
			if err != nil {
				t.Fatalf("Compact(keep=%d): %v", keep, err)
			}
			assertNoOrphanedToolPairs(t, fmt.Sprintf("orphan+nil keep=%d", keep), res.Messages)
		}
	})
}
