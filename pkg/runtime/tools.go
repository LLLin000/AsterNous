package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/eino-contrib/jsonschema"

	"github.com/LLLin000/AsterCore/asterviz"
	"github.com/LLLin000/AsterCore/asterviz/ir"
	"github.com/LLLin000/AsterCore/asterviz/registry"
	"github.com/LLLin000/AsterNous/pkg/asterml"
	"github.com/LLLin000/AsterNous/pkg/compaction"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/host"
	astercorehost "github.com/LLLin000/AsterNous/pkg/host/astercore"
	"github.com/LLLin000/AsterNous/pkg/host/standalone"
	"github.com/LLLin000/AsterNous/pkg/mcp"
	"github.com/LLLin000/AsterNous/pkg/scimath"
	"github.com/LLLin000/AsterNous/pkg/skills"
	"github.com/LLLin000/AsterNous/pkg/source"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type EditPromptInfo struct {
	URI          string
	ExpectedHash string
	DiffPreview  string
}

type EditInterruptState struct {
	URI            string
	ExpectedHash   string
	IdempotencyKey string
	Ops            []tx.EditOp `gob:"-"`
	OpsJSON        []byte
}

type ApprovalDecision struct {
	Approved bool
}

func init() {
	schema.Register[*EditPromptInfo]()
	schema.Register[*EditInterruptState]()
	schema.Register[*ApprovalDecision]()
}

type toolTelemetry struct {
	Bus       *control.EventBus
	Doom      *control.DoomLoopGuard
	Budget    *control.BudgetGuard
	Trace     *tx.TraceLogger
	mu        sync.Mutex
	sessionID string
	turnID    string
}

func (tt *toolTelemetry) SetActiveTurn(sessionID, turnID string) {
	if tt == nil {
		return
	}
	tt.mu.Lock()
	tt.sessionID = sessionID
	tt.turnID = turnID
	tt.mu.Unlock()
}

func (tt *toolTelemetry) activeTurn() (string, string) {
	if tt == nil {
		return "", ""
	}
	tt.mu.Lock()
	defer tt.mu.Unlock()
	return tt.sessionID, tt.turnID
}

// codedErr is a structured diagnostic: [CODE] message | hint: ...
func codedErr(code, msg, hint string) error {
	return fmt.Errorf("[%s] %s | hint: %s", code, msg, hint)
}

func budgetLimits(g *control.BudgetGuard) (maxSteps, maxTokens int) {
	if g == nil {
		return 24, 0
	}
	cfg := g.Config()
	return cfg.MaxToolSteps, cfg.MaxSessionTokens
}

// preCheck blocks tool execution before the body runs when budget is exhausted.
func (tt *toolTelemetry) preCheck(toolName string) error {
	if tt == nil || tt.Budget == nil {
		return nil
	}
	stats := tt.Budget.Stats()
	maxSteps, maxTokens := budgetLimits(tt.Budget)
	if maxSteps > 0 && stats.ToolSteps >= maxSteps {
		err := codedErr("BUDGET_EXCEEDED", fmt.Sprintf("tool step budget exhausted: %d/%d steps used", stats.ToolSteps, maxSteps), "finish with a summary instead of starting new tool calls")
		if tt.Bus != nil {
			tt.Bus.Publish(control.HarnessEvent{Kind: control.EventToolResult, ToolName: toolName, IsError: true, Error: err.Error()})
		}
		return err
	}
	if maxTokens > 0 && stats.SessionTokens >= maxTokens {
		err := codedErr("BUDGET_EXCEEDED", fmt.Sprintf("session token budget exhausted: %d/%d tokens used", stats.SessionTokens, maxTokens), "finish with a summary instead of starting new tool calls")
		if tt.Bus != nil {
			tt.Bus.Publish(control.HarnessEvent{Kind: control.EventToolResult, ToolName: toolName, IsError: true, Error: err.Error()})
		}
		return err
	}
	return nil
}

var runtimeCallSeq atomic.Int64

func (tt *toolTelemetry) record(toolName, argsJSON string, start time.Time, err error) error {
	return tt.recordFull(toolName, argsJSON, start, "", "", "", "", false, nil, err)
}

func (tt *toolTelemetry) recordSource(toolName, argsJSON string, start time.Time, sourceID, sourceLabel, sourceURI string, err error) error {
	return tt.recordFull(toolName, argsJSON, start, "", sourceID, sourceLabel, sourceURI, false, nil, err)
}

func (tt *toolTelemetry) recordOutput(toolName, argsJSON string, start time.Time, outStr string, txCommitted bool, txAffectedIDs []string, err error) error {
	return tt.recordFull(toolName, argsJSON, start, outStr, "", "", "", txCommitted, txAffectedIDs, err)
}

func (tt *toolTelemetry) recordFull(toolName, argsJSON string, start time.Time, outStr, sourceID, sourceLabel, sourceURI string, txCommitted bool, txAffectedIDs []string, err error) error {
	durMs := time.Since(start).Milliseconds()
	errCode := ""
	if err != nil {
		errCode = err.Error()
	}
	if len(outStr) > 8192 {
		outStr = truncateUTF8Bytes(outStr, 8192) + "..."
	}
	trimArgs := argsJSON
	if len(trimArgs) > 4096 {
		trimArgs = truncateUTF8Bytes(trimArgs, 4096) + "..."
	}
	callID := fmt.Sprintf("rt-%d", runtimeCallSeq.Add(1))
	if tt != nil && tt.Bus != nil {
		sessionID, turnID := tt.activeTurn()
		tt.Bus.Publish(control.HarnessEvent{
			Kind:          control.EventToolResult,
			SessionID:     sessionID,
			TurnID:        turnID,
			ToolName:      toolName,
			CallID:        callID,
			ToolCallID:    callID,
			ToolArgsJSON:  trimArgs,
			DurationMs:    durMs,
			TxCommitted:   txCommitted,
			TxAffectedIDs: append([]string(nil), txAffectedIDs...),
			ToolOutput:    outStr,
			SourceID:      sourceID,
			SourceLabel:   sourceLabel,
			SourceURI:     sourceURI,
			IsError:       err != nil,
			Error:         errCode,
		})
	}
	if tt != nil && tt.Trace != nil {
		_ = tt.Trace.Record(tx.TraceEvent{
			Kind:       "tool",
			ToolName:   toolName,
			DurationMs: durMs,
			IsError:    err != nil,
			ErrorCode:  errCode,
		})
	}
	if tt != nil && tt.Budget != nil {
		warn, exceeded := tt.Budget.RecordStep(0)
		if warn && tt.Bus != nil {
			tt.Bus.Publish(control.HarnessEvent{Kind: control.EventBudgetWarning, ToolName: toolName})
		}
		if exceeded {
			return fmt.Errorf("tool step budget exceeded")
		}
	}
	if tt != nil && tt.Doom != nil {
		tripped, hint := tt.Doom.Record(toolName, argsJSON, errCode)
		if tripped {
			if tt.Bus != nil {
				tt.Bus.Publish(control.HarnessEvent{Kind: control.EventDoomLoopTriggered, ToolName: toolName, Error: hint})
			}
			return fmt.Errorf("doom loop circuit breaker: %s", hint)
		}
	}
	return err
}

// --- 1. read ---

type ReadTool struct {
	Router          *source.Router
	Doc             *tx.LiveDocument
	Docs            host.DocumentHost
	Viz             host.VizHost
	Workspace       host.WorkspaceHost
	WorkspaceLedger *WorkspaceLedger
	Skills          *skills.Registry
	MCP             *mcp.Registry
	SpillMaxByte    int
	Telemetry       *toolTelemetry
}

func (t *ReadTool) sceneIRHost() (host.SceneIRHost, bool) {
	if t.Viz != nil {
		if sir, ok := t.Viz.(host.SceneIRHost); ok {
			return sir, true
		}
	}
	if t.Docs != nil {
		if sir, ok := t.Docs.(host.SceneIRHost); ok {
			return sir, true
		}
	}
	if t.Workspace != nil {
		if sir, ok := t.Workspace.(host.SceneIRHost); ok {
			return sir, true
		}
	}
	return nil, false
}

func (t *ReadTool) Info(context.Context) (*schema.ToolInfo, error) {
	const desc = "Unified read over sources and workspace state. Valid URI formats: asterml://current/{raw|objects|graph|schedule|assess|outline}, obj://<id>, ledger://{current|open_questions|decisions|evidence|constraints|facts}, vault://<relpath>, vault://files, vault://file/<path>, vault://index, vivarium://..., pantry://..., calendar://..., timer://..., run://..., gallery://..., krt://..., ui://..., cfg://..., cmd://{list|describe/<id>}, help://{cards|actions|uris|edit}[/<topic>], skill://index, skill://<name>, agent://..., scheme://index, reagent://..., source://search/{web|lit}?q=<query>, source://ref-xxx, doi://<doi>, pmid://<pmid>, pmc://<pmcid>, rrid://<rrid>, pubchem://<query>, mcp://..., https://..."
	return &schema.ToolInfo{
		Name: "read",
		Desc: desc,
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"uri":     {Type: schema.String, Required: true, Desc: "Valid URI formats: asterml://current/{raw|objects|graph|schedule|assess|outline}, obj://<id>, ledger://{current|open_questions|decisions|evidence|constraints|facts}, vault://<relpath>, vault://files[?<filters>], vault://file/<path>, vault://index, vivarium://{cages|cage/<id>|alerts|selection}, pantry://{items|item/<id>|boxes|box/<id>|low|expiring|expired|selection}, calendar://{events|event/<id>|today|upcoming|date/YYYY-MM-DD}, timer://{active|bench|timer/<id>}, run://{active|current|step/<id>}, gallery://{photos|photo/<id>|selection}, krt://{rows|row/<id>}, ui://state, cfg://settings, cmd://{list|describe/<id>}, help://{cards|actions|uris|edit}[/<topic>], skill://{index|<name>}, agent://<id>, scheme://index, reagent://<query>, source://search/{web|lit}?q=<query>, doi://<doi>, pmid://<pmid>, pmc://<pmcid>, rrid://<rrid>, pubchem://<query>, mcp://..., https://..."},
			"section": {Type: schema.String, Desc: "Section heading to read within the resource"},
			"offset":  {Type: schema.Integer, Desc: "0-based line/record offset"},
			"limit":   {Type: schema.Integer, Desc: "Maximum lines/records to return"},
			"query":   {Type: schema.String, Desc: "Text query filter"},
		}),
	}, nil
}

func (t *ReadTool) InvokableRun(ctx context.Context, argsJSON string, _ ...tool.Option) (string, error) {
	if err := t.Telemetry.preCheck("read"); err != nil {
		return "", err
	}
	start := time.Now()
	var req struct {
		URI     string `json:"uri"`
		Section string `json:"section"`
		Offset  int    `json:"offset"`
		Limit   int    `json:"limit"`
		Query   string `json:"query"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
		return "", t.Telemetry.record("read", argsJSON, start, codedErr("INVALID_ARGS", "malformed JSON arguments: "+err.Error(), "resend read args as a JSON object with uri"))
	}
	if req.URI == "" {
		return "", t.Telemetry.record("read", argsJSON, start, codedErr("INVALID_ARGS", "uri is required", `set uri, e.g. "vault://exp.asterml"`))
	}
	if req.URI == "source://" || req.URI == "source://search" || req.URI == "source://search/" {
		return "", t.Telemetry.record("read", argsJSON, start, codedErr("INVALID_URI", fmt.Sprintf("incomplete source URI %q", req.URI), "use source://search/web?q=<query> for web/datasheet search or source://search/lit?q=<query> for literature search"))
	}

	if strings.HasPrefix(req.URI, "ledger://") {
		if t.WorkspaceLedger == nil {
			return "", t.Telemetry.record("read", argsJSON, start, codedErr("LEDGER_UNAVAILABLE", "workspace ledger is not attached", "open a session with a workspace ledger"))
		}
		var out string
		switch req.URI {
		case "ledger://current":
			b, err := t.WorkspaceLedger.SnapshotJSON()
			if err != nil {
				return "", t.Telemetry.record("read", argsJSON, start, err)
			}
			out = string(b)
		case "ledger://open_questions":
			b, _ := json.MarshalIndent(map[string]any{"uri": req.URI, "entries": t.WorkspaceLedger.Filter(StateOpenQuestion)}, "", "  ")
			out = string(b)
		case "ledger://decisions":
			b, _ := json.MarshalIndent(map[string]any{"uri": req.URI, "entries": t.WorkspaceLedger.Filter(StateConfirmedDecision)}, "", "  ")
			out = string(b)
		case "ledger://evidence":
			b, _ := json.MarshalIndent(map[string]any{"uri": req.URI, "entries": t.WorkspaceLedger.Filter(StateEvidenceRef)}, "", "  ")
			out = string(b)
		case "ledger://constraints":
			b, _ := json.MarshalIndent(map[string]any{"uri": req.URI, "entries": t.WorkspaceLedger.Filter(StateUserConstraint)}, "", "  ")
			out = string(b)
		case "ledger://facts":
			b, _ := json.MarshalIndent(map[string]any{"uri": req.URI, "entries": t.WorkspaceLedger.Filter(StateConfirmedFact)}, "", "  ")
			out = string(b)
		default:
			return "", t.Telemetry.record("read", argsJSON, start, codedErr("INVALID_ARGS", fmt.Sprintf("unknown ledger URI %q", req.URI), "use ledger://current, ledger://open_questions, ledger://decisions, ledger://evidence, ledger://constraints, or ledger://facts"))
		}
		return out, t.Telemetry.record("read", argsJSON, start, nil)
	}

	if strings.HasPrefix(req.URI, "help://") {
		out, err := RenderHelpURI(req.URI)
		return out, t.Telemetry.record("read", argsJSON, start, err)
	}

	isVaultListing := req.URI == "vault://index" ||
		strings.HasPrefix(req.URI, "vault://index?") ||
		req.URI == "vault://files" ||
		strings.HasPrefix(req.URI, "vault://files?") ||
		req.URI == "vault://assets" ||
		strings.HasPrefix(req.URI, "vault://assets?")
	isVaultFile := strings.HasPrefix(req.URI, "vault://file/") ||
		strings.HasPrefix(req.URI, "vault://asset/") ||
		strings.HasPrefix(req.URI, "vault://assets/")

	if strings.HasPrefix(req.URI, "cmd://") ||
		strings.HasPrefix(req.URI, "calendar://") ||
		strings.HasPrefix(req.URI, "pantry://") ||
		strings.HasPrefix(req.URI, "vivarium://") ||
		strings.HasPrefix(req.URI, "timer://") ||
		strings.HasPrefix(req.URI, "krt://") ||
		strings.HasPrefix(req.URI, "gallery://") ||
		strings.HasPrefix(req.URI, "cfg://") ||
		strings.HasPrefix(req.URI, "app://") ||
		strings.HasPrefix(req.URI, "ui://") ||
		strings.HasPrefix(req.URI, "run://") ||
		isVaultListing ||
		(isVaultFile && t.Workspace != nil) {
		var out string
		var err error
		if t.Workspace != nil {
			out, err = t.Workspace.ReadWorkspace(req.URI, req.Query, req.Offset, req.Limit)
			if err == nil && isVaultFile {
				out = enrichVaultFileJSONWithHashlines(req.URI, out)
			}
		} else if strings.HasPrefix(req.URI, "cmd://") {
			out, err = astercorehost.ReadBuiltinWorkspace("", req.URI, req.Query, req.Offset, req.Limit)
		} else {
			err = codedErr("WORKSPACE_UNAVAILABLE", "workspace host is not attached", "attach host.WorkspaceHost to read calendar/pantry/vivarium/timer/vault://files")
		}
		if err != nil {
			return "", t.Telemetry.record("read", argsJSON, start, err)
		}
		if t.SpillMaxByte > 0 && len(out) > t.SpillMaxByte {
			reduced, _, rerr := compaction.ReduceToolResult("read", out, t.SpillMaxByte, func(body string) (string, error) {
				return req.URI, nil
			})
			if rerr == nil {
				out = reduced
			}
		}
		return out, t.Telemetry.record("read", argsJSON, start, nil)
	}

	// Fallback when vault://file/<path> is invoked without WorkspaceHost attached:
	// normalize to vault://<path> for source.Router direct file reading + Hashlines.
	if isVaultFile {
		req.URI = "vault://" + strings.TrimPrefix(req.URI, "vault://file/")
	}

	if strings.HasPrefix(req.URI, "scene://") || strings.HasPrefix(req.URI, "viz://") {
		var sceneID string
		if strings.HasPrefix(req.URI, "scene://") {
			sceneID = strings.TrimPrefix(req.URI, "scene://")
		} else {
			sceneID = strings.TrimPrefix(req.URI, "viz://")
		}
		sceneID = strings.Trim(strings.TrimSpace(sceneID), "/")
		if sceneID == "" {
			return "", t.Telemetry.record("read", argsJSON, start, codedErr("INVALID_URI", fmt.Sprintf("missing scene id in %q", req.URI), "use scene://<id> or emit ```asterlab / ```svg visual cards directly (call read(\"help://cards\"))"))
		}
		sir, ok := t.sceneIRHost()
		if !ok {
			return "", t.Telemetry.record("read", argsJSON, start, codedErr("SCENE_IR_UNAVAILABLE", "host does not implement SceneIRHost", "emit ```asterlab or ```svg visual cards directly (call read(\"help://cards\") for schemas)"))
		}
		out, err := sir.GetSceneIR(sceneID)
		if err != nil {
			if strings.Contains(err.Error(), "unknown scene_id") {
				return "", t.Telemetry.record("read", argsJSON, start, codedErr("UNKNOWN_SCENE", err.Error(), "emit a native visual card using fenced ```asterlab or ```svg blocks (call read(\"help://cards\") for schemas)"))
			}
			return "", t.Telemetry.record("read", argsJSON, start, err)
		}
		if t.SpillMaxByte > 0 && len(out) > t.SpillMaxByte {
			reduced, _, rerr := compaction.ReduceToolResult("read", out, t.SpillMaxByte, func(body string) (string, error) {
				return req.URI, nil
			})
			if rerr == nil {
				out = reduced
			}
		}
		return out, t.Telemetry.record("read", argsJSON, start, nil)
	}

	if strings.HasPrefix(req.URI, "asterml://") {
		normURI := strings.TrimSuffix(strings.TrimSpace(req.URI), "/")
		if normURI == "asterml://current" || strings.HasSuffix(normURI, ".asterml") || strings.HasSuffix(normURI, ".md") {
			req.URI = "asterml://current/raw"
			normURI = req.URI
		}
		if t.Docs != nil {
			out, err := t.Docs.Inspect(req.URI)
			if err == nil && normURI == "asterml://current/raw" {
				name := filepath.Base(t.Docs.Path())
				if name == "" || name == "." {
					name = "current.asterml"
				}
				rawSrc := StripHashlinePrefixes(out)
				_, out = formatHashlinesRangeWithHeader(name, rawSrc, req.Offset, req.Limit)
			}
			return out, t.Telemetry.record("read", argsJSON, start, err)
		}
		if t.Doc == nil {
			return "", t.Telemetry.record("read", argsJSON, start, fmt.Errorf("no active LiveDocument"))
		}
		if normURI == "asterml://current/raw" {
			name := filepath.Base(t.Doc.Path)
			if name == "" || name == "." {
				name = "current.asterml"
			}
			_, out := formatHashlinesRangeWithHeader(name, t.Doc.Buffer, req.Offset, req.Limit)
			return out, t.Telemetry.record("read", argsJSON, start, nil)
		}
		out, err := asterml.ReadURI(t.Doc.Buffer, req.URI)
		return out, t.Telemetry.record("read", argsJSON, start, err)
	}
	if strings.HasPrefix(req.URI, "skill://") {
		if t.Skills == nil {
			return "", t.Telemetry.record("read", argsJSON, start, fmt.Errorf("no active skills registry"))
		}
		out, err := t.Skills.ReadURI(req.URI)
		return out, t.Telemetry.record("read", argsJSON, start, err)
	}
	if strings.HasPrefix(req.URI, "mcp://") {
		if t.MCP == nil {
			return "", t.Telemetry.record("read", argsJSON, start, fmt.Errorf("no active MCP registry"))
		}
		out, err := t.MCP.ReadURI(ctx, req.URI)
		if err != nil {
			return "", t.Telemetry.record("read", argsJSON, start, err)
		}
		if t.SpillMaxByte > 0 && len(out) > t.SpillMaxByte {
			reduced, _, rerr := compaction.ReduceToolResult("read", out, t.SpillMaxByte, func(body string) (string, error) {
				return req.URI, nil
			})
			if rerr == nil {
				out = reduced
			}
		}
		return out, t.Telemetry.record("read", argsJSON, start, nil)
	}

	if t.Router == nil {
		if strings.HasPrefix(req.URI, "vault://") && t.Workspace != nil {
			wsURI := req.URI
			if !strings.HasPrefix(wsURI, "vault://file/") &&
				wsURI != "vault://index" && !strings.HasPrefix(wsURI, "vault://index?") &&
				wsURI != "vault://files" && !strings.HasPrefix(wsURI, "vault://files?") {
				wsURI = "vault://file/" + strings.TrimLeft(strings.TrimPrefix(wsURI, "vault://"), "/")
			}
			out, err := t.Workspace.ReadWorkspace(wsURI, req.Query, req.Offset, req.Limit)
			if err != nil && wsURI != req.URI {
				if altOut, altErr := t.Workspace.ReadWorkspace(req.URI, req.Query, req.Offset, req.Limit); altErr == nil {
					out, err = altOut, nil
				}
			}
			if err != nil {
				return "", t.Telemetry.record("read", argsJSON, start, err)
			}
			out = enrichVaultFileJSONWithHashlines(req.URI, out)
			if t.SpillMaxByte > 0 && len(out) > t.SpillMaxByte {
				reduced, _, rerr := compaction.ReduceToolResult("read", out, t.SpillMaxByte, func(body string) (string, error) {
					return req.URI, nil
				})
				if rerr == nil {
					out = reduced
				}
			}
			return out, t.Telemetry.record("read", argsJSON, start, nil)
		}
		return "", t.Telemetry.record("read", argsJSON, start, codedErr("UNAVAILABLE", fmt.Sprintf("source router is not attached for %q", req.URI), "configure HarnessConfig.Router or VaultRoot to enable source and vault reads"))
	}

	readOpts := source.ReadOptions{
		Section: req.Section,
		Offset:  req.Offset,
		Limit:   req.Limit,
		Query:   req.Query,
	}
	if isEditableTextVaultURI(req.URI) && readOpts.Limit <= 0 && readOpts.Offset == 0 && readOpts.Section == "" && readOpts.Query == "" {
		readOpts.Limit = maxVaultHashlineBytes
	}
	rec, err := t.Router.Read(ctx, req.URI, readOpts)
	if err != nil {
		return "", t.Telemetry.record("read", argsJSON, start, err)
	}
	out, err := marshalReadSourceRecord(req.URI, rec)
	return string(out), t.Telemetry.recordSource("read", argsJSON, start, rec.SourceID, rec.Title, rec.URI, err)
}

const maxVaultHashlineBytes = 65536 // 64 KB cap for non-active vault:// text files

func formatHashlinesRangeWithHeader(name, content string, offset, limit int) (tag string, out string) {
	if offset <= 0 && limit <= 0 {
		return FormatHashlinesWithHeader(name, content)
	}
	tag = SnapshotTag(content)
	hdr := "[" + strings.TrimSpace(name) + tag + "]"
	lines, _, _ := splitLogicalLines(content)
	if len(lines) == 0 {
		return tag, hdr
	}
	start := offset
	if start < 0 {
		start = 0
	}
	if start > len(lines) {
		start = len(lines)
	}
	end := len(lines)
	if limit > 0 && start+limit < end {
		end = start + limit
	}
	var b strings.Builder
	b.WriteString(hdr)
	for i := start; i < end; i++ {
		b.WriteByte('\n')
		fmt.Fprintf(&b, "%d#%s| %s", i+1, LineHash(lines[i]), lines[i])
	}
	return tag, b.String()
}

func isEditableTextVaultURI(uri string) bool {
	if !strings.HasPrefix(uri, "vault://") {
		return false
	}
	clean := uri
	if idx := strings.IndexAny(clean, "?#"); idx >= 0 {
		clean = clean[:idx]
	}
	clean = strings.ToLower(clean)
	switch filepath.Ext(clean) {
	case ".asterml", ".md", ".markdown", ".txt", ".yaml", ".yml", ".json", ".csv", ".tsv":
		return true
	default:
		return false
	}
}

func enrichVaultFileJSONWithHashlines(uri, rawJSON string) string {
	if !isEditableTextVaultURI(uri) {
		return rawJSON
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(rawJSON), &obj); err != nil || obj == nil {
		return rawJSON
	}
	if _, exists := obj["hashlines"]; exists {
		return rawJSON
	}
	content, ok := obj["content"].(string)
	if !ok || content == "" || len(content) > maxVaultHashlineBytes {
		return rawJSON
	}
	if trunc, _ := obj["truncated"].(bool); trunc {
		return rawJSON
	}
	tag, numbered := FormatHashlines(content)
	obj["hashline_tag"] = tag
	obj["hashlines"] = numbered
	if b, err := json.Marshal(obj); err == nil {
		return string(b)
	}
	return rawJSON
}

func marshalReadSourceRecord(uri string, rec *source.SourceRecord) ([]byte, error) {
	if rec == nil || rec.Truncated || rec.Content == "" || len(rec.Content) > maxVaultHashlineBytes || !isEditableTextVaultURI(uri) {
		return json.Marshal(rec)
	}
	tag, numbered := FormatHashlines(rec.Content)
	type enrichedSourceRecord struct {
		*source.SourceRecord
		HashlineTag string `json:"hashline_tag,omitempty"`
		Hashlines   string `json:"hashlines,omitempty"`
	}
	return json.Marshal(enrichedSourceRecord{
		SourceRecord: rec,
		HashlineTag:  tag,
		Hashlines:    numbered,
	})
}

// --- 2. calc ---

type CalcTool struct {
	Compute   host.ComputeHost
	Telemetry *toolTelemetry
}

func (t *CalcTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name: "calc",
		Desc: "Deterministic Quantity-Aware scientific expression evaluator supporting mass, volume, molarity, mass concentration, time, wells, and cell units (cells, cells/well, cells/mL, cells/uL)",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"expr": {Type: schema.String, Desc: "Scientific expression, e.g. \"4 * 3 * 100 uL\" or \"(48 wells * 10000 cells/well * 1.1) / (1000000 cells/mL)\""},
			"steps": {Type: schema.Array, Desc: "Optional sequential calculations: [{id,expr,display_unit}]", ElemInfo: &schema.ParameterInfo{Type: schema.Object, SubParams: map[string]*schema.ParameterInfo{
				"id": {Type: schema.String, Required: true}, "expr": {Type: schema.String, Required: true}, "display_unit": {Type: schema.String},
			}}},
			"display_unit": {Type: schema.String, Desc: "Optional unit to format the result in, e.g. mL, uL, cells/mL"},
			"vars": {
				Type: schema.Object,
				Desc: "Variables available in expr: each value is an object {value: number, unit: string}, e.g. {\"vol\": {\"value\": 100, \"unit\": \"uL\"}}",
				ElemInfo: &schema.ParameterInfo{
					Type: schema.Object,
					SubParams: map[string]*schema.ParameterInfo{
						"value": {Type: schema.Number, Required: true, Desc: "Numeric value"},
						"unit":  {Type: schema.String, Desc: "Unit of value, e.g. uL, mg/mL, cells/mL, cells/well"},
					},
				},
			},
		}),
	}, nil
}

func (t *CalcTool) InvokableRun(_ context.Context, argsJSON string, _ ...tool.Option) (string, error) {
	if err := t.Telemetry.preCheck("calc"); err != nil {
		return "", err
	}
	start := time.Now()
	var req struct {
		Expr        string `json:"expr"`
		DisplayUnit string `json:"display_unit"`
		Steps       []struct {
			ID          string `json:"id"`
			Expr        string `json:"expr"`
			DisplayUnit string `json:"display_unit"`
		} `json:"steps"`
		Vars map[string]struct {
			Value float64 `json:"value"`
			Unit  string  `json:"unit"`
		} `json:"vars"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
		return "", t.Telemetry.record("calc", argsJSON, start, codedErr("INVALID_ARGS", "malformed JSON arguments: "+err.Error(), `resend calc args as {"expr":"..."}`))
	}
	if len(req.Steps) > 0 {
		if err := validateCalcSteps(req.Steps); err != nil {
			return "", t.Telemetry.record("calc", argsJSON, start, err)
		}
		vars := make(map[string]host.QuantityInput, len(req.Vars)+len(req.Steps))
		for k, v := range req.Vars {
			vars[k] = host.QuantityInput{Value: v.Value, Unit: v.Unit}
		}
		results := make([]map[string]any, 0, len(req.Steps))
		var final map[string]any
		for _, step := range req.Steps {
			var formatted, dim string
			var base float64
			if t.Compute != nil {
				res, err := t.Compute.Eval(step.Expr, vars, step.DisplayUnit)
				if err != nil {
					return "", t.Telemetry.record("calc", argsJSON, start, err)
				}
				formatted, base, dim = res.Formatted, res.Base, res.Dim
			} else {
				qvars := make(map[string]scimath.Quantity, len(vars))
				for k, v := range vars {
					q, err := scimath.NewQuantity(v.Value, v.Unit)
					if err != nil {
						return "", t.Telemetry.record("calc", argsJSON, start, fmt.Errorf("var %s: %w", k, err))
					}
					qvars[k] = q
				}
				q, err := scimath.Eval(step.Expr, qvars)
				if err != nil {
					return "", t.Telemetry.record("calc", argsJSON, start, err)
				}
				formatted, base, dim = fmt.Sprintf("%g (%s)", q.Base, q.Dim.String()), q.Base, q.Dim.String()
				if step.DisplayUnit != "" {
					formatted, err = q.Format(step.DisplayUnit)
					if err != nil {
						return "", t.Telemetry.record("calc", argsJSON, start, err)
					}
				}
			}
			unit, err := calcBaseUnit(dim)
			if err != nil {
				return "", t.Telemetry.record("calc", argsJSON, start, err)
			}
			vars[step.ID] = host.QuantityInput{Value: base, Unit: unit}
			final = map[string]any{"id": step.ID, "formatted": formatted, "base": base, "dim": dim}
			results = append(results, final)
		}
		b, _ := json.Marshal(map[string]any{"steps": results, "final": final})
		return string(b), t.Telemetry.recordOutput("calc", argsJSON, start, string(b), false, nil, nil)
	}
	if req.Expr == "" {
		return "", t.Telemetry.record("calc", argsJSON, start, codedErr("INVALID_ARGS", "expr is required", `set expr, e.g. "4 * 100 uL"`))
	}
	if t.Compute != nil {
		hvars := make(map[string]host.QuantityInput, len(req.Vars))
		for k, v := range req.Vars {
			hvars[k] = host.QuantityInput{Value: v.Value, Unit: v.Unit}
		}
		res, err := t.Compute.Eval(req.Expr, hvars, req.DisplayUnit)
		if err != nil {
			return "", t.Telemetry.record("calc", argsJSON, start, err)
		}
		b, _ := json.Marshal(map[string]any{"formatted": res.Formatted, "base": res.Base, "dim": res.Dim})
		return string(b), t.Telemetry.recordOutput("calc", argsJSON, start, string(b), false, nil, nil)
	}
	vars := make(map[string]scimath.Quantity, len(req.Vars))
	for k, v := range req.Vars {
		q, err := scimath.NewQuantity(v.Value, v.Unit)
		if err != nil {
			return "", t.Telemetry.record("calc", argsJSON, start, fmt.Errorf("var %s: %w", k, err))
		}
		vars[k] = q
	}
	q, err := scimath.Eval(req.Expr, vars)
	if err != nil {
		return "", t.Telemetry.record("calc", argsJSON, start, err)
	}
	formatted := fmt.Sprintf("%g (%s)", q.Base, q.Dim.String())
	if req.DisplayUnit != "" {
		f, err := q.Format(req.DisplayUnit)
		if err != nil {
			return "", t.Telemetry.record("calc", argsJSON, start, err)
		}
		formatted = f
	}
	b, _ := json.Marshal(map[string]any{"formatted": formatted, "base": q.Base, "dim": q.Dim.String()})
	return string(b), t.Telemetry.recordOutput("calc", argsJSON, start, string(b), false, nil, nil)
}

func validateCalcSteps(steps []struct {
	ID          string `json:"id"`
	Expr        string `json:"expr"`
	DisplayUnit string `json:"display_unit"`
}) error {
	seen := make(map[string]bool, len(steps))
	for _, step := range steps {
		if step.ID == "" || step.Expr == "" || seen[step.ID] {
			return codedErr("INVALID_ARGS", "each calc step requires a unique id and expr", "provide non-empty, unique step ids and expressions")
		}
		seen[step.ID] = true
	}
	return nil
}

func calcBaseUnit(dim string) (string, error) {
	switch dim {
	case "Dimensionless", "dimensionless", "1", "":
		return "1", nil
	case "Mass":
		return "g", nil
	case "M^1":
		return "ug", nil
	case "Volume", "L^3":
		return "L", nil
	case "V^1":
		return "uL", nil
	case "Length", "L^1":
		return "m", nil
	case "Time", "T^1":
		return "s", nil
	case "Amount":
		return "mol", nil
	case "n^1":
		return "fmol", nil
	case "MassConcentration", "M^1 L^-3":
		return "g/L", nil
	case "M^1 V^-1", "M^1*V^-1":
		return "ug/uL", nil
	case "Molarity", "N^1 L^-3":
		return "M", nil
	case "N^1 V^-1", "V^-1*n^1", "n^1*V^-1":
		return "nM", nil
	case "CellConcentration":
		return "cells/L", nil
	case "V^-1":
		return "cells/uL", nil
	default:
		return "", fmt.Errorf("cannot chain calc result with unsupported dimension %q", dim)
	}
}

// --- 3. viz ---

type VizTool struct {
	mu        sync.Mutex
	Viz       host.VizHost
	scenes    map[string]*scimath.RuntimeScene
	Telemetry *toolTelemetry
}

func NewVizTool(tt *toolTelemetry) *VizTool {
	return &VizTool{
		Viz:       standalone.NewHost(nil, nil).Viz,
		scenes:    make(map[string]*scimath.RuntimeScene),
		Telemetry: tt,
	}
}

func (t *VizTool) Info(context.Context) (*schema.ToolInfo, error) {
	specSchema := asterviz.InteractiveSceneJSONSchema()
	root := map[string]any{
		"type":     "object",
		"required": []string{"action"},
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"enum":        []string{"catalog", "schema", "compose", "patch", "compile_to", "get", "patch_ir"},
				"description": "catalog=list components, schema=describe spec format, compose=create scene from spec, patch=set an input/state value, compile_to=project scene to asterml, get=read canonical DocumentIR, patch_ir=apply ID-addressed IR patch_batch",
			},
			"scene_id": map[string]any{
				"type":        "string",
				"description": "Scene identifier (required for compose/patch/compile_to/get/patch_ir)",
			},
			"component": map[string]any{
				"type":        "string",
				"description": "Component name for catalog/schema queries, e.g. plate_grid, calculator",
			},
			"tier": map[string]any{
				"type":        "string",
				"description": "Optional catalog filter: L1, L2, L3, custom, generated, or all",
			},
			"include_advanced": map[string]any{
				"type":        "boolean",
				"description": "When true, catalog includes L1/L2 primitives in addition to default L3/custom/generated items",
			},
			"patch_batch": map[string]any{
				"type":        "object",
				"description": "ID-addressed ir.PatchBatch ({expect_rev, author, ops}) for patch_ir action",
			},
			"spec": specSchema,
			"input_id": map[string]any{
				"type":        "string",
				"description": "Input or state id to patch (patch action)",
			},
			"state_id": map[string]any{
				"type":        "string",
				"description": "Alias for input_id when patching typed state",
			},
			"value": map[string]any{
				"type":        "string",
				"description": "New value for input_id/state_id (JSON number, boolean, or string)",
			},
		},
	}
	raw, err := json.Marshal(root)
	if err != nil {
		return nil, err
	}
	var js jsonschema.Schema
	if err := json.Unmarshal(raw, &js); err != nil {
		return nil, err
	}
	return &schema.ToolInfo{
		Name:        "viz",
		Desc:        "AsterViz v2 declarative scientific canvas (catalog, schema, compose, patch, compile_to, get, patch_ir)",
		ParamsOneOf: schema.NewParamsOneOfByJSONSchema(&js),
	}, nil
}

func (t *VizTool) publishScene(sceneID, out string) {
	if t.Telemetry != nil && t.Telemetry.Bus != nil && out != "" {
		sid, tid := t.Telemetry.activeTurn()
		var meta struct {
			Revision uint64 `json:"revision"`
			Rev      uint64 `json:"rev"`
		}
		_ = json.Unmarshal([]byte(out), &meta)
		rev := meta.Revision
		if rev == 0 {
			rev = meta.Rev
		}
		t.Telemetry.Bus.Publish(control.HarnessEvent{
			Kind:          control.EventSceneUpdated,
			SessionID:     sid,
			TurnID:        tid,
			ToolName:      "viz",
			SceneID:       sceneID,
			SceneRevision: rev,
			SceneJSON:     out,
		})
	}
}

func vizCatalogActions() []string {
	return []string{"catalog", "schema", "compose", "patch", "compile_to", "get", "patch_ir"}
}

func filterRegistryItems(reg *registry.Registry, tier string, includeAdvanced bool) ([]*ir.ComponentDef, error) {
	norm := strings.TrimSpace(tier)
	if norm == "" {
		return reg.PickerItems(includeAdvanced), nil
	}
	switch strings.ToUpper(norm) {
	case "L1":
		return reg.ListByTier(ir.TierL1), nil
	case "L2":
		return reg.ListByTier(ir.TierL2), nil
	case "L3":
		return reg.ListByTier(ir.TierL3), nil
	case "CUSTOM":
		return reg.ListByOrigin(ir.OriginCustom), nil
	case "GENERATED":
		return reg.ListByOrigin(ir.OriginGenerated), nil
	case "ALL":
		return reg.List(), nil
	default:
		return nil, codedErr("INVALID_ARGS", fmt.Sprintf("unsupported tier filter %q", tier), "use one of L1, L2, L3, custom, generated, all")
	}
}

func compactRegistryCatalogItems(defs []*ir.ComponentDef) []map[string]any {
	items := make([]map[string]any, 0, len(defs))
	for _, d := range defs {
		if d == nil {
			continue
		}
		entry := map[string]any{
			"id":       d.ID,
			"version":  d.Version,
			"origin":   d.Origin,
			"tier":     d.Tier,
			"category": d.Category,
			"title":    d.Title,
		}
		if d.Subtitle != "" {
			entry["subtitle"] = d.Subtitle
		}
		if len(d.Slots) > 0 {
			names := make([]string, len(d.Slots))
			for i, sl := range d.Slots {
				names[i] = sl.Name
			}
			entry["slots"] = names
		}
		if len(d.LockedFields) > 0 {
			entry["locked_fields"] = append([]string(nil), d.LockedFields...)
		}
		items = append(items, entry)
	}
	return items
}

func enrichCatalogWithRegistry(obj map[string]any, tier string, includeAdvanced bool) error {
	reg := registry.DefaultRegistry()
	defs, err := filterRegistryItems(reg, tier, includeAdvanced)
	if err != nil {
		return err
	}
	obj["actions"] = vizCatalogActions()
	obj["catalog_summary"] = reg.CatalogPromptSummary()
	obj["registry_items"] = compactRegistryCatalogItems(defs)
	obj["include_advanced"] = includeAdvanced
	if strings.TrimSpace(tier) != "" {
		obj["tier_filter"] = strings.TrimSpace(tier)
	}
	return nil
}

func (t *VizTool) InvokableRun(_ context.Context, argsJSON string, _ ...tool.Option) (string, error) {
	if err := t.Telemetry.preCheck("viz"); err != nil {
		return "", err
	}
	start := time.Now()
	var req struct {
		Action          string             `json:"action"`
		SceneID         string             `json:"scene_id"`
		Component       string             `json:"component"`
		Tier            string             `json:"tier"`
		IncludeAdvanced bool               `json:"include_advanced"`
		PatchBatch      json.RawMessage    `json:"patch_batch"`
		Spec            *scimath.SceneSpec `json:"spec"`
		InputID         string             `json:"input_id"`
		StateID         string             `json:"state_id"`
		Value           any                `json:"value"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
		return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "malformed JSON arguments: "+err.Error(), `resend viz args as {"action":"catalog"}`))
	}
	if req.Action == "" {
		return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "action is required", "use viz catalog to list actions and components"))
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.scenes == nil {
		t.scenes = make(map[string]*scimath.RuntimeScene)
	}

	if t.Viz != nil {
		switch req.Action {
		case "catalog":
			raw, err := t.Viz.Catalog()
			if err != nil {
				return "", t.Telemetry.record("viz", argsJSON, start, err)
			}
			var obj map[string]any
			if json.Unmarshal([]byte(raw), &obj) == nil && obj != nil {
				if req.Component != "" {
					findMatch := func(arrKey string) map[string]any {
						list, _ := obj[arrKey].([]any)
						for _, rawItem := range list {
							if it, ok := rawItem.(map[string]any); ok {
								if name, _ := it["name"].(string); strings.EqualFold(name, req.Component) {
									return it
								}
							}
						}
						return nil
					}
					if it := findMatch("components"); it != nil {
						b, _ := json.Marshal(map[string]any{"actions": vizCatalogActions(), "component": req.Component, "component_info": it})
						return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
					}
					if it := findMatch("doc_modules"); it != nil {
						b, _ := json.Marshal(map[string]any{"actions": vizCatalogActions(), "component": req.Component, "component_info": it})
						return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
					}
					if def, ok := registry.DefaultRegistry().Get(req.Component); ok {
						b, _ := json.Marshal(map[string]any{"actions": vizCatalogActions(), "component": req.Component, "component_info": def})
						return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
					}
					return "", t.Telemetry.record("viz", argsJSON, start, codedErr("UNKNOWN_COMPONENT", fmt.Sprintf("unknown component %q", req.Component), "call viz catalog without component for the full list"))
				}
				if err := enrichCatalogWithRegistry(obj, req.Tier, req.IncludeAdvanced); err != nil {
					return "", t.Telemetry.record("viz", argsJSON, start, err)
				}
				b, err := json.Marshal(obj)
				if err != nil {
					return "", t.Telemetry.record("viz", argsJSON, start, err)
				}
				return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
			}
			if req.Component != "" {
				var items []map[string]any
				_ = json.Unmarshal([]byte(raw), &items)
				for _, it := range items {
					if name, _ := it["name"].(string); strings.EqualFold(name, req.Component) {
						b, _ := json.Marshal(map[string]any{"actions": vizCatalogActions(), "component": req.Component, "component_info": it})
						return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
					}
				}
				if def, ok := registry.DefaultRegistry().Get(req.Component); ok {
					b, _ := json.Marshal(map[string]any{"actions": vizCatalogActions(), "component": req.Component, "component_info": def})
					return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
				}
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("UNKNOWN_COMPONENT", fmt.Sprintf("unknown component %q", req.Component), "call viz catalog without component for the full list"))
			}
			var items any
			_ = json.Unmarshal([]byte(raw), &items)
			respObj := map[string]any{"actions": vizCatalogActions(), "components": items}
			if err := enrichCatalogWithRegistry(respObj, req.Tier, req.IncludeAdvanced); err != nil {
				return "", t.Telemetry.record("viz", argsJSON, start, err)
			}
			b, _ := json.Marshal(respObj)
			return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
		case "get":
			if strings.TrimSpace(req.SceneID) == "" {
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "scene_id is required for get", "set scene_id to an existing scene identifier"))
			}
			sir, ok := t.Viz.(host.SceneIRHost)
			if !ok {
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("SCENE_IR_UNAVAILABLE", "host does not implement SceneIRHost", "attach an astercore host implementing host.SceneIRHost"))
			}
			out, err := sir.GetSceneIR(req.SceneID)
			if err != nil {
				if strings.Contains(err.Error(), "unknown scene_id") {
					return "", t.Telemetry.record("viz", argsJSON, start, codedErr("UNKNOWN_SCENE", err.Error(), "compose the scene first with action compose"))
				}
				return "", t.Telemetry.record("viz", argsJSON, start, err)
			}
			return out, t.Telemetry.record("viz", argsJSON, start, nil)
		case "patch_ir":
			if strings.TrimSpace(req.SceneID) == "" {
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "scene_id is required for patch_ir", "set scene_id and patch_batch"))
			}
			batchStr := strings.TrimSpace(string(req.PatchBatch))
			if batchStr == "" || batchStr == "null" {
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "patch_batch is required for patch_ir", "provide patch_batch as {expect_rev, author, ops}"))
			}
			sir, ok := t.Viz.(host.SceneIRHost)
			if !ok {
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("SCENE_IR_UNAVAILABLE", "host does not implement SceneIRHost", "attach an astercore host implementing host.SceneIRHost"))
			}
			out, err := sir.ApplyScenePatch(req.SceneID, batchStr)
			if err != nil {
				msg := err.Error()
				switch {
				case strings.Contains(msg, "unknown scene_id"):
					return "", t.Telemetry.record("viz", argsJSON, start, codedErr("UNKNOWN_SCENE", msg, "compose the scene first with action compose"))
				case strings.Contains(msg, "REV_CONFLICT"):
					return "", t.Telemetry.record("viz", argsJSON, start, codedErr("REV_CONFLICT", msg, "re-read the scene IR via read scene://<id> or viz(action=\"get\") and retry with the current rev"))
				case strings.Contains(msg, "scientific_locked"):
					return "", t.Telemetry.record("viz", argsJSON, start, codedErr("SCIENTIFIC_LOCKED", msg, "do not mutate scientific_locked fields via patch_ir; inspect locked_fields returned by get"))
				default:
					return "", t.Telemetry.record("viz", argsJSON, start, codedErr("VIZ_PATCH_ERROR", msg, "fix patch_batch ops to match the component schema and re-read IR if needed"))
				}
			}
			t.publishScene(req.SceneID, out)
			return out, t.Telemetry.record("viz", argsJSON, start, nil)
		case "schema":
			raw, err := t.Viz.Schema(req.Component)
			if err != nil {
				return "", t.Telemetry.record("viz", argsJSON, start, err)
			}
			return raw, t.Telemetry.record("viz", argsJSON, start, nil)
		case "compose":
			if req.SceneID == "" {
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "scene_id is required for compose", "set scene_id and spec, or call viz schema for the spec format"))
			}
			var rawArgs map[string]json.RawMessage
			_ = json.Unmarshal([]byte(argsJSON), &rawArgs)
			specJSON := rawArgs["spec"]
			if len(specJSON) == 0 || string(specJSON) == "null" {
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "compose requires spec", "call viz schema for the spec format"))
			}
			var probe struct {
				Inputs     []any           `json:"inputs"`
				State      []any           `json:"state"`
				Derived    []any           `json:"derived"`
				Nodes      []any           `json:"nodes"`
				Components []any           `json:"components"`
				Data       json.RawMessage `json:"data"`
			}
			hasData := false
			if json.Unmarshal(specJSON, &probe) == nil {
				trimmedData := strings.TrimSpace(string(probe.Data))
				hasData = trimmedData != "" && trimmedData != "null" && trimmedData != "[]" && trimmedData != "{}"
				if len(probe.Inputs) == 0 && len(probe.State) == 0 && len(probe.Derived) == 0 && len(probe.Nodes) == 0 && len(probe.Components) == 0 && !hasData {
					return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", fmt.Sprintf("compose spec must declare at least one of inputs, state, derived, nodes, components, or data (got args=%s)", argsJSON), "provide non-empty inputs/state/derived/nodes/components/data inside spec"))
				}
			}
			if diags := asterviz.ValidateSceneSpecStrict(specJSON); len(diags) > 0 {
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("VIZ_SCHEMA_ERROR", strings.Join(diags, "; "), "fix the invalid fields or call viz(action='schema') and retry"))
			}
			out, err := t.Viz.Compose(req.SceneID, specJSON)
			if err != nil {
				return "", t.Telemetry.record("viz", argsJSON, start, err)
			}
			if sc, scErr := asterviz.ComposeInteractiveScene(req.SceneID, []byte(out)); scErr == nil {
				if diags := asterviz.ValidateComposedScene(sc); len(diags) > 0 {
					return "", t.Telemetry.record("viz", argsJSON, start, codedErr("VIZ_BINDING_ERROR", strings.Join(diags, "; "), "fix the component bindings/data_ref and call viz compose again"))
				}
			}
			t.publishScene(req.SceneID, out)
			return out, t.Telemetry.record("viz", argsJSON, start, nil)
		case "patch":
			targetID := req.InputID
			if targetID == "" {
				targetID = req.StateID
			}
			if targetID == "" {
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "input_id or state_id is required for patch", "set input_id/state_id and value"))
			}
			var out string
			var err error
			if sv, ok := t.Viz.(host.StateVizHost); ok {
				out, err = sv.PatchState(req.SceneID, targetID, req.Value)
			} else if f, ok := req.Value.(float64); ok {
				out, err = t.Viz.Patch(req.SceneID, targetID, f)
			} else {
				err = codedErr("INVALID_ARGS", "value must be numeric on this host", "provide numeric value or astercore host")
			}
			if err != nil && strings.Contains(err.Error(), "unknown scene_id") {
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("UNKNOWN_SCENE", err.Error(), "compose the scene first with action compose"))
			}
			if err == nil {
				t.publishScene(req.SceneID, out)
			}
			return out, t.Telemetry.record("viz", argsJSON, start, err)
		case "compile_to":
			aml, err := t.Viz.CompileToAsterML(req.SceneID)
			if err != nil {
				if strings.Contains(err.Error(), "unknown scene_id") {
					return "", t.Telemetry.record("viz", argsJSON, start, codedErr("UNKNOWN_SCENE", err.Error(), "compose the scene first with action compose"))
				}
				return "", t.Telemetry.record("viz", argsJSON, start, err)
			}
			b, _ := json.Marshal(map[string]any{"scene_id": req.SceneID, "asterml": aml})
			return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
		default:
			return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", fmt.Sprintf("unsupported viz action %q", req.Action), "use one of catalog, schema, compose, patch, compile_to, get, patch_ir"))
		}
	}

	switch req.Action {
	case "catalog":
		cat := asterviz.BuiltinCapabilityCatalog()
		if req.Component != "" {
			for _, c := range cat.Components {
				if strings.EqualFold(c.Name, req.Component) {
					b, _ := json.Marshal(map[string]any{"actions": vizCatalogActions(), "component": req.Component, "component_info": c})
					return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
				}
			}
			if def, ok := registry.DefaultRegistry().Get(req.Component); ok {
				b, _ := json.Marshal(map[string]any{"actions": vizCatalogActions(), "component": req.Component, "component_info": def})
				return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
			}
			return "", t.Telemetry.record("viz", argsJSON, start, codedErr("UNKNOWN_COMPONENT", fmt.Sprintf("unknown component %q", req.Component), "call viz catalog without component for the full list"))
		}
		catBytes, _ := json.Marshal(cat)
		var obj map[string]any
		_ = json.Unmarshal(catBytes, &obj)
		if obj == nil {
			obj = map[string]any{}
		}
		if err := enrichCatalogWithRegistry(obj, req.Tier, req.IncludeAdvanced); err != nil {
			return "", t.Telemetry.record("viz", argsJSON, start, err)
		}
		b, _ := json.Marshal(obj)
		return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
	case "get", "patch_ir":
		return "", t.Telemetry.record("viz", argsJSON, start, codedErr("SCENE_IR_UNAVAILABLE", "host does not implement SceneIRHost", "attach an astercore host implementing host.SceneIRHost"))
	case "schema":
		if req.Component != "" {
			b, err := asterviz.ComponentSchemaJSON(req.Component)
			if err != nil {
				return "", t.Telemetry.record("viz", argsJSON, start, codedErr("UNKNOWN_COMPONENT", err.Error(), "call viz catalog without component for the full list"))
			}
			return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
		}
		b, err := asterviz.InteractiveSceneSchemaJSON()
		if err != nil {
			return "", t.Telemetry.record("viz", argsJSON, start, err)
		}
		return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
	case "compose":
		if req.SceneID == "" {
			return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "scene_id is required for compose", "set scene_id and spec, or call viz schema for the spec format"))
		}
		if req.Spec == nil {
			return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "compose requires spec", "call viz schema for the spec format"))
		}
		rs, err := scimath.NewRuntimeScene(*req.Spec)
		if err != nil {
			return "", t.Telemetry.record("viz", argsJSON, start, err)
		}
		t.scenes[req.SceneID] = rs
		b, _ := json.Marshal(map[string]any{"scene_id": req.SceneID, "formatted": rs.LastEval.Formatted, "violations": rs.LastEval.Violations, "wells": len(rs.LastEval.Wells)})
		t.publishScene(req.SceneID, string(b))
		return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
	case "patch":
		targetID := req.InputID
		if targetID == "" {
			targetID = req.StateID
		}
		if targetID == "" {
			return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "input_id is required for patch", "set input_id and value"))
		}
		rs, ok := t.scenes[req.SceneID]
		if !ok {
			return "", t.Telemetry.record("viz", argsJSON, start, codedErr("UNKNOWN_SCENE", fmt.Sprintf("unknown scene_id %q", req.SceneID), "compose the scene first with action compose"))
		}
		fval, ok := req.Value.(float64)
		if !ok {
			return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", "value must be numeric on standalone runtime scene", "pass numeric value"))
		}
		if err := rs.Patch(targetID, fval); err != nil {
			return "", t.Telemetry.record("viz", argsJSON, start, err)
		}
		b, _ := json.Marshal(map[string]any{"scene_id": req.SceneID, "formatted": rs.LastEval.Formatted, "violations": rs.LastEval.Violations, "wells": len(rs.LastEval.Wells)})
		t.publishScene(req.SceneID, string(b))
		return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
	case "compile_to":
		rs, ok := t.scenes[req.SceneID]
		if !ok {
			return "", t.Telemetry.record("viz", argsJSON, start, codedErr("UNKNOWN_SCENE", fmt.Sprintf("unknown scene_id %q", req.SceneID), "compose the scene first with action compose"))
		}
		b, _ := json.Marshal(map[string]any{"scene_id": req.SceneID, "asterml": rs.CompileToAsterML()})
		return string(b), t.Telemetry.record("viz", argsJSON, start, nil)
	default:
		return "", t.Telemetry.record("viz", argsJSON, start, codedErr("INVALID_ARGS", fmt.Sprintf("unsupported viz action %q", req.Action), "use one of catalog, schema, compose, patch, compile_to"))
	}
}

// --- 4. edit (wrapped by Harness Gate) ---

type EditTool struct {
	Doc             *tx.LiveDocument
	Docs            host.DocumentHost
	Gate            *tx.HarnessGate
	WorkspaceLedger *WorkspaceLedger
	Telemetry       *toolTelemetry
	AlwaysAskEdit   bool
	AutoApproveEdit bool
}

func (t *EditTool) Info(context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{
		Name: "edit",
		Desc: "Atomic hybrid & semantic document edit (in-process astercmd command_id batches, ledger://current state ops, line:hash anchors, or target_block_id patches) governed by Harness Gate + Intent WAL",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"uri":             {Type: schema.String, Required: true, Desc: "Target document URI (e.g. vault://exp.asterml or ledger://current)"},
			"expected_hash":   {Type: schema.String, Required: true, Desc: "SHA-256 of current on-disk content the edit is based on (optional for ledger://current)"},
			"idempotency_key": {Type: schema.String, Required: true, Desc: "Idempotency key unique per edit intent"},
			"ops": {
				Type:     schema.Array,
				Required: true,
				Desc:     "Edit operations: either semantic astercmd {command_id, args, client_ref} (inspect commands via read('cmd://list') / read('cmd://describe/<id>')), ledger ops (ledger.upsert, ledger.resolve, ledger.remove on ledger://current), OR surgical {anchor, replacement} / {target_block_id, field, value}",
				ElemInfo: &schema.ParameterInfo{
					Type: schema.Object,
					SubParams: map[string]*schema.ParameterInfo{
						"command_id":      {Type: schema.String, Desc: "In-process astercmd command ID (e.g. group.create, plate.create, plate.assign_wells, step.create, block.insert, block.update, lab.check) or ledger command (ledger.upsert, ledger.resolve, ledger.remove)"},
						"args":            {Type: schema.Object, Desc: "Arguments object for command_id (schema from read('cmd://describe/<id>'))"},
						"client_ref":      {Type: schema.String, Desc: "Optional intra-batch reference ID so later ops (e.g. plate.assign_wells) can reference an ID created earlier in the same batch"},
						"anchor":          {Type: schema.String, Desc: "Line anchor 'line:hash' for raw replacement"},
						"replacement":     {Type: schema.String, Desc: "Replacement text for anchor"},
						"target_block_id": {Type: schema.String, Desc: "Target fenced block id"},
						"field":           {Type: schema.String, Desc: "Field within the target block"},
						"value":           {Type: schema.String, Desc: "New field value"},
					},
				},
			},
		}),
	}, nil
}

// editOpJSON accepts both snake_case keys (as declared in Info) and the
// capitalized keys of tx.EditOp (existing callers/tests).
type editOpJSON struct {
	Anchor        string         `json:"anchor"`
	Replacement   string         `json:"replacement"`
	TargetBlockID string         `json:"target_block_id"`
	Field         string         `json:"field"`
	Value         string         `json:"value"`
	CommandID     string         `json:"command_id"`
	Args          map[string]any `json:"args"`
	ClientRef     string         `json:"client_ref"`
	AnchorAlt     string         `json:"Anchor"`
	ReplAlt       string         `json:"Replacement"`
	TargetAlt     string         `json:"TargetBlockID"`
	FieldAlt      string         `json:"Field"`
	ValueAlt      string         `json:"Value"`
	CommandAlt    string         `json:"CommandID"`
	ArgsAlt       map[string]any `json:"Args"`
	ClientRefAlt  string         `json:"ClientRef"`
}

func (o editOpJSON) toEditOp() tx.EditOp {
	pick := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	args := o.Args
	if args == nil {
		args = o.ArgsAlt
	}
	return tx.EditOp{
		Anchor:        pick(o.Anchor, o.AnchorAlt),
		Replacement:   pick(o.Replacement, o.ReplAlt),
		TargetBlockID: pick(o.TargetBlockID, o.TargetAlt),
		Field:         pick(o.Field, o.FieldAlt),
		Value:         pick(o.Value, o.ValueAlt),
		CommandID:     pick(o.CommandID, o.CommandAlt),
		Args:          args,
		ClientRef:     pick(o.ClientRef, o.ClientRefAlt),
	}
}

func (t *EditTool) InvokableRun(ctx context.Context, argsJSON string, _ ...tool.Option) (string, error) {
	if err := t.Telemetry.preCheck("edit"); err != nil {
		return "", err
	}
	start := time.Now()
	wasInterrupted, hasState, st := tool.GetInterruptState[*EditInterruptState](ctx)
	if !wasInterrupted {
		var req struct {
			URI            string       `json:"uri"`
			ExpectedHash   string       `json:"expected_hash"`
			IdempotencyKey string       `json:"idempotency_key"`
			Ops            []editOpJSON `json:"ops"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
			return "", t.Telemetry.record("edit", argsJSON, start, codedErr("INVALID_ARGS", "malformed JSON arguments: "+err.Error(), "resend edit args as a JSON object with uri, expected_hash, idempotency_key, ops"))
		}
		if strings.HasPrefix(req.URI, "ledger://") {
			if len(req.Ops) == 0 {
				return "", t.Telemetry.record("edit", argsJSON, start, codedErr("INVALID_ARGS", "non-empty ops are required for ledger edit", "provide ledger.upsert, ledger.resolve, or ledger.remove ops"))
			}
			ops := make([]tx.EditOp, len(req.Ops))
			for i, o := range req.Ops {
				ops[i] = o.toEditOp()
			}
			return t.runLedgerEdit(argsJSON, start, req.URI, ops)
		}
		if req.URI == "" || req.ExpectedHash == "" || req.IdempotencyKey == "" || len(req.Ops) == 0 {
			return "", t.Telemetry.record("edit", argsJSON, start, codedErr("INVALID_ARGS", "uri, expected_hash, idempotency_key and non-empty ops are required", "declare all required fields; see edit tool schema"))
		}
		ops := make([]tx.EditOp, len(req.Ops))
		for i, o := range req.Ops {
			ops[i] = o.toEditOp()
		}
		if t.Docs != nil {
			if t.Docs.Dirty() {
				return "", t.Telemetry.record("edit", argsJSON, start, tx.ErrUnsavedDraft)
			}
			if _, err := t.Docs.RefreshContext(); err != nil {
				return "", t.Telemetry.record("edit", argsJSON, start, err)
			}
			if tx.NormalizeHash(t.Docs.DiskHash()) != tx.NormalizeHash(req.ExpectedHash) {
				return "", t.Telemetry.record("edit", argsJSON, start, fmt.Errorf("%w: disk=%s expected=%s | hint: re-read the document and retry with its current hash", tx.ErrConflict, safeShort(t.Docs.DiskHash()), safeShort(req.ExpectedHash)))
			}
			diff, err := t.Docs.PreviewEdit(req.ExpectedHash, ops)
			if err != nil {
				if strings.Contains(err.Error(), tx.ErrModeLabShield.Error()) {
					return "", t.Telemetry.record("edit", argsJSON, start, err)
				}
				return "", t.Telemetry.record("edit", argsJSON, start, codedErr("EDIT_FAILED", err.Error(), "check command_id/args or anchor/target_block_id values, then re-read the document"))
			}
			if t.AutoApproveEdit && !t.AlwaysAskEdit {
				res, err := t.Docs.CommitEdit(req.ExpectedHash, req.IdempotencyKey, ops)
				if err != nil {
					return "", t.Telemetry.record("edit", argsJSON, start, err)
				}
				out, _ := json.Marshal(res)
				return string(out), t.Telemetry.recordOutput("edit", argsJSON, start, string(out), true, res.AffectedIDs, nil)
			}
			opsJSON, _ := json.Marshal(ops)
			return "", tool.StatefulInterrupt(ctx,
				&EditPromptInfo{URI: req.URI, ExpectedHash: req.ExpectedHash, DiffPreview: diff},
				&EditInterruptState{URI: req.URI, ExpectedHash: req.ExpectedHash, IdempotencyKey: req.IdempotencyKey, OpsJSON: opsJSON},
			)
		}
		if t.Doc == nil || t.Gate == nil {
			return "", t.Telemetry.record("edit", argsJSON, start, codedErr("EDIT_UNAVAILABLE", "no active document/gate", "open a session with a document before editing"))
		}
		if t.Gate.ModeLab && t.Gate.ApplyFn == nil {
			return "", t.Telemetry.record("edit", argsJSON, start, tx.ErrModeLabShield)
		}
		if t.Doc.Dirty {
			return "", t.Telemetry.record("edit", argsJSON, start, tx.ErrUnsavedDraft)
		}
		if _, err := t.Doc.RefreshContext(); err != nil {
			return "", t.Telemetry.record("edit", argsJSON, start, err)
		}
		if tx.NormalizeHash(t.Doc.DiskHash) != tx.NormalizeHash(req.ExpectedHash) {
			return "", t.Telemetry.record("edit", argsJSON, start, fmt.Errorf("%w: disk=%s expected=%s | hint: re-read the document and retry with its current hash", tx.ErrConflict, safeShort(t.Doc.DiskHash), safeShort(req.ExpectedHash)))
		}
		var nextSrc string
		var err error
		if t.Gate.ApplyFn != nil {
			nextSrc, err = t.Gate.ApplyFn(t.Doc.Buffer, ops, t.Gate.ModeLab)
		} else {
			nextSrc, err = tx.ApplyHybridEdit(t.Doc.Buffer, ops)
		}
		if err != nil {
			if strings.Contains(err.Error(), tx.ErrModeLabShield.Error()) {
				return "", t.Telemetry.record("edit", argsJSON, start, err)
			}
			return "", t.Telemetry.record("edit", argsJSON, start, codedErr("EDIT_FAILED", err.Error(), "check command_id/args or anchor/target_block_id values, then re-read the document"))
		}
		diff := tx.UnifiedDiff(t.Doc.Buffer, nextSrc, t.Doc.Path)
		if t.AutoApproveEdit && !t.AlwaysAskEdit {
			prevApprove := t.Gate.ApproveFn
			t.Gate.ApproveFn = func(string) bool { return true }
			res, err := t.Gate.ExecuteEdit(t.Doc, req.ExpectedHash, req.IdempotencyKey, ops)
			t.Gate.ApproveFn = prevApprove
			if err != nil {
				return "", t.Telemetry.record("edit", argsJSON, start, err)
			}
			out, _ := json.Marshal(res)
			return string(out), t.Telemetry.recordOutput("edit", argsJSON, start, string(out), true, res.AffectedIDs, nil)
		}
		opsJSON, _ := json.Marshal(ops)
		return "", tool.StatefulInterrupt(ctx,
			&EditPromptInfo{URI: req.URI, ExpectedHash: req.ExpectedHash, DiffPreview: diff},
			&EditInterruptState{URI: req.URI, ExpectedHash: req.ExpectedHash, IdempotencyKey: req.IdempotencyKey, OpsJSON: opsJSON},
		)
	}
	if !hasState {
		return "", fmt.Errorf("missing edit interrupt state")
	}
	ops := st.Ops
	if len(ops) == 0 && len(st.OpsJSON) > 0 {
		if err := json.Unmarshal(st.OpsJSON, &ops); err != nil {
			return "", fmt.Errorf("decode edit interrupt ops: %w", err)
		}
	}
	usedArgs := argsJSON
	if strings.TrimSpace(usedArgs) == "" && len(st.OpsJSON) > 0 {
		usedArgs = string(st.OpsJSON)
	}
	isResume, hasData, ans := tool.GetResumeContext[*ApprovalDecision](ctx)
	if !isResume || !hasData || !ans.Approved {
		return "edit_declined_by_user", t.Telemetry.recordOutput("edit", usedArgs, start, "edit_declined_by_user", false, nil, nil)
	}
	if t.Docs != nil {
		res, err := t.Docs.CommitEdit(st.ExpectedHash, st.IdempotencyKey, ops)
		if err != nil {
			return "", t.Telemetry.record("edit", usedArgs, start, err)
		}
		out, _ := json.Marshal(res)
		return string(out), t.Telemetry.recordOutput("edit", usedArgs, start, string(out), true, res.AffectedIDs, nil)
	}
	prevApprove := t.Gate.ApproveFn
	t.Gate.ApproveFn = func(string) bool { return true }
	res, err := t.Gate.ExecuteEdit(t.Doc, st.ExpectedHash, st.IdempotencyKey, ops)
	t.Gate.ApproveFn = prevApprove
	if err != nil {
		return "", t.Telemetry.record("edit", usedArgs, start, err)
	}
	out, _ := json.Marshal(res)
	return string(out), t.Telemetry.recordOutput("edit", usedArgs, start, string(out), true, res.AffectedIDs, nil)
}

func (t *EditTool) runLedgerEdit(argsJSON string, start time.Time, uri string, ops []tx.EditOp) (string, error) {
	if t.WorkspaceLedger == nil {
		return "", t.Telemetry.record("edit", argsJSON, start, codedErr("LEDGER_UNAVAILABLE", "workspace ledger is not attached", "open a session with a workspace ledger"))
	}
	if uri != "ledger://current" {
		return "", t.Telemetry.record("edit", argsJSON, start, codedErr("INVALID_ARGS", fmt.Sprintf("unsupported ledger edit URI %q", uri), "use uri='ledger://current'"))
	}
	working := make([]WorkspaceEntry, len(t.WorkspaceLedger.Entries))
	copy(working, t.WorkspaceLedger.Entries)
	now := time.Now().UTC().Format(time.RFC3339)

	strArg := func(m map[string]any, key string) string {
		if m == nil {
			return ""
		}
		v, _ := m[key].(string)
		return strings.TrimSpace(v)
	}

	for _, op := range ops {
		switch op.CommandID {
		case "ledger.upsert":
			id := strArg(op.Args, "id")
			kind := InfoStateKind(strArg(op.Args, "kind"))
			summary := strArg(op.Args, "summary")
			if id == "" || kind == "" || summary == "" {
				return "", t.Telemetry.record("edit", argsJSON, start, codedErr("INVALID_ARGS", "ledger.upsert requires args.id, args.kind, and args.summary", "provide id, kind, and summary inside args"))
			}
			entry := WorkspaceEntry{
				ID:            id,
				Kind:          kind,
				Summary:       summary,
				SourceURI:     strArg(op.Args, "source_uri"),
				LinkedBlockID: strArg(op.Args, "linked_block_id"),
				UpdatedAt:     now,
			}
			if r, ok := op.Args["resolved"].(bool); ok {
				entry.Resolved = r
			}
			replaced := false
			for i := range working {
				if working[i].ID == entry.ID {
					working[i] = entry
					replaced = true
					break
				}
			}
			if !replaced {
				working = append(working, entry)
			}
		case "ledger.resolve":
			id := strArg(op.Args, "id")
			if id == "" {
				return "", t.Telemetry.record("edit", argsJSON, start, codedErr("INVALID_ARGS", "ledger.resolve requires args.id", "provide args.id"))
			}
			resolved := true
			if r, ok := op.Args["resolved"].(bool); ok {
				resolved = r
			}
			found := false
			for i := range working {
				if working[i].ID == id {
					working[i].Resolved = resolved
					working[i].UpdatedAt = now
					if s := strArg(op.Args, "summary"); s != "" {
						working[i].Summary = s
					}
					if lb := strArg(op.Args, "linked_block_id"); lb != "" {
						working[i].LinkedBlockID = lb
					}
					found = true
					break
				}
			}
			if !found {
				return "", t.Telemetry.record("edit", argsJSON, start, codedErr("LEDGER_NOT_FOUND", fmt.Sprintf("ledger entry %q not found", id), "read ledger://current to inspect existing entry ids"))
			}
		case "ledger.remove":
			id := strArg(op.Args, "id")
			if id == "" {
				return "", t.Telemetry.record("edit", argsJSON, start, codedErr("INVALID_ARGS", "ledger.remove requires args.id", "provide args.id"))
			}
			next := make([]WorkspaceEntry, 0, len(working))
			for _, e := range working {
				if e.ID != id {
					next = append(next, e)
				}
			}
			working = next
		default:
			return "", t.Telemetry.record("edit", argsJSON, start, codedErr("INVALID_ARGS", fmt.Sprintf("unsupported ledger command %q", op.CommandID), "use ledger.upsert, ledger.resolve, or ledger.remove"))
		}
	}

	t.WorkspaceLedger.Entries = working
	if err := t.WorkspaceLedger.save(); err != nil {
		return "", t.Telemetry.record("edit", argsJSON, start, err)
	}
	snap, err := t.WorkspaceLedger.SnapshotJSON()
	if err != nil {
		return "", t.Telemetry.record("edit", argsJSON, start, err)
	}
	if t.Telemetry != nil && t.Telemetry.Bus != nil {
		sid, tid := t.Telemetry.activeTurn()
		t.Telemetry.Bus.Publish(control.HarnessEvent{
			Kind:       control.EventLedgerUpdated,
			SessionID:  sid,
			TurnID:     tid,
			ToolName:   "edit",
			LedgerJSON: string(snap),
		})
	}
	return string(snap), t.Telemetry.record("edit", argsJSON, start, nil)
}

func safeShort(s string) string {
	r := []rune(s)
	if len(r) <= 8 {
		return s
	}
	return strings.TrimSpace(string(r[:8]))
}
