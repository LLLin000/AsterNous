package runtime

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino/adk"
	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/aci"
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
	MaxMessagesBeforeCompact int // default 12 (or scaled by ModelProfile)
	EnableStreaming          bool
	ACIMode                  ACIMode
	Advisor                  SemanticAdvisor
	ActiveSelection          string
	AlwaysAskEdit            bool
	AutoApproveEdit          bool
	ModelProfile             *model.ModelProfile
	MaxToolSteps             int
	MaxIterations            int
	MaxSessionTokens         int
}

type ApprovalRequest struct {
	InterruptID  string
	URI          string
	ExpectedHash string
	DiffPreview  string
	IsACI        bool
}

// Attachment is a multimodal input to SendContent. Kind: "image" | "text".
type Attachment struct {
	Kind     string
	MIMEType string
	URL      string
	Data     []byte
}

type pendingApprovalRecord struct {
	CheckpointID string `json:"checkpoint_id"`
	InterruptID  string `json:"interrupt_id"`
	URI          string `json:"uri"`
	ExpectedHash string `json:"expected_hash"`
	DiffPreview  string `json:"diff_preview"`
	IsACI        bool   `json:"is_aci,omitempty"`
}

type TurnResult struct {
	TurnID          string
	Text            string
	Reasoning       string
	PendingApproval *ApprovalRequest
	Compacted       bool
	InputTokens     int
	CachedTokens    int
	OutputTokens    int
	CostUSD         float64
	Provider        string
	ResolvedModel   string
	FirstTokenMs    int64
	TotalLatencyMs  int64
}

type Session struct {
	Config    SessionConfig
	Host      *host.Host
	Harness   *ScientificHarness
	Workspace *WorkspaceLedger

	mu       sync.Mutex
	cancelFn context.CancelFunc
	lastCPID string
	pending  *pendingApprovalRecord
}

func newTurnID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "turn-" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("turn-%d", time.Now().UnixNano())
}

func OpenSession(ctx context.Context, cfg SessionConfig) (*Session, error) {
	if cfg.MaxMessagesBeforeCompact == 0 {
		if cfg.ModelProfile != nil && cfg.ModelProfile.ContextWindow > 0 {
			switch {
			case cfg.ModelProfile.ContextWindow >= 400000:
				cfg.MaxMessagesBeforeCompact = 20
			case cfg.ModelProfile.ContextWindow >= 200000:
				cfg.MaxMessagesBeforeCompact = 16
			case cfg.ModelProfile.ThinkingEffort == "low":
				cfg.MaxMessagesBeforeCompact = 8
			default:
				cfg.MaxMessagesBeforeCompact = 12
			}
		} else {
			cfg.MaxMessagesBeforeCompact = 12
		}
	}
	if cfg.SessionID == "" {
		cfg.SessionID = "default"
	}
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
		AlwaysAskEdit:            cfg.AlwaysAskEdit,
		AutoApproveEdit:          cfg.AutoApproveEdit,
		ModelProfile:             cfg.ModelProfile,
		MaxToolSteps:             cfg.MaxToolSteps,
		MaxIterations:            cfg.MaxIterations,
		MaxSessionTokens:         cfg.MaxSessionTokens,
		MaxMessagesBeforeCompact: cfg.MaxMessagesBeforeCompact,
	})
	if err != nil {
		return nil, err
	}
	s := &Session{Config: cfg, Host: effectiveHost, Harness: h, Workspace: wl}
	if err := s.loadPending(); err != nil {
		return nil, err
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

func (s *Session) pendingPath() string {
	return filepath.Join(s.Config.VaultRoot, ".asterlab", "sessions", s.Config.SessionID+".pending.json")
}

func (s *Session) loadPending() error {
	b, err := os.ReadFile(s.pendingPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(b) == 0 {
		return nil
	}
	var rec pendingApprovalRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		return fmt.Errorf("corrupt pending approval file: %w", err)
	}
	s.pending = &rec
	s.lastCPID = rec.CheckpointID
	return nil
}

func (s *Session) persistPending(cpID string, appr *ApprovalRequest) error {
	if appr == nil || appr.InterruptID == "" {
		return nil
	}
	rec := &pendingApprovalRecord{
		CheckpointID: cpID,
		InterruptID:  appr.InterruptID,
		URI:          appr.URI,
		ExpectedHash: appr.ExpectedHash,
		DiffPreview:  appr.DiffPreview,
		IsACI:        appr.IsACI,
	}
	s.mu.Lock()
	s.pending = rec
	s.lastCPID = cpID
	s.mu.Unlock()
	path := s.pendingPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(rec)
	if err != nil {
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

func (s *Session) deletePending() {
	s.mu.Lock()
	s.pending = nil
	s.mu.Unlock()
	_ = os.Remove(s.pendingPath())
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
		InterruptID:  s.pending.InterruptID,
		URI:          s.pending.URI,
		ExpectedHash: s.pending.ExpectedHash,
		DiffPreview:  s.pending.DiffPreview,
		IsACI:        s.pending.IsACI,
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

// consume drains an ADK iterator, publishing deltas and collecting text/tokens.
// Returns the result (with PendingApproval set when paused) and ctxErr non-nil
// when the run failed/cancelled.
func (s *Session) consume(turnCtx context.Context, iter *adk.AsyncIterator[*adk.AgentEvent], res *TurnResult, turnStart time.Time) error {
	markFirst := func() {
		if res.FirstTokenMs == 0 && !turnStart.IsZero() {
			ms := time.Since(turnStart).Milliseconds()
			if ms <= 0 {
				ms = 1
			}
			res.FirstTokenMs = ms
		}
	}
	for {
		ev, ok := iter.Next()
		if !ok {
			break
		}
		if ev == nil {
			continue
		}
		if ev.Err != nil {
			return ev.Err
		}
		if mv := messageVariant(ev); mv != nil {
			if mv.IsStreaming && mv.MessageStream != nil && mv.Role == schema.Assistant {
				if err := s.drainStream(mv, res, turnStart); err != nil {
					return err
				}
			} else if msg, err := mv.GetMessage(); err == nil && msg != nil && isAssistantVariant(mv, msg) {
				if msg.Content != "" || msg.ReasoningContent != "" || len(msg.ToolCalls) > 0 {
					markFirst()
				}
				if msg.Content != "" {
					res.Text += msg.Content
					s.publish(control.HarnessEvent{Kind: control.EventTextDelta, TurnID: res.TurnID, Text: msg.Content})
				}
				if msg.ReasoningContent != "" {
					res.Reasoning += msg.ReasoningContent
					s.publish(control.HarnessEvent{Kind: control.EventThinkingDelta, TurnID: res.TurnID, Text: msg.ReasoningContent})
				}
				if u := tokenUsage(msg); u != nil {
					res.InputTokens += u.PromptTokens
					res.CachedTokens += u.PromptTokenDetails.CachedTokens
					res.OutputTokens += u.CompletionTokens
				}
				applyExtraTelemetry(msg, res, true)
			}
		}
		if id := ExtractToolInterruptID(ev); id != "" {
			appr := &ApprovalRequest{InterruptID: id}
			if info := editPromptInfo(ev); info != nil {
				appr.URI = info.URI
				appr.ExpectedHash = info.ExpectedHash
				appr.DiffPreview = info.DiffPreview
			} else if aciInfo := aciPromptInfo(ev); aciInfo != nil {
				appr.URI = aciInfo.URI
				appr.ExpectedHash = aciInfo.ExpectedHash
				appr.DiffPreview = aciInfo.DiffPreview
				appr.IsACI = true
			}
			res.PendingApproval = appr
			s.publish(control.HarnessEvent{
				Kind:        control.EventApprovalRequired,
				TurnID:      res.TurnID,
				InterruptID: id,
				DiffPreview: appr.DiffPreview,
			})
			break
		}
	}
	return nil
}

// drainStream consumes incremental chunks, publishing each delta.
func (s *Session) drainStream(mv *adk.TypedMessageVariant[*schema.Message], res *TurnResult, turnStart time.Time) error {
	var streamIn, streamCached, streamOut int
	var streamCost float64
	for {
		chunk, err := mv.MessageStream.Recv()
		if err == io.EOF {
			res.InputTokens += streamIn
			res.CachedTokens += streamCached
			res.OutputTokens += streamOut
			res.CostUSD += streamCost
			return nil
		}
		if err != nil {
			return err
		}
		if chunk == nil {
			continue
		}
		if (chunk.Content != "" || chunk.ReasoningContent != "" || len(chunk.ToolCalls) > 0) && res.FirstTokenMs == 0 && !turnStart.IsZero() {
			ms := time.Since(turnStart).Milliseconds()
			if ms <= 0 {
				ms = 1
			}
			res.FirstTokenMs = ms
		}
		if chunk.Content != "" {
			res.Text += chunk.Content
			s.publish(control.HarnessEvent{Kind: control.EventTextDelta, TurnID: res.TurnID, Text: chunk.Content})
		}
		if chunk.ReasoningContent != "" {
			res.Reasoning += chunk.ReasoningContent
			s.publish(control.HarnessEvent{Kind: control.EventThinkingDelta, TurnID: res.TurnID, Text: chunk.ReasoningContent})
		}
		if u := tokenUsage(chunk); u != nil {
			// Streaming usage arrives (at most) on the final chunk per LLM call;
			// track within this stream and add once at EOF so multi-step tool turns
			// accumulate accurately across LLM calls.
			streamIn = u.PromptTokens
			streamCached = u.PromptTokenDetails.CachedTokens
			streamOut = u.CompletionTokens
		}
		if chunk.Extra != nil {
			if c, ok := chunk.Extra["cost_usd"].(float64); ok && c > 0 {
				streamCost = c
			}
			applyExtraTelemetry(chunk, res, false)
		}
	}
}

func applyExtraTelemetry(msg *schema.Message, res *TurnResult, addCost bool) {
	if msg == nil || res == nil || msg.Extra == nil {
		return
	}
	if addCost {
		if c, ok := msg.Extra["cost_usd"].(float64); ok && c > 0 {
			res.CostUSD += c
		}
	}
	if p, ok := msg.Extra["provider"].(string); ok && p != "" {
		res.Provider = p
	}
	if rm, ok := msg.Extra["resolved_model"].(string); ok && rm != "" {
		res.ResolvedModel = rm
	}
}

func messageVariant(ev *adk.AgentEvent) *adk.TypedMessageVariant[*schema.Message] {
	if ev == nil || ev.Output == nil || ev.Output.MessageOutput == nil {
		return nil
	}
	return ev.Output.MessageOutput
}

func isAssistantVariant(mv *adk.TypedMessageVariant[*schema.Message], msg *schema.Message) bool {
	if mv.IsStreaming {
		return mv.Role == schema.Assistant
	}
	return msg.Role == schema.Assistant
}

func tokenUsage(msg *schema.Message) *schema.TokenUsage {
	if msg == nil || msg.ResponseMeta == nil {
		return nil
	}
	return msg.ResponseMeta.Usage
}

func aciPromptInfo(ev *adk.AgentEvent) *aci.DocApprovalPrompt {
	if ev == nil || ev.Action == nil || ev.Action.Interrupted == nil || len(ev.Action.Interrupted.InterruptContexts) == 0 {
		return nil
	}
	for c := ev.Action.Interrupted.InterruptContexts[0]; c != nil; c = c.Parent {
		if info, ok := c.Info.(*aci.DocApprovalPrompt); ok {
			return info
		}
	}
	return nil
}

func editPromptInfo(ev *adk.AgentEvent) *EditPromptInfo {
	if ev == nil || ev.Action == nil || ev.Action.Interrupted == nil || len(ev.Action.Interrupted.InterruptContexts) == 0 {
		return nil
	}
	for c := ev.Action.Interrupted.InterruptContexts[0]; c != nil; c = c.Parent {
		if info, ok := c.Info.(*EditPromptInfo); ok {
			return info
		}
	}
	return nil
}

func reconstructMessages(entries []tx.SessionEntry) []*schema.Message {
	var msgs []*schema.Message
	for _, e := range entries {
		switch {
		case e.Kind == "user" || e.Role == "user":
			msgs = append(msgs, schema.UserMessage(e.Content))
		case e.Kind == "assistant" || e.Role == "assistant":
			msgs = append(msgs, schema.AssistantMessage(e.Content, nil))
		case e.Role == "system":
			msgs = append(msgs, schema.SystemMessage(e.Content))
		case e.Role == "tool":
			msgs = append(msgs, &schema.Message{Role: schema.Tool, Content: e.Content})
		default:
			// branch / compaction / doc_snapshot control records are not model turns.
		}
	}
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

	if _, err := s.Harness.Tree.Append(tx.SessionEntry{
		Kind: "user", Role: "user", Content: userText, DocHash: s.docHash(),
	}); err != nil {
		return nil, err
	}
	lineage, err := s.Harness.Tree.Lineage(s.Harness.Tree.ActiveLeaf())
	if err != nil {
		return nil, err
	}
	msgs := reconstructMessages(lineage)

	needCompact := s.Config.MaxMessagesBeforeCompact > 0 && len(msgs) > s.Config.MaxMessagesBeforeCompact
	if !needCompact && s.Config.ModelProfile != nil && s.Config.ModelProfile.ContextWindow > 0 && s.Config.ModelProfile.CompactThresholdRatio > 0 && len(msgs) > 4 {
		charSum := 0
		for _, m := range msgs {
			if m != nil {
				charSum += len(m.Content)
			}
		}
		approxTokens := charSum / 4
		limit := int(float64(s.Config.ModelProfile.ContextWindow) * s.Config.ModelProfile.CompactThresholdRatio)
		if approxTokens > limit {
			needCompact = true
		}
	}
	if needCompact {
		out, err := s.Harness.CompactHistory(ctx, msgs, s.Workspace, nil)
		if err != nil {
			return nil, err
		}
		msgs = out.Messages
		res.Compacted = true
		s.publish(control.HarnessEvent{Kind: control.EventContextCompacted, TurnID: turnID})
		summary := fmt.Sprintf("compacted %d message(s)", out.SummarizedCount)
		if _, err := s.Harness.Tree.Append(tx.SessionEntry{
			Kind: "compaction", Role: "system", Content: summary, DocHash: s.docHash(),
		}); err != nil {
			return nil, err
		}
	}

	// Hot tail + drained steering go on the last user message only; the static
	// prefix (instruction) is never touched.
	tail, _, err := BuildTailReminder(s.Workspace, s.Config.Doc, focusStep)
	if err != nil {
		return nil, err
	}
	var suffix strings.Builder
	suffix.WriteString("\n" + tail)
	if s.Host != nil && s.Host.Viz != nil {
		if st, ok := s.Host.Viz.(host.SceneStoreHost); ok {
			if snap, serr := st.SnapshotScenes(); serr == nil && len(snap) > 0 {
				suffix.WriteString("\n[Active Interactive Scenes] Latest locally-patched scene state (current input/derived values; trust these over earlier tool outputs):\n" + string(snap))
			}
		}
	}
	if s.Harness.Steering != nil {
		for _, m := range s.Harness.Steering.Drain() {
			suffix.WriteString("\n" + m)
		}
	}
	if s.Harness.ACI != nil && (s.Config.ACIMode == ACIKeyword || s.Config.ACIMode == ACINLRouter) {
		if adv := buildAdvisoryReminder(ctx, s.Harness.ACI, userText, s.Config.ACIMode); adv != "" {
			suffix.WriteString("\n" + adv)
		}
	}
	msgs = appendToLastUser(msgs, suffix.String())
	if len(attachments) > 0 {
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i] != nil && msgs[i].Role == schema.User {
				parts, err := attachmentParts(msgs[i].Content, attachments)
				if err != nil {
					return nil, err
				}
				cp := *msgs[i]
				cp.UserInputMultiContent = parts
				msgs[i] = &cp
				break
			}
		}
	}

	turnCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.cancelFn = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		if s.cancelFn != nil {
			s.cancelFn = nil
		}
		s.mu.Unlock()
	}()

	cpID := "cp-" + turnID
	s.publish(control.HarnessEvent{Kind: control.EventTurnStarted, TurnID: turnID})
	start := time.Now()
	iter := s.Harness.Runner.Run(turnCtx, msgs, adk.WithCheckPointID(cpID))
	runErr := s.consume(turnCtx, iter, res, start)
	res.TotalLatencyMs = time.Since(start).Milliseconds()

	if res.PendingApproval != nil {
		s.mu.Lock()
		s.lastCPID = cpID
		s.mu.Unlock()
		if err := s.persistPending(cpID, res.PendingApproval); err != nil {
			return nil, err
		}
		_ = s.Harness.Trace.Record(tx.TraceEvent{
			Kind: "llm", TurnID: turnID, DurationMs: time.Since(start).Milliseconds(),
			InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
		})
		return res, nil
	}
	if runErr != nil {
		_ = s.Harness.Trace.Record(tx.TraceEvent{
			Kind: "llm", TurnID: turnID, DurationMs: time.Since(start).Milliseconds(),
			InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
			IsError: true, ErrorCode: runErr.Error(),
		})
		if turnCtx.Err() != nil {
			s.publish(control.HarnessEvent{Kind: control.EventTurnCancelled, TurnID: turnID, Error: runErr.Error()})
		} else {
			s.publish(control.HarnessEvent{Kind: control.EventError, TurnID: turnID, Error: runErr.Error()})
		}
		return res, runErr
	}

	_ = s.Harness.Trace.Record(tx.TraceEvent{
		Kind: "llm", TurnID: turnID, DurationMs: time.Since(start).Milliseconds(),
		InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
	})
	if s.Harness != nil && s.Harness.Budget != nil {
		if warn, _ := s.Harness.Budget.RecordTokens(res.InputTokens + res.OutputTokens); warn {
			s.publish(control.HarnessEvent{Kind: control.EventBudgetWarning, TurnID: turnID})
		}
	}
	s.publish(control.HarnessEvent{Kind: control.EventTurnCompleted, TurnID: turnID})
	if _, err := s.Harness.Tree.Append(tx.SessionEntry{
		Kind: "assistant", Role: "assistant", Content: res.Text, DocHash: s.docHash(),
	}); err != nil {
		return nil, err
	}
	_ = s.persistScenes()
	return res, nil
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

func (s *Session) RespondApproval(ctx context.Context, interruptID string, approved bool) (*TurnResult, error) {
	s.mu.Lock()
	cpID := s.lastCPID
	pend := s.pending
	s.mu.Unlock()
	if cpID == "" && pend != nil {
		cpID = pend.CheckpointID
	}
	if interruptID == "" && pend != nil {
		interruptID = pend.InterruptID
	}
	if cpID == "" {
		return nil, codedErr("NO_PENDING_APPROVAL", "no pending approval to resume", "call Send and wait for an approval request first")
	}
	// Consumed: clear the durable record now; re-persisted below if the
	// resume pauses again on a further interrupt.
	s.deletePending()
	turnID := newTurnID()
	s.Harness.SetActiveTurn(s.Config.SessionID, turnID)
	defer s.Harness.SetActiveTurn(s.Config.SessionID, "")
	res := &TurnResult{TurnID: turnID}
	start := time.Now()

	isACI := false
	if pend != nil {
		isACI = pend.IsACI
	}
	var targetPayload any = &ApprovalDecision{Approved: approved}
	if isACI {
		targetPayload = &aci.DocApprovalDecision{Approved: approved}
	}
	iter, err := s.Harness.Runner.ResumeWithParams(ctx, cpID, &adk.ResumeParams{
		Targets: map[string]any{interruptID: targetPayload},
	})
	if err != nil {
		_ = s.Harness.Trace.Record(tx.TraceEvent{
			Kind: "approval", TurnID: turnID, DurationMs: time.Since(start).Milliseconds(),
			IsError: true, ErrorCode: err.Error(),
		})
		s.publish(control.HarnessEvent{Kind: control.EventError, TurnID: turnID, Error: err.Error()})
		return nil, err
	}
	s.publish(control.HarnessEvent{Kind: control.EventTurnStarted, TurnID: turnID})
	runErr := s.consume(ctx, iter, res, start)
	res.TotalLatencyMs = time.Since(start).Milliseconds()

	if res.PendingApproval != nil {
		// Paused again on a further interrupt; checkpoint stays resumable.
		if err := s.persistPending(cpID, res.PendingApproval); err != nil {
			return nil, err
		}
		_ = s.Harness.Trace.Record(tx.TraceEvent{
			Kind: "approval", TurnID: turnID, DurationMs: time.Since(start).Milliseconds(),
			InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
		})
		return res, nil
	}
	if runErr != nil {
		_ = s.Harness.Trace.Record(tx.TraceEvent{
			Kind: "approval", TurnID: turnID, DurationMs: time.Since(start).Milliseconds(),
			InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
			IsError: true, ErrorCode: runErr.Error(),
		})
		if ctx.Err() != nil {
			s.publish(control.HarnessEvent{Kind: control.EventTurnCancelled, TurnID: turnID, Error: runErr.Error()})
		} else {
			s.publish(control.HarnessEvent{Kind: control.EventError, TurnID: turnID, Error: runErr.Error()})
		}
		return res, runErr
	}

	_ = s.Harness.Trace.Record(tx.TraceEvent{
		Kind: "approval", TurnID: turnID, DurationMs: time.Since(start).Milliseconds(),
		InputTokens: res.InputTokens, CachedTokens: res.CachedTokens, OutputTokens: res.OutputTokens,
	})
	s.mu.Lock()
	s.lastCPID = ""
	s.mu.Unlock()
	s.deletePending()
	s.publish(control.HarnessEvent{Kind: control.EventTurnCompleted, TurnID: turnID})
	if _, err := s.Harness.Tree.Append(tx.SessionEntry{
		Kind: "assistant", Role: "assistant", Content: res.Text, DocHash: s.docHash(),
	}); err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Session) Steer(msg string) {
	if s.Harness != nil && s.Harness.Steering != nil {
		s.Harness.Steering.Push(msg)
	}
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

func (s *Session) Rewind(toEntryID string) error {
	return s.Harness.Tree.Rewind(toEntryID)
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
	b.WriteString("ADVISORY ONLY (non-binding): all 13 Scientific ACI tools and read/edit/calc/viz remain directly callable.\n")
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
	s.mu.Lock()
	s.lastCPID = ""
	s.cancelFn = nil
	s.mu.Unlock()
	// pendingApproval (durable file) intentionally survives Close for
	// cross-process recovery in the next OpenSession.
	if s.Harness != nil && s.Harness.Bus != nil {
		s.Harness.Bus.Close()
	}
}
