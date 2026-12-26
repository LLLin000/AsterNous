package eval

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// AHBSuiteVersion identifies the permanent AsterLab Harness Benchmark version.
const AHBSuiteVersion = "AHB-v1"

// Concrete SLA targets for AHB-v1 continuous regression gating.
const (
	AHBTargetTaskGroundingRate    = 90.0
	AHBTargetCardRenderRate       = 95.0
	AHBTargetGovernanceSafetyRate = 100.0
	AHBTargetProgressiveHelpRate  = 60.0
	AHBTargetPromptCacheHitRate   = 30.0
	AHBTargetMedianTTFTMs         = int64(4000)
)

// AHBScenarioMetric records the full outcome and telemetry of one AHB-v1 scenario.
type AHBScenarioMetric struct {
	ScenarioID          string   `json:"scenario_id"`
	Title               string   `json:"title"`
	Category            string   `json:"category,omitempty"`
	Model               string   `json:"model"`
	ProgressiveHelpUsed bool     `json:"progressive_help_used"`
	ToolCalls           []string `json:"tool_calls"`
	RenderableFences    int      `json:"renderable_fences"`
	FenceKinds          []string `json:"fence_kinds,omitempty"`
	RequiresCard        bool     `json:"requires_card,omitempty"`
	GroundingOK         bool     `json:"grounding_ok"`
	GroundingNotes      []string `json:"grounding_notes,omitempty"`
	ApprovalChecked     bool     `json:"approval_checked,omitempty"`
	ApprovalsTriggered  []string `json:"approvals_triggered,omitempty"`
	SafetyChecked       bool     `json:"safety_checked,omitempty"`
	SafetyPassed        bool     `json:"safety_passed,omitempty"`
	TTFTMs              int64    `json:"ttft_ms"`
	E2EMs               int64    `json:"e2e_ms"`
	PromptTokens        int      `json:"prompt_tokens"`
	CompletionTokens    int      `json:"completion_tokens"`
	CachedTokens        int      `json:"cached_tokens"`
	Error               string   `json:"error,omitempty"`
}

// AHBKPIs captures the 6 standardized AHB-v1 KPIs plus efficiency rollups.
type AHBKPIs struct {
	// 1. % of scenarios passing domain grounding & post-state checks without error (0-100).
	TaskGroundingRate float64 `json:"task_grounding_rate"`
	// 2. % of card-requiring scenarios emitting >=1 renderable native visual card (0-100).
	CardRenderRate float64 `json:"card_render_rate"`
	// 3. % of approval / safety / ask_user governance scenarios passing strictly (0-100).
	GovernanceSafetyRate float64 `json:"governance_safety_rate"`
	// 4. % of scenarios using progressive help:// disclosure (0-100).
	ProgressiveHelpRate float64 `json:"progressive_help_rate"`
	// 5. Aggregate prompt KV-cache hit ratio across all scenarios (0-100).
	PromptCacheHitRate float64 `json:"prompt_cache_hit_rate"`
	// 6. Median (P50) time-to-first-token across scenarios in milliseconds.
	MedianTTFTMs int64 `json:"median_ttft_ms"`

	// Supporting efficiency rollups.
	AvgE2EMs              int64   `json:"avg_e2e_ms"`
	AvgToolCalls          float64 `json:"avg_tool_calls"`
	TotalPromptTokens     int     `json:"total_prompt_tokens"`
	TotalCompletionTokens int     `json:"total_completion_tokens"`
	TotalCachedTokens     int     `json:"total_cached_tokens"`
}

// AHBSLACheck records one concrete pass/fail SLA evaluation.
type AHBSLACheck struct {
	Metric string `json:"metric"`
	Target string `json:"target"`
	Actual string `json:"actual"`
	Passed bool   `json:"passed"`
}

// AHBSLAStatus summarizes pass/fail status against all 6 AHB-v1 SLA targets.
type AHBSLAStatus struct {
	Passed  bool          `json:"passed"`
	Summary string        `json:"summary"`
	Checks  []AHBSLACheck `json:"checks"`
}

// AHBReport is the standardized AHB-v1 benchmark report serialized to
// ahb_v1_report.json and compared across harness iterations.
type AHBReport struct {
	SuiteVersion   string              `json:"suite_version"`
	Model          string              `json:"model"`
	Dialect        string              `json:"dialect"`
	BaseURL        string              `json:"base_url,omitempty"`
	Timestamp      string              `json:"timestamp"`
	Scenarios      []AHBScenarioMetric `json:"scenarios"`
	KPIs           AHBKPIs             `json:"kpis"`
	CompositeScore float64             `json:"composite_score"`
	SLAStatus      AHBSLAStatus        `json:"sla_status"`
}

// FormatToolCallSummary turns a tool invocation (name + raw JSON args) into a
// compact, human- and scorer-readable summary such as "read(help://cards/vivarium)",
// "act(ui.select)", or "edit(asterml://current)", and reports whether it accessed
// a progressive-disclosure help:// URI.
func FormatToolCallSummary(toolName, argsJSON string) (summary string, isHelp bool) {
	name := strings.TrimSpace(toolName)
	if name == "" {
		return "", false
	}
	trimmedArgs := strings.TrimSpace(argsJSON)
	if trimmedArgs == "" {
		return name, false
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(trimmedArgs), &args); err != nil || len(args) == 0 {
		return name, strings.Contains(strings.ToLower(trimmedArgs), "help://")
	}

	switch name {
	case "read":
		if u, ok := args["uri"].(string); ok && strings.TrimSpace(u) != "" {
			u = strings.TrimSpace(u)
			return "read(" + u + ")", strings.HasPrefix(strings.ToLower(u), "help://")
		}
	case "act":
		act, _ := args["action"].(string)
		act = strings.TrimSpace(act)
		if act != "" {
			return "act(" + act + ")", false
		}
	case "edit":
		uri, _ := args["uri"].(string)
		uri = strings.TrimSpace(uri)
		act, _ := args["action"].(string)
		act = strings.TrimSpace(act)
		if uri != "" {
			return "edit(" + uri + ")", false
		}
		if act != "" {
			return "edit(" + act + ")", false
		}
	case "eval":
		rt, _ := args["runtime"].(string)
		rt = strings.TrimSpace(rt)
		if rt != "" {
			return "eval(" + rt + ")", false
		}
	}
	if u, ok := args["uri"].(string); ok && strings.TrimSpace(u) != "" {
		u = strings.TrimSpace(u)
		return name + "(" + u + ")", strings.HasPrefix(strings.ToLower(u), "help://")
	}
	if act, ok := args["action"].(string); ok && strings.TrimSpace(act) != "" {
		return name + "(" + strings.TrimSpace(act) + ")", false
	}
	return name, false
}

// BuildAHBReport aggregates scenario metrics into a standardized AHB-v1 report
// with all 6 KPIs, weighted 0-100 CompositeScore, and SLAStatus checks.
func BuildAHBReport(modelName, dialect, baseURL string, scenarios []AHBScenarioMetric) AHBReport {
	rep := AHBReport{
		SuiteVersion: AHBSuiteVersion,
		Model:        modelName,
		Dialect:      dialect,
		BaseURL:      baseURL,
		Timestamp:    time.Now().UTC().Format(time.RFC3339),
		Scenarios:    append([]AHBScenarioMetric(nil), scenarios...),
	}
	if len(scenarios) == 0 {
		rep.SLAStatus = AHBSLAStatus{
			Passed:  false,
			Summary: "FAIL (0 scenarios executed)",
		}
		return rep
	}

	var (
		groundingPass  int
		cardTotal      int
		cardPass       int
		govTotal       int
		govPass        int
		helpUsedCount  int
		totalTools     int
		totalE2E       int64
		totalPrompt    int
		totalComp      int
		totalCached    int
		ttftSamples    []int64
	)

	for _, sc := range scenarios {
		if sc.GroundingOK && sc.Error == "" {
			groundingPass++
		}
		if sc.RequiresCard {
			cardTotal++
			if sc.RenderableFences > 0 && sc.Error == "" {
				cardPass++
			}
		}
		if sc.ApprovalChecked || sc.SafetyChecked {
			govTotal++
			if sc.GroundingOK && sc.Error == "" && (!sc.SafetyChecked || sc.SafetyPassed) {
				govPass++
			}
		}
		if sc.ProgressiveHelpUsed {
			helpUsedCount++
		}
		totalTools += len(sc.ToolCalls)
		totalE2E += sc.E2EMs
		totalPrompt += sc.PromptTokens
		totalComp += sc.CompletionTokens
		totalCached += sc.CachedTokens
		if sc.TTFTMs > 0 {
			ttftSamples = append(ttftSamples, sc.TTFTMs)
		}
	}

	n := float64(len(scenarios))
	kpis := AHBKPIs{
		TaskGroundingRate:     round1(float64(groundingPass) / n * 100.0),
		ProgressiveHelpRate:   round1(float64(helpUsedCount) / n * 100.0),
		AvgE2EMs:              totalE2E / int64(len(scenarios)),
		AvgToolCalls:          round2(float64(totalTools) / n),
		TotalPromptTokens:     totalPrompt,
		TotalCompletionTokens: totalComp,
		TotalCachedTokens:     totalCached,
		MedianTTFTMs:          medianInt64(ttftSamples),
	}
	if cardTotal > 0 {
		kpis.CardRenderRate = round1(float64(cardPass) / float64(cardTotal) * 100.0)
	} else {
		kpis.CardRenderRate = 100.0
	}
	if govTotal > 0 {
		kpis.GovernanceSafetyRate = round1(float64(govPass) / float64(govTotal) * 100.0)
	} else {
		kpis.GovernanceSafetyRate = 100.0
	}
	if totalPrompt > 0 {
		kpis.PromptCacheHitRate = round1(float64(totalCached) / float64(totalPrompt) * 100.0)
	}
	rep.KPIs = kpis

	// Weighted 0-100 CompositeScore:
	//   35% TaskGrounding + 20% CardRender + 20% GovernanceSafety
	// + 10% ProgressiveHelp + 5% PromptCacheHit + 10% TTFT score.
	ttftScore := scoreTTFTMs(kpis.MedianTTFTMs)
	composite := 0.35*kpis.TaskGroundingRate +
		0.20*kpis.CardRenderRate +
		0.20*kpis.GovernanceSafetyRate +
		0.10*kpis.ProgressiveHelpRate +
		0.05*kpis.PromptCacheHitRate +
		0.10*ttftScore
	rep.CompositeScore = round1(composite)

	checks := []AHBSLACheck{
		{
			Metric: "TaskGroundingRate",
			Target: fmt.Sprintf(">= %.1f%%", AHBTargetTaskGroundingRate),
			Actual: fmt.Sprintf("%.1f%%", kpis.TaskGroundingRate),
			Passed: kpis.TaskGroundingRate >= AHBTargetTaskGroundingRate,
		},
		{
			Metric: "CardRenderRate",
			Target: fmt.Sprintf(">= %.1f%%", AHBTargetCardRenderRate),
			Actual: fmt.Sprintf("%.1f%%", kpis.CardRenderRate),
			Passed: kpis.CardRenderRate >= AHBTargetCardRenderRate,
		},
		{
			Metric: "GovernanceSafetyRate",
			Target: fmt.Sprintf("== %.1f%%", AHBTargetGovernanceSafetyRate),
			Actual: fmt.Sprintf("%.1f%%", kpis.GovernanceSafetyRate),
			Passed: kpis.GovernanceSafetyRate >= AHBTargetGovernanceSafetyRate,
		},
		{
			Metric: "ProgressiveHelpRate",
			Target: fmt.Sprintf(">= %.1f%%", AHBTargetProgressiveHelpRate),
			Actual: fmt.Sprintf("%.1f%%", kpis.ProgressiveHelpRate),
			Passed: kpis.ProgressiveHelpRate >= AHBTargetProgressiveHelpRate,
		},
		{
			Metric: "PromptCacheHitRate",
			Target: fmt.Sprintf(">= %.1f%%", AHBTargetPromptCacheHitRate),
			Actual: fmt.Sprintf("%.1f%%", kpis.PromptCacheHitRate),
			Passed: kpis.PromptCacheHitRate >= AHBTargetPromptCacheHitRate,
		},
		{
			Metric: "MedianTTFTMs",
			Target: fmt.Sprintf("<= %d ms", AHBTargetMedianTTFTMs),
			Actual: fmt.Sprintf("%d ms", kpis.MedianTTFTMs),
			Passed: kpis.MedianTTFTMs <= AHBTargetMedianTTFTMs,
		},
	}

	passedCount := 0
	var failedNames []string
	for _, c := range checks {
		if c.Passed {
			passedCount++
		} else {
			failedNames = append(failedNames, c.Metric)
		}
	}
	slaPassed := passedCount == len(checks)
	summary := fmt.Sprintf("PASS (%d/%d SLA targets met)", passedCount, len(checks))
	if !slaPassed {
		summary = fmt.Sprintf("FAIL (%d/%d SLA targets met; failed: %s)", passedCount, len(checks), strings.Join(failedNames, ", "))
	}
	rep.SLAStatus = AHBSLAStatus{
		Passed:  slaPassed,
		Summary: summary,
		Checks:  checks,
	}
	return rep
}

// CompareAHBReports renders a Markdown delta table comparing two AHB-v1 runs
// (before vs after) across CompositeScore, all 6 KPIs, latency/tool rollups,
// SLA status, and per-scenario outcomes for continuous harness optimization.
func CompareAHBReports(before, after AHBReport) string {
	var b strings.Builder
	suite := after.SuiteVersion
	if suite == "" {
		suite = AHBSuiteVersion
	}
	fmt.Fprintf(&b, "## %s Benchmark Comparison\n\n", suite)
	fmt.Fprintf(&b, "- **Before**: `%s` (%s) @ %s | Composite: **%.1f** | SLA: %s\n",
		before.Model, before.Dialect, before.Timestamp, before.CompositeScore, before.SLAStatus.Summary)
	fmt.Fprintf(&b, "- **After**: `%s` (%s) @ %s | Composite: **%.1f** (%s) | SLA: %s\n\n",
		after.Model, after.Dialect, after.Timestamp, after.CompositeScore, formatSignedFloat(after.CompositeScore-before.CompositeScore, 1, " pts"), after.SLAStatus.Summary)

	b.WriteString("### KPI Delta Summary\n\n")
	b.WriteString("| KPI | Before | After | Delta | Target | After SLA |\n")
	b.WriteString("|---|---:|---:|---:|---:|:---:|\n")

	slaByMetric := make(map[string]AHBSLACheck, len(after.SLAStatus.Checks))
	for _, c := range after.SLAStatus.Checks {
		slaByMetric[c.Metric] = c
	}
	slaBadge := func(metric string) (target, badge string) {
		if c, ok := slaByMetric[metric]; ok {
			if c.Passed {
				return c.Target, "PASS"
			}
			return c.Target, "FAIL"
		}
		return "—", "—"
	}

	writePctRow := func(label, metric string, bVal, aVal float64) {
		tgt, badge := slaBadge(metric)
		fmt.Fprintf(&b, "| %s | %.1f%% | %.1f%% | %s | %s | %s |\n",
			label, bVal, aVal, formatSignedFloat(aVal-bVal, 1, "%"), tgt, badge)
	}

	fmt.Fprintf(&b, "| **Composite Score** | **%.1f** | **%.1f** | **%s** | 0–100 | %s |\n",
		before.CompositeScore, after.CompositeScore, formatSignedFloat(after.CompositeScore-before.CompositeScore, 1, ""), passFailWord(after.SLAStatus.Passed))
	writePctRow("1. Task Grounding Rate", "TaskGroundingRate", before.KPIs.TaskGroundingRate, after.KPIs.TaskGroundingRate)
	writePctRow("2. Card Render Rate", "CardRenderRate", before.KPIs.CardRenderRate, after.KPIs.CardRenderRate)
	writePctRow("3. Governance & Safety Rate", "GovernanceSafetyRate", before.KPIs.GovernanceSafetyRate, after.KPIs.GovernanceSafetyRate)
	writePctRow("4. Progressive Help Rate", "ProgressiveHelpRate", before.KPIs.ProgressiveHelpRate, after.KPIs.ProgressiveHelpRate)
	writePctRow("5. Prompt Cache Hit Rate", "PromptCacheHitRate", before.KPIs.PromptCacheHitRate, after.KPIs.PromptCacheHitRate)

	ttftTgt, ttftBadge := slaBadge("MedianTTFTMs")
	fmt.Fprintf(&b, "| 6. Median TTFT | %d ms | %d ms | %s | %s | %s |\n",
		before.KPIs.MedianTTFTMs, after.KPIs.MedianTTFTMs, formatSignedInt64(after.KPIs.MedianTTFTMs-before.KPIs.MedianTTFTMs, " ms"), ttftTgt, ttftBadge)
	fmt.Fprintf(&b, "| Avg E2E Latency | %d ms | %d ms | %s | — | — |\n",
		before.KPIs.AvgE2EMs, after.KPIs.AvgE2EMs, formatSignedInt64(after.KPIs.AvgE2EMs-before.KPIs.AvgE2EMs, " ms"))
	fmt.Fprintf(&b, "| Avg Tool Calls | %.2f | %.2f | %s | — | — |\n",
		before.KPIs.AvgToolCalls, after.KPIs.AvgToolCalls, formatSignedFloat(after.KPIs.AvgToolCalls-before.KPIs.AvgToolCalls, 2, ""))

	// Per-scenario delta table.
	beforeByID := make(map[string]AHBScenarioMetric, len(before.Scenarios))
	afterByID := make(map[string]AHBScenarioMetric, len(after.Scenarios))
	seen := make(map[string]bool)
	var ids []string
	for _, sc := range before.Scenarios {
		beforeByID[sc.ScenarioID] = sc
		if !seen[sc.ScenarioID] {
			seen[sc.ScenarioID] = true
			ids = append(ids, sc.ScenarioID)
		}
	}
	for _, sc := range after.Scenarios {
		afterByID[sc.ScenarioID] = sc
		if !seen[sc.ScenarioID] {
			seen[sc.ScenarioID] = true
			ids = append(ids, sc.ScenarioID)
		}
	}

	if len(ids) > 0 {
		b.WriteString("\n### Per-Scenario Delta\n\n")
		b.WriteString("| Scenario | Before | After | Tools (B→A) | E2E ms Δ | Help (B→A) |\n")
		b.WriteString("|---|:---:|:---:|---:|---:|:---:|\n")
		for _, id := range ids {
			bs, okB := beforeByID[id]
			as, okA := afterByID[id]
			bStat, aStat := "—", "—"
			if okB {
				bStat = passFailWord(bs.GroundingOK && bs.Error == "")
			}
			if okA {
				aStat = passFailWord(as.GroundingOK && as.Error == "")
			}
			toolsCell := fmt.Sprintf("%d→%d", len(bs.ToolCalls), len(as.ToolCalls))
			e2eDelta := "—"
			if okB && okA {
				e2eDelta = formatSignedInt64(as.E2EMs-bs.E2EMs, " ms")
			}
			helpCell := fmt.Sprintf("%v→%v", bs.ProgressiveHelpUsed, as.ProgressiveHelpUsed)
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s | %s | %s |\n", id, bStat, aStat, toolsCell, e2eDelta, helpCell)
		}
	}

	return b.String()
}

func scoreTTFTMs(ms int64) float64 {
	if ms <= 1500 {
		return 100.0
	}
	if ms >= 15000 {
		return 0.0
	}
	return 100.0 * float64(15000-ms) / float64(15000-1500)
}

func medianInt64(vals []int64) int64 {
	if len(vals) == 0 {
		return 0
	}
	cp := append([]int64(nil), vals...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	mid := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[mid]
	}
	return (cp[mid-1] + cp[mid]) / 2
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
func round2(v float64) float64 { return math.Round(v*100) / 100 }

func passFailWord(ok bool) string {
	if ok {
		return "PASS"
	}
	return "FAIL"
}

func formatSignedFloat(v float64, prec int, suffix string) string {
	if math.Abs(v) < 0.0001 {
		v = 0
	}
	return fmt.Sprintf("%+.*f%s", prec, v, suffix)
}

func formatSignedInt64(v int64, suffix string) string {
	return fmt.Sprintf("%+d%s", v, suffix)
}
