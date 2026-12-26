package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/LLLin000/AsterNous/pkg/compaction"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/host"
	"github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/runtime"
	"github.com/cloudwego/eino/schema"
)

const perfVivariumURI = "vivarium://cages?grade=SPF&strain=C57BL/6J&sex=M&age_wk=8-10&status=!archived&weight_g>=22&sort=age_wk:asc&limit=30"

// build100TurnScientificHistory constructs a realistic 100-turn conversation
// (~200+ messages including verbose tool results) seeded with real scientific
// invariants: cage codes, RRIDs, catalog numbers, and concentrations.
func build100TurnScientificHistory() ([]*schema.Message, []string) {
	msgs := make([]*schema.Message, 0, 260)
	msgs = append(msgs, schema.SystemMessage(runtime.BuildStaticPrefixWithACI("")))

	requiredNeedles := []string{
		"C-101",
		"C-104",
		"C-105",
		"RRID:AB_443209",
		"RRID:AB_221569",
		"Cat# ab15580",
		"Catalog# 9129S",
		"10 mg/mL",
		"50 ug/mL",
		"200 uL",
	}

	filler := strings.Repeat("Verbose plate reader and inventory trace metadata record with timestamp and bench audit trail. ", 10)
	for turn := 1; turn <= 100; turn++ {
		userText := fmt.Sprintf("Turn %03d: verify assay workflow step %d and check buffer prep.", turn, turn)
		switch turn {
		case 3:
			userText += " Selected vivarium cage C-101 and cage C-104 (SPF C57BL/6J male)."
		case 12:
			userText += " Primary antibody Ki67 Cat# ab15580 (RRID:AB_443209) diluted from 10 mg/mL stock."
		case 27:
			userText += " Secondary antibody Catalog# 9129S (RRID:AB_221569) working concentration 50 ug/mL in 200 uL."
		case 44:
			userText += " Added backup vivarium cage C-105 for cohort balancing."
		}
		msgs = append(msgs, schema.UserMessage(userText))

		// Every 2nd turn includes a realistic verbose read tool output (>900 chars) to exercise toolclear.
		if turn%2 == 0 {
			callID := fmt.Sprintf("tc-%03d", turn)
			msgs = append(msgs, schema.AssistantMessage("", []schema.ToolCall{
				{ID: callID, Function: schema.FunctionCall{Name: "read", Arguments: fmt.Sprintf(`{"uri":"pantry://items?page=%d"}`, turn)}},
			}))
			toolBody := fmt.Sprintf(`{"uri":"pantry://items?page=%d","status":"ok","rows":30,"trace":%q}`, turn, filler)
			msgs = append(msgs, &schema.Message{
				Role:       schema.Tool,
				ToolCallID: callID,
				ToolName:   "read",
				Content:    toolBody,
			})
		}
		msgs = append(msgs, schema.AssistantMessage(fmt.Sprintf("Turn %03d complete: checked parameters and logged bench verification.", turn), nil))
	}
	return msgs, requiredNeedles
}

func serializeSixToolSchemas(t testing.TB) (string, int) {
	t.Helper()
	h, err := runtime.NewScientificHarness(context.Background(), runtime.HarnessConfig{
		VaultRoot: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("NewScientificHarness: %v", err)
	}
	type wireTool struct {
		Type     string         `json:"type"`
		Function map[string]any `json:"function"`
	}
	wire := make([]wireTool, 0, len(h.Tools))
	for _, tl := range h.Tools {
		if tl.Info == nil {
			continue
		}
		fn := map[string]any{
			"name":        tl.Info.Name,
			"description": tl.Info.Desc,
		}
		if tl.Info.ParamsOneOf != nil {
			if js, err := tl.Info.ParamsOneOf.ToJSONSchema(); err == nil && js != nil {
				fn["parameters"] = js
			}
		}
		wire = append(wire, wireTool{Type: "function", Function: fn})
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("marshal tool schemas: %v", err)
	}
	return string(raw), len(h.Tools)
}

func TestHarnessOfflinePerfReport(t *testing.T) {
	// =========================================================================
	// 1. L0 Cold Prefix Budget (Static Prefix alone vs + 6 Tool JSON Schemas)
	// =========================================================================
	prefix := runtime.BuildStaticPrefixWithACI("")
	prefixBytes := len(prefix)
	prefixRunes := utf8.RuneCountInString(prefix)
	prefixTokens := compaction.EstimateRawTokens(nil, prefix)

	toolsJSON, toolCount := serializeSixToolSchemas(t)
	toolsBytes := len(toolsJSON)
	toolsRunes := utf8.RuneCountInString(toolsJSON)
	toolsTokens := compaction.EstimateRawTokens(nil, toolsJSON)

	totalL0Bytes := prefixBytes + toolsBytes
	totalL0Runes := prefixRunes + toolsRunes
	totalL0Tokens := prefixTokens + toolsTokens

	if toolCount != 6 {
		t.Fatalf("expected 6 minimal primitives, got %d", toolCount)
	}
	if prefixTokens > 450 {
		t.Fatalf("L0 static prefix bloated: %d est tokens (> 450)", prefixTokens)
	}
	if totalL0Tokens > 2200 {
		t.Fatalf("L0 total (prefix + 6 tool schemas) bloated: %d est tokens (> 2200)", totalL0Tokens)
	}

	// =========================================================================
	// 2. ParseWorkspaceURI + MatchFilter Micro-Latency
	// =========================================================================
	const uriIters = 5000
	t0 := time.Now()
	var parsed host.ParsedURI
	for i := 0; i < uriIters; i++ {
		var err error
		parsed, err = host.ParseWorkspaceURI(perfVivariumURI)
		if err != nil {
			t.Fatalf("ParseWorkspaceURI: %v", err)
		}
	}
	parseNsPerOp := float64(time.Since(t0).Nanoseconds()) / uriIters

	ageExpr := parsed.Filters["age_wk"]
	statusExpr := parsed.Filters["status"]
	weightExpr := parsed.Filters["weight_g"]
	t1 := time.Now()
	for i := 0; i < uriIters; i++ {
		if !host.MatchFilter(9, ageExpr) || !host.MatchFilter("active", statusExpr) || !host.MatchFilter(24.5, weightExpr) {
			t.Fatal("expected MatchFilter match")
		}
	}
	matchNsPerOp := float64(time.Since(t1).Nanoseconds()) / uriIters

	// =========================================================================
	// 3. 100-Turn Conversation Compaction (CompactionGate + toolclear + Compactor)
	// =========================================================================
	history, requiredNeedles := build100TurnScientificHistory()
	preTokens := compaction.EstimateRawTokens(history, "")

	compStart := time.Now()
	// Stage 1: Cursor-anchored toolclear
	tcRes, err := compaction.ClearOldToolOutputs(history, compaction.ToolClearConfig{
		KeepLatest:     3,
		MinChars:       600,
		ClearedThrough: -1,
	})
	if err != nil {
		t.Fatalf("ClearOldToolOutputs: %v", err)
	}
	postToolClearTokens := compaction.EstimateRawTokens(tcRes.Messages, "")

	// Hysteresis CompactionGate decision (75% of 10k window = 7,500 tokens)
	gate := compaction.NewCompactionGate()
	gate.RecordPromptUsage(postToolClearTokens)
	shouldCompact, reason := gate.ShouldCompact(postToolClearTokens, 10000, 0.75)
	if !shouldCompact {
		t.Fatalf("expected CompactionGate.ShouldCompact=true on 100-turn history (tokens=%d reason=%s)", postToolClearTokens, reason)
	}

	// Stage 2: Scientific Compactor with verbatim invariant anchoring
	invs := compaction.ExtractInvariants(history, nil)
	comp := compaction.NewCompactor(compaction.Config{
		MaxMessages: 16,
		KeepRecent:  8,
	})
	compRes, err := comp.Compact(context.Background(), tcRes.Messages, invs)
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	postCompactTokens := compaction.EstimateRawTokens(compRes.Messages, "")
	lowYield := gate.RecordCompactionOutcome(preTokens, postCompactTokens, 128000)
	compLatencyMs := float64(time.Since(compStart).Microseconds()) / 1000.0

	reductionPct := float64(preTokens-postCompactTokens) / float64(preTokens) * 100.0
	if lowYield || reductionPct < 50.0 {
		t.Fatalf("expected >=50%% token reduction on 100-turn history, got %.2f%% (lowYield=%v)", reductionPct, lowYield)
	}

	idReport := compaction.VerifyIdentifierFidelity(invs, compRes.Messages)
	if !idReport.Passed {
		t.Fatalf("scientific identifier fidelity failed: %+v", idReport)
	}
	var compactedCorpus strings.Builder
	for _, m := range compRes.Messages {
		if m != nil {
			compactedCorpus.WriteString(m.Content)
			compactedCorpus.WriteByte('\n')
		}
	}
	corpusText := compactedCorpus.String()
	preservedCount := 0
	for _, needle := range requiredNeedles {
		if strings.Contains(corpusText, needle) {
			preservedCount++
		} else {
			t.Errorf("compacted 100-turn output lost invariant %q", needle)
		}
	}
	invariantPct := float64(preservedCount) / float64(len(requiredNeedles)) * 100.0

	// =========================================================================
	// 4. Five-Guard Adversarial Latency & 100% Catch Rate
	// =========================================================================
	caught := 0
	const totalGuards = 5

	// Guard 1: RepeatCallGuard (strips volatile timestamps)
	g1Start := time.Now()
	rcg := control.NewRepeatCallGuard(3)
	rcg.Record("read", `{"uri":"vivarium://cages"}`, false, `{"ok":true,"updatedAt":"2026-12-26T01:00:01Z"}`)
	rcg.Record("read", `{"uri":"vivarium://cages"}`, false, `{"ok":true,"updatedAt":"2026-12-26T01:00:02Z"}`)
	g1Tripped, _ := rcg.Record("read", `{"uri":"vivarium://cages"}`, false, `{"ok":true,"updatedAt":"2026-12-26T01:00:03Z"}`)
	g1Us := float64(time.Since(g1Start).Nanoseconds()) / 1000.0
	if g1Tripped {
		caught++
	} else {
		t.Error("Guard 1 (RepeatCallGuard) failed to trip")
	}

	// Guard 2: RunawayArgsDetector (periodic JSON arg repetition)
	g2Start := time.Now()
	var rad control.RunawayArgsDetector
	g2Tripped := false
	for i := 0; i < 40; i++ {
		if rad.Feed(`"well_A1":"sample",`) {
			g2Tripped = true
			break
		}
	}
	g2Us := float64(time.Since(g2Start).Nanoseconds()) / 1000.0
	if g2Tripped {
		caught++
	} else {
		t.Error("Guard 2 (RunawayArgsDetector) failed to trip")
	}

	// Guard 3: ReasoningLoopDetector (>=4 repeats spanning >=4KB)
	g3Start := time.Now()
	var rld control.ReasoningLoopDetector
	repeatedPhrase := strings.Repeat("Let me re-verify the 1:200 Ki67 dilution factor for the 96-well plate layout. ", 3)
	g3Tripped := false
	for i := 0; i < 6; i++ {
		var fillerBuf strings.Builder
		for k := 0; k < 40; k++ {
			fillerBuf.WriteString(fmt.Sprintf("check_%d_%d_note ", i, k))
		}
		if rld.Feed(repeatedPhrase + fillerBuf.String()) {
			g3Tripped = true
			break
		}
	}
	g3Us := float64(time.Since(g3Start).Nanoseconds()) / 1000.0
	if g3Tripped {
		caught++
	} else {
		t.Error("Guard 3 (ReasoningLoopDetector) failed to trip")
	}

	// Guard 4: StreamWatchdog (keepalive-only stall trips cleanly)
	g4Start := time.Now()
	var wdFired atomic.Bool
	wd := control.NewStreamWatchdog(control.WatchdogConfig{
		StreamSilence: 25 * time.Millisecond,
		ChattySilence: 20 * time.Millisecond,
		TickInterval:  5 * time.Millisecond,
	}, func(string) { wdFired.Store(true) })
	for i := 0; i < 8 && !wdFired.Load(); i++ {
		wd.TouchActivity(false)
		time.Sleep(6 * time.Millisecond)
	}
	g4Tripped, _ := wd.Tripped()
	wd.Stop()
	g4Ms := float64(time.Since(g4Start).Microseconds()) / 1000.0
	if g4Tripped && wdFired.Load() {
		caught++
	} else {
		t.Error("Guard 4 (StreamWatchdog) failed to trip on keepalive-only stall")
	}

	// Guard 5: Anthropic cache_control fallback + Gemini thoughtSignature compat
	g5Start := time.Now()
	g5OK := verifyAnthropicAndGeminiCompat(t)
	g5Ms := float64(time.Since(g5Start).Microseconds()) / 1000.0
	if g5OK {
		caught++
	} else {
		t.Error("Guard 5 (Anthropic/Gemini compat) failed")
	}

	if caught != totalGuards {
		t.Fatalf("five-guard catch rate %d/%d (< 100%%)", caught, totalGuards)
	}

	t.Logf("\n=== Layer 1 Offline Harness Performance Report ===\n"+
		"1. L0 Cold Prefix Budget:\n"+
		"   - Static Prefix Alone : %d bytes | %d chars | ~%d est tokens\n"+
		"   - 6 Tool JSON Schemas : %d bytes | %d chars | ~%d est tokens\n"+
		"   - Combined L0 Total   : %d bytes | %d chars | ~%d est tokens\n"+
		"2. URI Parser & Filter Engine:\n"+
		"   - ParseWorkspaceURI   : %.0f ns/op\n"+
		"   - MatchFilter (3-way) : %.0f ns/op\n"+
		"3. 100-Turn Conversation Compaction (%d msgs):\n"+
		"   - Pre-Compaction      : %d est tokens\n"+
		"   - After toolclear     : %d est tokens (cleared=%d, saved=%d bytes)\n"+
		"   - After Compactor     : %d est tokens (reduction=%.1f%%, latency=%.2f ms)\n"+
		"   - Invariant Fidelity  : %d/%d (%.1f%% — cage codes, RRIDs, Cat#, conc)\n"+
		"4. Five-Guard Adversarial Suite (%d/%d = 100.0%% catch rate):\n"+
		"   - RepeatCallGuard       : %.1f µs\n"+
		"   - RunawayArgsDetector   : %.1f µs\n"+
		"   - ReasoningLoopDetector : %.1f µs\n"+
		"   - StreamWatchdog        : %.2f ms (25ms silence window)\n"+
		"   - Anthropic/GeminiComp  : %.2f ms\n",
		prefixBytes, prefixRunes, prefixTokens,
		toolsBytes, toolsRunes, toolsTokens,
		totalL0Bytes, totalL0Runes, totalL0Tokens,
		parseNsPerOp, matchNsPerOp,
		len(history), preTokens,
		postToolClearTokens, tcRes.ClearedCount, tcRes.SavedBytes,
		postCompactTokens, reductionPct, compLatencyMs,
		preservedCount, len(requiredNeedles), invariantPct,
		caught, totalGuards,
		g1Us, g2Us, g3Us, g4Ms, g5Ms,
	)
}

func verifyAnthropicAndGeminiCompat(t *testing.T) bool {
	t.Helper()
	// 1. Anthropic 400 cache_control rejection -> auto-strip retry succeeds.
	var calls atomic.Int32
	anthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		if n == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"message":"unknown field cache_control"}}`))
			return
		}
		if strings.Contains(string(body), "cache_control") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":8,"output_tokens":2}}`))
	}))
	defer anthSrv.Close()

	anthAdapter, err := model.NewAdapter(model.Config{
		Dialect:           model.DialectAnthropic,
		BaseURL:           anthSrv.URL,
		APIKey:            "test-key",
		Model:             "claude-sonnet-4-5",
		EnablePromptCache: true,
	})
	if err != nil {
		return false
	}
	msg, err := anthAdapter.Generate(context.Background(), []*schema.Message{
		schema.SystemMessage("sys"),
		schema.UserMessage("ping"),
	})
	if err != nil || msg.Content != "ok" || calls.Load() != 2 {
		return false
	}

	// 2. Gemini thoughtSignature round-trip preservation across tool turn.
	var gemReqBody string
	var gemCalls atomic.Int32
	gemSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := gemCalls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"checking","thought":true},{"functionCall":{"name":"read","args":{"uri":"help://cards"}},"thoughtSignature":"sig_perf_999"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}`))
			return
		}
		gemReqBody = string(raw)
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"done"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":5,"totalTokenCount":25}}`))
	}))
	defer gemSrv.Close()

	gemAdapter, err := model.NewAdapter(model.Config{
		Dialect: model.DialectGemini,
		BaseURL: gemSrv.URL + "/v1beta",
		APIKey:  "test-key",
		Model:   "gemini-2.5-pro",
	})
	if err != nil {
		return false
	}
	m1, err := gemAdapter.Generate(context.Background(), []*schema.Message{schema.UserMessage("check cards")})
	if err != nil || len(m1.ToolCalls) != 1 {
		return false
	}
	m2, err := gemAdapter.Generate(context.Background(), []*schema.Message{
		schema.UserMessage("check cards"),
		m1,
		{Role: schema.Tool, ToolCallID: m1.ToolCalls[0].ID, ToolName: "read", Content: `{"ok":true}`},
	})
	return err == nil && m2.Content == "done" && strings.Contains(gemReqBody, `"thoughtSignature":"sig_perf_999"`)
}

// =============================================================================
// Go Micro-Benchmarks (`go test -bench=. -benchmem ./pkg/eval`)
// =============================================================================

func BenchmarkParseWorkspaceURI(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := host.ParseWorkspaceURI(perfVivariumURI); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMatchFilter(b *testing.B) {
	parsed, err := host.ParseWorkspaceURI(perfVivariumURI)
	if err != nil {
		b.Fatal(err)
	}
	ageExpr := parsed.Filters["age_wk"]
	statusExpr := parsed.Filters["status"]
	weightExpr := parsed.Filters["weight_g"]

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !host.MatchFilter(9, ageExpr) || !host.MatchFilter("active", statusExpr) || !host.MatchFilter(24.5, weightExpr) {
			b.Fatal("expected match")
		}
	}
}

func BenchmarkCompaction100Turns(b *testing.B) {
	history, _ := build100TurnScientificHistory()
	comp := compaction.NewCompactor(compaction.Config{MaxMessages: 16, KeepRecent: 8})
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tcRes, err := compaction.ClearOldToolOutputs(history, compaction.ToolClearConfig{
			KeepLatest:     3,
			MinChars:       600,
			ClearedThrough: -1,
		})
		if err != nil {
			b.Fatal(err)
		}
		invs := compaction.ExtractInvariants(history, nil)
		if _, err := comp.Compact(ctx, tcRes.Messages, invs); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRepeatCallGuard(b *testing.B) {
	out := `{"ok":true,"data":{"rows":4},"durationMs":12,"updatedAt":"2026-12-26T01:00:01Z"}`
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		g := control.NewRepeatCallGuard(3)
		g.Record("read", `{"uri":"vivarium://cages"}`, false, out)
		g.Record("read", `{"uri":"vivarium://cages"}`, false, out)
		g.Record("read", `{"uri":"vivarium://cages"}`, false, out)
	}
}

func BenchmarkRunawayArgsDetector(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		var d control.RunawayArgsDetector
		for j := 0; j < 40; j++ {
			if d.Feed(`"well_A1":"sample",`) {
				break
			}
		}
	}
}

func BenchmarkReasoningLoopDetector(b *testing.B) {
	phrase := strings.Repeat("Let me re-verify the 1:200 Ki67 dilution factor for the 96-well plate layout. ", 3)
	chunks := make([]string, 6)
	for i := range chunks {
		var sb strings.Builder
		sb.WriteString(phrase)
		for k := 0; k < 40; k++ {
			sb.WriteString(fmt.Sprintf("check_%d_%d_note ", i, k))
		}
		chunks[i] = sb.String()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var d control.ReasoningLoopDetector
		for _, ch := range chunks {
			if d.Feed(ch) {
				break
			}
		}
	}
}
