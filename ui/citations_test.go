package ui

import (
	"testing"

	"github.com/LLLin000/AsterNous/pkg/control"
)

func TestToolResultAddsDeduplicatedCitation(t *testing.T) {
	store := NewChatStore()
	turn := store.BeginUserTurn("question", "assistant-1")
	ev := control.HarnessEvent{
		Kind: control.EventToolResult, TurnID: "assistant-1", ToolName: "read",
		SourceID: "source-1", SourceLabel: "Paper", SourceURI: "doi://10.1/example",
	}
	store.ApplyEvent(ev)
	store.ApplyEvent(ev)
	citations := turn.Citations.Peek()
	if len(citations) != 1 || citations[0].ID != "source-1" ||
		citations[0].Label != "Paper" || citations[0].URI != "doi://10.1/example" {
		t.Fatalf("unexpected citations: %+v", citations)
	}
	store.ApplyEvent(control.HarnessEvent{
		Kind: control.EventToolResult, TurnID: "assistant-1", ToolName: "read",
		SourceID: "source-2", SourceURI: "doi://10.2/example",
	})
	citations = turn.Citations.Peek()
	if len(citations) != 2 || citations[1].Label != "doi://10.2/example" {
		t.Fatalf("missing URI label fallback: %+v", citations)
	}
	store.ApplyEvent(control.HarnessEvent{
		Kind: control.EventToolResult, TurnID: "assistant-1", ToolName: "read",
		SourceID: "failed", SourceURI: "doi://10.3/example", IsError: true,
	})
	if len(turn.Citations.Peek()) != 2 {
		t.Fatalf("error result added citation: %+v", turn.Citations.Peek())
	}
}
