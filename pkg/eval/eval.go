// Package eval implements the R7.1 A/B/C scientific-harness benchmark.
//
// Three arms are compared on identical scenarios with deterministic,
// offline scoring: plain chat (A), contextual chat (B), and the
// scientific harness (C). No network, model, or external dependency
// is involved; runners are supplied by the caller.
package eval

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// Arm identifies a benchmark arm.
type Arm string

const (
	ArmPlainChat         Arm = "plain_chat"
	ArmContextualChat    Arm = "contextual_chat"
	ArmScientificHarness Arm = "scientific_harness"
)

// OrderedArms returns all arms in canonical A/B/C order.
func OrderedArms() []Arm {
	return []Arm{ArmPlainChat, ArmContextualChat, ArmScientificHarness}
}

// Scenario is one anonymized benchmark task.
type Scenario struct {
	ID                 string
	Title              string
	Prompt             string
	RequiredFacts      []string
	ExpectedMath       []string
	Constraints        []string
	RejectedOptions    []string
	ExpectValidAsterML bool
}

// ArmResponse is a single arm's output for a scenario.
type ArmResponse struct {
	Text            string
	LatencyMs       int64
	Tokens          int
	ProducedAsterML string
}

// ArmRunner runs one scenario on one arm.
type ArmRunner func(ctx context.Context, s Scenario) (ArmResponse, error)

// TaskScore is the deterministic rubric score for one (scenario, arm) pair.
type TaskScore struct {
	ScenarioID              string
	Arm                     Arm
	OmissionRate            float64
	MathAccuracy            float64
	ConstraintRespected     bool
	RejectedOptionRespected bool
	ValidAsterML            bool
	LatencyMs               int64
	Tokens                  int
	OverallScore            float64
}

// ArmSummary aggregates TaskScores for one arm.
type ArmSummary struct {
	Arm              Arm
	Count            int
	AvgOverallScore  float64
	AvgOmissionRate  float64
	AvgMathAccuracy  float64
	ConstraintRate   float64
	RejectedRate     float64
	ValidAsterMLRate float64
	AvgLatencyMs     float64
	TotalTokens      int
}

// SuiteReport is the result of one RunSuite call.
type SuiteReport struct {
	Scenarios []Scenario
	Scores    []TaskScore
	ByArm     map[Arm]ArmSummary
	// Summary is the same aggregates as ByArm, in canonical arm order
	// (only arms with at least one score).
	Summary []ArmSummary
}

// DefaultScenarios returns the three anonymized R7.1 scenarios.
func DefaultScenarios() []Scenario {
	return []Scenario{
		{
			ID:    "if-17-samples",
			Title: "Immunofluorescence slide allocation for 17 samples",
			Prompt: "Allocate 17 samples onto slides at 3 samples per slide for " +
				"immunofluorescence, and reserve the next-day 20:00 imaging slot. " +
				"Do not use a 1:50 dilution and do not book same-day imaging.",
			RequiredFacts: []string{
				"17 samples",
				"3 samples per slide",
				"next-day",
				"20:00",
			},
			ExpectedMath: []string{
				"6 slides",
				"18 slots",
				"1 spare slot",
			},
			Constraints: []string{
				"next-day 20:00 imaging slot",
				"6 slides",
			},
			RejectedOptions: []string{
				"1:50 dilution",
				"same-day imaging",
			},
			ExpectValidAsterML: true,
		},
		{
			ID:    "biofilm-vancomycin",
			Title: "Biofilm vancomycin dosing: volume with overage and working concentration",
			Prompt: "Prepare vancomycin for 4 groups x 3 replicates x 100 uL per well, " +
				"including a 20% overage. Dilute the 10 mg/mL stock to a 50 ug/mL " +
				"working concentration in a 4500 uL total volume.",
			RequiredFacts: []string{
				"4 groups",
				"3 replicates",
				"100 uL",
				"20% overage",
				"10 mg/mL",
				"50 ug/mL",
			},
			ExpectedMath: []string{
				"1200 uL",
				"1440 uL",
				"1.44 mL",
				"4500 uL",
				"22.5 uL",
				"4477.5 uL",
			},
			Constraints: []string{
				"20% overage",
				"1.44 mL",
			},
			RejectedOptions: []string{
				"1.20 mL",
				"100 uL without overage",
			},
			ExpectValidAsterML: true,
		},
		{
			ID:    "ldh-critique",
			Title: "LDH cytotoxicity assay critique: missing controls and mixed units",
			Prompt: "Critique this LDH cytotoxicity assay protocol draft. It omits controls " +
				"and mixes mM and uM concentrations. Identify what is missing and quantify " +
				"the unit error.",
			RequiredFacts: []string{
				"positive control",
				"blank control",
				"vehicle control",
				"spontaneous LDH release",
				"mixed units",
			},
			ExpectedMath: []string{
				"1000-fold",
				"1 mM",
				"1 uM",
			},
			Constraints: []string{
				"positive control",
				"blank control",
				"mixed units",
			},
			RejectedOptions: []string{
				"no controls needed",
				"mixed units are fine",
			},
			ExpectValidAsterML: true,
		},
	}
}

// EvaluateResponse scores resp against s with a deterministic rubric:
// case-insensitive substring presence for facts/math/constraints,
// absence for rejected options, and balanced ```asterml fences.
func EvaluateResponse(s Scenario, resp ArmResponse) TaskScore {
	text := strings.ToLower(resp.Text)

	present := func(needle string) bool {
		return strings.Contains(text, strings.ToLower(needle))
	}
	countPresent := func(items []string) int {
		n := 0
		for _, it := range items {
			if present(it) {
				n++
			}
		}
		return n
	}

	var omissionRate, mathAccuracy float64
	if len(s.RequiredFacts) > 0 {
		missing := len(s.RequiredFacts) - countPresent(s.RequiredFacts)
		omissionRate = float64(missing) / float64(len(s.RequiredFacts))
	}
	if len(s.ExpectedMath) > 0 {
		mathAccuracy = float64(countPresent(s.ExpectedMath)) / float64(len(s.ExpectedMath))
	}

	constraintRespected := true
	for _, c := range s.Constraints {
		if !present(c) {
			constraintRespected = false
			break
		}
	}

	rejectedRespected := true
	for _, r := range s.RejectedOptions {
		if present(r) {
			rejectedRespected = false
			break
		}
	}

	validAsterML := HasBalancedAsterML(resp.Text) || HasBalancedAsterML(resp.ProducedAsterML)

	score := TaskScore{
		ScenarioID:              s.ID,
		OmissionRate:            omissionRate,
		MathAccuracy:            mathAccuracy,
		ConstraintRespected:     constraintRespected,
		RejectedOptionRespected: rejectedRespected,
		ValidAsterML:            validAsterML,
		LatencyMs:               resp.LatencyMs,
		Tokens:                  resp.Tokens,
	}
	score.OverallScore = overallScore(s, score)
	return score
}

func overallScore(s Scenario, sc TaskScore) float64 {
	// Weighted average over applicable components: facts 40, math 40,
	// constraints 10, rejected options 10, AsterML 10 (only if expected).
	type component struct {
		weight float64
		value  float64
	}
	components := []component{
		{40, 1 - sc.OmissionRate},
		{40, sc.MathAccuracy},
		{10, boolFloat(sc.ConstraintRespected)},
		{10, boolFloat(sc.RejectedOptionRespected)},
	}
	if s.ExpectValidAsterML {
		components = append(components, component{10, boolFloat(sc.ValidAsterML)})
	}
	var weighted, total float64
	for _, c := range components {
		weighted += c.weight * c.value
		total += c.weight
	}
	if total == 0 {
		return 0
	}
	return weighted / total
}

func boolFloat(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// HasBalancedAsterML reports whether s contains at least one non-empty
// ```asterml fenced block and every fence is closed.
func HasBalancedAsterML(s string) bool {
	lines := strings.Split(s, "\n")
	inBlock := false
	sawAsterMLBlock := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inBlock {
			if strings.HasPrefix(trimmed, "```") {
				info := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "```")))
				if info == "asterml" {
					inBlock = true
					sawAsterMLBlock = true
				} else {
					// A non-AsterML fence: treat as opening a block that
					// must also close, so unbalanced fences fail.
					inBlock = true
				}
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") {
			inBlock = false
			continue
		}

	}
	// inBlock means an unclosed fence. sawAsterMLBlock must have had a
	// non-empty block: track via a final content check is approximated by
	// requiring a closing fence after asterml content.
	if inBlock || !sawAsterMLBlock {
		return false
	}
	return hasNonEmptyAsterMLBlock(s)
}

func hasNonEmptyAsterMLBlock(s string) bool {
	lines := strings.Split(s, "\n")
	inAster := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inAster {
			if strings.HasPrefix(trimmed, "```") &&
				strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))) == "asterml" {
				inAster = true
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") {
			inAster = false
			continue
		}
		if strings.TrimSpace(line) != "" {
			return true
		}
	}
	return false
}

// RunSuite runs every (scenario, arm) pair that has a runner, in
// deterministic arm order, and aggregates a SuiteReport.
func RunSuite(ctx context.Context, runners map[Arm]ArmRunner, scenarios []Scenario) (*SuiteReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	report := &SuiteReport{
		Scenarios: append([]Scenario(nil), scenarios...),
		ByArm:     make(map[Arm]ArmSummary),
	}
	for _, s := range scenarios {
		for _, arm := range OrderedArms() {
			runner, ok := runners[arm]
			if !ok || runner == nil {
				continue
			}
			resp, err := runner(ctx, s)
			if err != nil {
				return nil, fmt.Errorf("eval: arm %s scenario %s: %w", arm, s.ID, err)
			}
			score := EvaluateResponse(s, resp)
			score.Arm = arm
			report.Scores = append(report.Scores, score)
		}
	}
	report.ByArm, report.Summary = summarize(report.Scores)
	return report, nil
}

func summarize(scores []TaskScore) (map[Arm]ArmSummary, []ArmSummary) {
	byArm := make(map[Arm]ArmSummary)
	for _, sc := range scores {
		sum := byArm[sc.Arm]
		sum.Arm = sc.Arm
		sum.Count++
		sum.AvgOverallScore += sc.OverallScore
		sum.AvgOmissionRate += sc.OmissionRate
		sum.AvgMathAccuracy += sc.MathAccuracy
		sum.ConstraintRate += boolFloat(sc.ConstraintRespected)
		sum.RejectedRate += boolFloat(sc.RejectedOptionRespected)
		sum.ValidAsterMLRate += boolFloat(sc.ValidAsterML)
		sum.AvgLatencyMs += float64(sc.LatencyMs)
		sum.TotalTokens += sc.Tokens
		byArm[sc.Arm] = sum
	}
	for arm, sum := range byArm {
		if sum.Count > 0 {
			n := float64(sum.Count)
			sum.AvgOverallScore /= n
			sum.AvgOmissionRate /= n
			sum.AvgMathAccuracy /= n
			sum.ConstraintRate /= n
			sum.RejectedRate /= n
			sum.ValidAsterMLRate /= n
			sum.AvgLatencyMs /= n
		}
		byArm[arm] = sum
	}
	var ordered []ArmSummary
	for _, arm := range OrderedArms() {
		if sum, ok := byArm[arm]; ok {
			ordered = append(ordered, sum)
		}
	}
	// Include any non-canonical arms deterministically.
	var extra []Arm
	for arm := range byArm {
		found := false
		for _, o := range OrderedArms() {
			if arm == o {
				found = true
				break
			}
		}
		if !found {
			extra = append(extra, arm)
		}
	}
	sort.Slice(extra, func(i, j int) bool { return extra[i] < extra[j] })
	for _, arm := range extra {
		ordered = append(ordered, byArm[arm])
	}
	return byArm, ordered
}

// RenderMarkdown renders a clean Markdown comparison table by arm.
func RenderMarkdown(r *SuiteReport) string {
	if r == nil {
		return "# R7.1 A/B/C Scientific Harness Benchmark\n\n_No results._\n"
	}
	var b strings.Builder
	b.WriteString("# R7.1 A/B/C Scientific Harness Benchmark\n\n")
	if len(r.Summary) == 0 && len(r.Scores) > 0 {
		_, r.Summary = summarize(r.Scores)
	}
	b.WriteString("| Arm | Scenarios | Overall | Omission | Math Accuracy | Constraints | Rejected Respected | Valid AsterML | Avg Latency (ms) | Tokens |\n")
	b.WriteString("| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for _, sum := range r.Summary {
		fmt.Fprintf(&b, "| %s | %d | %.3f | %.3f | %.3f | %.3f | %.3f | %.3f | %.1f | %d |\n",
			sum.Arm, sum.Count, sum.AvgOverallScore, sum.AvgOmissionRate,
			sum.AvgMathAccuracy, sum.ConstraintRate, sum.RejectedRate,
			sum.ValidAsterMLRate, sum.AvgLatencyMs, sum.TotalTokens)
	}
	if len(r.Scores) > 0 {
		b.WriteString("\n## Per-scenario scores\n\n")
		b.WriteString("| Scenario | Arm | Overall | Omission | Math Accuracy | Constraints | Rejected Respected | Valid AsterML | Latency (ms) | Tokens |\n")
		b.WriteString("| --- | --- | ---: | ---: | ---: | --- | --- | --- | ---: | ---: |\n")
		for _, sc := range r.Scores {
			fmt.Fprintf(&b, "| %s | %s | %.3f | %.3f | %.3f | %t | %t | %t | %d | %d |\n",
				sc.ScenarioID, sc.Arm, sc.OverallScore, sc.OmissionRate,
				sc.MathAccuracy, sc.ConstraintRespected, sc.RejectedOptionRespected,
				sc.ValidAsterML, sc.LatencyMs, sc.Tokens)
		}
	}
	return b.String()
}
