package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/schema"
)

// AskUserRequest represents a structured human-in-the-loop question emitted by
// the ask_user primitive (replaces bespoke interactive JSON UI controls).
type AskUserRequest struct {
	Question      string   `json:"question"`
	Options       []string `json:"options,omitempty"`
	MultiSelect   bool     `json:"multi_select,omitempty"`
	AllowFreeform *bool    `json:"allow_freeform,omitempty"`
	DefaultValue  string   `json:"default_value,omitempty"`
}

// AskUserHandler optionally answers ask_user synchronously when wired by a host
// UI (e.g. interactive modal or CLI prompt). When nil, ask_user suspends via
// PendingWrite so the UI renders an inline ask_user card and resumes cleanly.
type AskUserHandler func(ctx context.Context, req AskUserRequest) (answer string, err error)

func askUserToolInfo() *schema.ToolInfo {
	return &schema.ToolInfo{
		Name: "ask_user",
		Desc: "Ask the researcher a concise clarifying question, confirmation, or parameter choice when ambiguity blocks proceeding safely. Renders a calm structured card with clickable options or freeform input.",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"question":       {Type: schema.String, Required: true, Desc: "Clear, concise question for the researcher"},
			"options":        {Type: schema.Array, Desc: "Optional list of discrete clickable options", ElemInfo: &schema.ParameterInfo{Type: schema.String}},
			"multi_select":   {Type: schema.Boolean, Desc: "Allow selecting multiple options (default false)"},
			"allow_freeform": {Type: schema.Boolean, Desc: "Allow a custom write-in answer (default true)"},
			"default_value":  {Type: schema.String, Desc: "Optional recommended default option or value"},
		}),
	}
}

func buildAskUserTool(handler AskUserHandler, onConfirmed ...func(question, answer string)) LoopTool {
	var notifyConfirmed func(question, answer string)
	if len(onConfirmed) > 0 {
		notifyConfirmed = onConfirmed[0]
	}
	return LoopTool{
		Name:       "ask_user",
		Info:       askUserToolInfo(),
		ReadOnly:   false,
		MutatesDoc: false,
		PrepareWrite: func(ctx context.Context, callID, argsJSON string) (*PendingWrite, error) {
			var req AskUserRequest
			if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
				return nil, codedErr("INVALID_ARGS", "malformed JSON arguments: "+err.Error(), `pass {"question":"...","options":["..."]}`)
			}
			req.Question = strings.TrimSpace(req.Question)
			if req.Question == "" {
				return nil, codedErr("INVALID_ARGS", "question is required", `pass {"question":"Which concentration should we use?"}`)
			}
			if handler != nil {
				ans, err := handler(ctx, req)
				if err != nil {
					return nil, err
				}
				ans = strings.TrimSpace(ans)
				if notifyConfirmed != nil && ans != "" {
					notifyConfirmed(req.Question, ans)
				}
				b, _ := json.Marshal(map[string]any{
					"ok":       true,
					"question": req.Question,
					"answer":   ans,
				})
				return &PendingWrite{
					ToolName:      "ask_user",
					CallID:        callID,
					ArgsJSON:      argsJSON,
					URI:           "ask_user://prompt",
					BlockedOutput: string(b),
				}, nil
			}
			// Suspend turn cleanly via checkpoint so host UI renders the ask_user card.
			preview, _ := json.Marshal(req)
			return &PendingWrite{
				ToolName:      "ask_user",
				CallID:        callID,
				ArgsJSON:      argsJSON,
				URI:           "ask_user://prompt",
				DiffPreview:   string(preview),
				ForceApproval: true,
			}, nil
		},
		CommitWrite: func(_ context.Context, pw *PendingWrite) (string, error) {
			var req AskUserRequest
			_ = json.Unmarshal([]byte(pw.ArgsJSON), &req)
			req.Question = strings.TrimSpace(req.Question)
			ans := strings.TrimSpace(pw.UserAnswer)
			if ans == "" {
				ans = strings.TrimSpace(req.DefaultValue)
			}
			if ans == "" && len(req.Options) > 0 {
				ans = strings.TrimSpace(req.Options[0])
			}
			if ans == "" {
				ans = "confirmed"
			}
			if notifyConfirmed != nil && (req.Question != "" || ans != "") {
				notifyConfirmed(req.Question, ans)
			}
			b, _ := json.Marshal(map[string]any{
				"ok":       true,
				"question": req.Question,
				"answer":   ans,
			})
			return string(b), nil
		},
		DeclineWrite: func(_ context.Context, pw *PendingWrite) (string, error) {
			var req AskUserRequest
			_ = json.Unmarshal([]byte(pw.ArgsJSON), &req)
			return fmt.Sprintf(`{"ok":false,"status":"skipped","question":%q,"message":"user skipped question"}`, req.Question), nil
		},
	}
}
