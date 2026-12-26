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
	"github.com/LLLin000/AsterNous/pkg/auth"
	asterhost "github.com/LLLin000/AsterNous/pkg/host"
	"github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/source"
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
	// AuthStore optionally supplies an encrypted auth.Store (for tests or shared app store).
	// When nil, OpenDefaultAuthStore() is opened automatically.
	AuthStore *asternous.AuthStore
	// SkillsRegistry optionally supplies a workspace-aware skills registry.
	SkillsRegistry *asternous.SkillsRegistry
	// MCPRegistry optionally supplies an MCP registry.
	MCPRegistry *asternous.MCPRegistry
	// PostFn marshals store mutations onto the UI goroutine (pass c.Post in a
	// live MyGo window). Nil means direct synchronous execution (headless).
	PostFn func(func())
	// ACIMode selects Scientific ACI tool mode (defaults to ACIUnified when empty).
	ACIMode asternous.ACIMode
	// Advisor supplies optional non-binding semantic tool/object/example ranking (B3).
	Advisor asternous.SemanticAdvisor
	// ActiveSelection identifies the currently focused object ID in the Notebook UI.
	ActiveSelection string
	// ReagentLookup optionally supplies a shared ReagentLookupService so the
	// Harness reuses the host app's Vault cache, per-host rate limiter, and offline mode.
	ReagentLookup *source.ReagentLookupService
	// EvalMobileMode forces the eval primitive into pure-Go embedded JS (goja)
	// mode for mobile builds where native Python/R/Shell subprocesses are unavailable.
	EvalMobileMode bool
}

// LiveControllerOptions is an alias for ControllerConfig for embedding hosts.
type LiveControllerOptions = ControllerConfig

var errNoAPIKey = errors.New("未登录或未配置 API 密钥：请输入 /login 登录或配置服务商；本地 Ollama / LM Studio 可直接探测使用")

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
	store     *ChatStore
	cfg       ControllerConfig
	authStore *asternous.AuthStore

	mu             sync.Mutex
	headlessPostMu sync.Mutex
	sess           *asternous.Session
	unsub          func()
	contextDirty   bool
	ctx            context.Context
	cancel         context.CancelFunc
	closed         bool
	wg             sync.WaitGroup
}

// NewLiveController creates a controller wired to store, auth.Store, skills, and MCP.
func NewLiveController(store *ChatStore, cfg ControllerConfig) *LiveController {
	cfg.VaultRoot = strings.TrimSpace(cfg.VaultRoot)
	if cfg.VaultRoot == "" {
		cfg.VaultRoot = "."
	}
	if store != nil {
		store.VaultRoot = cfg.VaultRoot
	}
	if cfg.SessionID == "" {
		cfg.SessionID = "default"
	}
	authSt := cfg.AuthStore
	if authSt == nil {
		if existing := store.AuthStore(); existing != nil {
			authSt = existing
		} else if opened, err := asternous.OpenDefaultAuthStore(); err == nil {
			authSt = opened
		}
	}
	if authSt != nil {
		store.SetAuthStore(authSt)
	}
	if cfg.SkillsRegistry != nil {
		store.SetSkillsRegistry(cfg.SkillsRegistry)
	}
	if cfg.MCPRegistry != nil {
		store.SetMCPRegistry(cfg.MCPRegistry)
	}

	ctx, cancel := context.WithCancel(context.Background())
	ctrl := &LiveController{
		store:     store,
		cfg:       cfg,
		authStore: authSt,
		ctx:       ctx,
		cancel:    cancel,
	}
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
	store.Hooks = SessionHooks{
		OnBranch: func(fromEntryID, label string) (string, error) {
			return ctrl.Branch(fromEntryID, label)
		},
		OnRewind: func(toEntryID string) error {
			return ctrl.Rewind(toEntryID)
		},
		OnCompact: func() error {
			return ctrl.CompactNow(ctrl.ctx)
		},
		OnHandoff: func(localOnly bool) (string, string, error) {
			return ctrl.Handoff(ctrl.ctx, localOnly)
		},
		OnQueueFollowUp: func(msg string) {
			ctrl.QueueFollowUp(msg)
		},
		OnRemoveSteering: func(idx int) {
			ctrl.RemoveSteering(idx)
		},
		OnRemoveFollowUp: func(idx int) {
			ctrl.RemoveFollowUp(idx)
		},
		OnApproveSession: func(interruptID string) {
			ctrl.ApproveForSession(interruptID)
		},
		OnAnswerAskUser: func(interruptID, answer string) {
			ctrl.RespondApprovalWithAnswer(interruptID, true, answer)
		},
		OnDenyAndSteer: func(interruptID, feedback string) {
			ctrl.DenyAndSteer(interruptID, feedback)
		},
		OnRetryLast: func(prompt string) {
			ctrl.Send(prompt, nil)
		},
		OnRefreshList: func() ([]SessionMeta, error) {
			return ctrl.RefreshSessions()
		},
		OnSwitchSession: func(sessionID string) error {
			return ctrl.SwitchSession(ctrl.ctx, sessionID)
		},
		OnNewSession: func() {
			id := ctrl.store.NewSession("", ctrl.Context().DocID)
			_ = ctrl.SwitchSession(ctrl.ctx, id)
		},
	}
	return ctrl
}

func (c *LiveController) postFn() func(func()) {
	if c.cfg.PostFn != nil {
		return c.cfg.PostFn
	}
	return func(f func()) {
		c.headlessPostMu.Lock()
		defer c.headlessPostMu.Unlock()
		f()
	}
}

func (c *LiveController) session() *asternous.Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sess
}

// LiveContext holds mutable host context refreshed from the embedding app.
type LiveContext struct {
	VaultRoot       string
	DocID           string
	DocPath         string
	ActiveSelection string
}

// UpdateContext updates the controller's live Vault/document/selection context.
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
	if c.store != nil {
		c.store.VaultRoot = vaultRoot
	}

	var oldSess *asternous.Session
	var oldUnsub func()
	if c.sess != nil {
		streaming := c.store != nil && c.store.Streaming.Peek()
		hasPending := c.sess.PendingApproval() != nil
		if vaultChanged || docChanged || docPathChanged {
			if streaming || hasPending {
				// Defer full session reopen until idle so switching tabs during
				// streaming or pending ask_user/ForceApproval never drops the
				// interrupt or severs EventBus delivery.
				c.contextDirty = true
				if c.sess.Harness != nil && c.sess.Harness.ACI != nil {
					c.sess.Harness.ACI.SetActiveSelection(activeSel)
				}
			} else {
				oldSess, oldUnsub = c.sess, c.unsub
				c.sess, c.unsub = nil, nil
				c.contextDirty = false
			}
		} else {
			if !streaming {
				c.sess.Config.ActiveSelection = activeSel
			}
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

// SetReagentLookup updates the shared ReagentLookupService used by this
// controller and pushes it into the active session's Router immediately.
func (c *LiveController) SetReagentLookup(svc *source.ReagentLookupService) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.cfg.ReagentLookup = svc
	sess := c.sess
	c.mu.Unlock()
	if sess != nil && sess.Config.Router != nil {
		sess.Config.Router.SetReagentLookup(svc)
	}
}

// Context returns a snapshot of the controller's current live context.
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

func providerIDForSettings(st SettingsState) string {
	reg := model.NewDefaultRegistry()
	if entry, ok := reg.GetModel(st.ModelID); ok && entry.ProviderID != "" {
		return entry.ProviderID
	}
	base := strings.ToLower(strings.TrimRight(strings.TrimSpace(st.BaseURL), "/"))
	for _, spec := range auth.Catalog() {
		if spec.DefaultBaseURL != "" && strings.EqualFold(strings.TrimRight(spec.DefaultBaseURL, "/"), base) {
			return spec.ID
		}
	}
	switch st.Dialect {
	case asternous.DialectAnthropic:
		return "anthropic"
	case asternous.DialectGemini:
		return "gemini"
	case asternous.DialectOpenAIResponses:
		return "openai-codex"
	default:
		if isLocalModelEndpoint(st.BaseURL) {
			if strings.Contains(base, "1234") {
				return "lmstudio"
			}
			return "ollama"
		}
		return "openai"
	}
}

// effectiveAPIKey resolves credentials cleanly through auth.Store.Resolve (which
// implements the full 5-tier cascade covering ALL 18+ provider env vars, OAuth
// tokens with auto-refresh, encrypted auth.enc.json keys, and local keyless).
func (c *LiveController) effectiveAPIKey() string {
	return c.effectiveAPIKeyFor(c.store.Settings.Peek())
}

func cloneHeaders(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func allowLegacyKeyFallback(pid string, st SettingsState, hasAuthStore bool) bool {
	if !hasAuthStore {
		return true
	}
	if pid == model.OpenCodeGoProviderID || strings.Contains(strings.ToLower(st.BaseURL), "opencode.ai") {
		return false
	}
	if spec, ok := auth.LookupProvider(pid); ok {
		if spec.AuthKind == auth.AuthOAuthPKCE || spec.AuthKind == auth.AuthDeviceCode {
			return false
		}
	}
	return true
}

func (c *LiveController) resolveCredentialFor(st SettingsState) (string, map[string]string) {
	pid := providerIDForSettings(st)
	as := c.authStore
	if as == nil {
		as = c.store.AuthStore()
	}
	if as != nil {
		if cred, ok := as.Resolve(c.ctx, pid); ok {
			if tok := cred.Token(); tok != "" {
				return tok, cloneHeaders(cred.ExtraHeaders)
			}
		}
		// Fallback to any configured credential only if the model endpoint matches.
		if base := strings.TrimRight(strings.ToLower(strings.TrimSpace(st.BaseURL)), "/"); base != "" {
			for _, spec := range auth.Catalog() {
				if spec.DefaultBaseURL != "" && strings.EqualFold(strings.TrimRight(spec.DefaultBaseURL, "/"), base) {
					if cred, ok := as.Resolve(c.ctx, spec.ID); ok {
						if tok := cred.Token(); tok != "" {
							return tok, cloneHeaders(cred.ExtraHeaders)
						}
					}
				}
			}
		}
		// Also check custom endpoint credential.
		if cred, ok := as.Resolve(c.ctx, "custom"); ok && cred.Token() != "" &&
			strings.EqualFold(strings.TrimRight(cred.BaseURL, "/"), strings.TrimRight(st.BaseURL, "/")) {
			return cred.Token(), cloneHeaders(cred.ExtraHeaders)
		}
	}
	if !allowLegacyKeyFallback(pid, st, as != nil) {
		return "", nil
	}
	if k := c.store.APIKey(); k != "" {
		return k, nil
	}
	if k := strings.TrimSpace(os.Getenv("ASTERNOUS_API_KEY")); k != "" {
		return k, nil
	}
	return "", nil
}

func (c *LiveController) effectiveAPIKeyFor(st SettingsState) string {
	k, _ := c.resolveCredentialFor(st)
	return k
}

func (c *LiveController) effectiveExaKey() string {
	if k := c.store.ExaKey(); k != "" {
		return k
	}
	as := c.authStore
	if as == nil {
		as = c.store.AuthStore()
	}
	if as != nil {
		if cred, ok := as.Resolve(c.ctx, "exa"); ok {
			if tok := cred.Token(); tok != "" {
				return tok
			}
		}
	}
	return ""
}

// ApplySettings (re)opens the live session from st. Raw keys are resolved
// exclusively through the store / auth.Store and never logged or serialized.
func (c *LiveController) ApplySettings(ctx context.Context, st SettingsState) error {
	if ctx == nil {
		ctx = c.ctx
	}
	c.mu.Lock()
	cfg := c.cfg
	c.mu.Unlock()

	if st.AlwaysAskEdit {
		st.ApprovalMode = asternous.ApprovalAskEveryTime
	} else if st.ApprovalMode == "" {
		st.ApprovalMode = asternous.ApprovalAutoEdit
	}
	st.AlwaysAskEdit = st.ApprovalMode == asternous.ApprovalAskEveryTime
	st.MaskSecrets = true // security invariant: always mask secrets

	apiKey, extraHeaders := c.resolveCredentialFor(st)
	if apiKey == "" && !isLocalModelEndpoint(st.BaseURL) {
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
		c.postFn()(func() {
			c.store.Settings.Set(st)
			c.store.ModeLab.Set(st.ModeLabShield)
			c.store.SelectedModel.Set(st.ModelID)
		})
		_ = SaveSettingsFile(cfg.VaultRoot, st)
		return errNoAPIKey
	}

	eff := effortToReasoningEffort(c.store.Effort.Peek())
	if st.Effort != "" {
		eff = effortToReasoningEffort(st.Effort)
	}
	exaKey := c.effectiveExaKey()
	if exaKey != "" {
		st.SearchProvider = "exa"
	}
	primary, err := asternous.NewModel(asternous.ModelConfig{
		Dialect:            st.Dialect,
		BaseURL:            st.BaseURL,
		APIKey:             apiKey,
		Model:              st.ModelID,
		Headers:            extraHeaders,
		EnablePromptCache:  true,
		PromptCacheKey:     cfg.SessionID,
		StreamIncludeUsage: true,
		ReasoningEffort:    eff,
	})
	if err != nil {
		return fmt.Errorf("model: %w", err)
	}
	m := asternous.NewRetryingModel(primary, asternous.RetryConfig{})
	if st.FailoverModel != "" {
		fb, err := asternous.NewModel(asternous.ModelConfig{
			Dialect:            st.Dialect,
			BaseURL:            st.BaseURL,
			APIKey:             apiKey,
			Model:              st.FailoverModel,
			Headers:            extraHeaders,
			EnablePromptCache:  true,
			PromptCacheKey:     cfg.SessionID,
			StreamIncludeUsage: true,
			ReasoningEffort:    eff,
		})
		if err != nil {
			return fmt.Errorf("failover model: %w", err)
		}
		m = asternous.NewFailoverModel(m, asternous.NewRetryingModel(fb, asternous.RetryConfig{}))
	}

	routerCfg := asternous.SourceConfig{
		VaultRoot:     cfg.VaultRoot,
		ReagentLookup: cfg.ReagentLookup,
	}
	if exaKey != "" {
		routerCfg.SearchProvider = &asternous.ExaProvider{APIKey: exaKey}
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
		g.ModeLab = st.ModeLabShield
		doc, gate = d, g
		host = asternous.NewAsterCoreHost(doc, gate)
	}

	prof := asternous.DefaultModelProfile(st.Dialect, st.ModelID)
	if cw := asternous.ContextWindowFor(st.Dialect, st.ModelID); cw > 0 {
		prof.ContextWindow = cw
		prof.CompactThresholdTokens = 0
	}
	sess, err := asternous.OpenSession(ctx, asternous.SessionConfig{
		VaultRoot:                cfg.VaultRoot,
		SessionID:                cfg.SessionID,
		DocID:                    cfg.DocID,
		Goal:                     cfg.Goal,
		Model:                    m,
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
		ApprovalMode:             st.ApprovalMode,
		AlwaysAskEdit:            st.AlwaysAskEdit,
		AutoApproveEdit:          st.ApprovalMode == asternous.ApprovalAutoEdit && !st.AlwaysAskEdit,
		ModelProfile:             &prof,
		EvalPolicy:               asternous.EvalPolicy{MobileMode: cfg.EvalMobileMode},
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
	c.contextDirty = false
	c.mu.Unlock()
	if oldUnsub != nil {
		oldUnsub()
	}
	if oldSess != nil {
		oldSess.Close()
	}

	_ = SaveSettingsFile(cfg.VaultRoot, st)
	c.postFn()(func() {
		c.store.Settings.Set(st)
		c.store.ModeLab.Set(st.ModeLabShield)
		c.store.SelectedModel.Set(st.ModelID)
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

// TestConnection probes the configured model endpoint via auth.ValidateCredential.
func (c *LiveController) TestConnection(ctx context.Context, st SettingsState) (int64, error) {
	if ctx == nil {
		ctx = c.ctx
	}
	key := c.effectiveAPIKeyFor(st)
	pid := providerIDForSettings(st)
	if key == "" && !isLocalModelEndpoint(st.BaseURL) {
		err := errNoAPIKey
		c.postFn()(func() {
			c.store.ConnStatus.Set("error")
			c.store.ConnError.Set(err.Error())
		})
		return 0, err
	}
	c.postFn()(func() {
		c.store.ConnStatus.Set("testing")
	})
	var err error
	if key == "" && isLocalModelEndpoint(st.BaseURL) {
		baseLower := strings.ToLower(st.BaseURL)
		if strings.Contains(baseLower, ":11434") {
			err = auth.ValidateCredential(ctx, auth.Credential{
				ProviderID: "ollama",
				Kind:       "local",
				Origin:     auth.OriginLocal,
				BaseURL:    st.BaseURL,
				Dialect:    st.Dialect,
			})
		} else {
			_, err = auth.ProbeLocalModels(ctx, st.BaseURL, auth.LocalLMStudio)
		}
	} else {
		cred := auth.Credential{
			ProviderID: pid,
			Kind:       "api_key",
			Origin:     auth.OriginAPIKey,
			APIKey:     key,
			BaseURL:    st.BaseURL,
			Dialect:    st.Dialect,
			ModelID:    st.ModelID,
		}
		if isLocalModelEndpoint(st.BaseURL) {
			endpoint := strings.TrimRight(strings.TrimSpace(st.BaseURL), "/") + "/models"
			req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
			if rerr != nil {
				err = rerr
			} else {
				req.Header.Set("Authorization", "Bearer "+key)
				if pid == model.OpenCodeGoProviderID {
					req.Header.Set("User-Agent", model.OpenCodeUserAgent)
				}
				cl := &http.Client{Timeout: 8 * time.Second}
				resp, derr := cl.Do(req)
				if derr != nil {
					err = derr
				} else {
					_ = resp.Body.Close()
					if resp.StatusCode < 200 || resp.StatusCode >= 300 {
						err = fmt.Errorf("HTTP %d", resp.StatusCode)
					}
				}
			}
		} else {
			err = auth.ValidateCredential(ctx, cred)
		}
	}
	if err != nil {
		c.postFn()(func() {
			c.store.ConnStatus.Set("error")
			c.store.ConnError.Set(err.Error())
		})
		return 0, err
	}
	c.postFn()(func() {
		c.store.ConnStatus.Set("connected")
		c.store.ConnLatencyMs.Set(1)
		c.store.ConnError.Set("")
	})
	return 1, nil
}

// Send begins a user turn and runs sess.SendContent on a goroutine.
func (c *LiveController) Send(prompt string, atts []asternous.Attachment) {
	if len(atts) == 0 {
		atts = c.store.DrainAttachments()
	}
	// Apply any deferred tab/context switch now that the previous turn is idle.
	c.mu.Lock()
	var staleSess *asternous.Session
	var staleUnsub func()
	if c.contextDirty && c.sess != nil && c.sess.PendingApproval() == nil {
		staleSess, staleUnsub = c.sess, c.unsub
		c.sess, c.unsub = nil, nil
		c.contextDirty = false
	}
	c.mu.Unlock()
	if staleUnsub != nil {
		staleUnsub()
	}
	if staleSess != nil {
		staleSess.Close()
	}
	curEffort := c.store.Effort.Peek()
	curSettings := c.store.Settings.Peek()
	if curEffort != "" && curSettings.Effort != curEffort {
		curSettings.Effort = curEffort
		if c.session() != nil {
			_ = c.ApplySettings(c.ctx, curSettings)
		} else {
			updated := curSettings
			c.postFn()(func() {
				c.store.Settings.Set(updated)
			})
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
			c.store.SetLastError("AUTH", err.Error())
		})
		return
	}
	asst := c.store.BeginUserTurn(prompt, "")
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		res, serr := sess.SendContent(c.ctx, prompt, atts, "")
		c.postFn()(func() {
			c.finishTurn(asst, sess, res, serr)
			// Auto-dispatch queued follow-up message after turn yields cleanly.
			if serr == nil && (res == nil || res.PendingApproval == nil) {
				if next, ok := c.store.PopFollowUp(); ok && strings.TrimSpace(next) != "" {
					if s := c.session(); s != nil {
						_, _ = s.PopFollowUp()
					}
					go c.Send(next, nil)
				}
			}
		})
	}()
}

// Wait blocks until in-flight Send/RespondApproval goroutines finish.
func (c *LiveController) Wait() { c.wg.Wait() }

func (c *LiveController) PatchScene(sceneID, inputID string, value float64) (string, error) {
	return c.PatchSceneState(sceneID, inputID, value)
}

func (c *LiveController) PatchSceneState(sceneID, stateID string, value any) (string, error) {
	sess := c.session()
	if sess == nil {
		return "", errors.New("no live session: configure a model key first")
	}
	return sess.PatchSceneState(sceneID, stateID, value)
}

func (c *LiveController) MutateScene(sceneID, snapshotJSON string) (string, error) {
	sess := c.session()
	if sess == nil {
		return "", errors.New("no live session: configure a model key first")
	}
	return sess.MutateScene(sceneID, []byte(snapshotJSON))
}

func (c *LiveController) PatchDraftWidget(draftID string, patch map[string]any) (*asternous.DraftWidget, error) {
	sess := c.session()
	if sess == nil {
		return nil, errors.New("no live session: configure a model key first")
	}
	return sess.PatchDraftWidget(draftID, patch)
}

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

func (c *LiveController) UpsertLedgerEntry(entry asternous.WorkspaceEntry) error {
	sess := c.session()
	if sess == nil {
		return errors.New("no live session: configure a model key first")
	}
	return sess.UpsertLedgerEntry(entry)
}

// RefreshSessions scans persisted JSONL sessions via asternous.ListSessions and
// updates store.Sessions.
func (c *LiveController) RefreshSessions() ([]SessionMeta, error) {
	c.mu.Lock()
	vaultRoot := c.cfg.VaultRoot
	docID := c.cfg.DocID
	c.mu.Unlock()
	sums, err := asternous.ListSessions(vaultRoot)
	if err != nil {
		return nil, err
	}
	out := make([]SessionMeta, 0, len(sums))
	for _, sm := range sums {
		out = append(out, SessionMeta{
			ID:           sm.ID,
			Title:        sm.Title,
			DocID:        docID,
			TurnCount:    sm.MessageCount / 2,
			MessageCount: sm.MessageCount,
			BranchCount:  sm.BranchCount,
			UpdatedAt:    sm.UpdatedAt,
		})
	}
	c.postFn()(func() {
		c.store.Sessions.Set(out)
	})
	return out, nil
}

// SwitchSession switches the active session ID, RELOADS persisted JSONL turns
// via asternous.LoadHistoryMessages into ChatStore.Turns, and re-opens the session.
func (c *LiveController) SwitchSession(ctx context.Context, sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return errors.New("session id is required")
	}
	c.mu.Lock()
	c.cfg.SessionID = sid
	vaultRoot := c.cfg.VaultRoot
	c.mu.Unlock()

	c.postFn()(func() {
		if err := c.store.SwitchSessionReload(vaultRoot, sid); err != nil {
			c.store.SwitchSession(sid)
			c.store.ClearTurns()
		}
	})
	return c.ApplySettings(ctx, c.store.Settings.Peek())
}

// CompactNow triggers immediate context compaction on the active session.
func (c *LiveController) CompactNow(ctx context.Context) error {
	sess := c.session()
	if sess == nil {
		return errors.New("当前无活跃会话，无法压缩上下文")
	}
	if ctx == nil {
		ctx = c.ctx
	}
	_, err := sess.CompactNow(ctx)
	return err
}

// Handoff creates a fresh session seeded with a handoff brief (model-assisted
// or deterministic zero-LLM when localOnly is true) and switches to it.
func (c *LiveController) Handoff(ctx context.Context, localOnly bool) (string, string, error) {
	sess := c.session()
	if sess == nil {
		return "", "", errors.New("当前无活跃会话，无法创建交接")
	}
	if ctx == nil {
		ctx = c.ctx
	}
	newID, summary, err := sess.Handoff(ctx, localOnly)
	if err != nil {
		return "", "", err
	}
	_, _ = c.RefreshSessions()
	_ = c.SwitchSession(ctx, newID)
	return newID, summary, nil
}

// Branch creates a named non-destructive branch from fromEntryID.
func (c *LiveController) Branch(fromEntryID, label string) (string, error) {
	sess := c.session()
	if sess == nil {
		return "", errors.New("当前无活跃会话")
	}
	bid, err := sess.Branch(fromEntryID, label)
	if err != nil {
		return "", err
	}
	c.postFn()(func() {
		c.store.ActiveBranch.Set(label)
		cur := append([]BranchOption(nil), c.store.Branches.Peek()...)
		cur = append(cur, BranchOption{EntryID: bid, Label: label})
		c.store.Branches.Set(cur)
	})
	return bid, nil
}

// Rewind moves the active leaf to toEntryID without deleting history, reloading turns.
func (c *LiveController) Rewind(toEntryID string) error {
	sess := c.session()
	if sess == nil {
		return errors.New("当前无活跃会话")
	}
	if err := sess.Rewind(toEntryID); err != nil {
		return err
	}
	c.mu.Lock()
	vaultRoot, sid := c.cfg.VaultRoot, c.cfg.SessionID
	c.mu.Unlock()
	if entries, err := asternous.LoadHistoryMessages(vaultRoot, sid); err == nil {
		c.postFn()(func() { c.store.LoadEntries(entries) })
	}
	return nil
}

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
		c.store.HydratePendingForTurn(res.TurnID, res.PendingApproval)
	case err != nil:
		if asst != nil {
			asst.Error.Set(err.Error())
			asst.Status.Set(agent.StatusFailed)
			asst.Done.Set(true)
		}
		c.store.SetLastError("ERROR", err.Error())
		c.store.Streaming.Set(false)
	case asst != nil:
		asst.Done.Set(true)
		asst.Status.Set(agent.StatusCompleted)
		c.store.Streaming.Set(false)
	default:
		c.store.Streaming.Set(false)
	}
}

// Steer queues a mid-turn steering message and mirrors it into the composer queue pills.
func (c *LiveController) Steer(msg string) {
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" {
		return
	}
	c.store.PushSteering(trimmed)
	if s := c.session(); s != nil {
		s.Steer(trimmed)
	}
}

// RemoveSteering removes a queued steering pill by index.
func (c *LiveController) RemoveSteering(idx int) {
	c.store.RemoveSteering(idx)
	if s := c.session(); s != nil {
		_, _ = s.RemoveSteering(idx)
	}
}

// QueueFollowUp appends an after-yield follow-up message.
func (c *LiveController) QueueFollowUp(msg string) {
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" {
		return
	}
	c.store.PushFollowUp(trimmed)
	if s := c.session(); s != nil {
		s.QueueFollowUp(trimmed)
	}
}

// RemoveFollowUp removes a queued follow-up pill by index.
func (c *LiveController) RemoveFollowUp(idx int) {
	c.store.RemoveFollowUp(idx)
	if s := c.session(); s != nil {
		_, _ = s.RemoveFollowUp(idx)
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
	c.RespondApprovalWithAnswer(interruptID, approved, "")
}

// RespondApprovalWithAnswer clears the card immediately and resumes the session
// with an explicit answer payload (used by ask_user option clicks and freeform replies).
func (c *LiveController) RespondApprovalWithAnswer(interruptID string, approved bool, answer string) {
	sess := c.session()
	var ensureErr error
	if sess == nil {
		sess, ensureErr = c.ensureSession()
	}
	c.postFn()(func() {
		if strings.TrimSpace(answer) != "" || c.store.isPendingAskUser(interruptID) {
			c.store.RecordAskUserAnswer(interruptID, answer, !approved)
		}
		c.store.ClearApproval(interruptID)
		if sess != nil {
			c.store.Streaming.Set(true)
		} else {
			c.store.Streaming.Set(false)
			msg := "当前无活跃会话，无法提交审批结果"
			if ensureErr != nil {
				msg = ensureErr.Error()
			}
			c.store.SetLastError("SESSION", msg)
		}
	})
	if sess == nil {
		return
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		res, err := sess.RespondApprovalWithAnswer(c.ctx, interruptID, approved, answer)
		c.postFn()(func() { c.finishTurn(nil, sess, res, err) })
	}()
}

// ApproveForSession grants the current tool/URI category for this session and approves.
func (c *LiveController) ApproveForSession(interruptID string) {
	if c.store.IsApprovalForced(interruptID) {
		return
	}
	sess := c.session()
	var ensureErr error
	if sess == nil {
		sess, ensureErr = c.ensureSession()
	}
	c.postFn()(func() {
		c.store.ClearApproval(interruptID)
		if sess != nil {
			c.store.Streaming.Set(true)
		} else {
			c.store.Streaming.Set(false)
			msg := "当前无活跃会话，无法提交审批结果"
			if ensureErr != nil {
				msg = ensureErr.Error()
			}
			c.store.SetLastError("SESSION", msg)
		}
	})
	if sess == nil {
		return
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		res, err := sess.ApproveForSession(c.ctx, interruptID)
		c.postFn()(func() { c.finishTurn(nil, sess, res, err) })
	}()
}

// DenyAndSteer queues corrective steering feedback first and then rejects the pending interrupt.
func (c *LiveController) DenyAndSteer(interruptID, feedback string) {
	if trimmed := strings.TrimSpace(feedback); trimmed != "" {
		c.Steer(trimmed)
	}
	c.RespondApproval(interruptID, false)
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
