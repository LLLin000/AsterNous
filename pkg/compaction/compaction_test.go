package compaction

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
)

func TestCompactAnchorsScientificInvariants(t *testing.T) {
	messages := make([]*schema.Message, 20)
	for i := range messages {
		messages[i] = schema.UserMessage(fmt.Sprintf("Turn %d: planning the IF design.", i+1))
	}
	messages[2].Content += " Use 17 samples and 4 groups."
	messages[5].Content += " Prepare 10 mg/mL stock and 50 ug/mL working solution."
	messages[9].Content += " Use 4.5 mL and incubate overnight."
	messages[13].Content += " Image at 20:00."
	pinned := []Invariant{
		{Kind: "user_constraint", Value: "Keep the primary antibody dilution fixed", Source: "user"},
		{Kind: "rejected_option", Value: "1:50 primary Ab", Source: "user"},
	}
	compactor := NewCompactor(Config{
		MaxMessages: 12,
		KeepRecent:  4,
		Summarizer: func(context.Context, []*schema.Message) (string, error) {
			return "discussed experiment", nil
		},
	})

	result, err := compactor.Compact(context.Background(), messages, pinned)
	if err != nil {
		t.Fatal(err)
	}
	if result.SummarizedCount != 16 {
		t.Fatalf("SummarizedCount = %d, want 16", result.SummarizedCount)
	}
	if !result.Report.Passed || result.Report.Missing != nil {
		t.Fatalf("Compact report = %+v; want Passed=true and Missing=nil", result.Report)
	}
	for _, value := range []string{"17 samples", "10 mg/mL", "50 ug/mL", "4.5 mL", "20:00", "Keep the primary antibody dilution fixed", "1:50 primary Ab"} {
		if !strings.Contains(anchorText(result.Messages), value) {
			t.Errorf("invariant %q not present in anchor", value)
		}
	}
	if report := VerifyFidelity(result.Anchored, result.Messages); !report.Passed || report.Missing != nil {
		t.Fatalf("VerifyFidelity = %+v; want Passed=true and Missing=nil", report)
	}
}

func TestReduceToolResult(t *testing.T) {
	t.Run("under threshold", func(t *testing.T) {
		got, spilled, err := ReduceToolResult("search", "small", 10, nil)
		if err != nil || spilled || got != "small" {
			t.Fatalf("got (%q, %v, %v), want (small, false, nil)", got, spilled, err)
		}
	})
	t.Run("over threshold spills with bounded excerpt", func(t *testing.T) {
		content := strings.Repeat("x", 100)
		called := false
		got, spilled, err := ReduceToolResult("search", content, 90, func(value string) (string, error) {
			called = value == content
			return "source://ref-123", nil
		})
		if err != nil || !spilled || !called {
			t.Fatalf("got spilled=%v called=%v err=%v, want spill", spilled, called, err)
		}
		if len(got) > 90 || !strings.Contains(got, "source://ref-123") {
			t.Fatalf("reduced result length=%d content=%q, want bounded notice", len(got), got)
		}
	})
	t.Run("spill error", func(t *testing.T) {
		wantErr := errors.New("disk full")
		_, spilled, err := ReduceToolResult("search", strings.Repeat("x", 20), 5, func(string) (string, error) {
			return "", wantErr
		})
		if spilled || !errors.Is(err, wantErr) {
			t.Fatalf("got spilled=%v err=%v, want spill error", spilled, err)
		}
	})
}

func anchorText(messages []*schema.Message) string {
	for _, message := range messages {
		if strings.Contains(message.Content, "[Scientific Invariants Anchor]") {
			return message.Content
		}
	}
	return ""
}
