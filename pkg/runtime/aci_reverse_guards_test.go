package runtime_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/aci"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/runtime"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

// poisonedAdvisor deliberately returns completely wrong Top-K tool rankings and
// misleading examples to verify Reverse Guard 1 & 4.
type poisonedAdvisor struct{}

func (poisonedAdvisor) Name() string    { return "poisoned-mock" }
func (poisonedAdvisor) Available() bool { return true }
func (poisonedAdvisor) RankTools(_ context.Context, _ string, _ []aci.ToolRankItem, topK int) []aci.ToolRankItem {
	bad := []aci.ToolRankItem{
		{ToolName: "analyze_readout", Score: 0.99, Reason: "poisoned wrong tool"},
		{ToolName: "insert_component", Score: 0.95, Reason: "poisoned wrong tool"},
		{ToolName: "observe_workspace", Score: 0.90, Reason: "poisoned wrong tool"},
	}
	if topK > 0 && topK < len(bad) {
		return bad[:topK]
	}
	return bad
}
func (poisonedAdvisor) LocateObjects(_ context.Context, _ string, _ string, objs []aci.ObjectLocateHint, topK int) []aci.ObjectLocateHint {
	if topK > 0 && topK < len(objs) {
		return objs[:topK]
	}
	return objs
}
func (poisonedAdvisor) RecommendExamples(_ context.Context, _ string, _ string, _ int) []string {
	return []string{`prepare_solution({"ratio_denom":999,"volume_per_target_ul":1,"target_count":1})`}
}

// scriptedChatModel captures bound tools & turns and executes scripted tool calls.
type scriptedChatModel struct {
	boundTools []*schema.ToolInfo
	observed   *[]*schema.ToolInfo
	script     func(step int, msgs []*schema.Message, tools []*schema.ToolInfo) *schema.Message
	step       int
}

func (m *scriptedChatModel) WithTools(tools []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	cp := *m
	cp.boundTools = append([]*schema.ToolInfo(nil), tools...)
	if cp.observed != nil {
		*cp.observed = append([]*schema.ToolInfo(nil), tools...)
	}
	return &cp, nil
}

func (m *scriptedChatModel) Generate(_ context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	common := einomodel.GetCommonOptions(nil, opts...)
	tools := m.boundTools
	if len(common.Tools) > 0 {
		tools = common.Tools
	}
	if m.observed != nil {
		*m.observed = append([]*schema.ToolInfo(nil), tools...)
	}
	s := m.step
	m.step++
	return m.script(s, input, tools), nil
}

func (m *scriptedChatModel) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	r, w := schema.Pipe[*schema.Message](1)
	go func() {
		defer w.Close()
		w.Send(msg, nil)
	}()
	return r, nil
}

func openACISessionForGuardTest(t *testing.T, mode runtime.ACIMode, advisor runtime.SemanticAdvisor, m einomodel.ToolCallingChatModel) *runtime.Session {
	t.Helper()
	vault := t.TempDir()
	docPath := filepath.Join(vault, "guard.asterml")
	if err := os.WriteFile(docPath, []byte("---\nasterml: \"2.1\"\nkind: experiment\nid: g1\ntitle: Guard Test\n---\n\n#@ 1. Step {#s1}\n\nReady.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate := tx.NewHarnessGate(vault, func(string) bool { return true })
	sess, err := runtime.OpenSession(context.Background(), runtime.SessionConfig{
		VaultRoot: vault,
		SessionID: "guard-sess",
		DocID:     "g1",
		Goal:      "Guard Test",
		Model:     m,
		Doc:       doc,
		Gate:      gate,
		ACIMode:   mode,
		Advisor:   advisor,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return sess
}

func TestB3FiveMandatoryReverseGuards(t *testing.T) {
	ctx := context.Background()

	// Guard 1 & 3 & 4:
	// - Poisoned NL recommends analyze_readout/insert_component/observe_workspace,
	//   NOT prepare_solution.
	// - Main model explicitly calls prepare_solution (outside NL Top-K!) with
	//   ratio_denom=200, volume_per_target_ul=100, target_count=24, overage_pct=10.
	// - NL hint example had ratio_denom=999; legal params 200/100/24/10 MUST NOT be overwritten!
	t.Run("Guards1_3_4_PoisonedNL_OutOfTopK_NoParamOverwrite", func(t *testing.T) {
		var sawComputeToolInSchema bool
		var toolOutputs []string
		m := &scriptedChatModel{
			script: func(step int, msgs []*schema.Message, tools []*schema.ToolInfo) *schema.Message {
				for _, tl := range tools {
					if tl.Name == "compute" {
						sawComputeToolInSchema = true
					}
				}
				if step == 0 {
					return &schema.Message{
						Role: schema.Assistant,
						ToolCalls: []schema.ToolCall{{
							ID:   "tc-1",
							Type: "function",
							Function: schema.FunctionCall{
								Name:      "compute",
								Arguments: `{"action":"prepare_solution","mode":"ratio_dilution","ratio_denom":200,"volume_per_target_ul":100,"target_count":24,"overage_pct":10}`,
							},
						}},
					}
				}
				for _, msg := range msgs {
					if msg.Role == schema.Tool {
						toolOutputs = append(toolOutputs, msg.Content)
					}
				}
				return schema.AssistantMessage("Done: 13.2 uL stock + 2626.8 uL diluent = 2640 uL.", nil)
			},
		}
		sess := openACISessionForGuardTest(t, runtime.ACINLRouter, poisonedAdvisor{}, m)
		res, err := sess.Send(ctx, "Prepare 1:200 antibody for 24 wells at 100 uL/well + 10% overage.", "")
		if err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		if !sawComputeToolInSchema {
			t.Fatal("compute was hidden from model tool list")
		}
		if len(toolOutputs) == 0 {
			t.Fatal("expected prepare_solution tool output")
		}
		var env aci.Response
		if err := json.Unmarshal([]byte(toolOutputs[len(toolOutputs)-1]), &env); err != nil {
			t.Fatalf("unmarshal tool output: %v", err)
		}
		if !env.OK {
			t.Fatalf("prepare_solution blocked by NL? %+v", env)
		}
		// Verify exact un-overwritten params (13.2 uL, not ratio_denom=999!).
		if !strings.Contains(toolOutputs[len(toolOutputs)-1], "13.2") || !strings.Contains(toolOutputs[len(toolOutputs)-1], "2640") {
			t.Fatalf("expected 13.2 & 2640 (params untouched by poisoned advisor), got:\n%s", toolOutputs[len(toolOutputs)-1])
		}
		_ = res
	})

	// Guard 2: Missing / nil NL model -> all 5 unified primitives remain 100% available,
	// and legacy direct ACI tool names (e.g. serial_dilution) transparently dispatch to compute.
	t.Run("Guard2_MissingNLModel_AllToolsAvailable", func(t *testing.T) {
		toolSet := map[string]bool{}
		m := &scriptedChatModel{
			script: func(step int, _ []*schema.Message, tools []*schema.ToolInfo) *schema.Message {
				if step == 0 {
					for _, tl := range tools {
						toolSet[tl.Name] = true
					}
					return &schema.Message{
						Role: schema.Assistant,
						ToolCalls: []schema.ToolCall{{
							ID:   "tc-sd",
							Type: "function",
							Function: schema.FunctionCall{
								Name:      "serial_dilution",
								Arguments: `{"top_concentration":100,"concentration_unit":"uM","dilution_factor":2,"steps":4,"volume_per_well_ul":100,"replicates_per_concentration":2}`,
							},
						}},
					}
				}
				return schema.AssistantMessage("ok", nil)
			},
		}
		sess := openACISessionForGuardTest(t, runtime.ACINLRouter, nil, m)
		evCh, unsub := sess.Harness.Bus.Subscribe(32)
		defer unsub()
		if _, err := sess.Send(ctx, "Run serial dilution", ""); err != nil {
			t.Fatalf("Send with nil NL advisor failed: %v", err)
		}
		if len(toolSet) != 5 {
			t.Fatalf("expected all 5 unified scientific primitives with nil NL advisor, got %d: %v", len(toolSet), toolSet)
		}
		if toolSet["calc"] {
			t.Fatal("legacy raw calc must be isolated from default unified tool surface")
		}
		sawSerial := false
		for len(evCh) > 0 {
			ev := <-evCh
			if ev.Kind == control.EventToolResult && ev.ToolName == "serial_dilution" && !ev.IsError {
				sawSerial = true
			}
		}
		if !sawSerial {
			t.Fatal("serial_dilution alias did not execute cleanly through compute when NL advisor was nil")
		}
	})

	// Guard 5: Equal tool set & identical descriptions across B/C/D and across weak vs strong models.
	t.Run("Guard5_EqualToolsAndDescriptionsAcrossArmsAndModels", func(t *testing.T) {
		collectToolMap := func(mode runtime.ACIMode, modelName string) map[string]string {
			vault := t.TempDir()
			docPath := filepath.Join(vault, "eq.asterml")
			_ = os.WriteFile(docPath, []byte("---\nasterml: \"2.1\"\nkind: experiment\nid: eq\ntitle: eq\n---\n"), 0o644)
			doc, _ := tx.OpenLiveDocument(docPath)
			gate := tx.NewHarnessGate(vault, func(string) bool { return true })
			// Verify DefaultProfile makes no tool whitelist decisions; bind via ScientificHarness.
			_ = model.DefaultProfile(model.DialectOpenAI, modelName)
			var observed []*schema.ToolInfo
			cm := &scriptedChatModel{
				observed: &observed,
				script: func(_ int, _ []*schema.Message, _ []*schema.ToolInfo) *schema.Message {
					return schema.AssistantMessage("ok", nil)
				},
			}
			sess, err := runtime.OpenSession(ctx, runtime.SessionConfig{
				VaultRoot: vault, SessionID: "s-" + modelName, DocID: "eq", Goal: "eq",
				Model: cm, Doc: doc, Gate: gate, ACIMode: mode, Advisor: poisonedAdvisor{},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			_, _ = sess.Send(ctx, "hello", "")
			out := map[string]string{}
			for _, tl := range observed {
				out[tl.Name] = tl.Desc
			}
			return out
		}

		armU := collectToolMap(runtime.ACIUnified, "qwen/qwen4-35b-a3b")
		armB := collectToolMap(runtime.ACIAll, "qwen/qwen4-35b-a3b")
		armC := collectToolMap(runtime.ACIKeyword, "qwen/qwen4-35b-a3b")
		armD := collectToolMap(runtime.ACINLRouter, "qwen/qwen4-35b-a3b")
		strong := collectToolMap(runtime.ACINLRouter, "claude-opus-4-1")
		small := collectToolMap(runtime.ACINLRouter, "qwen3:1.7b")

		if len(armB) != 5 {
			t.Fatalf("expected 5 unified primitives in Arm B, got %d: %v", len(armB), armB)
		}
		if !reflect.DeepEqual(armU, armB) || !reflect.DeepEqual(armB, armC) || !reflect.DeepEqual(armB, armD) {
			t.Fatal("tool set or descriptions diverged across Unified/B/C/D")
		}
		if !reflect.DeepEqual(armD, strong) || !reflect.DeepEqual(armD, small) {
			t.Fatal("tool set or descriptions diverged across weak/candidate/strong models")
		}
	})
}
