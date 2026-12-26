package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/LLLin000/AsterNous/pkg/aci"
	"github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/tx"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
)

type unavailableAdvisor struct {
	called     int
	rankCalled int
}

func (u *unavailableAdvisor) Name() string { return "fake-unavail" }
func (u *unavailableAdvisor) Available() bool {
	u.called++
	return false
}
func (u *unavailableAdvisor) RankTools(_ context.Context, _ string, candidates []aci.ToolRankItem, _ int) []aci.ToolRankItem {
	u.rankCalled++
	return candidates
}
func (u *unavailableAdvisor) LocateObjects(_ context.Context, _, _ string, objects []aci.ObjectLocateHint, _ int) []aci.ObjectLocateHint {
	return objects
}
func (u *unavailableAdvisor) RecommendExamples(_ context.Context, _, _ string, _ int) []string {
	return nil
}

func TestACINLRouterFallbackDoesNotUseKeywordAdvisor(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	// 1. ACINLRouter with nil advisor falls back to NO advisor (ACIAll), never KeywordAdvisor.
	hNil, err := NewScientificHarness(ctx, HarnessConfig{
		VaultRoot: vault, SessionID: "s-nl-nil", Model: &scriptedModel{}, Doc: doc, Gate: gate, Router: router,
		ACIMode: ACINLRouter,
	})
	if err != nil {
		t.Fatalf("NewScientificHarness ACINLRouter nil advisor: %v", err)
	}
	if hNil.ACI.Advisor() != nil {
		t.Fatalf("expected ACINLRouter with nil advisor to leave Advisor nil, got %T (%v)", hNil.ACI.Advisor(), hNil.ACI.Advisor().Name())
	}
	if rem := buildAdvisoryReminder(ctx, hNil.ACI, "prepare serial dilution", ACINLRouter); rem != "" {
		t.Fatalf("expected ACINLRouter with nil advisor to emit empty advisory reminder (no KeywordAdvisor fallback), got:\n%s", rem)
	}

	// 2. ACINLRouter with unavailable advisor also falls back to NO advisor (nil), never KeywordAdvisor.
	unavail := &unavailableAdvisor{}
	hUnavail, err := NewScientificHarness(ctx, HarnessConfig{
		VaultRoot: vault, SessionID: "s-nl-unavail", Model: &scriptedModel{}, Doc: doc, Gate: gate, Router: router,
		ACIMode: ACINLRouter,
		Advisor: unavail,
	})
	if err != nil {
		t.Fatalf("NewScientificHarness ACINLRouter unavail advisor: %v", err)
	}
	if unavail.called == 0 {
		t.Fatalf("expected Available() probe on Advisor")
	}
	if hUnavail.ACI.Advisor() != nil {
		t.Fatalf("expected unavailable ACINLRouter to drop Advisor to nil, got %v", hUnavail.ACI.Advisor())
	}
	if rem := buildAdvisoryReminder(ctx, hUnavail.ACI, "prepare serial dilution", ACINLRouter); rem != "" || unavail.rankCalled > 0 {
		t.Fatalf("expected unavailable ACINLRouter to emit empty reminder and skip RankTools, rankCalled=%d rem=%s", unavail.rankCalled, rem)
	}

	// 3. ACIKeyword explicitly wires KeywordAdvisor.
	hKW, err := NewScientificHarness(ctx, HarnessConfig{
		VaultRoot: vault, SessionID: "s-kw", Model: &scriptedModel{}, Doc: doc, Gate: gate, Router: router,
		ACIMode: ACIKeyword,
	})
	if err != nil {
		t.Fatalf("NewScientificHarness ACIKeyword: %v", err)
	}
	if hKW.ACI.Advisor() == nil || hKW.ACI.Advisor().Name() != "keyword" {
		t.Fatalf("expected ACIKeyword to select KeywordAdvisor, got %v", hKW.ACI.Advisor())
	}
	remKW := buildAdvisoryReminder(ctx, hKW.ACI, "prepare serial dilution", ACIKeyword)
	if !strings.Contains(remKW, `advisor="keyword"`) {
		t.Fatalf("expected ACIKeyword reminder with advisor=\"keyword\", got:\n%s", remKW)
	}
}

func TestCalcToolSupportsCellsUnitsAndVolumeInverse(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()
	h, err := NewScientificHarness(ctx, HarnessConfig{
		VaultRoot: vault, SessionID: "s-calc-cells", Model: &scriptedModel{}, Doc: doc, Gate: gate, Router: router,
	})
	if err != nil {
		t.Fatal(err)
	}
	ct := &CalcTool{Telemetry: &toolTelemetry{Bus: h.Bus, Doom: h.Doom, Budget: h.Budget, Trace: h.Trace}}

	for _, tc := range []struct {
		name string
		args string
		want string
	}{
		{
			name: "cells_per_ml_times_ul",
			args: `{"vars":{"c":{"value":1500000,"unit":"cells/mL"},"v":{"value":20,"unit":"uL"}},"expr":"c * v","display_unit":"cells"}`,
			want: "30000",
		},
		{
			name: "cells_per_well_times_count",
			args: `{"vars":{"seed":{"value":50000,"unit":"cells/well"},"wells":{"value":24,"unit":"1"}},"expr":"seed * wells","display_unit":"cells"}`,
			want: "1200000",
		},
		{
			name: "cells_divided_by_volume_yields_cell_conc",
			args: `{"vars":{"total":{"value":120000,"unit":"cells"},"vol":{"value":500,"unit":"uL"}},"expr":"total / vol","display_unit":"cells/mL"}`,
			want: "240000",
		},
	} {
		out, err := ct.InvokableRun(ctx, tc.args)
		if err != nil {
			t.Fatalf("%s failed: %v", tc.name, err)
		}
		if !strings.Contains(out, tc.want) {
			t.Fatalf("%s expected %q in output, got %s", tc.name, tc.want, out)
		}
	}
}

func TestAlwaysAskEditGatesAllWriteTools(t *testing.T) {
	vault, docPath, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	verifyRejectsInterrupt := func(name string, tc schema.ToolCall) {
		t.Helper()
		before, _ := os.ReadFile(docPath)
		beforeWrites := gate.DiskWrites
		docClean, err := tx.OpenLiveDocument(docPath)
		if err != nil {
			t.Fatal(err)
		}
		llm := &scriptedModel{steps: []*schema.Message{
			schema.AssistantMessage("", []schema.ToolCall{tc}),
			schema.AssistantMessage("stopped", nil),
		}}
		h, err := NewScientificHarness(ctx, HarnessConfig{
			VaultRoot: vault, SessionID: "s-ask-" + name, Model: llm, Doc: docClean, Gate: gate, Router: router,
			AlwaysAskEdit: true,
			ACIMode:       ACIAll,
		})
		if err != nil {
			t.Fatalf("%s NewScientificHarness: %v", name, err)
		}
		out1, err := h.RunTurn(ctx, "ask-"+name, []*schema.Message{schema.UserMessage("do " + name)}, time.Now())
		if err != nil {
			t.Fatalf("%s RunTurn err: %v", name, err)
		}
		if out1.Checkpoint == nil || out1.Checkpoint.InterruptID == "" {
			t.Fatalf("%s expected unified approval checkpoint when AlwaysAskEdit=true", name)
		}
		out2, err := h.ResumeTurn(ctx, "ask-"+name+"-resume", out1.Checkpoint, false, time.Now())
		if err != nil {
			t.Fatalf("%s ResumeTurn err: %v", name, err)
		}
		if out2.Checkpoint != nil {
			t.Fatalf("%s unexpected second checkpoint: %+v", name, out2.Checkpoint)
		}
		if gate.DiskWrites != beforeWrites {
			t.Fatalf("%s expected 0 disk writes on decline, delta=%d", name, gate.DiskWrites-beforeWrites)
		}
		after, _ := os.ReadFile(docPath)
		if string(after) != string(before) {
			t.Fatalf("%s mutated document despite approval decline", name)
		}
	}

	verifyRejectsInterrupt("eval_native_shell", schema.ToolCall{
		ID: "t1", Function: schema.FunctionCall{
			Name:      "eval",
			Arguments: `{"runtime":"shell","code":"echo hello"}`,
		},
	})
	verifyRejectsInterrupt("edit_insert_component", schema.ToolCall{
		ID: "t2", Function: schema.FunctionCall{
			Name:      "edit",
			Arguments: `{"action":"insert","kind":"timer","title":"Incubation","props":{"mode":"countdown","duration":{"value":15,"unit":"min"}}}`,
		},
	})
	verifyRejectsInterrupt("ask_user_prompt", schema.ToolCall{
		ID: "t3", Function: schema.FunctionCall{
			Name:      "ask_user",
			Arguments: `{"question":"Proceed with 24-well layout?","options":["Yes","No"]}`,
		},
	})
	editArgs, _ := json.Marshal(map[string]any{
		"uri":             "vault://exp.asterml",
		"expected_hash":   doc.DiskHash,
		"idempotency_key": "idem-ask-edit",
		"ops":             []map[string]any{{"TargetBlockID": "calc-1", "Field": "replicates", "Value": "6"}},
	})
	verifyRejectsInterrupt("edit", schema.ToolCall{
		ID: "t4", Function: schema.FunctionCall{
			Name:      "edit",
			Arguments: string(editArgs),
		},
	})
}

func TestModeLabShieldBlocksAllACIWriteTools(t *testing.T) {
	_, docPath, doc, gate, _ := setupRuntimeEnv(t)
	ctx := context.Background()
	gate.ModeLab = true
	before, _ := os.ReadFile(docPath)

	svc := aci.NewService(aci.Config{
		Doc:  doc,
		Gate: gate,
	})
	tools := aci.BuildTools(svc, nil)
	byName := map[string]tool.InvokableTool{}
	for _, tl := range tools {
		info, _ := tl.Info(ctx)
		if inv, ok := tl.(tool.InvokableTool); ok {
			byName[info.Name] = inv
		}
	}

	writeCases := []struct {
		name string
		args string
	}{
		{"insert_component", `{"kind":"timer","title":"Blocked Timer","duration":"5m"}`},
		{"create_plate", `{"title":"Blocked Plate","format":24,"groups":[{"name":"Ctrl","role":"vehicle","independent_n":3,"technical_repeats":2}]}`},
		{"assign_samples", `{"plate_id":"p1","group_id":"g1","wells":["A1"]}`},
		{"update_component", `{"object_id":"calc-1","patch":{"title":"Blocked"}}`},
		{"prepare_solution", `{"mode":"ratio_dilution","ratio_denom":100,"final_volume":2000,"final_volume_unit":"uL","commit":true}`},
		{"calculate_seeding", `{"target_cells_per_well":50000,"volume_per_well_ul":100,"target_well_count":24,"actual_stock_cells_per_ml":1500000,"commit":true}`},
		{"serial_dilution", `{"top_conc":100,"conc_unit":"ug/mL","dilution_factor":2,"steps":6,"well_volume_ul":100,"commit":true}`},
		{"fit_standard_curve", `{"model":"ols","standards":[{"conc":0,"signal":0.1},{"conc":100,"signal":1.1}],"commit":true}`},
	}
	for _, tc := range writeCases {
		tl := byName[tc.name]
		if tl == nil {
			t.Fatalf("missing tool %q", tc.name)
		}
		out, err := tl.InvokableRun(ctx, tc.args)
		if err == nil && !strings.Contains(out, "MODE_BLOCKED") && !strings.Contains(out, "ModeLab") && !errors.Is(err, tx.ErrModeLabShield) {
			t.Fatalf("%s unexpectedly allowed in ModeLab: out=%s", tc.name, out)
		}
	}
	commitResp := svc.CommitDraftWidget(ctx, "d1", "")
	if commitResp.OK || commitResp.Error == nil || commitResp.Error.Code != "MODE_BLOCKED" {
		t.Fatalf("expected CommitDraftWidget blocked by MODE_BLOCKED in ModeLab, got %+v", commitResp)
	}
	after, _ := os.ReadFile(docPath)
	if string(after) != string(before) {
		t.Fatalf("ModeLab mutated disk")
	}
}

func TestModelProfileBudgetsWiredIntoSessionAndGuards(t *testing.T) {
	vault, _, doc, gate, router := setupRuntimeEnv(t)
	ctx := context.Background()

	prof := model.ModelProfile{
		Name:                  "test-compact-profile",
		Dialect:               model.DialectOpenAI,
		ContextWindow:         32000,
		CompactThresholdRatio: 0.5,
	}
	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot:    vault,
		SessionID:    "s-profile",
		DocID:        "exp-prof",
		Goal:         "verify profile budgets",
		Model:        &scriptedModel{},
		Doc:          doc,
		Gate:         gate,
		Router:       router,
		ModelProfile: &prof,
	})
	if err != nil {
		t.Fatalf("OpenSession with ModelProfile: %v", err)
	}
	defer sess.Close()

	if sess.Harness == nil || sess.Harness.Budget == nil {
		t.Fatal("expected Harness.Budget initialized")
	}
	// Default MaxSessionTokens == 0 (unlimited cumulative multi-turn billing):
	// accumulating 40k billing tokens on a 32k context window must NOT lock out tools.
	for i := 0; i < 40; i++ {
		if w, ex := sess.Harness.Budget.RecordTokens(1000); w || ex {
			t.Fatalf("expected default MaxSessionTokens=0 to stay unlimited at %dk tokens, got warn=%v exceeded=%v", i+1, w, ex)
		}
	}

	// Explicit MaxSessionTokens > 0 must still honor CompactThresholdRatio warning and hard cap.
	sessCap, err := OpenSession(ctx, SessionConfig{
		VaultRoot:        vault,
		SessionID:        "s-profile-cap",
		DocID:            "exp-prof",
		Goal:             "verify explicit session token budget",
		Model:            &scriptedModel{},
		Doc:              doc,
		Gate:             gate,
		Router:           router,
		ModelProfile:     &prof,
		MaxSessionTokens: 32000,
	})
	if err != nil {
		t.Fatalf("OpenSession with explicit MaxSessionTokens: %v", err)
	}
	defer sessCap.Close()

	warn := false
	exceeded := false
	for i := 0; i < 40; i++ {
		w, ex := sessCap.Harness.Budget.RecordTokens(1000)
		if w {
			warn = true
		}
		if ex {
			exceeded = true
			break
		}
	}
	if !warn || !exceeded {
		t.Fatalf("expected explicit MaxSessionTokens=32000 to warn and eventually exceed within 40k tokens, got warn=%v exceeded=%v", warn, exceeded)
	}
}
