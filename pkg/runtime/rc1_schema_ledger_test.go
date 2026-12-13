package runtime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/control"
	astercorehost "github.com/LLLin000/AsterNous/pkg/host/astercore"
	"github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type capturingScriptedModel struct {
	onGenerate func([]*schema.Message) *schema.Message
}

func (m *capturingScriptedModel) Generate(_ context.Context, msgs []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	return m.onGenerate(msgs), nil
}

func (m *capturingScriptedModel) Stream(ctx context.Context, msgs []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, msgs, opts...)
	if err != nil {
		return nil, err
	}
	sr, sw := schema.Pipe[*schema.Message](1)
	sw.Send(msg, nil)
	sw.Close()
	return sr, nil
}

func (m *capturingScriptedModel) WithTools(_ []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return m, nil
}

func TestRC1_VizToolSchemaAcrossDialects(t *testing.T) {
	ctx := context.Background()
	vt := NewVizTool(nil)
	info, err := vt.Info(ctx)
	if err != nil {
		t.Fatalf("VizTool.Info: %v", err)
	}
	js, err := info.ParamsOneOf.ToJSONSchema()
	if err != nil {
		t.Fatalf("ToJSONSchema: %v", err)
	}
	rawJS, err := json.Marshal(js)
	if err != nil {
		t.Fatalf("Marshal JSONSchema: %v", err)
	}
	requiredKeys := []string{
		`"components"`,
		`"data"`,
		`"shapes"`,
		`"scale_mode"`,
		`"density"`,
		`"abstraction"`,
		`"bindings"`,
		`"state"`,
	}
	for _, key := range requiredKeys {
		if !strings.Contains(string(rawJS), key) {
			t.Fatalf("VizTool ToJSONSchema missing %s", key)
		}
	}

	dialects := []struct {
		dialect model.Dialect
		resp    string
	}{
		{
			dialect: model.DialectOpenAI,
			resp:    `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`,
		},
		{
			dialect: model.DialectAnthropic,
			resp:    `{"content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn"}`,
		},
		{
			dialect: model.DialectGemini,
			resp:    `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`,
		},
	}

	for _, tc := range dialects {
		t.Run(string(tc.dialect), func(t *testing.T) {
			var captured string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				captured = string(b)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.resp))
			}))
			defer srv.Close()

			adapter, err := model.NewAdapter(model.Config{
				Dialect:    tc.dialect,
				BaseURL:    srv.URL,
				APIKey:     "test-key",
				Model:      "test-model",
				HTTPClient: srv.Client(),
			})
			if err != nil {
				t.Fatalf("NewAdapter(%s): %v", tc.dialect, err)
			}
			withTools, err := adapter.WithTools([]*schema.ToolInfo{info})
			if err != nil {
				t.Fatalf("WithTools(%s): %v", tc.dialect, err)
			}
			if _, err := withTools.Generate(ctx, []*schema.Message{schema.UserMessage("hello")}); err != nil {
				t.Fatalf("Generate(%s): %v", tc.dialect, err)
			}
			for _, key := range requiredKeys {
				if !strings.Contains(captured, key) {
					t.Fatalf("%s serialized tool payload missing %s", tc.dialect, key)
				}
			}
		})
	}
}

func TestRC1_VizStrictSchemaErrorAndCatalog(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	docPath := filepath.Join(dir, "exp.asterml")
	if err := os.WriteFile(docPath, []byte("---\nasterml: \"2.1\"\nkind: experiment\nid: exp-rc1\ntitle: RC1\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate := tx.NewHarnessGate(dir, nil)
	h := astercorehost.NewHost(doc, gate)
	vt := &VizTool{Viz: h.Viz}

	catOut, err := vt.InvokableRun(ctx, `{"action":"catalog"}`)
	if err != nil {
		t.Fatalf("catalog: %v", err)
	}
	if !strings.Contains(catOut, `"components"`) || !strings.Contains(catOut, `"doc_modules"`) || !strings.Contains(catOut, `"plate_grid"`) {
		t.Fatalf("unexpected catalog output: %s", catOut)
	}

	schemaOut, err := vt.InvokableRun(ctx, `{"action":"schema"}`)
	if err != nil {
		t.Fatalf("schema: %v", err)
	}
	if !strings.Contains(schemaOut, `"components"`) || !strings.Contains(schemaOut, `"scale_mode"`) {
		t.Fatalf("unexpected scene schema output: %s", schemaOut)
	}

	compSchema, err := vt.InvokableRun(ctx, `{"action":"schema","component":"plate_grid"}`)
	if err != nil {
		t.Fatalf("component schema: %v", err)
	}
	if !strings.Contains(compSchema, `"plate_grid"`) {
		t.Fatalf("unexpected plate_grid schema: %s", compSchema)
	}

	// Invalid component type should trigger [VIZ_SCHEMA_ERROR] from ValidateSceneSpecStrict.
	invalidSpec := `{"action":"compose","scene_id":"bad1","spec":{"id":"bad1","title":"Bad","root":"r1","components":[{"id":"r1","type":"nonexistent_widget_xyz"}]}}`
	_, err = vt.InvokableRun(ctx, invalidSpec)
	if err == nil || !strings.Contains(err.Error(), "[VIZ_SCHEMA_ERROR]") || !strings.Contains(err.Error(), "hint:") {
		t.Fatalf("expected [VIZ_SCHEMA_ERROR] with hint, got: %v", err)
	}

	// Data-only spec passes the non-empty spec probe.
	dataSpec := `{"action":"compose","scene_id":"data1","spec":{"id":"data1","title":"Data Only","data":[{"id":"d1","kind":"table","columns":["a"],"rows":[[1]]}]}}`
	if _, err := vt.InvokableRun(ctx, dataSpec); err != nil && strings.Contains(err.Error(), "compose spec must declare at least one") {
		t.Fatalf("data-only spec rejected by empty-spec probe: %v", err)
	}
}

func TestRC1_LedgerToolingTailReminderAndMutateSceneRestart(t *testing.T) {
	ctx := context.Background()
	vault := t.TempDir()
	docPath := filepath.Join(vault, "exp.asterml")
	docSrc := `---
asterml: "2.1"
kind: experiment
id: exp-rc1
title: RC1 Ledger & Scene
---

` + "```step\nid: s1\ntitle: Step 1\n```\n"
	if err := os.WriteFile(docPath, []byte(docSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate := tx.NewHarnessGate(vault, nil)
	h := astercorehost.NewHost(doc, gate)

	var seenPrompt string
	lm := &capturingScriptedModel{
		onGenerate: func(msgs []*schema.Message) *schema.Message {
			if len(msgs) > 0 {
				seenPrompt = msgs[len(msgs)-1].Content
			}
			return schema.AssistantMessage("acknowledged", nil)
		},
	}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault,
		SessionID: "rc1-sess",
		DocID:     "exp-rc1",
		Goal:      "Validate Wave 2B ledger and scene mutation",
		Model:     lm,
		Host:      h,
		Doc:       doc,
		Gate:      gate,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}

	evCh, unsub := sess.Harness.Bus.Subscribe(16)
	defer unsub()

	readTool := &ReadTool{WorkspaceLedger: sess.Workspace}
	editTool := &EditTool{WorkspaceLedger: sess.Workspace, Telemetry: sess.Harness.telemetry}

	// Upsert all 7 active state kinds via edit("ledger://current") without expected_hash or approval modal.
	upsertArgs := `{
		"uri": "ledger://current",
		"ops": [
			{"command_id": "ledger.upsert", "args": {"id": "f1", "kind": "ConfirmedFact", "summary": "Cells seeded at 1e5/well"}},
			{"command_id": "ledger.upsert", "args": {"id": "c1", "kind": "UserConstraint", "summary": "Max 5 mL total volume", "linked_block_id": "s1"}},
			{"command_id": "ledger.upsert", "args": {"id": "e1", "kind": "EvidenceRef", "summary": "PMID 123456 uses 10% FBS", "source_uri": "pmid://123456"}},
			{"command_id": "ledger.upsert", "args": {"id": "o1", "kind": "CandidateOption", "summary": "Try 24-well plate"}},
			{"command_id": "ledger.upsert", "args": {"id": "d1", "kind": "ConfirmedDecision", "summary": "Use 96-well plate"}},
			{"command_id": "ledger.upsert", "args": {"id": "q1", "kind": "OpenQuestion", "summary": "Confirm incubation temp"}},
			{"command_id": "ledger.upsert", "args": {"id": "q2", "kind": "OpenQuestion", "summary": "Confirm antibody lot"}},
			{"command_id": "ledger.upsert", "args": {"id": "r1", "kind": "RejectedOption", "summary": "Skip 6-well format"}}
		]
	}`
	if _, err := editTool.InvokableRun(ctx, upsertArgs); err != nil {
		t.Fatalf("ledger.upsert: %v", err)
	}

	// Resolve q2 and remove o1.
	resolveArgs := `{
		"uri": "ledger://current",
		"ops": [
			{"command_id": "ledger.resolve", "args": {"id": "q2"}},
			{"command_id": "ledger.remove", "args": {"id": "o1"}}
		]
	}`
	if _, err := editTool.InvokableRun(ctx, resolveArgs); err != nil {
		t.Fatalf("ledger.resolve/remove: %v", err)
	}

	// Verify EventLedgerUpdated was published.
	sawLedgerEvent := false
	for len(evCh) > 0 {
		ev := <-evCh
		if ev.Kind == control.EventLedgerUpdated && strings.Contains(ev.LedgerJSON, "Use 96-well plate") {
			sawLedgerEvent = true
		}
	}
	if !sawLedgerEvent {
		t.Fatalf("expected EventLedgerUpdated on EventBus")
	}

	// Verify read("ledger://current") and filtered views.
	curOut, err := readTool.InvokableRun(ctx, `{"uri":"ledger://current"}`)
	if err != nil || !strings.Contains(curOut, "Cells seeded at 1e5/well") || strings.Contains(curOut, "Try 24-well plate") {
		t.Fatalf("read ledger://current unexpected: err=%v out=%s", err, curOut)
	}
	decOut, err := readTool.InvokableRun(ctx, `{"uri":"ledger://decisions"}`)
	if err != nil || !strings.Contains(decOut, "Use 96-well plate") {
		t.Fatalf("read ledger://decisions unexpected: err=%v out=%s", err, decOut)
	}

	// Verify BuildTailReminder includes active states and skips resolved q2 / removed o1.
	tail, _, err := BuildTailReminder(sess.Workspace, doc, "")
	if err != nil {
		t.Fatalf("BuildTailReminder: %v", err)
	}
	for _, want := range []string{
		"Cells seeded at 1e5/well",
		"Max 5 mL total volume",
		"PMID 123456 uses 10% FBS",
		"Use 96-well plate",
		"Confirm incubation temp",
		"Skip 6-well format",
		"[block:s1]",
	} {
		if !strings.Contains(tail, want) {
			t.Fatalf("tail reminder missing %q:\n%s", want, tail)
		}
	}
	if strings.Contains(tail, "Confirm antibody lot") || strings.Contains(tail, "Try 24-well plate") {
		t.Fatalf("tail reminder should exclude resolved/removed entries:\n%s", tail)
	}

	// Compose a scene and mutate it via Session.MutateScene.
	mutatedSpec := []byte(`{"id":"sc1","title":"Mutated Dilution","inputs":[{"id":"v","label":"Vol","value":250,"unit":"uL"}],"derived":[{"id":"tot","label":"Tot","expr":"2 * v","unit":"uL"}]}`)
	mutOut, err := sess.MutateScene("sc1", mutatedSpec)
	if err != nil || !strings.Contains(mutOut, `"formatted": "500 uL"`) {
		t.Fatalf("MutateScene failed: err=%v out=%s", err, mutOut)
	}
	sawSceneEvent := false
	for len(evCh) > 0 {
		ev := <-evCh
		if ev.Kind == control.EventSceneUpdated && ev.SceneID == "sc1" && strings.Contains(ev.SceneJSON, `"formatted": "500 uL"`) {
			sawSceneEvent = true
		}
	}
	if !sawSceneEvent {
		t.Fatalf("expected EventSceneUpdated after MutateScene")
	}
	sess.Close()

	// Reopen session from disk and verify restart persistence + next-turn visibility.
	doc2, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate2 := tx.NewHarnessGate(vault, nil)
	h2 := astercorehost.NewHost(doc2, gate2)
	sess2, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault,
		SessionID: "rc1-sess",
		DocID:     "exp-rc1",
		Model:     lm,
		Host:      h2,
		Doc:       doc2,
		Gate:      gate2,
	})
	if err != nil {
		t.Fatalf("reopen OpenSession: %v", err)
	}
	defer sess2.Close()

	if snap := sess2.LedgerSnapshot(); len(snap) == 0 {
		t.Fatalf("expected persisted ledger entries after restart")
	}
	compiled, err := sess2.CompileSceneToAsterML("sc1")
	if err != nil || !strings.Contains(compiled, "Mutated Dilution") || !strings.Contains(compiled, "250") {
		t.Fatalf("expected mutated scene persisted across restart, err=%v compiled=%s", err, compiled)
	}
	if _, err := sess2.Send(ctx, "next turn check", ""); err != nil {
		t.Fatalf("sess2.Send: %v", err)
	}
	if !strings.Contains(seenPrompt, "Use 96-well plate") || !strings.Contains(seenPrompt, "Cells seeded at 1e5/well") {
		t.Fatalf("expected persisted ledger entries injected into next turn prompt, got:\n%s", seenPrompt)
	}
}
