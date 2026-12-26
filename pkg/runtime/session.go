package runtime

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/aci"
	"github.com/LLLin000/AsterNous/pkg/compaction"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/host"
	astercorehost "github.com/LLLin000/AsterNous/pkg/host/astercore"
	"github.com/LLLin000/AsterNous/pkg/mcp"
	"github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/skills"
	"github.com/LLLin000/AsterNous/pkg/source"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type SessionConfig struct {
	VaultRoot                string
	SessionID                string
	DocID                    string
	Goal                     string
	Model                    einomodel.ToolCallingChatModel
	Host                     *host.Host
	Doc                      *tx.LiveDocument
	Gate                     *tx.HarnessGate
	Router                   *source.Router
	Skills                   *skills.Registry
	MCP                      *mcp.Registry
	MaxMessagesBeforeCompact int // default resolved via resolveModelProfileBudgets
	EnableStreaming          bool
	ACIMode                  ACIMode
	Advisor                  SemanticAdvisor
	ActiveSelection          string
	ActivePageContext        ActivePageContext
	ApprovalMode             ApprovalMode
	AlwaysAskEdit            bool
	AutoApproveEdit          bool
	ModelProfile             *model.ModelProfile
	MaxToolSteps             int
	MaxIterations            int
	MaxSessionTokens         int
	EvalPolicy               EvalPolicy
	AskUserHandler           AskUserHandler
	Schemes                  *SchemeRegistry
	SummarizerModel          einomodel.ToolCallingChatModel
}

type ApprovalRequest struct {
	InterruptID   string
	URI           string
	ExpectedHash  string
	DiffPreview   string
	ToolName      string
	ForceApproval bool
}

// Attachment is a multimodal input to SendContent. Kind: "image" | "text".
type Attachment struct {
	Kind     string
	MIMEType string
	URL      string
	Data     []byte
}

type TurnResult struct {
	TurnID           string
	UserEntryID      string
	EntryID          string
	Text             string
	Reasoning        string
	PendingApproval  *ApprovalRequest
	Compacted        bool
	InputTokens         int
	CachedTokens        int
	CacheWriteTokens    int
	OutputTokens        int
	ActiveContextTokens int
	FinishReason        string
	CostUSD          float64
	Provider         string
	ResolvedModel    string
	FirstTokenMs     int64
	TotalLatencyMs   int64
}

type Session struct {
	Config    SessionConfig
	Host      *host.Host
	Harness   *ScientificHarness
	Workspace *WorkspaceLedger

	mu                 sync.Mutex
	cancelFn           context.CancelFunc
	pending            *LoopCheckpoint
	activePageCtx      ActivePageContext
	estimator          *compaction.OutboundEstimator
	compGate           *compaction.CompactionGate
	prefixGuard        *PrefixEpochGuard
	lastReminderHash   string
	toolClearedThrough int
}

// SetActivePageContext updates the active AsterLab page/view context for
// subsequent turns. It is injected strictly via append-only <system-reminder>
// when its SHA-256 fingerprint changes so L0 prompt cache prefixes stay intact.
func (s *Session) SetActivePageContext(page ActivePageContext) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.activePageCtx = page.clone()
	s.mu.Unlock()
}

// ActivePageContext returns a snapshot copy of the current active page context.
func (s *Session) ActivePageContext() ActivePageContext {
	if s == nil {
		return ActivePageContext{}
	}
	s.mu.Lock()
	cp := s.activePageCtx.clone()
	s.mu.Unlock()
	return cp
}

// CancelSubagent cancels an in-flight delegated subagent by its agentID.
// Returns true if the subagent was active and cancelled.
func (s *Session) CancelSubagent(agentID string) bool {
	if s == nil || s.Harness == nil {
		return false
	}
	return s.Harness.CancelSubagent(agentID)
}

// PrefixGuard returns the session's PrefixEpochGuard for inspecting prefix
// epochs and cache invalidation telemetry.
func (s *Session) PrefixGuard() *PrefixEpochGuard {
	if s == nil {
		return nil
	}
	return s.prefixGuard
}

func newTurnID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "turn-" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("turn-%d", time.Now().UnixNano())
}

func OpenSession(ctx context.Context, cfg SessionConfig) (*Session, error) {
	if cfg.SessionID == "" {
		cfg.SessionID = "default"
	}
	if cfg.Router == nil && strings.TrimSpace(cfg.VaultRoot) != "" {
		cfg.Router = source.NewRouter(source.RouterConfig{VaultRoot: cfg.VaultRoot})
	}
	// Single canonical resolver for compaction & budget defaults.
	_, _, compactMsgs := resolveModelProfileBudgets(HarnessConfig{
		ModelProfile:             cfg.ModelProfile,
		MaxToolSteps:             cfg.MaxToolSteps,
		MaxIterations:            cfg.MaxIterations,
		MaxSessionTokens:         cfg.MaxSessionTokens,
		MaxMessagesBeforeCompact: cfg.MaxMessagesBeforeCompact,
	})
	cfg.MaxMessagesBeforeCompact = compactMsgs

	effectiveHost := cfg.Host
	if effectiveHost == nil {
		effectiveHost = astercorehost.NewHost(cfg.Doc, cfg.Gate)
	}
	if effectiveHost != nil && effectiveHost.Docs != nil {
		if _, err := effectiveHost.Docs.Recover(); err != nil {
			return nil, err
		}
	} else if cfg.Gate != nil {
		if _, err := cfg.Gate.Recover(); err != nil {
			return nil, err
		}
	}
	wl, err := OpenWorkspaceLedger(cfg.VaultRoot, cfg.DocID, cfg.Goal)
	if err != nil {
		return nil, err
	}
	approvalMode := ResolveApprovalMode(cfg.ApprovalMode, cfg.AlwaysAskEdit, cfg.AutoApproveEdit)
	cfg.ApprovalMode = approvalMode
	cfg.AutoApproveEdit = approvalMode == ApprovalAutoEdit
	cfg.AlwaysAskEdit = approvalMode == ApprovalAskEveryTime

	h, err := NewScientificHarness(ctx, HarnessConfig{
		VaultRoot:                cfg.VaultRoot,
		SessionID:                cfg.SessionID,
		Model:                    cfg.Model,
		Host:                     effectiveHost,
		Doc:                      cfg.Doc,
		Gate:                     cfg.Gate,
		Workspace:                wl,
		Router:                   cfg.Router,
		Skills:                   cfg.Skills,
		MCP:                      cfg.MCP,
		EnableStreaming:          cfg.EnableStreaming,
		ACIMode:                  cfg.ACIMode,
		Advisor:                  cfg.Advisor,
		ActiveSelection:          cfg.ActiveSelection,
		ApprovalMode:             cfg.ApprovalMode,
		AlwaysAskEdit:            cfg.AlwaysAskEdit,
		AutoApproveEdit:          cfg.AutoApproveEdit,
		ModelProfile:             cfg.ModelProfile,
		MaxToolSteps:             cfg.MaxToolSteps,
		MaxIterations:            cfg.MaxIterations,
		MaxSessionTokens:         cfg.MaxSessionTokens,
		MaxMessagesBeforeCompact: cfg.MaxMessagesBeforeCompact,
		EvalPolicy:               cfg.EvalPolicy,
		AskUserHandler:           cfg.AskUserHandler,
		Schemes:                  cfg.Schemes,
		SummarizerModel:          cfg.SummarizerModel,
	})
	if err != nil {
		return nil, err
	}
	s := &Session{
		Config:             cfg,
		Host:               effectiveHost,
		Harness:            h,
		Workspace:          wl,
		activePageCtx:      cfg.ActivePageContext.clone(),
		estimator:          compaction.NewOutboundEstimator(),
		compGate:           compaction.NewCompactionGate(),
		prefixGuard:        NewPrefixEpochGuard(),
		toolClearedThrough: -1,
	}
	if cp, err := loadLoopCheckpoint(cfg.VaultRoot, cfg.SessionID); err != nil {
		return nil, err
	} else if cp != nil {
		if isInterruptResolvedInTree(h.Tree, cp.InterruptID) {
			deleteLoopCheckpoint(cfg.VaultRoot, cfg.SessionID)
		} else {
			s.pending = cp
		}
	}
	if err := s.loadScenes(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Session) scenesPath() string {
	return filepath.Join(s.Config.VaultRoot, ".asterlab", "sessions", s.Config.SessionID+".scenes.json")
}

func (s *Session) loadScenes() error {
	if s.Host == nil || s.Host.Viz == nil {
		return nil
	}
	st, ok := s.Host.Viz.(host.SceneStoreHost)
	if !ok {
		return nil
	}
	b, err := os.ReadFile(s.scenesPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(b) == 0 {
		return nil
	}
	return st.RestoreScenes(b)
}

func (s *Session) persistScenes() error {
	if s.Host == nil || s.Host.Viz == nil {
		return nil
	}
	st, ok := s.Host.Viz.(host.SceneStoreHost)
	if !ok {
		return nil
	}
	b, err := st.SnapshotScenes()
	if err != nil || len(b) == 0 {
		return err
	}
	path := s.scenesPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// buildScenePointers builds a lean hot-tail summary of active scenes so full
// raw JSON is never dumped on every turn (model calls read("scene://<id>") on demand).
func (s *Session) buildScenePointers() string {
	if s.Host == nil || s.Host.Viz == nil {
		return ""
	}
	st, ok := s.Host.Viz.(host.SceneStoreHost)
	if !ok {
		return ""
	}
	raw, err := st.SnapshotScenes()
	if err != nil || len(raw) == 0 {
		return ""
	}
	var scenes map[string]json.RawMessage
	if err := json.Unmarshal(raw, &scenes); err != nil || len(scenes) == 0 {
		return ""
	}
	ids := make([]string, 0, len(scenes))
	for id := range scenes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var b strings.Builder
	b.WriteString("\n[Active Interactive Scenes] (compact pointers; call read(\"scene://<id>\") for full state):")
	for _, id := range ids {
		var meta struct {
			Title    string `json:"title"`
			Revision uint64 `json:"revision"`
			Rev      uint64 `json:"rev"`
			Inputs   []struct {
				ID    string  `json:"id"`
				Value float64 `json:"value"`
				Unit  string  `json:"unit"`
			} `json:"inputs"`
			Derived []struct {
				ID        string  `json:"id"`
				Formatted string  `json:"formatted"`
				Value     float64 `json:"value"`
				Unit      string  `json:"unit"`
			} `json:"derived"`
			Nodes []struct {
				ID    string `json:"id"`
				Label string `json:"label"`
			} `json:"nodes"`
		}
		_ = json.Unmarshal(scenes[id], &meta)
		rev := meta.Revision
		if rev == 0 {
			rev = meta.Rev
		}
		fmt.Fprintf(&b, "\n- scene_id=%s rev=%d", id, rev)
		if meta.Title != "" {
			fmt.Fprintf(&b, " title=%q", meta.Title)
		}
		if len(meta.Inputs) > 0 {
			parts := make([]string, 0, min(len(meta.Inputs), 8))
			for i, in := range meta.Inputs {
				if i >= 8 {
					parts = append(parts, fmt.Sprintf("+%d", len(meta.Inputs)-8))
					break
				}
				if in.Unit != "" {
					parts = append(parts, fmt.Sprintf("%s=%g %s", in.ID, in.Value, in.Unit))
				} else {
					parts = append(parts, fmt.Sprintf("%s=%g", in.ID, in.Value))
				}
			}
			fmt.Fprintf(&b, " inputs=[%s]", strings.Join(parts, ", "))
		}
		if len(meta.Derived) > 0 {
			parts := make([]string, 0, min(len(meta.Derived), 8))
			for i, d := range meta.Derived {
				if i >= 8 {
					parts = append(parts, fmt.Sprintf("+%d", len(meta.Derived)-8))
					break
				}
				val := strings.TrimSpace(d.Formatted)
				if val == "" {
					if d.Unit != "" {
						val = fmt.Sprintf("%g %s", d.Value, d.Unit)
					} else {
						val = fmt.Sprintf("%g", d.Value)
					}
				}
				parts = append(parts, fmt.Sprintf("%s=%s", d.ID, val))
			}
			fmt.Fprintf(&b, " derived=[%s]", strings.Join(parts, ", "))
		}
		if len(meta.Nodes) > 0 {
			parts := make([]string, 0, min(len(meta.Nodes), 8))
			for i, nd := range meta.Nodes {
				if i >= 8 {
					parts = append(parts, fmt.Sprintf("+%d", len(meta.Nodes)-8))
					break
				}
				lbl := strings.TrimSpace(nd.Label)
				if lbl == "" {
					lbl = nd.ID
				}
				parts = append(parts, lbl)
			}
			fmt.Fprintf(&b, " nodes=[%s]", strings.Join(parts, ", "))
		}
	}
	return b.String()
}

// PatchScene deterministically patches a live scene input (0 LLM calls),
// persists scenes atomically, and broadcasts EventSceneUpdated.
func (s *Session) PatchScene(sceneID, inputID string, value float64) (string, error) {
	return s.PatchSceneState(sceneID, inputID, value)
}

// PatchSceneState deterministically patches any typed state (number, quantity,
// bool, enum, selection, collection) with 0 LLM calls, persists scenes
// atomically, and broadcasts EventSceneUpdated.
func (s *Session) PatchSceneState(sceneID, stateID string, value any) (string, error) {
	if s.Host == nil || s.Host.Viz == nil {
		return "", codedErr("NO_VIZ_HOST", "no viz host configured", "configure Host.Viz")
	}
	var out string
	var err error
	if sv, ok := s.Host.Viz.(host.StateVizHost); ok {
		out, err = sv.PatchState(sceneID, stateID, value)
	} else if f, ok := value.(float64); ok {
		out, err = s.Host.Viz.Patch(sceneID, stateID, f)
	} else {
		return "", codedErr("NO_STATE_VIZ_HOST", "host does not support non-numeric state patching", "use astercore host")
	}
	if err != nil {
		return "", err
	}
	if err := s.persistScenes(); err != nil {
		return out, err
	}
	var meta struct {
		Revision uint64 `json:"revision"`
	}
	_ = json.Unmarshal([]byte(out), &meta)
	s.publish(control.HarnessEvent{
		Kind:          control.EventSceneUpdated,
		SessionID:     s.Config.SessionID,
		ToolName:      "viz",
		SceneID:       sceneID,
		SceneRevision: meta.Revision,
		SceneJSON:     out,
	})
	return out, nil
}

// CompileSceneToAsterML projects a live scene losslessly to AsterML.
func (s *Session) CompileSceneToAsterML(sceneID string) (string, error) {
	if s.Host == nil || s.Host.Viz == nil {
		return "", codedErr("NO_VIZ_HOST", "no viz host configured", "configure Host.Viz")
	}
	return s.Host.Viz.CompileToAsterML(sceneID)
}

// MutateScene replaces/recomposes a live scene from a full snapshot JSON,
// persists scenes atomically, and broadcasts EventSceneUpdated.
func (s *Session) MutateScene(sceneID string, snapshotJSON []byte) (string, error) {
	if s.Host == nil || s.Host.Viz == nil {
		return "", codedErr("NO_VIZ_HOST", "no viz host configured", "configure Host.Viz")
	}
	sm, ok := s.Host.Viz.(host.SceneMutateHost)
	if !ok {
		return "", codedErr("NO_SCENE_MUTATE_HOST", "host does not support scene snapshot mutation", "use astercore host")
	}
	out, err := sm.ReplaceSceneSnapshot(sceneID, snapshotJSON)
	if err != nil {
		return "", err
	}
	if err := s.persistScenes(); err != nil {
		return out, err
	}
	var meta struct {
		Revision uint64 `json:"revision"`
	}
	_ = json.Unmarshal([]byte(out), &meta)
	s.publish(control.HarnessEvent{
		Kind:          control.EventSceneUpdated,
		SessionID:     s.Config.SessionID,
		ToolName:      "viz",
		SceneID:       sceneID,
		SceneRevision: meta.Revision,
		SceneJSON:     out,
	})
	return out, nil
}

// UpsertLedgerEntry upserts a WorkspaceEntry into the session's WorkspaceLedger
// and publishes EventLedgerUpdated.
func (s *Session) UpsertLedgerEntry(entry WorkspaceEntry) error {
	if s.Workspace == nil {
		return codedErr("LEDGER_UNAVAILABLE", "workspace ledger is not configured", "open session with DocID/VaultRoot")
	}
	if err := s.Workspace.Upsert(entry); err != nil {
		return err
	}
	snap, err := s.Workspace.SnapshotJSON()
	if err != nil {
		return err
	}
	s.publish(control.HarnessEvent{
		Kind:       control.EventLedgerUpdated,
		SessionID:  s.Config.SessionID,
		ToolName:   "edit",
		LedgerJSON: string(snap),
	})
	return nil
}

// LedgerSnapshot returns a copy of all entries currently in the WorkspaceLedger.
func (s *Session) LedgerSnapshot() []WorkspaceEntry {
	if s.Workspace == nil || len(s.Workspace.Entries) == 0 {
		return nil
	}
	out := make([]WorkspaceEntry, len(s.Workspace.Entries))
	copy(out, s.Workspace.Entries)
	return out
}

// PendingApproval returns the suspended approval, if any (incl. recovered
// from a previous process via OpenSession).
func (s *Session) PendingApproval() *ApprovalRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pending == nil {
		return nil
	}
	return &ApprovalRequest{
		InterruptID:   s.pending.InterruptID,
		URI:           s.pending.Pending.URI,
		ExpectedHash:  s.pending.Pending.ExpectedHash,
		DiffPreview:   s.pending.Pending.DiffPreview,
		ToolName:      s.pending.Pending.ToolName,
		ForceApproval: s.pending.Pending.ForceApproval,
	}
}

func (s *Session) publish(ev control.HarnessEvent) {
	if s.Harness != nil && s.Harness.Bus != nil {
		s.Harness.Bus.Publish(ev)
	}
}

func (s *Session) docHash() string {
	if s.Host != nil && s.Host.Docs != nil {
		return s.Host.Docs.DiskHash()
	}
	if s.Config.Doc != nil {
		return s.Config.Doc.DiskHash
	}
	return ""
}

const cancelledTurnCoalesceNotice = "[上一条请求已被用户中断，请忽略上述未完成请求，仅回应以下新请求]"

func sanitizeReplayToolArgs(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "{}"
	}
	if json.Valid([]byte(trimmed)) {
		return trimmed
	}
	if repaired, ok := model.RepairToolArgsJSON(trimmed); ok && json.Valid([]byte(repaired)) {
		return repaired
	}
	return "{}"
}

func lineageEndedWithHollowCancel(entries []tx.SessionEntry) bool {
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		switch e.Kind {
		case "branch", "approval_decision", "confirmed_decision", "doc_snapshot", "rewind", "session_meta":
			continue
		case "assistant":
			return e.Cancelled && strings.TrimSpace(e.Content) == "" && len(e.ToolCalls) == 0
		default:
			return false
		}
	}
	return false
}

func appendOrCoalesceUserMessage(msgs []*schema.Message, userMsg *schema.Message, prevWasCancelled bool) []*schema.Message {
	if userMsg == nil {
		return msgs
	}
	if len(msgs) > 0 && msgs[len(msgs)-1] != nil && msgs[len(msgs)-1].Role == schema.User {
		prev := *msgs[len(msgs)-1]
		sep := "\n\n"
		if prevWasCancelled {
			sep = "\n\n" + cancelledTurnCoalesceNotice + "\n\n"
		}
		if len(prev.UserInputMultiContent) > 0 || len(userMsg.UserInputMultiContent) > 0 {
			var parts []schema.MessageInputPart
			if len(prev.UserInputMultiContent) > 0 {
				parts = append(parts, prev.UserInputMultiContent...)
			} else if strings.TrimSpace(prev.Content) != "" {
				parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: prev.Content})
			}
			parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: sep})
			if len(userMsg.UserInputMultiContent) > 0 {
				parts = append(parts, userMsg.UserInputMultiContent...)
			} else if strings.TrimSpace(userMsg.Content) != "" {
				parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: userMsg.Content})
			}
			prev.UserInputMultiContent = parts
		}
		prev.Content = prev.Content + sep + userMsg.Content
		msgs[len(msgs)-1] = &prev
		return msgs
	}
	return append(msgs, userMsg)
}

// reconstructMessages scans backward to the latest persisted compaction node
// and rebuilds wire-safe full-fidelity messages (including tool_calls, tool_results,
// reasoning, and pinned confirmed decisions) while enforcing OMP/Alma replay hygiene:
//   - drops hollow 0-byte cancelled/empty assistant turns (even if they hold reasoning only)
//   - coalesces adjacent user turns cleanly (marking interrupted prior requests)
//   - synthesizes aborted tool_result entries for any orphaned tool_use calls
//   - sanitizes malformed/empty tool_call arguments to valid JSON "{}"
func reconstructMessages(entries []tx.SessionEntry) []*schema.Message {
	startIdx := 0
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].Kind == "compaction" && strings.TrimSpace(entries[i].Content) != "" {
			startIdx = i
			break
		}
	}

	// Collect confirmed_decision entries from before (and up to) the compaction
	// boundary so every user-confirmed decision survives compaction verbatim.
	var preCompactDecisions []compaction.ConfirmedDecision
	if startIdx > 0 {
		for _, e := range entries[:startIdx] {
			if e.Kind == "confirmed_decision" {
				preCompactDecisions = append(preCompactDecisions, compaction.ConfirmedDecision{
					Question:  e.Question,
					Answer:    e.Answer,
					Timestamp: e.Timestamp,
				})
			}
		}
	}

	msgs := make([]*schema.Message, 0, len(entries)-startIdx)
	seenCallIDs := make(map[string]struct{})
	var pendingCalls []schema.ToolCall
	pendingSet := make(map[string]struct{})
	prevTurnCancelled := false

	flushPendingAbortedTools := func() {
		if len(pendingCalls) == 0 {
			return
		}
		for _, tc := range pendingCalls {
			id := strings.TrimSpace(tc.ID)
			if id == "" {
				continue
			}
			if _, stillPending := pendingSet[id]; !stillPending {
				continue
			}
			delete(pendingSet, id)
			msgs = append(msgs, &schema.Message{
				Role:       schema.Tool,
				ToolCallID: id,
				ToolName:   tc.Function.Name,
				Content:    "[Aborted: tool execution was cancelled by user]",
			})
		}
		pendingCalls = nil
	}

	appendAssistant := func(e tx.SessionEntry) {
		var tcs []schema.ToolCall
		for _, r := range e.ToolCalls {
			id := strings.TrimSpace(r.ID)
			if id != "" {
				seenCallIDs[id] = struct{}{}
			}
			tc := schema.ToolCall{
				ID:       r.ID,
				Type:     r.Type,
				Function: schema.FunctionCall{Name: r.Name, Arguments: sanitizeReplayToolArgs(r.Arguments)},
			}
			tcs = append(tcs, tc)
		}
		// Drop hollow assistant entries (0-byte content & 0 tool calls, including
		// pre-TTFT cancelled tombstones or reasoning-only aborted turns) so strict
		// Anthropic/Gemini/OpenAI wire replay never sees empty assistant messages.
		if strings.TrimSpace(e.Content) == "" && len(tcs) == 0 {
			if e.Cancelled {
				prevTurnCancelled = true
			}
			return
		}
		flushPendingAbortedTools()
		prevTurnCancelled = false
		msg := schema.AssistantMessage(e.Content, tcs)
		msg.ReasoningContent = e.Reasoning
		msgs = append(msgs, msg)
		for _, tc := range tcs {
			if id := strings.TrimSpace(tc.ID); id != "" {
				pendingCalls = append(pendingCalls, tc)
				pendingSet[id] = struct{}{}
			}
		}
	}

	for _, e := range entries[startIdx:] {
		switch e.Kind {
		case "compaction":
			flushPendingAbortedTools()
			var b strings.Builder
			compText := compaction.EnsureConfirmedDecisions(strings.TrimSpace(e.Content), preCompactDecisions)
			b.WriteString(compText)
			if len(e.Invariants) > 0 && !strings.Contains(compText, "[Scientific Invariants Anchor]") {
				b.WriteString("\n[Scientific Invariants Anchor]\n")
				for _, inv := range e.Invariants {
					b.WriteString("- " + inv + "\n")
				}
			}
			msgs = append(msgs, schema.SystemMessage(strings.TrimSpace(b.String())))
		case "user":
			flushPendingAbortedTools()
			msgs = appendOrCoalesceUserMessage(msgs, schema.UserMessage(e.Content), prevTurnCancelled)
			prevTurnCancelled = false
		case "assistant":
			appendAssistant(e)
		case "tool":
			callID := strings.TrimSpace(e.ToolCallID)
			if callID == "" {
				continue
			}
			if _, ok := seenCallIDs[callID]; !ok {
				continue
			}
			delete(pendingSet, callID)
			msgs = append(msgs, &schema.Message{
				Role:       schema.Tool,
				ToolCallID: e.ToolCallID,
				ToolName:   e.ToolName,
				Content:    e.Content,
			})
		case "branch", "approval_decision", "confirmed_decision", "doc_snapshot", "rewind", "session_meta":
			// control & decision metadata records are not raw wire role messages.
		default:
			// Backwards compatibility for legacy entries lacking Kind.
			switch e.Role {
			case "user":
				flushPendingAbortedTools()
				msgs = appendOrCoalesceUserMessage(msgs, schema.UserMessage(e.Content), prevTurnCancelled)
				prevTurnCancelled = false
			case "assistant":
				appendAssistant(e)
			case "system":
				flushPendingAbortedTools()
				msgs = append(msgs, schema.SystemMessage(e.Content))
			case "tool":
				callID := strings.TrimSpace(e.ToolCallID)
				if callID == "" {
					continue
				}
				if _, ok := seenCallIDs[callID]; !ok {
					continue
				}
				delete(pendingSet, callID)
				msgs = append(msgs, &schema.Message{Role: schema.Tool, ToolCallID: e.ToolCallID, ToolName: e.ToolName, Content: e.Content})
			}
		}
	}
	flushPendingAbortedTools()
	return msgs
}

func attachmentParts(text string, atts []Attachment) ([]schema.MessageInputPart, error) {
	parts := []schema.MessageInputPart{{Type: schema.ChatMessagePartTypeText, Text: text}}
	for _, att := range atts {
		switch att.Kind {
		case "image":
			img := &schema.MessageInputImage{}
			img.MIMEType = att.MIMEType
			if att.URL != "" {
				u := att.URL
				img.URL = &u
			}
			if len(att.Data) > 0 {
				b64 := base64.StdEncoding.EncodeToString(att.Data)
				img.Base64Data = &b64
			}
			if img.URL == nil && img.Base64Data == nil {
				return nil, codedErr("INVALID_ATTACHMENT", "image attachment needs URL or Data", "set Attachment.URL or Attachment.Data")
			}
			parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeImageURL, Image: img})
		case "text":
			txt := string(att.Data)
			if txt == "" {
				txt = att.URL
			}
			parts = append(parts, schema.MessageInputPart{Type: schema.ChatMessagePartTypeText, Text: txt})
		default:
			return nil, codedErr("INVALID_ATTACHMENT", fmt.Sprintf("unknown attachment kind %q", att.Kind), `use kind "image" or "text"`)
		}
	}
	return parts, nil
}

func (s *Session) Send(ctx context.Context, userText string, focusStep string) (*TurnResult, error) {
	return s.SendContent(ctx, userText, nil, focusStep)
}

func (s *Session) SendContent(ctx context.Context, userText string, attachments []Attachment, focusStep string) (*TurnResult, error) {
	if s.Harness != nil && s.Harness.Budget != nil {
		s.Harness.Budget.ResetTurnSteps()
	}
	turnID := newTurnID()
	s.Harness.SetActiveTurn(s.Config.SessionID, turnID)
	defer s.Harness.SetActiveTurn(s.Config.SessionID, "")
	res := &TurnResult{TurnID: turnID}

	lineage, err := s.Harness.Tree.Lineage(s.Harness.Tree.ActiveLeaf())
	if err != nil {
		return nil, err
	}
	// Preserve historical user turns byte-for-byte (append-only prefix stability):
	// never strip <system-reminder> from earlier turns mid-history.
	msgs := reconstructMessages(lineage)
	lastPinnedHash := s.lastReminderHash
	if lastPinnedHash == "" {
		lastPinnedHash = ExtractLastReminderFingerprint(msgs)
	}

	modelKey := s.modelCalibrationKey()
	ctxWindow := 0
	compactRatio := 0.0
	maxThreshTokens := 0
	if s.Config.ModelProfile != nil {
		ctxWindow = s.Config.ModelProfile.ContextWindow
		compactRatio = s.Config.ModelProfile.CompactThresholdRatio
		maxThreshTokens = s.Config.ModelProfile.EffectiveCompactionThreshold()
	}

	// Stage 1a: supersede identical duplicate read(uri) bodies under the same doc state.
	if supRes := compaction.SupersedeDuplicateReads(msgs); supRes != nil && supRes.SupersededCount > 0 {
		msgs = supRes.Messages
		s.prefixGuard.AdvanceEpoch("read_supersede")
	}

	// Stage 1b: cursor-anchored toolclear trims old verbose tool outputs (>12 KB
	// outside latest 3, never archiving help://) while locking prefix indices.
	if tcRes, tcErr := compaction.ClearOldToolOutputs(msgs, compaction.ToolClearConfig{
		KeepLatest:     3,
		MinChars:       compaction.DefaultToolInlineBytes,
		ClearedThrough: s.toolClearedThrough,
		ArchiveFn:      compaction.FileToolArchiver(s.Config.VaultRoot, s.Config.SessionID),
	}); tcErr == nil && tcRes != nil {
		if tcRes.ClearedCount > 0 {
			s.prefixGuard.AdvanceEpoch("tool_clear")
		}
		msgs = tcRes.Messages
		s.toolClearedThrough = tcRes.NewClearedThrough
	}

	sysPrompt := ""
	if s.Harness != nil {
		sysPrompt = s.Harness.Instruction
	}
	// Account for the upcoming user turn when evaluating pre-turn compaction triggers.
	provisional := append(append([]*schema.Message(nil), msgs...), schema.UserMessage(userText))
	estTokens := s.estimator.Estimate(modelKey, provisional, sysPrompt)
	needCompact := s.Config.MaxMessagesBeforeCompact > 0 && len(provisional) > s.Config.MaxMessagesBeforeCompact
	if !needCompact && ctxWindow > 0 && compactRatio > 0 && len(provisional) > 4 {
		if should, _ := s.compGate.ShouldCompactWithCeiling(estTokens, ctxWindow, compactRatio, maxThreshTokens); should {
			needCompact = true
		}
	}
	var postCompactReminder string
	if needCompact && len(msgs) > 0 {
		var out *compaction.CompactionResult
		var cerr error
		if len(msgs) > 4 {
			out, cerr = s.Harness.CompactHistoryForce(ctx, msgs, s.Workspace, nil)
		} else {
			keep := len(msgs) - 2
			if keep < 0 {
				keep = 0
			}
			tmpComp := compaction.NewCompactor(compaction.Config{
				MaxMessages:        1,
				KeepRecent:         keep,
				Summarizer:         compaction.DefaultScientificSummarizer,
				HandoffModel:       s.Config.SummarizerModel,
				ConfirmedDecisions: s.confirmedDecisions(),
			})
			out, cerr = tmpComp.Compact(ctx, msgs, s.workspaceInvariants())
		}
		if cerr != nil {
			return nil, cerr
		}
		if out != nil && out.SummarizedCount > 0 {
			if err := s.persistCompactionUninterruptible(turnID, out); err != nil {
				return nil, err
			}
			afterEst := s.estimator.Estimate(modelKey, out.Messages, sysPrompt)
			s.compGate.RecordCompactionOutcome(s.compGate.EffectiveTokens(estTokens), afterEst, ctxWindow)
			s.toolClearedThrough = -1
			s.lastReminderHash = ""
			lastPinnedHash = ""
			s.prefixGuard.AdvanceEpoch("pre_turn_compaction")
			msgs = PruneStaleSystemReminders(out.Messages, false)
			res.Compacted = true
			postCompactReminder = compaction.PostCompactionReminder(out)
		}
	}

	// OMP-style append-only <system-reminder> pinning:
	// Compute SHA-256 fingerprint of L1/L2/L3 reminder (+ ActivePageContext + active scene pointers).
	// Append it to the current user turn ONLY when it is the first turn, right
	// after compaction, or the fingerprint changed since the last pinned turn —
	// and persist THAT frozen user message so turn N-1's wire bytes NEVER mutate!
	pageCtx := s.ActivePageContext()
	tail, _, err := BuildTailReminderWithPage(s.Workspace, s.Config.Doc, focusStep, pageCtx)
	if err != nil {
		return nil, err
	}
	if ptrs := s.buildScenePointers(); ptrs != "" {
		if idx := strings.LastIndex(tail, systemReminderCloseTag); idx >= 0 {
			tail = tail[:idx] + strings.TrimLeft(ptrs, "\n") + "\n" + tail[idx:]
		} else {
			tail += ptrs
		}
	}
	reminderFP := ReminderFingerprint(tail)
	pinReminder := lastPinnedHash == "" || reminderFP != lastPinnedHash

	var wsHost host.WorkspaceHost
	var docHost host.DocumentHost
	if s.Host != nil {
		wsHost = s.Host.Workspace
		docHost = s.Host.Docs
	}
	refBlock, _ := ResolveInlineURIReferences(ctx, userText, RefResolverDeps{
		VaultRoot:       s.Config.VaultRoot,
		Workspace:       wsHost,
		Router:          s.Config.Router,
		Docs:            docHost,
		Doc:             s.Config.Doc,
		WorkspaceLedger: s.Workspace,
	})
	displayText := FormatDisplayTextWithRefs(userText)

	var frozenUser strings.Builder
	frozenUser.WriteString(userText)
	if refBlock != "" {
		frozenUser.WriteString("\n" + refBlock)
	}
	if pinReminder {
		frozenUser.WriteString("\n" + tail)
		s.lastReminderHash = reminderFP
	}
	if postCompactReminder != "" {
		frozenUser.WriteString("\n" + postCompactReminder)
	}
	var preTurnSteered []string
	if s.Harness.Steering != nil {
		for _, m := range s.Harness.Steering.Drain() {
			m = strings.TrimSpace(m)
			if m == "" {
				continue
			}
			preTurnSteered = append(preTurnSteered, m)
			frozenUser.WriteString("\n" + m)
		}
	}
	if s.Harness.ACI != nil && (s.Config.ACIMode == ACIKeyword || s.Config.ACIMode == ACINLRouter) {
		if adv := buildAdvisoryReminder(ctx, s.Harness.ACI, userText, s.Config.ACIMode); adv != "" {
			frozenUser.WriteString("\n" + adv)
		}
	}
	frozenText := frozenUser.String()

	userEntryID, err := s.Harness.Tree.Append(tx.SessionEntry{
		Kind:        "user",
		Role:        "user",
		Content:     frozenText,
		DisplayText: displayText,
		DocID:       s.Config.DocID,
		DocHash:     s.docHash(),
	})
	if err != nil {
		return nil, err
	}
	res.UserEntryID = userEntryID

	userMsg := schema.UserMessage(frozenText)
	if len(attachments) > 0 {
		parts, err := attachmentParts(frozenText, attachments)
		if err != nil {
			return nil, err
		}
		userMsg.UserInputMultiContent = parts
	}
	msgs = appendOrCoalesceUserMessage(msgs, userMsg, !res.Compacted && lineageEndedWithHollowCancel(lineage))

	rawPreTurnEst := compaction.EstimateRawTokens(msgs, sysPrompt)

	turnCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.cancelFn = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		s.cancelFn = nil
		s.mu.Unlock()
	}()

	midCompactFn := func(mctx context.Context, cur []*schema.Message, lastPrompt int) ([]*schema.Message, *compaction.CompactionResult, error) {
		if lastPrompt > 0 {
			s.compGate.RecordPromptUsage(lastPrompt)
		}
		working := cur
		if supRes := compaction.SupersedeDuplicateReads(working); supRes != nil && supRes.SupersededCount > 0 {
			working = supRes.Messages
			s.prefixGuard.AdvanceEpoch("mid_read_supersede")
		}
		if tcRes, tcErr := compaction.ClearOldToolOutputs(working, compaction.ToolClearConfig{
			KeepLatest:     3,
			MinChars:       compaction.DefaultToolInlineBytes,
			ClearedThrough: s.toolClearedThrough,
			ArchiveFn:      compaction.FileToolArchiver(s.Config.VaultRoot, s.Config.SessionID),
		}); tcErr == nil && tcRes != nil {
			if tcRes.ClearedCount > 0 {
				s.prefixGuard.AdvanceEpoch("mid_tool_clear")
			}
			working = tcRes.Messages
			s.toolClearedThrough = tcRes.NewClearedThrough
		}
		if ctxWindow <= 0 || compactRatio <= 0 || len(working) <= 6 {
			return working, nil, nil
		}
		curEst := s.estimator.Estimate(modelKey, working, sysPrompt)
		if should, _ := s.compGate.ShouldCompactWithCeiling(curEst, ctxWindow, compactRatio, maxThreshTokens); !should {
			return working, nil, nil
		}
		body := working
		if len(body) > 0 && body[0] != nil && body[0].Role == schema.System && body[0].Content == sysPrompt {
			body = body[1:]
		}
		cres, cerr := s.Harness.CompactHistoryForce(mctx, body, s.Workspace, nil)
		if cerr != nil || cres == nil || cres.SummarizedCount <= 0 {
			return working, nil, cerr
		}
		afterEst := s.estimator.Estimate(modelKey, cres.Messages, sysPrompt)
		s.compGate.RecordCompactionOutcome(s.compGate.EffectiveTokens(curEst), afterEst, ctxWindow)
		s.toolClearedThrough = -1
		s.lastReminderHash = ""
		return cres.Messages, cres, nil
	}

	forceCompactFn := func(fctx context.Context, cur []*schema.Message, reason string) ([]*schema.Message, *compaction.CompactionResult, error) {
		body := cur
		if len(body) > 0 && body[0] != nil && body[0].Role == schema.System && body[0].Content == sysPrompt {
			body = body[1:]
		}
		if supRes := compaction.SupersedeDuplicateReads(body); supRes != nil && supRes.SupersededCount > 0 {
			body = supRes.Messages
		}
		if tcRes, tcErr := compaction.ClearOldToolOutputs(body, compaction.ToolClearConfig{
			KeepLatest:     2,
			MinChars:       compaction.DefaultToolInlineBytes,
			ClearedThrough: -1,
			ArchiveFn:      compaction.FileToolArchiver(s.Config.VaultRoot, s.Config.SessionID),
		}); tcErr == nil && tcRes != nil {
			body = tcRes.Messages
		}
		if len(body) == 0 {
			return cur, nil, nil
		}
		curEst := s.estimator.Estimate(modelKey, body, sysPrompt)
		var cres *compaction.CompactionResult
		var cerr error
		if len(body) > 4 {
			cres, cerr = s.Harness.CompactHistoryForce(fctx, body, s.Workspace, nil)
		} else {
			keep := len(body) / 2
			if keep >= len(body) {
				keep = len(body) - 1
			}
			tmpComp := compaction.NewCompactor(compaction.Config{
				MaxMessages:        1,
				KeepRecent:         keep,
				Summarizer:         compaction.DefaultScientificSummarizer,
				HandoffModel:       s.Config.SummarizerModel,
				ConfirmedDecisions: s.confirmedDecisions(),
			})
			cres, cerr = tmpComp.Compact(fctx, body, s.workspaceInvariants())
		}
		if cerr != nil || cres == nil {
			return cur, nil, cerr
		}
		afterEst := s.estimator.Estimate(modelKey, cres.Messages, sysPrompt)
		s.compGate.RecordCompactionOutcome(s.compGate.EffectiveTokens(curEst), afterEst, ctxWindow)
		s.toolClearedThrough = -1
		s.lastReminderHash = ""
		return cres.Messages, cres, nil
	}

	aboveThresholdFn := func(cur []*schema.Message, lastPrompt int) bool {
		if ctxWindow <= 0 || compactRatio <= 0 {
			return false
		}
		limit := maxThreshTokens
		if limit <= 0 {
			limit = int(float64(ctxWindow) * compactRatio)
		}
		if ctxWindow >= 1_000_000 && limit > compaction.DefaultCompactionTokenCeiling {
			limit = compaction.DefaultCompactionTokenCeiling
		}
		est := s.estimator.Estimate(modelKey, cur, sysPrompt)
		eff := s.compGate.EffectiveTokens(est)
		if lastPrompt > eff {
			eff = lastPrompt
		}
		return limit > 0 && eff >= limit
	}

	s.publish(control.HarnessEvent{
		Kind:        control.EventTurnStarted,
		SessionID:   s.Config.SessionID,
		TurnID:      turnID,
		UserEntryID: userEntryID,
	})
	if len(preTurnSteered) > 0 {
		s.publish(control.HarnessEvent{
			Kind:      control.EventSteeringDrained,
			SessionID: s.Config.SessionID,
			TurnID:    turnID,
			Text:      strings.Join(preTurnSteered, "\n"),
		})
	}
	start := time.Now()
	outcome, runErr := s.Harness.RunTurnWithHooks(turnCtx, turnID, msgs, start, LoopHooks{
		MidTurnCompact:        midCompactFn,
		ForceCompact:          forceCompactFn,
		AboveCompactThreshold: aboveThresholdFn,
		PrefixGuard:           s.prefixGuard,
	})
	res.TotalLatencyMs = time.Since(start).Milliseconds()

	// All-exit-path guarantee: persist any mid-turn compactions regardless of
	// normal return, user cancel, watchdog abort, approval checkpoint, or error,
	// without reusing the potentially canceled turnCtx.
	if outcome != nil && len(outcome.MidTurnCompactions) > 0 {
		for _, cres := range outcome.MidTurnCompactions {
			_ = s.persistCompactionUninterruptible(turnID, cres)
			res.Compacted = true
		}
	}

	assistantEntryID := ""
	if outcome != nil {
		assistantEntryID = outcome.LastEntryID
		res.EntryID = assistantEntryID
		res.Text = outcome.Text
		res.Reasoning = outcome.Reasoning
		res.InputTokens = outcome.InputTokens
		res.CachedTokens = outcome.CachedTokens
		res.CacheWriteTokens = outcome.CacheWriteTokens
		res.OutputTokens = outcome.OutputTokens
		res.ActiveContextTokens = outcome.ActiveContextTokens
		res.FinishReason = outcome.FinishReason
		res.CostUSD = outcome.CostUSD
		res.Provider = outcome.Provider
		res.ResolvedModel = outcome.ResolvedModel
		res.FirstTokenMs = outcome.FirstTokenMs
		stepPrompt := outcome.LastStepPromptTokens
		if stepPrompt <= 0 {
			stepPrompt = outcome.InputTokens
		}
		if stepPrompt > 0 {
			s.estimator.ObserveActual(modelKey, rawPreTurnEst, stepPrompt)
			s.compGate.RecordPromptUsage(stepPrompt)
		}
	}

	if outcome != nil && outcome.Checkpoint != nil {
		cp := outcome.Checkpoint
		s.mu.Lock()
		s.pending = cp
		s.mu.Unlock()
		if err := saveLoopCheckpoint(s.Config.VaultRoot, s.Config.SessionID, cp); err != nil {
			return nil, err
		}
		appr := &ApprovalRequest{
			InterruptID:   cp.InterruptID,
			URI:           cp.Pending.URI,
			ExpectedHash:  cp.Pending.ExpectedHash,
			DiffPreview:   cp.Pending.DiffPreview,
			ToolName:      cp.Pending.ToolName,
			ForceApproval: cp.Pending.ForceApproval,
		}
		res.PendingApproval = appr
		s.publish(control.HarnessEvent{
			Kind:          control.EventApprovalRequired,
			SessionID:     s.Config.SessionID,
			TurnID:        turnID,
			ToolName:      appr.ToolName,
			InterruptID:   appr.InterruptID,
			URI:           appr.URI,
			ForceApproval: appr.ForceApproval,
			DiffPreview:   appr.DiffPreview,
		})
		_ = s.Harness.Trace.Record(tx.TraceEvent{
			Kind: "llm", TurnID: turnID, DurationMs: res.TotalLatencyMs,
			InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
		})
		return res, nil
	}

	if runErr != nil {
		isCancelled := errors.Is(runErr, context.Canceled) || errors.Is(turnCtx.Err(), context.Canceled)
		// Always persist a Cancelled tombstone (even on 0-byte pre-TTFT abort)
		// so reload never leaves an orphaned user bubble without "已停止生成".
		if isCancelled && assistantEntryID == "" {
			usage := buildTurnUsageRecord(s.Harness.loopConfig(turnID), outcome, start)
			if usage != nil {
				usage.ContextTokens = 0
			}
			if id, aerr := s.Harness.Tree.Append(tx.SessionEntry{
				Kind:      "assistant",
				Role:      "assistant",
				Content:   res.Text,
				Reasoning: res.Reasoning,
				Cancelled: true,
				Usage:     usage,
				DocHash:   s.docHash(),
			}); aerr == nil {
				assistantEntryID = id
				res.EntryID = id
			}
		}
		_ = s.Harness.Trace.Record(tx.TraceEvent{
			Kind: "llm", TurnID: turnID, DurationMs: res.TotalLatencyMs,
			InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
			IsError: true, ErrorCode: runErr.Error(),
		})
		if turnCtx.Err() != nil || isCancelled {
			s.publish(control.HarnessEvent{
				Kind:        control.EventTurnCancelled,
				SessionID:   s.Config.SessionID,
				TurnID:      turnID,
				EntryID:     assistantEntryID,
				UserEntryID: userEntryID,
				Cancelled:   true,
				Error:       runErr.Error(),
			})
		} else {
			s.publish(control.HarnessEvent{
				Kind:        control.EventError,
				SessionID:   s.Config.SessionID,
				TurnID:      turnID,
				EntryID:     assistantEntryID,
				UserEntryID: userEntryID,
				Error:       runErr.Error(),
			})
		}
		return res, runErr
	}

	if assistantEntryID == "" && s.Harness != nil && s.Harness.Tree != nil {
		assistantEntryID = s.Harness.Tree.ActiveLeaf()
		res.EntryID = assistantEntryID
	}

	_ = s.Harness.Trace.Record(tx.TraceEvent{
		Kind: "llm", TurnID: turnID, DurationMs: res.TotalLatencyMs,
		InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
	})
	if s.Harness != nil && s.Harness.Budget != nil {
		if warn, _ := s.Harness.Budget.RecordTokens(res.InputTokens + res.OutputTokens); warn {
			s.publish(control.HarnessEvent{Kind: control.EventBudgetWarning, SessionID: s.Config.SessionID, TurnID: turnID})
		}
	}
	s.publish(control.HarnessEvent{
		Kind:             control.EventTurnCompleted,
		SessionID:        s.Config.SessionID,
		TurnID:           turnID,
		EntryID:          assistantEntryID,
		UserEntryID:      userEntryID,
		FirstTokenMs:     res.FirstTokenMs,
		DurationMs:       res.TotalLatencyMs,
		CostUSD:          res.CostUSD,
		InputTokens:      res.InputTokens,
		OutputTokens:     res.OutputTokens,
		CachedTokens:     res.CachedTokens,
		CacheWriteTokens: res.CacheWriteTokens,
		ContextTokens:    res.ActiveContextTokens,
	})
	_ = s.persistScenes()
	return res, nil
}

func (s *Session) modelCalibrationKey() string {
	if s.Config.ModelProfile != nil && s.Config.ModelProfile.Name != "" {
		return s.Config.ModelProfile.Name
	}
	return "default"
}

// persistCompactionUninterruptible writes a compaction node + kept tail to
// SessionTree and emits EventContextCompacted without depending on turnCtx,
// guaranteeing mid-turn compactions survive cancels, errors, and watchdogs.
func (s *Session) persistCompactionUninterruptible(turnID string, out *compaction.CompactionResult) error {
	if out == nil || s.Harness == nil || s.Harness.Tree == nil {
		return nil
	}
	var summaryParts []string
	for _, m := range out.Messages {
		if m != nil && m.Role == schema.System && strings.TrimSpace(m.Content) != "" {
			summaryParts = append(summaryParts, strings.TrimSpace(m.Content))
		}
	}
	var invLines []string
	for _, inv := range out.Anchored {
		invLines = append(invLines, fmt.Sprintf("%s: %s", inv.Kind, inv.Value))
	}
	compContent := strings.Join(summaryParts, "\n\n")
	if compContent == "" {
		compContent = fmt.Sprintf("[Compacted %d message(s)]", out.SummarizedCount)
	}
	if _, err := s.Harness.Tree.Append(tx.SessionEntry{
		Kind:       "compaction",
		Role:       "system",
		Content:    compContent,
		Invariants: invLines,
		DocHash:    s.docHash(),
	}); err != nil {
		return err
	}
	for _, m := range out.Messages {
		if m == nil || m.Role == schema.System {
			continue
		}
		content := m.Content
		if m.Role == schema.User {
			content = StripSystemReminderBlocks(content)
			if strings.TrimSpace(content) == "" {
				continue
			}
		}
		entry := tx.SessionEntry{
			Kind:       string(m.Role),
			Role:       string(m.Role),
			Content:    content,
			Reasoning:  m.ReasoningContent,
			ToolCallID: m.ToolCallID,
			ToolName:   m.ToolName,
			DocHash:    s.docHash(),
		}
		for _, tc := range m.ToolCalls {
			entry.ToolCalls = append(entry.ToolCalls, tx.ToolCallRecord{
				ID: tc.ID, Type: tc.Type, Name: tc.Function.Name, Arguments: tc.Function.Arguments,
			})
		}
		if _, err := s.Harness.Tree.Append(entry); err != nil {
			return err
		}
	}
	s.publish(control.HarnessEvent{
		Kind:                control.EventContextCompacted,
		TurnID:              turnID,
		CompactedCount:      out.SummarizedCount,
		PreservedInvariants: invLines,
		Text:                compContent,
	})
	return nil
}

func appendToLastUser(msgs []*schema.Message, suffix string) []*schema.Message {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i] != nil && msgs[i].Role == schema.User {
			cp := *msgs[i]
			cp.Content += suffix
			msgs[i] = &cp
			return msgs
		}
	}
	return append(msgs, schema.UserMessage(suffix))
}

func extractApprovalDecisionInterruptID(content string) string {
	idx := strings.Index(content, "interrupt=")
	if idx < 0 {
		return ""
	}
	rest := content[idx+len("interrupt="):]
	if sp := strings.IndexAny(rest, " \t\r\n"); sp >= 0 {
		return strings.TrimSpace(rest[:sp])
	}
	return strings.TrimSpace(rest)
}

func isInterruptResolvedInTree(tree *tx.SessionTree, interruptID string) bool {
	want := strings.TrimSpace(interruptID)
	if tree == nil || want == "" {
		return false
	}
	lineage, err := tree.Lineage(tree.ActiveLeaf())
	if err != nil {
		return false
	}
	for _, e := range lineage {
		if e.Kind == "approval_decision" && extractApprovalDecisionInterruptID(e.Content) == want {
			return true
		}
	}
	return false
}

func (s *Session) RespondApproval(ctx context.Context, interruptID string, approved bool) (*TurnResult, error) {
	return s.RespondApprovalWithAnswer(ctx, interruptID, approved, "")
}

// RespondApprovalWithAnswer resumes a suspended approval or ask_user checkpoint
// while carrying an explicit user answer (selected option(s) or freeform text)
// directly into PendingWrite.UserAnswer without polluting SteeringQueue.
func (s *Session) RespondApprovalWithAnswer(ctx context.Context, interruptID string, approved bool, answer string) (*TurnResult, error) {
	s.mu.Lock()
	cp := s.pending
	s.mu.Unlock()
	if cp == nil {
		return nil, codedErr("NO_PENDING_APPROVAL", "no pending approval to resume", "call Send and wait for an approval request first")
	}
	if interruptID != "" && cp.InterruptID != interruptID {
		return nil, codedErr("INTERRUPT_MISMATCH", fmt.Sprintf("interrupt %q does not match pending %q", interruptID, cp.InterruptID), "use the interrupt_id returned by PendingApproval()")
	}
	s.mu.Lock()
	s.pending = nil
	s.mu.Unlock()
	deleteLoopCheckpoint(s.Config.VaultRoot, s.Config.SessionID)

	// Unconditionally guarantee s.pending and .pending.json stay cleared on exit
	// unless ResumeTurn explicitly arms a brand-new follow-up checkpoint.
	rearmedNextCheckpoint := false
	defer func() {
		if !rearmedNextCheckpoint {
			s.mu.Lock()
			s.pending = nil
			s.mu.Unlock()
			deleteLoopCheckpoint(s.Config.VaultRoot, s.Config.SessionID)
		}
	}()

	cp.Pending.UserAnswer = strings.TrimSpace(answer)

	// Persist the user's explicit approval decision in SessionTree.
	decision := approved
	decisionContent := fmt.Sprintf("approval=%v tool=%s interrupt=%s", approved, cp.Pending.ToolName, cp.InterruptID)
	if cp.Pending.UserAnswer != "" {
		decisionContent += fmt.Sprintf(" answer=%q", cp.Pending.UserAnswer)
	}
	_, _ = s.Harness.Tree.Append(tx.SessionEntry{
		Kind:     "approval_decision",
		Role:     "user",
		ToolName: cp.Pending.ToolName,
		Approved: &decision,
		Content:  decisionContent,
		DocHash:  s.docHash(),
	})

	// Notify subscribers immediately that this interrupt has been resolved so UI
	// approval / ForceApproval banners clear unconditionally even on live resume.
	s.publish(control.HarnessEvent{
		Kind:        control.EventApprovalResolved,
		SessionID:   s.Config.SessionID,
		TurnID:      cp.TurnID,
		ToolName:    cp.Pending.ToolName,
		InterruptID: cp.InterruptID,
		URI:         cp.Pending.URI,
		Approved:    approved,
	})

	turnID := newTurnID()
	s.Harness.SetActiveTurn(s.Config.SessionID, turnID)
	defer s.Harness.SetActiveTurn(s.Config.SessionID, "")
	res := &TurnResult{TurnID: turnID}
	start := time.Now()
	s.publish(control.HarnessEvent{
		Kind:      control.EventTurnStarted,
		SessionID: s.Config.SessionID,
		TurnID:    turnID,
	})

	outcome, runErr := s.Harness.ResumeTurn(ctx, turnID, cp, approved, start)
	res.TotalLatencyMs = time.Since(start).Milliseconds()
	assistantEntryID := ""
	if outcome != nil {
		assistantEntryID = outcome.LastEntryID
		res.EntryID = assistantEntryID
		res.Text = outcome.Text
		res.Reasoning = outcome.Reasoning
		res.InputTokens = outcome.InputTokens
		res.CachedTokens = outcome.CachedTokens
		res.CacheWriteTokens = outcome.CacheWriteTokens
		res.OutputTokens = outcome.OutputTokens
		res.ActiveContextTokens = outcome.ActiveContextTokens
		res.CostUSD = outcome.CostUSD
		res.Provider = outcome.Provider
		res.ResolvedModel = outcome.ResolvedModel
		res.FirstTokenMs = outcome.FirstTokenMs
	}

	if outcome != nil && outcome.Checkpoint != nil {
		nextCP := outcome.Checkpoint
		s.mu.Lock()
		s.pending = nextCP
		s.mu.Unlock()
		rearmedNextCheckpoint = true
		if err := saveLoopCheckpoint(s.Config.VaultRoot, s.Config.SessionID, nextCP); err != nil {
			rearmedNextCheckpoint = false
			return nil, err
		}
		appr := &ApprovalRequest{
			InterruptID:   nextCP.InterruptID,
			URI:           nextCP.Pending.URI,
			ExpectedHash:  nextCP.Pending.ExpectedHash,
			DiffPreview:   nextCP.Pending.DiffPreview,
			ToolName:      nextCP.Pending.ToolName,
			ForceApproval: nextCP.Pending.ForceApproval,
		}
		res.PendingApproval = appr
		s.publish(control.HarnessEvent{
			Kind:          control.EventApprovalRequired,
			SessionID:     s.Config.SessionID,
			TurnID:        turnID,
			ToolName:      appr.ToolName,
			InterruptID:   appr.InterruptID,
			URI:           appr.URI,
			ForceApproval: appr.ForceApproval,
			DiffPreview:   appr.DiffPreview,
		})
		_ = s.Harness.Trace.Record(tx.TraceEvent{
			Kind: "approval", TurnID: turnID, DurationMs: res.TotalLatencyMs,
			InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
		})
		return res, nil
	}

	if runErr != nil {
		isCancelled := errors.Is(runErr, context.Canceled) || errors.Is(ctx.Err(), context.Canceled)
		if isCancelled && assistantEntryID == "" {
			usage := buildTurnUsageRecord(s.Harness.loopConfig(turnID), outcome, start)
			if usage != nil {
				usage.ContextTokens = 0
			}
			if id, aerr := s.Harness.Tree.Append(tx.SessionEntry{
				Kind:      "assistant",
				Role:      "assistant",
				Content:   res.Text,
				Reasoning: res.Reasoning,
				Cancelled: true,
				Usage:     usage,
				DocHash:   s.docHash(),
			}); aerr == nil {
				assistantEntryID = id
				res.EntryID = id
			}
		}
		_ = s.Harness.Trace.Record(tx.TraceEvent{
			Kind: "approval", TurnID: turnID, DurationMs: res.TotalLatencyMs,
			InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
			IsError: true, ErrorCode: runErr.Error(),
		})
		if ctx.Err() != nil || isCancelled {
			s.publish(control.HarnessEvent{
				Kind:      control.EventTurnCancelled,
				SessionID: s.Config.SessionID,
				TurnID:    turnID,
				EntryID:   assistantEntryID,
				Cancelled: true,
				Error:     runErr.Error(),
			})
		} else {
			s.publish(control.HarnessEvent{
				Kind:      control.EventError,
				SessionID: s.Config.SessionID,
				TurnID:    turnID,
				EntryID:   assistantEntryID,
				Error:     runErr.Error(),
			})
		}
		return res, runErr
	}

	if assistantEntryID == "" && s.Harness != nil && s.Harness.Tree != nil {
		assistantEntryID = s.Harness.Tree.ActiveLeaf()
		res.EntryID = assistantEntryID
	}

	_ = s.Harness.Trace.Record(tx.TraceEvent{
		Kind: "approval", TurnID: turnID, DurationMs: res.TotalLatencyMs,
		InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
	})
	s.publish(control.HarnessEvent{
		Kind:             control.EventTurnCompleted,
		SessionID:        s.Config.SessionID,
		TurnID:           turnID,
		EntryID:          assistantEntryID,
		FirstTokenMs:     res.FirstTokenMs,
		DurationMs:       res.TotalLatencyMs,
		CostUSD:          res.CostUSD,
		InputTokens:      res.InputTokens,
		OutputTokens:     res.OutputTokens,
		CachedTokens:     res.CachedTokens,
		CacheWriteTokens: res.CacheWriteTokens,
		ContextTokens:    res.ActiveContextTokens,
	})
	return res, nil
}

func (s *Session) Steer(msg string) {
	if s.Harness != nil && s.Harness.Steering != nil {
		s.Harness.Steering.Push(msg)
	}
}

func (s *Session) PendingSteerings() []string {
	if s.Harness == nil || s.Harness.Steering == nil {
		return nil
	}
	return s.Harness.Steering.PeekAll()
}

func (s *Session) RemoveSteering(idx int) (string, bool) {
	if s.Harness == nil || s.Harness.Steering == nil {
		return "", false
	}
	return s.Harness.Steering.Remove(idx)
}

// QueueFollowUp appends a follow-up message to run after the active turn yields.
func (s *Session) QueueFollowUp(msg string) {
	if s.Harness != nil && s.Harness.FollowUp != nil {
		s.Harness.FollowUp.Push(msg)
	}
}

func (s *Session) PendingFollowUps() []string {
	if s.Harness == nil || s.Harness.FollowUp == nil {
		return nil
	}
	return s.Harness.FollowUp.PeekAll()
}

func (s *Session) RemoveFollowUp(idx int) (string, bool) {
	if s.Harness == nil || s.Harness.FollowUp == nil {
		return "", false
	}
	return s.Harness.FollowUp.Remove(idx)
}

func (s *Session) PopFollowUp() (string, bool) {
	if s.Harness == nil || s.Harness.FollowUp == nil {
		return "", false
	}
	return s.Harness.FollowUp.Pop()
}

// ApproveForSession caches a session-scoped grant for the pending interrupt's
// (tool, URI) category (for ApprovalSessionSmart mode) and approves the edit.
// Irreversible/destructive ForceApproval writes and ask_user prompts NEVER
// allow session-wide grants.
func (s *Session) ApproveForSession(ctx context.Context, interruptID string) (*TurnResult, error) {
	s.mu.Lock()
	cp := s.pending
	s.mu.Unlock()
	if cp == nil {
		return nil, codedErr("NO_PENDING_APPROVAL", "no pending approval to resume", "call Send and wait for an approval request first")
	}
	if interruptID != "" && cp.InterruptID != interruptID {
		return nil, codedErr("INTERRUPT_MISMATCH", fmt.Sprintf("interrupt %q does not match pending %q", interruptID, cp.InterruptID), "use the interrupt_id returned by PendingApproval()")
	}
	if cp.Pending.ForceApproval || cp.Pending.ToolName == "ask_user" || cp.Pending.URI == "ask_user://prompt" {
		return nil, codedErr("SESSION_GRANT_FORBIDDEN", fmt.Sprintf("tool %q on %q requires explicit per-action approval and cannot be granted for the session", cp.Pending.ToolName, cp.Pending.URI), "use RespondApproval(ctx, interruptID, true) for one-time explicit confirmation")
	}
	if s.Harness != nil {
		s.Harness.GrantSession(approvalGrantKey(cp.Pending.ToolName, cp.Pending.URI))
	}
	return s.RespondApproval(ctx, interruptID, true)
}

// SessionSummary describes a persisted session JSONL file for /resume pickers.
type SessionSummary struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	TitleSource  string    `json:"title_source,omitempty"`
	DocID        string    `json:"doc_id,omitempty"`
	UpdatedAt    time.Time `json:"updated_at"`
	MessageCount int       `json:"message_count"`
	BranchCount  int       `json:"branch_count"`
	MatchSnippet string    `json:"match_snippet,omitempty"`
}

const (
	searchMaxBytesPerFile = 512 * 1024
	searchMaxLinesPerFile = 2000
)

// RenameSession persists a lightweight "session_meta" title entry for sessionID.
// When titleSource == "auto", an existing "user" title is never overwritten.
func RenameSession(sessionsDir, sessionID, title, titleSource string) error {
	return tx.RenameSession(sessionsDir, sessionID, title, titleSource)
}

// DeleteSession safely deletes <sessionID>.jsonl, sibling <sessionID>.subagents/,
// and any session sidecar files.
func DeleteSession(sessionsDir, sessionID string) error {
	return tx.DeleteSession(sessionsDir, sessionID)
}

// ListSessions scans <vaultRoot>/.asterlab/sessions/*.jsonl and returns session
// summaries sorted newest UpdatedAt first.
func ListSessions(vaultRoot string) ([]SessionSummary, error) {
	if strings.TrimSpace(vaultRoot) == "" {
		return nil, nil
	}
	dir := filepath.Join(vaultRoot, ".asterlab", "sessions")
	return scanSessionsDir(dir, "")
}

// SearchSessions matches sessions in sessionsDir (or vaultRoot) by title, ID,
// DocID, and full-text entry content (capped cleanly per file for speed).
func SearchSessions(sessionsDir, query string) ([]SessionSummary, error) {
	if strings.TrimSpace(sessionsDir) == "" {
		return nil, nil
	}
	dir := tx.ResolveSessionsDir(sessionsDir)
	return scanSessionsDir(dir, strings.TrimSpace(query))
}

func scanSessionsDir(dir, query string) ([]SessionSummary, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	qLower := strings.ToLower(strings.TrimSpace(query))
	var out []SessionSummary
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".jsonl") {
			continue
		}
		sid := strings.TrimSuffix(de.Name(), ".jsonl")
		full := filepath.Join(dir, de.Name())
		sum := SessionSummary{ID: sid, Title: sid}
		if info, ierr := de.Info(); ierr == nil {
			sum.UpdatedAt = info.ModTime().UTC()
		}
		metaTitle := ""
		metaTitleSource := ""
		firstTitle := ""
		matchedContent := false
		matchSnippet := ""
		var latestTS time.Time

		if f, ferr := os.Open(full); ferr == nil {
			sc := bufio.NewScanner(f)
			sc.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
			bytesScanned := 0
			linesScanned := 0
			for sc.Scan() {
				rawLine := sc.Text()
				line := strings.TrimSpace(rawLine)
				if line == "" {
					continue
				}
				var e tx.SessionEntry
				if json.Unmarshal([]byte(line), &e) != nil {
					continue
				}
				if e.DocID != "" {
					sum.DocID = e.DocID
				}
				switch e.Kind {
				case "session_meta":
					if lbl := strings.TrimSpace(e.Label); lbl != "" {
						src := strings.TrimSpace(e.TitleSource)
						if src == "" {
							src = "user"
						}
						if !(metaTitleSource == "user" && src == "auto") {
							metaTitle = lbl
							metaTitleSource = src
						}
					}
				case "user":
					sum.MessageCount++
					if firstTitle == "" {
						t := strings.TrimSpace(e.DisplayText)
						if t == "" {
							t = strings.TrimSpace(StripSystemReminders(e.Content))
						}
						if t != "" {
							firstTitle = truncateRunes(strings.ReplaceAll(t, "\n", " "), 48)
						}
					}
				case "assistant":
					sum.MessageCount++
				case "branch":
					sum.BranchCount++
				}
				if e.Timestamp != "" {
					if ts, terr := time.Parse(time.RFC3339Nano, e.Timestamp); terr == nil && ts.After(latestTS) {
						latestTS = ts.UTC()
					}
				}
				if qLower != "" && !matchedContent && bytesScanned < searchMaxBytesPerFile && linesScanned < searchMaxLinesPerFile {
					linesScanned++
					bytesScanned += len(rawLine)
					if snip, ok := matchEntryFullText(e, qLower); ok {
						matchedContent = true
						matchSnippet = snip
					}
				}
			}
			_ = f.Close()
		}
		if metaTitle != "" {
			sum.Title = metaTitle
			sum.TitleSource = metaTitleSource
		} else if firstTitle != "" {
			sum.Title = firstTitle
		}
		if !latestTS.IsZero() {
			sum.UpdatedAt = latestTS
		}
		if qLower != "" {
			headerMatch := strings.Contains(strings.ToLower(sum.Title), qLower) ||
				strings.Contains(strings.ToLower(sum.ID), qLower) ||
				strings.Contains(strings.ToLower(sum.DocID), qLower)
			if !headerMatch && !matchedContent {
				continue
			}
			sum.MatchSnippet = matchSnippet
		}
		out = append(out, sum)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func matchEntryFullText(e tx.SessionEntry, qLower string) (string, bool) {
	candidates := []string{e.DisplayText, StripSystemReminders(e.Content), e.Reasoning, e.Label}
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		lower := strings.ToLower(c)
		idx := strings.Index(lower, qLower)
		if idx < 0 {
			continue
		}
		clean := strings.ReplaceAll(strings.ReplaceAll(c, "\r", " "), "\n", " ")
		return extractMatchSnippet(clean, qLower, 80), true
	}
	return "", false
}

func extractMatchSnippet(text, qLower string, maxRunes int) string {
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}
	lowerRunes := []rune(strings.ToLower(text))
	qRunes := []rune(qLower)
	matchPos := 0
	for i := 0; i+len(qRunes) <= len(lowerRunes); i++ {
		hit := true
		for j := range qRunes {
			if lowerRunes[i+j] != qRunes[j] {
				hit = false
				break
			}
		}
		if hit {
			matchPos = i
			break
		}
	}
	start := matchPos - maxRunes/3
	if start < 0 {
		start = 0
	}
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
		start = end - maxRunes
		if start < 0 {
			start = 0
		}
	}
	snip := string(runes[start:end])
	if start > 0 {
		snip = "…" + snip
	}
	if end < len(runes) {
		snip = snip + "…"
	}
	return snip
}

// LoadHistoryMessages loads the active lineage entries for sessionID so UI
// switchers can reload full persisted turns, tool calls, compaction dividers,
// and branches.
func LoadHistoryMessages(vaultRoot, sessionID string) ([]tx.SessionEntry, error) {
	tree, err := tx.OpenSessionTree(vaultRoot, sessionID)
	if err != nil {
		return nil, err
	}
	return tree.Lineage(tree.ActiveLeaf())
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return string(r[:maxRunes])
	}
	return string(r[:maxRunes-1]) + "…"
}

// CompactNow forces immediate compaction (for /compact), anchoring L1
// WorkspaceLedger invariants, persisting the compaction node, and publishing
// EventContextCompacted with CompactedCount and PreservedInvariants.
func (s *Session) CompactNow(ctx context.Context) (*compaction.CompactionResult, error) {
	return s.CompactNowWithFocus(ctx, "")
}

// CompactNowWithFocus forces immediate compaction (for /compact [focus]),
// anchoring L1 WorkspaceLedger invariants plus an optional focus directive,
// persisting the compaction node, and publishing EventContextCompacted.
func (s *Session) CompactNowWithFocus(ctx context.Context, focus string) (*compaction.CompactionResult, error) {
	lineage, err := s.Harness.Tree.Lineage(s.Harness.Tree.ActiveLeaf())
	if err != nil {
		return nil, err
	}
	msgs := reconstructMessages(lineage)
	pinned := s.workspaceInvariants()
	cleanFocus := strings.TrimSpace(focus)
	if cleanFocus != "" {
		pinned = append(pinned, compaction.Invariant{
			Kind:   "compaction_focus",
			Value:  cleanFocus,
			Source: "user",
		})
	}

	keep := 4
	if len(msgs) <= keep {
		keep = 0
	}
	comp := compaction.NewCompactor(compaction.Config{
		MaxMessages:        1,
		KeepRecent:         keep,
		Summarizer:         compaction.DefaultScientificSummarizer,
		HandoffModel:       s.Config.SummarizerModel,
		Focus:              cleanFocus,
		ConfirmedDecisions: s.confirmedDecisions(),
	})
	out, err := comp.Compact(ctx, msgs, pinned)
	if err != nil {
		return nil, err
	}
	var summaryParts []string
	for _, m := range out.Messages {
		if m != nil && m.Role == schema.System && strings.TrimSpace(m.Content) != "" {
			summaryParts = append(summaryParts, strings.TrimSpace(m.Content))
		}
	}
	var invLines []string
	for _, inv := range out.Anchored {
		invLines = append(invLines, fmt.Sprintf("%s: %s", inv.Kind, inv.Value))
	}
	compContent := strings.Join(summaryParts, "\n\n")
	if compContent == "" {
		compContent = fmt.Sprintf("[Compacted %d message(s)]", out.SummarizedCount)
	}
	label := "manual-compact"
	if cleanFocus != "" {
		label = "manual-compact: " + truncateRunes(cleanFocus, 40)
	}
	if _, err := s.Harness.Tree.Append(tx.SessionEntry{
		Kind:       "compaction",
		Role:       "system",
		Content:    compContent,
		Invariants: invLines,
		Label:      label,
		DocHash:    s.docHash(),
	}); err != nil {
		return nil, err
	}
	for _, m := range out.Messages {
		if m == nil || m.Role == schema.System {
			continue
		}
		entry := tx.SessionEntry{
			Kind:       string(m.Role),
			Role:       string(m.Role),
			Content:    m.Content,
			Reasoning:  m.ReasoningContent,
			ToolCallID: m.ToolCallID,
			ToolName:   m.ToolName,
			DocHash:    s.docHash(),
		}
		for _, tc := range m.ToolCalls {
			entry.ToolCalls = append(entry.ToolCalls, tx.ToolCallRecord{
				ID: tc.ID, Type: tc.Type, Name: tc.Function.Name, Arguments: tc.Function.Arguments,
			})
		}
		if _, err := s.Harness.Tree.Append(entry); err != nil {
			return nil, err
		}
	}
	s.toolClearedThrough = -1
	s.lastReminderHash = ""
	s.prefixGuard.AdvanceEpoch("manual_compact")
	s.publish(control.HarnessEvent{
		Kind:                control.EventContextCompacted,
		SessionID:           s.Config.SessionID,
		CompactedCount:      out.SummarizedCount,
		PreservedInvariants: invLines,
		Text:                compContent,
	})
	return out, nil
}

// Handoff creates a fresh session seeded with a concise continuation brief.
// When localOnly is true (--local), zero LLM calls are made: a deterministic
// brief is built from WorkspaceLedger, current document outline/hash, active
// DraftWidgets, and recent conversation takeaways.
func (s *Session) Handoff(ctx context.Context, localOnly bool) (newSessionID string, summary string, err error) {
	lineage, err := s.Harness.Tree.Lineage(s.Harness.Tree.ActiveLeaf())
	if err != nil {
		return "", "", err
	}
	msgs := reconstructMessages(lineage)
	pinned := s.workspaceInvariants()
	invs := compaction.ExtractInvariants(msgs, pinned)

	var invLines []string
	for _, inv := range invs {
		invLines = append(invLines, fmt.Sprintf("%s: %s", inv.Kind, inv.Value))
	}

	if localOnly {
		summary = s.buildLocalHandoffSummary(lineage, invs)
	} else {
		summary = s.buildModelHandoffSummary(ctx, msgs, lineage, invs)
	}

	var b [4]byte
	_, _ = rand.Read(b[:])
	newSessionID = fmt.Sprintf("handoff-%s", hex.EncodeToString(b[:]))

	newTree, err := tx.OpenSessionTree(s.Config.VaultRoot, newSessionID)
	if err != nil {
		return "", "", err
	}
	if _, err := newTree.Append(tx.SessionEntry{
		Kind:       "compaction",
		Role:       "system",
		Content:    summary,
		Invariants: invLines,
		Label:      "handoff-from:" + s.Config.SessionID,
		DocHash:    s.docHash(),
	}); err != nil {
		return "", "", err
	}
	return newSessionID, summary, nil
}

func (s *Session) workspaceInvariants() []compaction.Invariant {
	if s.Workspace == nil {
		return nil
	}
	var pinned []compaction.Invariant
	for _, e := range s.Workspace.Entries {
		switch e.Kind {
		case StateUserConstraint:
			pinned = append(pinned, compaction.Invariant{Kind: "user_constraint", Value: e.Summary, Source: "workspace"})
		case StateConfirmedDecision:
			pinned = append(pinned, compaction.Invariant{Kind: "confirmed_decision", Value: e.Summary, Source: "workspace"})
		case StateOpenQuestion:
			pinned = append(pinned, compaction.Invariant{Kind: "open_question", Value: e.Summary, Source: "workspace"})
		case StateRejectedOption:
			pinned = append(pinned, compaction.Invariant{Kind: "rejected_option", Value: e.Summary, Source: "workspace"})
		}
	}
	return pinned
}

func (s *Session) confirmedDecisions() []compaction.ConfirmedDecision {
	if s == nil {
		return nil
	}
	if s.Harness != nil {
		return s.Harness.collectConfirmedDecisions(s.Workspace)
	}
	return nil
}

func (s *Session) buildLocalHandoffSummary(lineage []tx.SessionEntry, invs []compaction.Invariant) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[Session Handoff Brief · Local]\nSource session: %s\n", s.Config.SessionID)
	if h := s.docHash(); h != "" {
		fmt.Fprintf(&b, "Document hash: %s\n", h)
	}
	if s.Workspace != nil {
		if strings.TrimSpace(s.Workspace.Goal) != "" {
			fmt.Fprintf(&b, "Goal: %s\n", strings.TrimSpace(s.Workspace.Goal))
		}
		if len(s.Workspace.Entries) > 0 {
			b.WriteString("\nWorkspace Ledger:\n")
			for _, e := range s.Workspace.Entries {
				fmt.Fprintf(&b, "- [%s] %s\n", e.Kind, e.Summary)
			}
		}
	}
	if s.Host != nil && s.Host.Docs != nil {
		if outline, err := s.Host.Docs.Inspect("asterml://current/outline"); err == nil && strings.TrimSpace(outline) != "" {
			b.WriteString("\nDocument Outline:\n")
			b.WriteString(truncateRunes(strings.TrimSpace(outline), 800))
			b.WriteByte('\n')
		}
	}
	if drafts := s.DraftWidgetsSnapshot(); len(drafts) > 0 {
		b.WriteString("\nActive Draft Widgets:\n")
		for _, d := range drafts {
			if d != nil {
				fmt.Fprintf(&b, "- %s (%s, rev=%d, status=%s)\n", d.DraftID, d.Component, d.Revision, d.Status)
			}
		}
	}
	var takeaways []string
	for i := len(lineage) - 1; i >= 0 && len(takeaways) < 6; i-- {
		e := lineage[i]
		if (e.Kind == "user" || e.Kind == "assistant") && strings.TrimSpace(e.Content) != "" {
			takeaways = append(takeaways, fmt.Sprintf("- %s: %s", e.Kind, truncateRunes(strings.ReplaceAll(strings.TrimSpace(e.Content), "\n", " "), 180)))
		}
	}
	if len(takeaways) > 0 {
		b.WriteString("\nRecent Takeaways:\n")
		for i := len(takeaways) - 1; i >= 0; i-- {
			b.WriteString(takeaways[i] + "\n")
		}
	}
	if len(invs) > 0 {
		b.WriteString("\n[Scientific Invariants Anchor]\n")
		for _, inv := range invs {
			fmt.Fprintf(&b, "- %s: %s\n", inv.Kind, inv.Value)
		}
	}
	return strings.TrimSpace(b.String())
}

func (s *Session) buildModelHandoffSummary(ctx context.Context, msgs []*schema.Message, lineage []tx.SessionEntry, invs []compaction.Invariant) string {
	// Fall back gracefully to deterministic local summary if no model is bound.
	if s.Config.Model == nil || len(msgs) == 0 {
		return s.buildLocalHandoffSummary(lineage, invs)
	}
	prompt := make([]*schema.Message, 0, len(msgs)+2)
	prompt = append(prompt, schema.SystemMessage("Produce a concise scientific session handoff brief covering: (1) Goal, (2) Confirmed decisions & exact parameters/units, (3) Rejected options, (4) Open questions & concrete next steps. Do not omit any numbers or constraints."))
	prompt = append(prompt, msgs...)
	prompt = append(prompt, schema.UserMessage("Summarize this session into a concise handoff brief for the next clean session."))
	if reply, err := s.Config.Model.Generate(ctx, prompt); err == nil && reply != nil && strings.TrimSpace(reply.Content) != "" {
		var b strings.Builder
		b.WriteString("[Session Handoff Brief]\n")
		b.WriteString(strings.TrimSpace(reply.Content))
		if len(invs) > 0 {
			b.WriteString("\n\n[Scientific Invariants Anchor]\n")
			for _, inv := range invs {
				fmt.Fprintf(&b, "- %s: %s\n", inv.Kind, inv.Value)
			}
		}
		return strings.TrimSpace(b.String())
	}
	compOut, err := compaction.NewCompactor(compaction.Config{
		MaxMessages: 1,
		KeepRecent:  0,
		Summarizer:  compaction.DefaultScientificSummarizer,
	}).Compact(ctx, msgs, invs)
	if err == nil && compOut != nil && len(compOut.Messages) > 0 {
		var parts []string
		for _, m := range compOut.Messages {
			if m != nil && strings.TrimSpace(m.Content) != "" {
				parts = append(parts, strings.TrimSpace(m.Content))
			}
		}
		if len(parts) > 0 {
			return "[Session Handoff Brief]\n" + strings.Join(parts, "\n\n")
		}
	}
	return s.buildLocalHandoffSummary(lineage, invs)
}

func (s *Session) Cancel() {
	s.mu.Lock()
	fn := s.cancelFn
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (s *Session) Branch(fromEntryID, label string) (string, error) {
	return s.Harness.Tree.Branch(fromEntryID, label)
}

// ListBranches returns every reachable leaf tip in the SessionTree so UI can
// display and switch between sibling branches.
func (s *Session) ListBranches() []tx.BranchLeaf {
	if s == nil || s.Harness == nil || s.Harness.Tree == nil {
		return nil
	}
	return s.Harness.Tree.ListLeaves()
}

// ClearHistory starts a fresh root branch in SessionTree and clears pending
// approvals, steering/follow-up queues, and prefix state so /clear resets the
// LLM conversation context cleanly while preserving prior history as a sibling
// branch in JSONL.
func (s *Session) ClearHistory(ctx context.Context) error {
	_ = ctx
	if s == nil || s.Harness == nil || s.Harness.Tree == nil {
		return nil
	}
	if s.Harness.Tree.ActiveLeaf() != "" {
		if _, err := s.Harness.Tree.ResetRoot("clear"); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.pending = nil
	s.lastReminderHash = ""
	s.toolClearedThrough = -1
	s.mu.Unlock()
	deleteLoopCheckpoint(s.Config.VaultRoot, s.Config.SessionID)
	if s.Harness.Steering != nil {
		_ = s.Harness.Steering.Drain()
	}
	if s.Harness.FollowUp != nil {
		for {
			if _, ok := s.Harness.FollowUp.Pop(); !ok {
				break
			}
		}
	}
	if s.Harness.Budget != nil {
		s.Harness.Budget.ResetTurnSteps()
	}
	s.prefixGuard.AdvanceEpoch("clear")
	return nil
}

// GenerateAutoTitle derives a concise session title for the current session
// using SummarizerModel/Model with a fast deterministic local fallback, and
// persists it with titleSource="auto" (never overwriting an existing "user" title).
func (s *Session) GenerateAutoTitle(ctx context.Context, userPrompt, assistantReply string) (string, error) {
	if s == nil {
		return "", errors.New("session is nil")
	}
	sessionsDir := filepath.Join(s.Config.VaultRoot, ".asterlab", "sessions")
	existingTitle, existingSource, _, _ := tx.ReadSessionMeta(sessionsDir, s.Config.SessionID)
	if existingSource == "user" && strings.TrimSpace(existingTitle) != "" {
		return existingTitle, nil
	}

	title := ""
	titleModel := s.Config.SummarizerModel
	if titleModel == nil {
		titleModel = s.Config.Model
	}
	if titleModel != nil && (strings.TrimSpace(userPrompt) != "" || strings.TrimSpace(assistantReply) != "") {
		tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		cleanUser := truncateRunes(FormatDisplayTextWithRefs(userPrompt), 400)
		cleanReply := truncateRunes(StripSystemReminders(assistantReply), 400)
		prompt := []*schema.Message{
			schema.SystemMessage("Generate a concise session title (6-24 characters in Chinese or 3-7 words in English, matching the user's language). Output ONLY the plain title text with no quotes, markdown, or trailing punctuation."),
			schema.UserMessage("User: " + cleanUser + "\nAssistant: " + cleanReply),
		}
		if reply, err := titleModel.Generate(tctx, prompt); err == nil && reply != nil {
			title = sanitizeAutoTitle(reply.Content)
		}
	}
	if title == "" {
		title = fallbackAutoTitle(userPrompt, assistantReply, s.Config.SessionID)
	}
	if s.Config.VaultRoot != "" && s.Config.SessionID != "" {
		if err := RenameSession(sessionsDir, s.Config.SessionID, title, "auto"); err != nil {
			return title, err
		}
	}
	return title, nil
}

func sanitizeAutoTitle(raw string) string {
	s := model.StripThinkTags(raw)
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		line = strings.TrimLeft(line, "#-*•> ")
		line = strings.Trim(line, `"'`+"`“”‘’《》【】")
		line = strings.TrimRight(line, "。.!！?？:：;；")
		line = strings.Join(strings.Fields(line), " ")
		if line != "" {
			return truncateRunes(line, 40)
		}
	}
	return ""
}

func fallbackAutoTitle(userPrompt, assistantReply, sessionID string) string {
	for _, raw := range []string{userPrompt, assistantReply} {
		clean := FormatDisplayTextWithRefs(raw)
		clean = strings.Join(strings.Fields(clean), " ")
		if clean == "" {
			continue
		}
		// Prefer first clause/sentence if concise.
		for _, sep := range []string{"。", "！", "？", "\n", ". ", "! ", "? "} {
			if idx := strings.Index(clean, sep); idx > 0 {
				cand := strings.TrimSpace(clean[:idx])
				if len([]rune(cand)) >= 4 {
					clean = cand
					break
				}
			}
		}
		return truncateRunes(clean, 36)
	}
	if strings.TrimSpace(sessionID) != "" {
		return sessionID
	}
	return "新会话"
}

func (s *Session) Rewind(toEntryID string) error {
	if err := s.Harness.Tree.Rewind(toEntryID); err != nil {
		return err
	}
	s.mu.Lock()
	s.pending = nil
	s.lastReminderHash = ""
	s.toolClearedThrough = -1
	s.mu.Unlock()
	deleteLoopCheckpoint(s.Config.VaultRoot, s.Config.SessionID)
	s.prefixGuard.AdvanceEpoch("rewind")
	return nil
}

func (s *Session) History() ([]tx.SessionEntry, error) {
	return s.Harness.Tree.Lineage(s.Harness.Tree.ActiveLeaf())
}

func (s *Session) TraceSummary() (tx.TraceSummary, error) {
	return s.Harness.Trace.Summarize()
}

// PatchDraftWidget recomputes a session-scoped Chat trial widget (0 LLM calls)
// without touching the formal .asterml document.
func (s *Session) PatchDraftWidget(draftID string, patch map[string]any) (*aci.DraftWidget, error) {
	if s.Harness == nil || s.Harness.ACI == nil {
		return nil, codedErr("NO_ACI_SERVICE", "ACI service is not enabled on this session", "open session with ACIMode enabled")
	}
	return s.Harness.ACI.RecomputeDraftWidget(draftID, patch)
}

// CommitDraftWidget promotes a Chat trial DraftWidget into the formal .asterml
// document via HarnessGate after explicit user confirmation (B4).
func (s *Session) CommitDraftWidget(ctx context.Context, draftID string) (aci.Response, error) {
	if s.Harness == nil || s.Harness.ACI == nil {
		return aci.Response{}, codedErr("NO_ACI_SERVICE", "ACI service is not enabled on this session", "open session with ACIMode enabled")
	}
	resp := s.Harness.ACI.CommitDraftWidget(ctx, draftID, s.docHash())
	return resp, nil
}

// DraftWidgetsSnapshot returns all Chat trial widgets stored in this session.
func (s *Session) DraftWidgetsSnapshot() []*aci.DraftWidget {
	if s.Harness == nil || s.Harness.Drafts == nil {
		return nil
	}
	return s.Harness.Drafts.List()
}

func buildAdvisoryReminder(ctx context.Context, svc *aci.Service, userQuery string, mode ACIMode) string {
	adv := svc.Advisor()
	if adv == nil || !adv.Available() {
		if mode != ACIKeyword {
			return ""
		}
		adv = aci.KeywordAdvisor{}
	}
	cat := aci.ToolCatalog()
	cands := make([]aci.ToolRankItem, 0, len(cat))
	for _, c := range cat {
		cands = append(cands, aci.ToolRankItem{
			ToolName:  c.ToolName,
			Component: strings.Join(c.Components, ","),
		})
	}
	ranked := adv.RankTools(ctx, userQuery, cands, 3)
	var b strings.Builder
	b.WriteString("<semantic-assist advisor=\"" + adv.Name() + "\">\n")
	b.WriteString("ADVISORY ONLY (non-binding): all 6 unified scientific primitives (read, edit, act, eval, ask_user, delegate) remain directly callable.\n")
	if sel := svc.ActiveSelection(); sel != "" {
		b.WriteString("ActiveSelection: " + sel + "\n")
	}
	for _, r := range ranked {
		exs := adv.RecommendExamples(ctx, r.ToolName, userQuery, 1)
		if len(exs) > 0 {
			b.WriteString(fmt.Sprintf("- Suggested: %s (score=%.2f) e.g. %s\n", r.ToolName, r.Score, exs[0]))
		} else {
			b.WriteString(fmt.Sprintf("- Suggested: %s (score=%.2f)\n", r.ToolName, r.Score))
		}
	}
	b.WriteString("</semantic-assist>")
	return b.String()
}

func (s *Session) Close() {
	s.Cancel()
	if s.Harness != nil && s.Harness.subagents != nil {
		s.Harness.subagents.CancelAll()
	}
	s.mu.Lock()
	s.cancelFn = nil
	s.mu.Unlock()
	// pending LoopCheckpoint (durable JSON file) intentionally survives Close
	// for cross-process recovery in the next OpenSession.
	if s.Harness != nil && s.Harness.Bus != nil {
		s.Harness.Bus.Close()
	}
}
