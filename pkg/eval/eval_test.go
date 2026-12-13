package eval

import (
	"context"
	"strings"
	"testing"
)

func TestDefaultScenariosCompareScriptedArms(t *testing.T) {
	scenarios := DefaultScenarios()
	if len(scenarios) != 3 {
		t.Fatalf("DefaultScenarios() returned %d scenarios, want 3", len(scenarios))
	}

	runners := map[Arm]ArmRunner{
		ArmPlainChat: func(_ context.Context, s Scenario) (ArmResponse, error) {
			return ArmResponse{Text: s.RequiredFacts[0], LatencyMs: 30, Tokens: 12}, nil
		},
		ArmContextualChat: func(_ context.Context, s Scenario) (ArmResponse, error) {
			text := strings.Join(s.RequiredFacts[:len(s.RequiredFacts)/2], "; ")
			if len(s.ExpectedMath) > 0 {
				text += "; " + s.ExpectedMath[0]
			}
			return ArmResponse{Text: text, LatencyMs: 40, Tokens: 18}, nil
		},
		ArmScientificHarness: func(_ context.Context, s Scenario) (ArmResponse, error) {
			text := strings.Join(s.RequiredFacts, "; ") + "; " +
				strings.Join(s.ExpectedMath, "; ") + "; " + strings.Join(s.Constraints, "; ") +
				"\n```asterml\nscenario: " + s.ID + "\nstatus: validated\n```"
			return ArmResponse{Text: text, LatencyMs: 50, Tokens: 30}, nil
		},
	}

	report, err := RunSuite(context.Background(), runners, scenarios)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Scores) != len(scenarios)*len(OrderedArms()) {
		t.Fatalf("got %d scores, want %d", len(report.Scores), len(scenarios)*len(OrderedArms()))
	}
	a := report.ByArm[ArmPlainChat].AvgOverallScore
	b := report.ByArm[ArmContextualChat].AvgOverallScore
	c := report.ByArm[ArmScientificHarness].AvgOverallScore
	if !(c > b && b > a) {
		t.Fatalf("want Arm C > Arm B > Arm A overall score; got C=%.3f B=%.3f A=%.3f", c, b, a)
	}
	if c != 1 {
		t.Errorf("Arm C average score = %.3f, want 1", c)
	}

	markdown := RenderMarkdown(report)
	for _, want := range []string{
		"# R7.1 A/B/C Scientific Harness Benchmark",
		"| Arm | Scenarios | Overall |",
		"| plain_chat | 3 |",
		"| contextual_chat | 3 |",
		"| scientific_harness | 3 |",
		"## Per-scenario scores",
		"| if-17-samples | plain_chat |",
	} {
		if !strings.Contains(markdown, want) {
			t.Errorf("RenderMarkdown missing %q:\n%s", want, markdown)
		}
	}
}

func TestEvaluateResponseRubricAndAsterMLFences(t *testing.T) {
	s := Scenario{
		ID:                 "rubric",
		RequiredFacts:      []string{"alpha", "beta"},
		ExpectedMath:       []string{"2 + 2 = 4"},
		Constraints:        []string{"sterile"},
		RejectedOptions:    []string{"1:50 dilution"},
		ExpectValidAsterML: true,
	}
	score := EvaluateResponse(s, ArmResponse{Text: "alpha; 2 + 2 = 4; sterile; use 1:100 dilution\n```asterml\nstep: mix\n```"})
	if score.OmissionRate != 0.5 || score.MathAccuracy != 1 || !score.ConstraintRespected || !score.RejectedOptionRespected || !score.ValidAsterML {
		t.Fatalf("unexpected rubric score: %+v", score)
	}
	if HasBalancedAsterML("```asterml\n```\n") {
		t.Error("empty AsterML block should be invalid")
	}
	if HasBalancedAsterML("```asterml\nstep: mix\n") {
		t.Error("unclosed AsterML fence should be invalid")
	}
}
