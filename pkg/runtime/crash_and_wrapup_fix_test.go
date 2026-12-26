package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	astercorehost "github.com/LLLin000/AsterNous/pkg/host/astercore"
	"github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type rawVaultWorkspaceHost struct {
	mu      sync.Mutex
	seenURI []string
	files   map[string]string
}

func (f *rawVaultWorkspaceHost) ReadWorkspace(uri, _ string, _, _ int) (string, error) {
	f.mu.Lock()
	f.seenURI = append(f.seenURI, uri)
	f.mu.Unlock()
	if strings.HasPrefix(uri, "vault://") && !strings.HasPrefix(uri, "vault://file/") {
		rel := strings.TrimPrefix(uri, "vault://")
		if content, ok := f.files[rel]; ok {
			b, _ := json.Marshal(map[string]any{
				"rel_path":  rel,
				"content":   content,
				"truncated": false,
			})
			return string(b), nil
		}
	}
	return "", errors.New("unsupported uri " + uri)
}

func TestReadTool_NilRouter_VaultFallbackAndCodedError(t *testing.T) {
	ctx := context.Background()
	vault := t.TempDir()
	docPath := filepath.Join(vault, "exp.asterml")
	docText := "# ELISA Assay\n\n## Step 1\nAdd 100 uL TMB substrate.\n"
	if err := os.WriteFile(docPath, []byte(docText), 0o644); err != nil {
		t.Fatal(err)
	}
	ld, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate := tx.NewHarnessGate(vault, func(string) bool { return true })
	hHost := astercorehost.NewHost(ld, gate)

	// 1. Nil Router + astercore WorkspaceHost: vault://<rel> falls back to WorkspaceHost
	//    via vault://file/<rel> and enriches editable text with Hashlines.
	rtWithWS := &ReadTool{
		Router:    nil,
		Workspace: hHost.Workspace,
	}
	out, err := rtWithWS.InvokableRun(ctx, `{"uri":"vault://exp.asterml"}`)
	if err != nil {
		t.Fatalf("expected vault:// fallback via WorkspaceHost to succeed without panic, got err: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("expected JSON response, got %q: %v", out, err)
	}
	if !strings.Contains(out, "Add 100 uL TMB substrate.") {
		t.Fatalf("expected file content in workspace fallback output, got %s", out)
	}
	if tag, _ := parsed["hashline_tag"].(string); tag == "" {
		t.Fatalf("expected hashline_tag on editable vault text fallback, got %s", out)
	}
	if hl, _ := parsed["hashlines"].(string); !strings.Contains(hl, "#") {
		t.Fatalf("expected hashlines on editable vault text fallback, got %s", out)
	}

	// 2. Nil Router + custom WorkspaceHost that only accepts raw vault://<rel> directly.
	rawWS := &rawVaultWorkspaceHost{
		files: map[string]string{
			"notes.md": "# Bench Notes\nUse 50 mM Tris-HCl.\n",
		},
	}
	rtRawWS := &ReadTool{
		Router:    nil,
		Workspace: rawWS,
	}
	rawOut, err := rtRawWS.InvokableRun(ctx, `{"uri":"vault://notes.md"}`)
	if err != nil {
		t.Fatalf("expected raw vault:// workspace fallback to succeed, got: %v", err)
	}
	if !strings.Contains(rawOut, "Use 50 mM Tris-HCl.") || !strings.Contains(rawOut, `"hashlines"`) {
		t.Fatalf("expected content + hashlines in raw workspace fallback, got: %s", rawOut)
	}

	// 3. Nil Router + nil WorkspaceHost: vault:// returns clean [UNAVAILABLE] coded error, never panics.
	rtBare := &ReadTool{}
	_, err = rtBare.InvokableRun(ctx, `{"uri":"vault://exp.asterml"}`)
	if err == nil {
		t.Fatal("expected [UNAVAILABLE] error when both Router and Workspace are nil")
	}
	if !strings.Contains(err.Error(), "[UNAVAILABLE]") {
		t.Fatalf("expected [UNAVAILABLE] coded error, got: %v", err)
	}

	// 4. Nil Router + non-nil WorkspaceHost on non-vault URI (doi://): returns clean [UNAVAILABLE] coded error.
	_, err = rtWithWS.InvokableRun(ctx, `{"uri":"doi://10.1000/example"}`)
	if err == nil {
		t.Fatal("expected [UNAVAILABLE] error for non-vault URI when Router is nil")
	}
	if !strings.Contains(err.Error(), "[UNAVAILABLE]") {
		t.Fatalf("expected [UNAVAILABLE] coded error for doi:// with nil Router, got: %v", err)
	}
}

func TestNewScientificHarnessAndOpenSession_AutoWireRouterFromVaultRoot(t *testing.T) {
	ctx := context.Background()
	vault := t.TempDir()
	protoPath := filepath.Join(vault, "protocol.asterml")
	if err := os.WriteFile(protoPath, []byte("# Western Blot\nTransfer at 100V for 60 min.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. NewScientificHarness auto-initializes cfg.Router when VaultRoot != "" and Router == nil.
	h, err := NewScientificHarness(ctx, HarnessConfig{
		VaultRoot: vault,
		SessionID: "s-autowire-harness",
	})
	if err != nil {
		t.Fatalf("NewScientificHarness: %v", err)
	}
	if h.Config.Router == nil {
		t.Fatal("expected NewScientificHarness to auto-initialize Config.Router when VaultRoot is set")
	}
	var readTool *LoopTool
	for i := range h.Tools {
		if h.Tools[i].Name == "read" {
			readTool = &h.Tools[i]
			break
		}
	}
	if readTool == nil {
		t.Fatal("expected read tool in harness")
	}
	out, err := readTool.Run(ctx, "call-1", `{"uri":"vault://protocol.asterml"}`)
	if err != nil {
		t.Fatalf("read(vault://protocol.asterml) via auto-wired harness router failed: %v", err)
	}
	if !strings.Contains(out, "Transfer at 100V for 60 min.") || !strings.Contains(out, `"hashlines"`) {
		t.Fatalf("expected content + hashlines from auto-wired harness read, got: %s", out)
	}

	// 2. OpenSession also auto-wires sess.Config.Router and sess.Harness.Config.Router.
	sess, err := OpenSession(ctx, SessionConfig{
		VaultRoot: vault,
		SessionID: "s-autowire-session",
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}
	defer sess.Close()
	if sess.Config.Router == nil {
		t.Fatal("expected OpenSession to auto-initialize Session.Config.Router")
	}
	if sess.Harness.Config.Router == nil {
		t.Fatal("expected OpenSession to propagate auto-initialized Router into Harness.Config.Router")
	}
}

type wrapUpToolChoiceFallbackModel struct {
	mu              sync.Mutex
	calls           int
	seenToolChoices []schema.ToolChoice
	hasToolChoice   []bool
	errOnForbidden  error
	fallbackMsg     *schema.Message
	firstStepMsg    *schema.Message
}

func (m *wrapUpToolChoiceFallbackModel) WithTools(_ []*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return m, nil
}

func (m *wrapUpToolChoiceFallbackModel) Generate(_ context.Context, _ []*schema.Message, opts ...einomodel.Option) (*schema.Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	idx := m.calls
	m.calls++
	common := einomodel.GetCommonOptions(nil, opts...)
	var tc schema.ToolChoice
	hasTC := common.ToolChoice != nil
	if hasTC {
		tc = *common.ToolChoice
	}
	m.seenToolChoices = append(m.seenToolChoices, tc)
	m.hasToolChoice = append(m.hasToolChoice, hasTC)

	if idx == 0 {
		return m.firstStepMsg, nil
	}
	if hasTC && tc == schema.ToolChoiceForbidden {
		return nil, m.errOnForbidden
	}
	return m.fallbackMsg, nil
}

func (m *wrapUpToolChoiceFallbackModel) Stream(ctx context.Context, input []*schema.Message, opts ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	msg, err := m.Generate(ctx, input, opts...)
	if err != nil {
		return nil, err
	}
	sr, sw := schema.Pipe[*schema.Message](2)
	go func() {
		defer sw.Close()
		sw.Send(msg, nil)
	}()
	return sr, nil
}

func TestRunForcedWrapUp_FallbackOnToolChoice400Rejection(t *testing.T) {
	tests := []struct {
		name           string
		enableStream   bool
		errOnForbidden error
	}{
		{
			name:         "streaming_muse_ember_tool_choice_none_400",
			enableStream: true,
			errOnForbidden: &model.APIError{
				StatusCode: 400,
				Body:       `{"model":"muse-ember-1.1","error":{"message":"only \"auto\" is supported for tool_choice. \"none\", \"required\", and named function choices are not currently supported","param":"tool_choice","type":"invalid_request_error"}}`,
			},
		},
		{
			name:         "non_streaming_tools_required_400",
			enableStream: false,
			errOnForbidden: &model.APIError{
				StatusCode: 400,
				Body:       `{"error":{"message":"tools must be supplied when tool history is present","type":"invalid_request_error"}}`,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			vault := t.TempDir()

			cm := &wrapUpToolChoiceFallbackModel{
				errOnForbidden: tc.errOnForbidden,
				firstStepMsg: &schema.Message{
					Role:    schema.Assistant,
					Content: "Starting calculation.",
					ToolCalls: []schema.ToolCall{
						{ID: "tc-1", Type: "function", Function: schema.FunctionCall{Name: "eval", Arguments: `{"runtime":"js","code":"6 * 7"}`}},
					},
				},
				// Fallback model returns BOTH text AND a stray tool call; runForcedWrapUp must
				// strip/ignore the tool call and return the joined text response cleanly.
				fallbackMsg: &schema.Message{
					Role:    schema.Assistant,
					Content: "Final wrap-up summary: 6 * 7 = 42.",
					ToolCalls: []schema.ToolCall{
						{ID: "tc-stray", Type: "function", Function: schema.FunctionCall{Name: "eval", Arguments: `{"runtime":"js","code":"999"}`}},
					},
				},
			}

			sess, err := OpenSession(ctx, SessionConfig{
				VaultRoot:       vault,
				SessionID:       "s-wrapup-fallback-" + tc.name,
				Model:           cm,
				EnableStreaming: tc.enableStream,
				MaxToolSteps:    1,
				EvalPolicy:      EvalPolicy{MobileMode: true},
			})
			if err != nil {
				t.Fatalf("OpenSession: %v", err)
			}
			defer sess.Close()

			res, err := sess.SendContent(ctx, "Compute 6*7 and summarize.", nil, "")
			if err != nil {
				t.Fatalf("expected forced wrap-up fallback to succeed cleanly, got error: %v", err)
			}
			if !strings.Contains(res.Text, "Starting calculation.") || !strings.Contains(res.Text, "Final wrap-up summary: 6 * 7 = 42.") {
				t.Fatalf("expected joined text response, got %q", res.Text)
			}
			if cm.calls != 3 {
				t.Fatalf("expected exactly 3 model calls (1 tool step + 1 rejected ToolChoiceForbidden wrap-up + 1 fallback retry), got %d", cm.calls)
			}
			if !cm.hasToolChoice[1] || cm.seenToolChoices[1] != schema.ToolChoiceForbidden {
				t.Fatalf("expected 2nd call to request ToolChoiceForbidden, got has=%v choice=%q", cm.hasToolChoice[1], cm.seenToolChoices[1])
			}
			if cm.hasToolChoice[2] {
				t.Fatalf("expected 3rd fallback call to omit ToolChoice (default auto), got %q", cm.seenToolChoices[2])
			}
		})
	}
}

func TestIsToolChoiceRejectionError(t *testing.T) {
	if !isToolChoiceRejectionError(&model.APIError{StatusCode: 400, Body: `{"error":{"message":"only \"auto\" is supported for tool_choice"}}`}) {
		t.Fatal("expected 400 tool_choice APIError to match")
	}
	if !isToolChoiceRejectionError(&model.APIError{StatusCode: 400, Body: `{"error":{"message":"tools parameter is required"}}`}) {
		t.Fatal("expected 400 tools APIError to match")
	}
	if !isToolChoiceRejectionError(errors.New(`model API status 400: unsupported tool_choice "none"`)) {
		t.Fatal("expected wrapped 400 tool_choice error string to match")
	}
	if isToolChoiceRejectionError(&model.APIError{StatusCode: 500, Body: `tool_choice internal error`}) {
		t.Fatal("expected 500 error not to match")
	}
	if isToolChoiceRejectionError(&model.APIError{StatusCode: 400, Body: `{"error":{"message":"invalid json syntax"}}`}) {
		t.Fatal("expected unrelated 400 error not to match")
	}
}
