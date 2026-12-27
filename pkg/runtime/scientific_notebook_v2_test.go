package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/compaction"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/source"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func TestScientificNotebookV2_PromptsHelpAndMDParity(t *testing.T) {
	// 1. Static L0 prompt stays <= 1600 B and aligns with .md-first + <step> + duration + experiment_ref.
	prefix := BuildStaticPrefixWithACI("")
	if len(prefix) > 1600 {
		t.Fatalf("L0 static prefix exceeds 1600B budget (%d bytes):\n%s", len(prefix), prefix)
	}
	if est := compaction.EstimateRawTokens(nil, prefix); est > 450 {
		t.Fatalf("L0 static prefix exceeds 450 est tokens (%d):\n%s", est, prefix)
	}
	for _, want := range []string{
		".md",
		"<step",
		"duration",
		"experiment_ref",
		`read("help://cards")`,
		`read("help://uris")`,
		`read("help://edit")`,
	} {
		if !strings.Contains(prefix, want) {
			t.Errorf("BuildStaticPrefixWithACI missing %q:\n%s", want, prefix)
		}
	}
	const retiredExt = "." + "asterml"
	if strings.Contains(strings.ToLower(prefix), retiredExt) {
		t.Errorf("BuildStaticPrefixWithACI must not mention retired extension:\n%s", prefix)
	}

	// 2. help://cards, help://uris, help://edit, and help://actions/calendar all reflect pure .md + <step> + duration + experiment_ref.
	rt := &ReadTool{}
	ctx := context.Background()
	cardsOut, err := rt.InvokableRun(ctx, `{"uri":"help://cards"}`)
	if err != nil {
		t.Fatalf("help://cards failed: %v", err)
	}
	for _, want := range []string{".md", "<step", "duration"} {
		if !strings.Contains(cardsOut, want) {
			t.Errorf("help://cards missing %q: %s", want, cardsOut)
		}
	}
	if strings.Contains(strings.ToLower(cardsOut), retiredExt) {
		t.Errorf("help://cards must not mention retired extension: %s", cardsOut)
	}

	urisOut, err := rt.InvokableRun(ctx, `{"uri":"help://uris"}`)
	if err != nil {
		t.Fatalf("help://uris failed: %v", err)
	}
	for _, want := range []string{".md", "experiment_ref", "<step>"} {
		if !strings.Contains(urisOut, want) {
			t.Errorf("help://uris missing %q: %s", want, urisOut)
		}
	}
	if strings.Contains(strings.ToLower(urisOut), retiredExt) {
		t.Errorf("help://uris must not mention retired extension: %s", urisOut)
	}

	editOut, err := rt.InvokableRun(ctx, `{"uri":"help://edit"}`)
	if err != nil {
		t.Fatalf("help://edit failed: %v", err)
	}
	for _, want := range []string{".md", "<step", "duration", "experiment_ref"} {
		if !strings.Contains(editOut, want) {
			t.Errorf("help://edit missing %q: %s", want, editOut)
		}
	}
	if strings.Contains(strings.ToLower(editOut), retiredExt) {
		t.Errorf("help://edit must not mention retired extension: %s", editOut)
	}

	calActOut, err := rt.InvokableRun(ctx, `{"uri":"help://actions/calendar"}`)
	if err != nil {
		t.Fatalf("help://actions/calendar failed: %v", err)
	}
	if !strings.Contains(calActOut, "experiment_ref") || !strings.Contains(calActOut, "<step>") {
		t.Errorf("help://actions/calendar must document experiment_ref appending <step>: %s", calActOut)
	}

	// 3. Vault .md file read & edit (hashlines, vault://file/<path>, replace edit).
	vault := t.TempDir()
	mdPath := filepath.Join(vault, "hydrogel.md")
	initialMD := "---\ntitle: Hydrogel Gelation\ndate: \"2026-12-26\"\nduration: 14d\n---\n# Hydrogel Study\n\n<step day=\"0\" at=\"09:00\" duration=\"30m\" mode=\"hands_on\">\nMix GelMA 5% w/v.\n</step>\n"
	if err := os.WriteFile(mdPath, []byte(initialMD), 0o644); err != nil {
		t.Fatal(err)
	}

	readWithRouter := &ReadTool{Router: source.NewRouter(source.RouterConfig{VaultRoot: vault})}
	for _, uri := range []string{"vault://hydrogel.md", "vault://file/hydrogel.md"} {
		got, err := readWithRouter.InvokableRun(ctx, `{"uri":"`+uri+`"}`)
		if err != nil {
			t.Fatalf("read(%s) failed: %v", uri, err)
		}
		if !strings.Contains(got, `"hashline_tag"`) || !strings.Contains(got, `"hashlines"`) || !strings.Contains(got, "Mix GelMA 5% w/v.") {
			t.Fatalf("read(%s) missing hashline enrichment or content: %s", uri, got)
		}
	}

	et := &EditTool{}
	cfg := HarnessConfig{VaultRoot: vault}
	pw, err := prepareOMPEdit(et, "call-md-1", `{"uri":"vault://file/hydrogel.md","old_text":"Mix GelMA 5% w/v.","new_text":"Mix GelMA 7.5% w/v."}`, ompEditArgs{
		URI:     "vault://file/hydrogel.md",
		OldText: strPtr("Mix GelMA 5% w/v."),
		NewText: strPtr("Mix GelMA 7.5% w/v."),
	}, cfg)
	if err != nil {
		t.Fatalf("prepareOMPEdit on vault://file/hydrogel.md failed: %v", err)
	}
	if _, err := commitOMPEdit(et, pw, cfg); err != nil {
		t.Fatalf("commitOMPEdit on vault://file/hydrogel.md failed: %v", err)
	}
	updated, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(updated), "Mix GelMA 7.5% w/v.") {
		t.Fatalf("expected updated .md content, got:\n%s", string(updated))
	}
}

func strPtr(s string) *string { return &s }

// TestScientificNotebookV2_ThreeStrikeWrapUpSuppressesDoomBanner verifies that when
// the 3-strike [INVALID_ARGS] circuit breaker triggers and forced wrap-up produces
// an honest assistant reply, EventDoomLoopTriggered is NOT emitted on EventBus.
func TestScientificNotebookV2_ThreeStrikeWrapUpSuppressesDoomBanner(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	docPath := filepath.Join(tmp, "protocol.md")
	if err := os.WriteFile(docPath, []byte("# Protocol\nreplicates: 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate := tx.NewHarnessGate(tmp, nil)

	var (
		mu    sync.Mutex
		calls int
	)
	typos := []string{
		`{"uri":"asterml://current","edits":[{"old_text":"replicates: 3","bad1":"replicates: 4"}]}`,
		`{"uri":"asterml://current","edits":[{"old_text":"replicates: 3","bad2":"replicates: 4"}]}`,
		`{"uri":"asterml://current","edits":[{"old_text":"replicates: 3","bad3":"replicates: 4"}]}`,
	}
	m := &hookScriptModel{
		handler: func(_ int, msgs []*schema.Message) *schema.Message {
			mu.Lock()
			calls++
			cur := calls
			mu.Unlock()
			for _, msg := range msgs {
				if msg != nil && msg.Role == schema.User && strings.Contains(msg.Content, "Repeated [INVALID_ARGS] schema errors triggered the circuit breaker") {
					return schema.AssistantMessage("已停止重复尝试编辑，请确认目标字段后我再更新。", nil)
				}
			}
			if cur <= len(typos) {
				return schema.AssistantMessage("", []schema.ToolCall{{
					ID:   "call-cb-" + string(rune('0'+cur)),
					Type: "function",
					Function: schema.FunctionCall{
						Name:      "edit",
						Arguments: typos[cur-1],
					},
				}})
			}
			return schema.AssistantMessage("done", nil)
		},
	}

	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot:     tmp,
		SessionID:     "sess-cb-clean-wrapup",
		DocID:         "protocol",
		Model:         m,
		Doc:           doc,
		Gate:          gate,
		MaxIterations: 12,
		MaxToolSteps:  20,
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()

	evCh, unsub := sess.Harness.Bus.Subscribe(64)
	defer unsub()

	res, err := sess.Send(ctx, "请把 replicates 改成 4", "")
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if !strings.Contains(res.Text, "已停止重复尝试编辑") {
		t.Fatalf("expected honest wrap-up reply, got %q", res.Text)
	}

	// Drain EventBus and confirm ZERO EventDoomLoopTriggered was published when wrap-up succeeded!
	for {
		select {
		case ev := <-evCh:
			if ev.Kind == control.EventDoomLoopTriggered {
				t.Fatalf("EventDoomLoopTriggered MUST NOT fire when 3-strike forced wrap-up succeeds cleanly: %+v", ev)
			}
		default:
			return
		}
	}
}
