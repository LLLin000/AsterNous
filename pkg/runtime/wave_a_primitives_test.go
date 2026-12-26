package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LLLin000/AsterNous/pkg/host"
)

type fakeWorkspaceMutateHost struct {
	preparedURI string
	committed   bool
}

func (f *fakeWorkspaceMutateHost) ReadWorkspace(uri string, _ string, _, _ int) (string, error) {
	return `{"uri":"` + uri + `","items":["PBS"]}`, nil
}

func (f *fakeWorkspaceMutateHost) PrepareWorkspaceEdit(uri string, _ string) (string, bool, error) {
	f.preparedURI = uri
	return "--- a\n+++ b\n+added PBS 10x", false, nil
}

func (f *fakeWorkspaceMutateHost) CommitWorkspaceEdit(uri string, _ string) (string, error) {
	f.committed = true
	return `{"ok":true,"uri":"` + uri + `"}`, nil
}

func TestConvergedFourPlusOnePrimitivesAndSchemeRegistry(t *testing.T) {
	tmp := t.TempDir()
	ws := &fakeWorkspaceMutateHost{}
	h, err := NewScientificHarness(context.Background(), HarnessConfig{
		VaultRoot: tmp,
		Host:      &host.Host{Workspace: ws},
	})
	if err != nil {
		t.Fatalf("NewScientificHarness failed: %v", err)
	}

	if len(h.Tools) != 6 {
		t.Fatalf("expected exactly 6 converged primitives (read/edit/act/eval/delegate/ask_user), got %d", len(h.Tools))
	}
	got := map[string]LoopTool{}
	for _, tl := range h.Tools {
		got[tl.Name] = tl
	}
	for _, want := range []string{"read", "edit", "act", "eval", "delegate", "ask_user"} {
		if _, ok := got[want]; !ok {
			t.Fatalf("missing required converged primitive %q", want)
		}
	}
	for _, retired := range []string{"compute", "viz"} {
		if _, ok := got[retired]; ok {
			t.Fatalf("retired tool %q must not be present in LLM tool surface", retired)
		}
	}

	// Verify read("scheme://index") exposes registered AsterLab URI schemes.
	idxOut, err := got["read"].Run(context.Background(), "c1", `{"uri":"scheme://index"}`)
	if err != nil {
		t.Fatalf("read(scheme://index) failed: %v", err)
	}
	for _, scheme := range []string{"asterml", "pantry", "vivarium", "calendar", "timer", "run", "krt", "app", "cfg"} {
		if !strings.Contains(idxOut, `"`+scheme+`"`) {
			t.Errorf("scheme://index missing %q", scheme)
		}
	}

	// Read-only scheme must reject edits deterministically.
	if _, err := got["edit"].PrepareWrite(context.Background(), "c2", `{"uri":"doi://10.1038/test","props":{"x":1}}`); err == nil || !strings.Contains(err.Error(), "READ_ONLY_SCHEME") {
		t.Fatalf("expected READ_ONLY_SCHEME error for doi:// edit, got %v", err)
	}

	// Approval-tier workspace scheme (pantry://) prepares PendingWrite & commits symmetrically.
	pw, err := got["edit"].PrepareWrite(context.Background(), "c3", `{"uri":"pantry://pbs-10x","props":{"volume_ml":500}}`)
	if err != nil {
		t.Fatalf("pantry:// PrepareWrite failed: %v", err)
	}
	if pw == nil || pw.BlockedOutput != "" || ws.preparedURI != "pantry://pbs-10x" {
		t.Fatalf("expected pending approval write for pantry://, got pw=%+v", pw)
	}
	commitOut, err := got["edit"].CommitWrite(context.Background(), pw)
	if err != nil || !ws.committed || !strings.Contains(commitOut, "pantry://pbs-10x") {
		t.Fatalf("pantry:// CommitWrite failed: out=%q err=%v", commitOut, err)
	}

	// Auto-tier workspace scheme (timer://) executes immediately without approval friction.
	ws.committed = false
	pwAuto, err := got["edit"].PrepareWrite(context.Background(), "c4", `{"uri":"timer://step1","props":{"minutes":30}}`)
	if err != nil {
		t.Fatalf("timer:// PrepareWrite failed: %v", err)
	}
	if pwAuto == nil || pwAuto.BlockedOutput == "" || !ws.committed {
		t.Fatalf("expected auto-committed output for WriteTierAuto timer://, got pw=%+v", pwAuto)
	}
}

func TestEvalEmbeddedGojaAndMobilePolicy(t *testing.T) {
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "plate.csv"), []byte("well,od\nA1,0.5\nA2,0.7\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Embedded pure-Go JS execution (math + console.log + readVaultFile).
	evalTool := buildEvalTool(HarnessConfig{
		VaultRoot:  tmp,
		EvalPolicy: EvalPolicy{MobileMode: true, MaxTimeout: 5 * time.Second},
	})
	pw, err := evalTool.PrepareWrite(context.Background(), "e1", `{
		"runtime": "auto",
		"code": "const rows = readVaultFile('plate.csv').trim().split('\\n').slice(1); const vals = rows.map(r => parseFloat(r.split(',')[1])); const avg = vals.reduce((a,b)=>a+b,0)/vals.length; console.log('avg=' + avg.toFixed(2)); avg;"
	}`)
	if err != nil {
		t.Fatalf("goja eval failed: %v", err)
	}
	if pw == nil || pw.BlockedOutput == "" {
		t.Fatalf("expected immediate execution for goja sandbox, got %+v", pw)
	}
	var res EvalResult
	if err := json.Unmarshal([]byte(pw.BlockedOutput), &res); err != nil {
		t.Fatalf("decode EvalResult: %v (%s)", err, pw.BlockedOutput)
	}
	if !res.OK || res.Runtime != "js" || !strings.Contains(res.Stdout, "avg=0.60") || res.Value != "0.6" {
		t.Fatalf("unexpected goja result: %+v", res)
	}

	// 2. Mobile mode rejects native python cleanly.
	if _, err := evalTool.PrepareWrite(context.Background(), "e2", `{"runtime":"python","code":"print(1)"}`); err == nil || !strings.Contains(err.Error(), "MOBILE_EVAL_JS_ONLY") {
		t.Fatalf("expected MOBILE_EVAL_JS_ONLY on mobile python request, got %v", err)
	}

	// 3. Infinite loop is cleanly interrupted by timeout.
	if _, err := evalTool.PrepareWrite(context.Background(), "e3", `{"runtime":"js","timeout_sec":1,"code":"while(true){}"}`); err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("expected timeout interruption for infinite JS loop, got %v", err)
	}
}

func TestEvalDesktopNativePythonWithArtifactDiscovery(t *testing.T) {
	if findPythonBinary() == "" {
		t.Skip("python3/python not available in test environment")
	}
	tmp := t.TempDir()
	evalTool := buildEvalTool(HarnessConfig{
		VaultRoot:  tmp,
		EvalPolicy: EvalPolicy{MobileMode: false},
	})

	args := `{"runtime":"python","code":"with open('plot_curve.svg','w') as f: f.write('<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>')\nprint('fitted IC50=12.4 nM')"}`
	pw, err := evalTool.PrepareWrite(context.Background(), "ep1", args)
	if err != nil {
		t.Fatalf("desktop python PrepareWrite failed: %v", err)
	}
	if pw == nil || pw.BlockedOutput != "" || pw.URI != "eval://python" {
		t.Fatalf("expected approval-gated PendingWrite for desktop native python, got %+v", pw)
	}
	out, err := evalTool.CommitWrite(context.Background(), pw)
	if err != nil {
		t.Fatalf("desktop python CommitWrite failed: %v", err)
	}
	var res EvalResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("decode EvalResult: %v", err)
	}
	if !res.OK || res.Runtime != "python" || !strings.Contains(res.Stdout, "IC50=12.4 nM") {
		t.Fatalf("unexpected desktop python result: %+v", res)
	}
	if len(res.Artifacts) != 1 || res.Artifacts[0].RelPath != "plot_curve.svg" || res.Artifacts[0].Kind != "svg" {
		t.Fatalf("expected side-channel SVG artifact discovery, got %+v", res.Artifacts)
	}
}

func TestAskUserToolHandlerAndSuspend(t *testing.T) {
	// With interactive handler: resolves immediately.
	t1 := buildAskUserTool(func(_ context.Context, req AskUserRequest) (string, error) {
		return req.Options[1], nil
	})
	pw, err := t1.PrepareWrite(context.Background(), "a1", `{"question":"Choose buffer","options":["PBS","TBS"]}`)
	if err != nil || pw == nil || !strings.Contains(pw.BlockedOutput, `"answer":"TBS"`) {
		t.Fatalf("expected immediate ask_user handler answer TBS, got pw=%+v err=%v", pw, err)
	}

	// Without handler: suspends cleanly as PendingWrite checkpoint.
	t2 := buildAskUserTool(nil)
	pw2, err := t2.PrepareWrite(context.Background(), "a2", `{"question":"Proceed with 96-well plate?","options":["Yes","No"]}`)
	if err != nil || pw2 == nil || pw2.BlockedOutput != "" || pw2.URI != "ask_user://prompt" {
		t.Fatalf("expected suspended ask_user PendingWrite, got pw=%+v err=%v", pw2, err)
	}
}
