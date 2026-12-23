package ui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/LLLin000/AsterUI/agent"

	asternous "github.com/LLLin000/AsterNous"
	asterhost "github.com/LLLin000/AsterNous/pkg/host"
)

// ControllerConfig configures a LiveController.
type ControllerConfig struct {
	VaultRoot string
	SessionID string
	DocID     string
	Goal      string
	// DocPath optionally opens a LiveDocument + HarnessGate + AsterCore host
	// when Host is nil.
	DocPath string
	// Host optionally supplies a pre-built document/compute/viz host.
	Host *asternous.Host
	// PostFn marshals store mutations onto the UI goroutine (pass c.Post in a
	// live MyGo window). Nil means direct synchronous execution (headless).
	PostFn func(func())
	// ACIMode selects Scientific ACI tool mode (defaults to ACIUnified when empty).
	ACIMode asternous.ACIMode
	// Advisor supplies optional non-binding semantic tool/object/example ranking (B3).
	Advisor asternous.SemanticAdvisor
	// ActiveSelection identifies the currently focused object ID in the Notebook UI.
	ActiveSelection string
}

var errNoAPIKey = errors.New("未配置模型 API 密钥：请在 设置 → 模型与凭据 中填写（或设置 OPENAI_API_KEY / DEEPSEEK_API_KEY）；本地 Ollama/vLLM 地址可留空")

// isLocalModelEndpoint reports whether rawURL targets localhost, 127.0.0.1, or [::1],
// allowing zero-friction keyless connections to Ollama, LM Studio, or local vLLM.
func isLocalModelEndpoint(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "http://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// effortToReasoningEffort converts the composer EffortLevel signal into the
// provider-native ReasoningEffort string passed to asternous.ModelConfig.
func effortToReasoningEffort(lv agent.EffortLevel) string {
	switch lv {
	case agent.EffortOff:
		return "off"
	case agent.EffortLow:
		return "low"
	case agent.EffortHigh:
		return "high"
	default:
		return "medium"
	}
}

// LiveController owns an asternous.Session and projects it onto a ChatStore.
type LiveController struct {
	store *ChatStore
	cfg   ControllerConfig

	mu     sync.Mutex
	sess   *asternous.Session
	unsub  func()
	ctx    context.Context
	cancel context.CancelFunc
	closed bool
	wg     sync.WaitGroup
}

// NewLiveController creates a controller; no session is opened until
// ApplySettings (or a lazy Send with a configured key).
func NewLiveController(store *ChatStore, cfg ControllerConfig) *LiveController {
	if cfg.VaultRoot == "" {
		cfg.VaultRoot = "."
	}
	if cfg.SessionID == "" {
		cfg.SessionID = "default"
	}
	ctx, cancel := context.WithCancel(context.Background())
	ctrl := &LiveController{store: store, cfg: cfg, ctx: ctx, cancel: cancel}
	store.OnPatchScene = func(sceneID, inputID string, value float64) (string, error) {
		return ctrl.PatchScene(sceneID, inputID, value)
	}
	store.OnPatchSceneState = func(sceneID, stateID string, value any) (string, error) {
		return ctrl.PatchSceneState(sceneID, stateID, value)
	}
	store.OnMutateScene = func(sceneID, snapshotJSON string) error {
		_, err := ctrl.MutateScene(sceneID, snapshotJSON)
		return err
	}
	store.OnUpsertLedger = func(entry asternous.WorkspaceEntry) error {
		return ctrl.UpsertLedgerEntry(entry)
	}
	store.OnPatchDraftWidget = func(draftID string, patch map[string]any) (*asternous.DraftWidget, error) {
		return ctrl.PatchDraftWidget(draftID, patch)
	}
	store.OnCommitDraftWidget = func(draftID string) (asternous.ACIResponse, error) {
		return ctrl.CommitDraftWidget(ctrl.ctx, draftID)
	}
	store.OnTestConnection = func(st SettingsState) {
		go func() {
			_, _ = ctrl.TestConnection(ctrl.ctx, st)
		}()
	}
	return ctrl
}

func (c *LiveController) postFn() func(func()) {
	if c.cfg.PostFn != nil {
		return c.cfg.PostFn
	}
	return func(f func()) { f() }
}

func (c *LiveController) session() *asternous.Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sess
}

// LiveContext holds mutable host context refreshed from the embedding app
// (VaultRoot, active document ID/path, and currently focused selection).
type LiveContext struct {
	VaultRoot       string
	DocID           string
	DocPath         string
	ActiveSelection string
}

// UpdateContext updates the controller's live Vault/document/selection context.
// When VaultRoot, DocID, or DocPath changes while a session is open, the open
// session is closed so the next turn re-opens against the new Vault/document.
// ActiveSelection updates are propagated immediately to any active ACI service.
func (c *LiveController) UpdateContext(ctx LiveContext) {
	if c == nil {
		return
	}
	vaultRoot := strings.TrimSpace(ctx.VaultRoot)
	if vaultRoot == "" {
		vaultRoot = "."
	}
	docID := strings.TrimSpace(ctx.DocID)
	docPath := strings.TrimSpace(ctx.DocPath)
	activeSel := strings.TrimSpace(ctx.ActiveSelection)

	c.mu.Lock()
	vaultChanged := c.cfg.VaultRoot != vaultRoot
	docChanged := c.cfg.DocID != docID
	docPathChanged := c.cfg.DocPath != docPath
	c.cfg.VaultRoot = vaultRoot
	c.cfg.DocID = docID
	c.cfg.DocPath = docPath
	c.cfg.ActiveSelection = activeSel

	var oldSess *asternous.Session
	var oldUnsub func()
	if c.sess != nil {
		if vaultChanged || docChanged || docPathChanged {
			oldSess, oldUnsub = c.sess, c.unsub
			c.sess, c.unsub = nil, nil
		} else {
			c.sess.Config.ActiveSelection = activeSel
			if c.sess.Harness != nil && c.sess.Harness.ACI != nil {
				c.sess.Harness.ACI.SetActiveSelection(activeSel)
			}
		}
	}
	c.mu.Unlock()

	if oldUnsub != nil {
		oldUnsub()
	}
	if oldSess != nil {
		oldSess.Close()
	}
}

// Context returns a snapshot of the controller's current live Vault/document/selection context.
func (c *LiveController) Context() LiveContext {
	if c == nil {
		return LiveContext{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return LiveContext{
		VaultRoot:       c.cfg.VaultRoot,
		DocID:           c.cfg.DocID,
		DocPath:         c.cfg.DocPath,
		ActiveSelection: c.cfg.ActiveSelection,
	}
}

func (c *LiveController) effectiveAPIKey() string {
	if k := c.store.APIKey(); k != "" {
		return k
	}
	for _, envName := range []string{"ASTERNOUS_API_KEY", "ASTERNOUS_LIVE_API_KEY", "DEEPSEEK_API_KEY", "OPENAI_API_KEY", "OPENROUTER_API_KEY"} {
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			return v
		}
	}
	return ""
}

// ApplySettings (re)opens the live session from st. Raw keys are read from
// the store under its mutex (or env fallback in memory) and never logged or serialized here.
func (c *LiveController) ApplySettings(ctx context.Context, st SettingsState) error {
	if ctx == nil {
		ctx = c.ctx
	}
	c.mu.Lock()
	cfg := c.cfg
	c.mu.Unlock()

	apiKey := c.effectiveAPIKey()
	if apiKey == "" && !isLocalModelEndpoint(st.BaseURL) {
		// Close any previously open session so a cleared key cannot remain active,
		// while still persisting non-secret settings so the UI reflects the save.
		c.mu.Lock()
		oldSess, oldUnsub := c.sess, c.unsub
		c.sess, c.unsub = nil, nil
		c.mu.Unlock()
		if oldUnsub != nil {
			oldUnsub()
		}
		if oldSess != nil {
			oldSess.Close()
		}
		c.store.Settings.Set(st)
		c.store.SelectedModel.Set(st.ModelID)
		_ = SaveSettingsFile(cfg.VaultRoot, st)
		return errNoAPIKey
	}
	eff := effortToReasoningEffort(c.store.Effort.Peek())
	if st.Effort != "" {
		eff = effortToReasoningEffort(st.Effort)
	}
	st.MaskSecrets = true // security invariant: always mask secrets in traces/exports
	if c.store.ExaKey() != "" {
		st.SearchProvider = "exa"
	}
	primary, err := asternous.NewModel(asternous.ModelConfig{
		Dialect:            st.Dialect,
		BaseURL:            st.BaseURL,
		APIKey:             apiKey,
		Model:              st.ModelID,
		EnablePromptCache:  true,
		PromptCacheKey:     cfg.SessionID,
		StreamIncludeUsage: true,
		ReasoningEffort:    eff,
	})
	if err != nil {
		return fmt.Errorf("model: %w", err)
	}
	model := asternous.NewRetryingModel(primary, asternous.RetryConfig{})
	if st.FailoverModel != "" {
		fb, err := asternous.NewModel(asternous.ModelConfig{
			Dialect:            st.Dialect,
			BaseURL:            st.BaseURL,
			APIKey:             apiKey,
			Model:              st.FailoverModel,
			EnablePromptCache:  true,
			PromptCacheKey:     cfg.SessionID,
			StreamIncludeUsage: true,
			ReasoningEffort:    eff,
		})
		if err != nil {
			return fmt.Errorf("failover model: %w", err)
		}
		model = asternous.NewFailoverModel(model, asternous.NewRetryingModel(fb, asternous.RetryConfig{}))
	}

	routerCfg := asternous.SourceConfig{VaultRoot: cfg.VaultRoot}
	if c.store.ExaKey() != "" {
		routerCfg.SearchProvider = &asternous.ExaProvider{APIKey: c.store.ExaKey()}
	}

	host := cfg.Host
	var doc *asternous.LiveDocument
	var gate *asternous.HarnessGate
	if host == nil && cfg.DocPath != "" {
		d, err := asternous.OpenLiveDocument(cfg.DocPath)
		if err != nil {
			return fmt.Errorf("open document: %w", err)
		}
		g := asternous.NewHarnessGate(cfg.VaultRoot, nil)
		doc, gate = d, g
		host = asternous.NewAsterCoreHost(doc, gate)
	}

	prof := asternous.DefaultModelProfile(st.Dialect, st.ModelID)
	sess, err := asternous.OpenSession(ctx, asternous.SessionConfig{
		VaultRoot:                cfg.VaultRoot,
		SessionID:                cfg.SessionID,
		DocID:                    cfg.DocID,
		Goal:                     cfg.Goal,
		Model:                    model,
		Host:                     host,
		Doc:                      doc,
		Gate:                     gate,
		Router:                   asternous.NewSourceRouter(routerCfg),
		EnableStreaming:          true,
		MaxMessagesBeforeCompact: st.CompactAfterMsgs,
		MaxToolSteps:             st.MaxToolSteps,
		MaxSessionTokens:         st.MaxSessionTokens,
		ACIMode:                  cfg.ACIMode,
		Advisor:                  cfg.Advisor,
		ActiveSelection:          cfg.ActiveSelection,
		AlwaysAskEdit:            st.AlwaysAskEdit,
		AutoApproveEdit:          !st.AlwaysAskEdit,
		ModelProfile:             &prof,
	})
	if err != nil {
		return fmt.Errorf("open session: %w", err)
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		sess.Close()
		return errors.New("controller closed")
	}
	oldSess, oldUnsub := c.sess, c.unsub
	c.sess, c.unsub = sess, nil
	c.mu.Unlock()
	if oldUnsub != nil {
		oldUnsub()
	}
	if oldSess != nil {
		oldSess.Close()
	}

	c.store.Settings.Set(st)
	c.store.SelectedModel.Set(st.ModelID)
	_ = SaveSettingsFile(cfg.VaultRoot, st)
	c.postFn()(func() {
		unsub := c.store.BindBus(sess.Harness.Bus, c.postFn())
		c.store.HydratePending(sess.PendingApproval())
		c.store.Ledger.Set(sess.LedgerSnapshot())
		if sess.Host != nil && sess.Host.Viz != nil {
			if sh, ok := sess.Host.Viz.(asterhost.SceneStoreHost); ok {
				if raw, err := sh.SnapshotScenes(); err == nil && len(raw) > 0 {
					c.store.HydrateScenes(raw)
				}
			}
		}
		if drafts := sess.DraftWidgetsSnapshot(); len(drafts) > 0 {
			c.store.HydrateDrafts(drafts)
		}
		c.mu.Lock()
		c.unsub = unsub
		c.mu.Unlock()
	})
	return nil
}

func (c *LiveController) ensureSession() (*asternous.Session, error) {
	if s := c.session(); s != nil {
		return s, nil
	}
	if err := c.ApplySettings(c.ctx, c.store.Settings.Peek()); err != nil {
		return nil, err
	}
	return c.session(), nil
}

// TestConnection probes the configured model endpoint using the stored write-only API key
// and updates ConnStatus / ConnLatencyMs / ConnError on the store.
func (c *LiveController) TestConnection(ctx context.Context, st SettingsState) (int64, error) {
	if ctx == nil {
		ctx = c.ctx
	}
	key := c.effectiveAPIKey()
	if key == "" && !isLocalModelEndpoint(st.BaseURL) {
		err := errNoAPIKey
		c.postFn()(func() {
			c.store.ConnStatus.Set("error")
			c.store.ConnError.Set(err.Error())
		})
		return 0, err
	}
	base := strings.TrimRight(strings.TrimSpace(st.BaseURL), "/")
	if base == "" {
		err := errors.New("base URL is required")
		c.postFn()(func() {
			c.store.ConnStatus.Set("error")
			c.store.ConnError.Set(err.Error())
		})
		return 0, err
	}
	probeURL := base + "/models"
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, probeURL, nil)
	if err != nil {
		c.postFn()(func() {
			c.store.ConnStatus.Set("error")
			c.store.ConnError.Set(err.Error())
		})
		return 0, err
	}
	if key != "" {
		switch st.Dialect {
		case asternous.DialectAnthropic:
			req.Header.Set("x-api-key", key)
			req.Header.Set("anthropic-version", "2023-06-01")
		case asternous.DialectGemini:
			req.Header.Set("x-goog-api-key", key)
		default:
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	start := time.Now()
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		c.postFn()(func() {
			c.store.ConnStatus.Set("error")
			c.store.ConnError.Set(err.Error())
		})
		return latency, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("HTTP %d from %s", resp.StatusCode, probeURL)
		c.postFn()(func() {
			c.store.ConnStatus.Set("error")
			c.store.ConnError.Set(err.Error())
		})
		return latency, err
	}
	c.postFn()(func() {
		c.store.ConnStatus.Set("connected")
		c.store.ConnLatencyMs.Set(latency)
		c.store.ConnError.Set("")
	})
	return latency, nil
}

// Send begins a user turn and runs sess.SendContent on a goroutine. Bus
// deltas land via BindBus; usage/trace/pending-approval land on completion.
func (c *LiveController) Send(prompt string, atts []asternous.Attachment) {
	if len(atts) == 0 {
		atts = c.store.DrainAttachments()
	}
	// Sync composer Effort toggle into Settings before ensuring session so
	// switching between 标准 / 深度思考 genuinely updates provider payloads.
	curEffort := c.store.Effort.Peek()
	curSettings := c.store.Settings.Peek()
	if curEffort != "" && curSettings.Effort != curEffort {
		curSettings.Effort = curEffort
		c.store.Settings.Set(curSettings)
		if c.session() != nil {
			_ = c.ApplySettings(c.ctx, curSettings)
		}
	}
	sess, err := c.ensureSession()
	if err != nil {
		asst := c.store.BeginUserTurn(prompt, "")
		c.postFn()(func() {
			asst.Error.Set(err.Error())
			asst.Status.Set(agent.StatusFailed)
			asst.Done.Set(true)
			c.store.Streaming.Set(false)
		})
		return
	}
	asst := c.store.BeginUserTurn(prompt, "")
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		res, serr := sess.SendContent(c.ctx, prompt, atts, "")
		c.postFn()(func() { c.finishTurn(asst, sess, res, serr) })
	}()
}

// Wait blocks until in-flight Send/RespondApproval goroutines finish.
func (c *LiveController) Wait() { c.wg.Wait() }

// PatchScene deterministically patches a live scene input via the session
// (0 LLM calls): persists .scenes.json and broadcasts EventSceneUpdated.
func (c *LiveController) PatchScene(sceneID, inputID string, value float64) (string, error) {
	return c.PatchSceneState(sceneID, inputID, value)
}

// PatchSceneState deterministically patches any typed state (number, bool,
// enum, selection, collection) via the session with 0 LLM calls.
func (c *LiveController) PatchSceneState(sceneID, stateID string, value any) (string, error) {
	sess := c.session()
	if sess == nil {
		return "", errors.New("no live session: configure a model key first")
	}
	return sess.PatchSceneState(sceneID, stateID, value)
}

// MutateScene replaces/recomposes a live scene from a full snapshot JSON
// via the session: persists .scenes.json and broadcasts EventSceneUpdated.
func (c *LiveController) MutateScene(sceneID, snapshotJSON string) (string, error) {
	sess := c.session()
	if sess == nil {
		return "", errors.New("no live session: configure a model key first")
	}
	return sess.MutateScene(sceneID, []byte(snapshotJSON))
}

// PatchDraftWidget recomputes a Chat trial draft widget (0 LLM calls) without
// modifying the formal .asterml document.
func (c *LiveController) PatchDraftWidget(draftID string, patch map[string]any) (*asternous.DraftWidget, error) {
	sess := c.session()
	if sess == nil {
		return nil, errors.New("no live session: configure a model key first")
	}
	return sess.PatchDraftWidget(draftID, patch)
}

// CommitDraftWidget promotes a Chat trial draft widget into the formal .asterml
// document after explicit user confirmation.
func (c *LiveController) CommitDraftWidget(ctx context.Context, draftID string) (asternous.ACIResponse, error) {
	sess := c.session()
	if sess == nil {
		return asternous.ACIResponse{}, errors.New("no live session: configure a model key first")
	}
	if ctx == nil {
		ctx = c.ctx
	}
	return sess.CommitDraftWidget(ctx, draftID)
}

// UpsertLedgerEntry upserts a WorkspaceEntry into the active session's
// WorkspaceLedger and broadcasts EventLedgerUpdated.
func (c *LiveController) UpsertLedgerEntry(entry asternous.WorkspaceEntry) error {
	sess := c.session()
	if sess == nil {
		return errors.New("no live session: configure a model key first")
	}
	return sess.UpsertLedgerEntry(entry)
}

// SwitchSession points the controller at a different persisted session id,
// clears turns, and re-opens via ApplySettings (restoring scenes/pending
// approvals for that session id).
func (c *LiveController) SwitchSession(ctx context.Context, sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return errors.New("session id is required")
	}
	c.mu.Lock()
	c.cfg.SessionID = sessionID
	c.mu.Unlock()
	c.store.SwitchSession(sessionID)
	c.store.ClearTurns()
	return c.ApplySettings(ctx, c.store.Settings.Peek())
}

// finishTurn must run via postFn (real goroutine in a live window).
func (c *LiveController) finishTurn(asst *agent.TurnModel, sess *asternous.Session, res *asternous.TurnResult, err error) {
	if res != nil {
		c.store.RecordTurnUsage(res.InputTokens, res.CachedTokens, res.OutputTokens)
	}
	if sess != nil {
		if sum, serr := sess.TraceSummary(); serr == nil {
			c.store.Trace.Set(TraceSnapshot{
				TotalTurns:   sum.TotalTurns,
				ToolCalls:    sum.ToolCalls,
				ToolErrors:   sum.ToolErrors,
				CacheHitRate: sum.CacheHitRate,
			})
		}
	}
	switch {
	case res != nil && res.PendingApproval != nil:
		c.store.HydratePending(res.PendingApproval)
	case err != nil:
		if asst != nil {
			asst.Error.Set(err.Error())
			asst.Status.Set(agent.StatusFailed)
			asst.Done.Set(true)
		}
		c.store.Streaming.Set(false)
	case asst != nil:
		asst.Done.Set(true)
		asst.Status.Set(agent.StatusCompleted)
	}
}

// Steer queues a steering message for the next model step (no-op without a session).
func (c *LiveController) Steer(msg string) {
	if s := c.session(); s != nil && strings.TrimSpace(msg) != "" {
		s.Steer(msg)
	}
}

// Cancel aborts the in-flight turn, if any.
func (c *LiveController) Cancel() {
	if s := c.session(); s != nil {
		s.Cancel()
	}
}

// RespondApproval clears the card immediately, then resumes the session.
func (c *LiveController) RespondApproval(interruptID string, approved bool) {
	c.postFn()(func() { c.store.ClearApproval(interruptID) })
	sess := c.session()
	if sess == nil {
		return
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		res, err := sess.RespondApproval(c.ctx, interruptID, approved)
		c.postFn()(func() { c.finishTurn(nil, sess, res, err) })
	}()
}

// Close cancels in-flight work, unsubscribes the bus, and closes the session.
func (c *LiveController) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	sess, unsub := c.sess, c.unsub
	c.sess, c.unsub = nil, nil
	c.mu.Unlock()

	c.cancel()
	if unsub != nil {
		unsub()
	}
	if sess != nil {
		sess.Close()
	}
	return nil
}
