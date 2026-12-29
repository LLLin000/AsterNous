package ui

import (
	"context"
	"strings"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/auth"
	"github.com/LLLin000/AsterNous/pkg/model"
)

// RoleModelBindings stores explicit user-assigned model IDs for each semantic role.
// Struct (rather than map) keeps SettingsState comparable and safe to copy by value.
type RoleModelBindings struct {
	Default   string `json:"default,omitempty"`
	Fast      string `json:"fast,omitempty"`
	Deep      string `json:"deep,omitempty"`
	Research  string `json:"research,omitempty"`
	Translate string `json:"translate,omitempty"`
	OCR       string `json:"ocr,omitempty"`
}

// Get returns the explicitly bound model ID for role, or "" when using auto-recommend.
func (b RoleModelBindings) Get(role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "default":
		return strings.TrimSpace(b.Default)
	case "fast":
		return strings.TrimSpace(b.Fast)
	case "deep":
		return strings.TrimSpace(b.Deep)
	case "research":
		return strings.TrimSpace(b.Research)
	case "translate":
		return strings.TrimSpace(b.Translate)
	case "ocr", "vision":
		return strings.TrimSpace(b.OCR)
	default:
		return ""
	}
}

// With returns a copy of b with role bound to modelID (empty string clears override).
func (b RoleModelBindings) With(role, modelID string) RoleModelBindings {
	id := strings.TrimSpace(modelID)
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "default":
		b.Default = id
	case "fast":
		b.Fast = id
	case "deep":
		b.Deep = id
	case "research":
		b.Research = id
	case "translate":
		b.Translate = id
	case "ocr", "vision":
		b.OCR = id
	}
	return b
}

// SettingsState holds persisted UI & harness configuration. Raw API keys are
// write-only: once saved they are cleared from draft inputs and never echoed.
type SettingsState struct {
	Dialect        asternous.ModelDialect
	BaseURL        string
	ModelID        string
	FailoverModel  string
	RoleModels     RoleModelBindings `json:"role_models,omitempty"`
	APIKeySet      bool
	APIKeyMasked   string
	SearchProvider string // "exa" | "duckduckgo"
	ExaKeySet      bool
	ExaKeyMasked   string
	EnablePubMed   bool
	EnableLazyMCP  bool

	Effort         agent.EffortLevel
	TranscriptMode agent.TranscriptViewMode
	CollapseTiming agent.CollapseTiming
	FoldedReplies  agent.FoldedReplies
	UsageMode      agent.PerformanceUsageMode

	CompactAfterMsgs int
	MaxToolSteps     int
	MaxSessionTokens int
	ModeLabShield    bool
	ApprovalMode     asternous.ApprovalMode
	AlwaysAskEdit    bool
	MaskSecrets      bool
}

// DefaultSettings returns safe scientific-harness defaults with
// ApprovalAutoEdit (workspace full permission inside VaultRoot).
func DefaultSettings() SettingsState {
	return SettingsState{
		Dialect:          asternous.DialectOpenAI,
		BaseURL:          "https://api.deepseek.com/v1",
		ModelID:          "deepseek-chat",
		SearchProvider:   "exa",
		EnablePubMed:     true,
		Effort:           agent.EffortMedium,
		TranscriptMode:   agent.TranscriptDetailed,
		CollapseTiming:   agent.CollapseOnCompletion,
		FoldedReplies:    agent.FoldedAll,
		UsageMode:        agent.UsageCompact,
		CompactAfterMsgs: 0,
		MaxToolSteps:     24,
		MaxSessionTokens: 0,
		ApprovalMode:     asternous.ApprovalAutoEdit,
		AlwaysAskEdit:    false,
		MaskSecrets:      true,
	}
}

// SettingsDraft holds persistent form draft signals so section navigation,
// connection tests, or mobile top-right Save never lose unsaved user edits.
type SettingsDraft struct {
	Dialect          *ui.Signal[string]
	BaseURL          *ui.Signal[string]
	ModelID          *ui.Signal[string]
	FailoverModel    *ui.Signal[string]
	APIKeySet        *ui.Signal[bool]
	APIKeyDraft      *ui.Signal[string]
	TranscriptMode   *ui.Signal[string]
	CollapseTiming   *ui.Signal[string]
	UsageMode        *ui.Signal[string]
	MaxToolSteps     *ui.Signal[float64]
	CompactAfterMsgs *ui.Signal[float64]
	SearchProvider   *ui.Signal[string]
	EnablePubMed     *ui.Signal[bool]
	EnableLazyMCP    *ui.Signal[bool]
	ExaKeySet        *ui.Signal[bool]
	ExaKeyDraft      *ui.Signal[string]
	ModeLabShield    *ui.Signal[bool]
	ApprovalMode     *ui.Signal[string]
	AlwaysAskEdit    *ui.Signal[bool]
	MaskSecrets      *ui.Signal[bool]
}

// SetAuthStore injects an encrypted auth.Store and bumps AuthVersion.
func (s *ChatStore) SetAuthStore(st *auth.Store) {
	s.mu.Lock()
	s.authStore = st
	s.mu.Unlock()
	s.BumpAuthVersion()
}

// AuthStore returns the attached auth.Store (may be nil in pure headless mocks).
func (s *ChatStore) AuthStore() *auth.Store {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.authStore
}

func tryCurrentUIContext() (ctx *ui.Context) {
	defer func() {
		if recover() != nil {
			ctx = nil
		}
	}()
	return ui.Current()
}

// BumpAuthVersion triggers reactive refresh of auth badges, model lock state, and settings count.
func (s *ChatStore) BumpAuthVersion() {
	if s.AuthVersion == nil {
		return
	}
	if s.initializing {
		s.AuthVersion = ui.NewSignal(s.AuthVersion.Peek() + 1)
		return
	}
	if c := tryCurrentUIContext(); c != nil {
		c.Post(func() {
			s.AuthVersion.Set(s.AuthVersion.Peek() + 1)
		})
		return
	}
	s.AuthVersion.Set(s.AuthVersion.Peek() + 1)
}

// SetSkillsRegistry injects the skills registry used by /skills.
func (s *ChatStore) SetSkillsRegistry(reg *asternous.SkillsRegistry) {
	s.mu.Lock()
	s.skillsReg = reg
	s.mu.Unlock()
}

// SkillsRegistry returns the attached or lazily initialized builtin skills registry.
func (s *ChatStore) SkillsRegistry() *asternous.SkillsRegistry {
	s.mu.Lock()
	reg := s.skillsReg
	s.mu.Unlock()
	if reg != nil {
		return reg
	}
	r, err := asternous.NewSkillsRegistry("")
	if err != nil {
		return nil
	}
	s.mu.Lock()
	if s.skillsReg == nil {
		s.skillsReg = r
	}
	out := s.skillsReg
	s.mu.Unlock()
	return out
}

// SetMCPRegistry injects the MCP registry used by /mcp.
func (s *ChatStore) SetMCPRegistry(reg *asternous.MCPRegistry) {
	s.mu.Lock()
	s.mcpReg = reg
	s.mu.Unlock()
}

// MCPRegistry returns the attached or lazily created MCP registry.
func (s *ChatStore) MCPRegistry() *asternous.MCPRegistry {
	s.mu.Lock()
	if s.mcpReg == nil {
		s.mcpReg = asternous.NewMCPRegistry()
	}
	out := s.mcpReg
	s.mu.Unlock()
	return out
}

// ConfiguredProviderCount returns the number of non-local authenticated providers
// (including in-memory APIKey if set).
func (s *ChatStore) ConfiguredProviderCount() int {
	as := s.AuthStore()
	count := 0
	if as != nil {
		for _, spec := range auth.Catalog() {
			if spec.AuthKind == auth.AuthLocal || spec.AuthKind == auth.AuthCustom {
				continue
			}
			if c, ok := as.Resolve(context.Background(), spec.ID); ok && c.Origin != auth.OriginNone && c.Origin != auth.OriginLocal {
				count++
			}
		}
		if c, ok := as.Resolve(context.Background(), "custom"); ok && c.BaseURL != "" {
			count++
		}
		if count > 0 {
			return count
		}
	}
	if s.APIKey() != "" || isLocalModelEndpoint(s.Settings.Peek().BaseURL) {
		return 1
	}
	return 0
}

// IsProviderAuthenticated reports whether providerID has a usable credential
// (runtime/oauth/saved key/env/local keyless).
func (s *ChatStore) IsProviderAuthenticated(providerID string) bool {
	pid := strings.ToLower(strings.TrimSpace(providerID))
	if pid == "ollama" || pid == "lmstudio" {
		return true
	}
	if as := s.AuthStore(); as != nil {
		if c, ok := as.Resolve(context.Background(), pid); ok {
			if c.Origin == auth.OriginLocal {
				return true
			}
			return c.Token() != "" || c.Kind == "custom" && c.BaseURL != ""
		}
	}
	if s.APIKey() != "" && (pid != model.OpenCodeGoProviderID || s.AuthStore() == nil) {
		st := s.Settings.Peek()
		if spec, ok := auth.LookupProvider(pid); ok {
			baseMatch := spec.DefaultBaseURL != "" && strings.EqualFold(strings.TrimRight(spec.DefaultBaseURL, "/"), strings.TrimRight(st.BaseURL, "/"))
			if baseMatch || (spec.DefaultBaseURL == "" && spec.Dialect == st.Dialect) {
				return true
			}
		}
	}
	return false
}

// ProviderOriginOf returns the auth.Origin for providerID.
func (s *ChatStore) ProviderOriginOf(providerID string) auth.Origin {
	if as := s.AuthStore(); as != nil {
		if c, ok := as.Resolve(context.Background(), providerID); ok {
			return c.Origin
		}
	}
	return auth.OriginNone
}

// HasAuthenticatedModel reports whether the currently selected model's provider
// has usable credentials (or an explicit local endpoint / in-memory API key).
func (s *ChatStore) HasAuthenticatedModel() bool {
	st := s.Settings.Peek()
	if s.APIKey() != "" || isLocalModelEndpoint(st.BaseURL) {
		return true
	}
	reg := model.NewDefaultRegistry()
	if entry, ok := reg.GetModel(st.ModelID); ok {
		if entry.IsLocal {
			return true
		}
		if s.IsProviderAuthenticated(entry.ProviderID) {
			return true
		}
	}
	if as := s.AuthStore(); as != nil {
		if _, ok := as.ResolveFirstAvailable(context.Background(), ""); ok {
			// Check whether there is a non-local provider configured.
			for _, spec := range auth.Catalog() {
				if spec.AuthKind == auth.AuthLocal {
					continue
				}
				if c, ok := as.Resolve(context.Background(), spec.ID); ok && (c.Token() != "" || (c.Kind == "custom" && c.BaseURL != "")) {
					return true
				}
			}
		}
	}
	return false
}

// AdoptProviderDefaultModel implements omp's safe post-login model adoption rule:
// when a provider logs in, adopt its default model ONLY if force is true OR no
// model is currently authenticated/active.
func (s *ChatStore) AdoptProviderDefaultModel(providerID string, force bool) string {
	spec, ok := auth.LookupProvider(providerID)
	if !ok {
		return ""
	}
	if !force && s.HasActiveAuthenticatedSelection() {
		return s.SelectedModel.Peek()
	}
	nextModel := spec.DefaultModel
	if nextModel == "" && len(spec.Models) > 0 {
		nextModel = spec.Models[0].ID
	}
	st := s.Settings.Peek()
	if spec.Dialect != "" {
		st.Dialect = spec.Dialect
	}
	if spec.DefaultBaseURL != "" {
		st.BaseURL = spec.DefaultBaseURL
	}
	if nextModel != "" {
		st.ModelID = nextModel
	}
	s.mu.Lock()
	s.activeModelProv = spec.ID
	draft := s.settingsDraft
	s.mu.Unlock()
	s.Settings.Set(st)
	if nextModel != "" {
		s.SelectModel(nextModel)
	} else if draft != nil {
		draft.Dialect.Set(string(st.Dialect))
		draft.BaseURL.Set(st.BaseURL)
	}
	return nextModel
}

// HasActiveAuthenticatedSelection returns true when the current model specifically
// has a valid credential in auth.Store (ignoring legacy fallback store.APIKey() so
// completing /login for a new provider adopts its model cleanly).
func (s *ChatStore) HasActiveAuthenticatedSelection() bool {
	curModel := strings.TrimSpace(s.SelectedModel.Peek())
	if curModel == "" {
		return false
	}
	as := s.AuthStore()
	if as == nil {
		return false
	}
	reg := model.NewDefaultRegistry()
	if entry, ok := reg.GetModel(curModel); ok {
		if entry.IsLocal {
			return false // local fallback shouldn't block adopting a newly logged-in cloud provider
		}
		if c, ok := as.Resolve(context.Background(), entry.ProviderID); ok {
			return c.Token() != "" || (c.Kind == "custom" && c.BaseURL != "")
		}
		return false
	}
	return false
}

// EnsureSettingsDraft returns the persistent draft signals for RenderSettings,
// lazily initializing them from the current committed SettingsState.
func (s *ChatStore) EnsureSettingsDraft() *SettingsDraft {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.settingsDraft != nil {
		return s.settingsDraft
	}
	st := s.Settings.Peek()
	appMode := string(st.ApprovalMode)
	if appMode == "" {
		appMode = string(asternous.ApprovalAutoEdit)
	}
	s.settingsDraft = &SettingsDraft{
		Dialect:          ui.NewSignal(string(st.Dialect)),
		BaseURL:          ui.NewSignal(st.BaseURL),
		ModelID:          ui.NewSignal(st.ModelID),
		FailoverModel:    ui.NewSignal(st.FailoverModel),
		APIKeySet:        ui.NewSignal(st.APIKeySet),
		APIKeyDraft:      ui.NewSignal(""),
		TranscriptMode:   ui.NewSignal(string(st.TranscriptMode)),
		CollapseTiming:   ui.NewSignal(string(st.CollapseTiming)),
		UsageMode:        ui.NewSignal(string(st.UsageMode)),
		MaxToolSteps:     ui.NewSignal(float64(st.MaxToolSteps)),
		CompactAfterMsgs: ui.NewSignal(float64(st.CompactAfterMsgs)),
		SearchProvider:   ui.NewSignal(st.SearchProvider),
		EnablePubMed:     ui.NewSignal(st.EnablePubMed),
		EnableLazyMCP:    ui.NewSignal(st.EnableLazyMCP),
		ExaKeySet:        ui.NewSignal(st.ExaKeySet),
		ExaKeyDraft:      ui.NewSignal(""),
		ModeLabShield:    ui.NewSignal(st.ModeLabShield),
		ApprovalMode:     ui.NewSignal(appMode),
		AlwaysAskEdit:    ui.NewSignal(st.AlwaysAskEdit),
		MaskSecrets:      ui.NewSignal(st.MaskSecrets),
	}
	return s.settingsDraft
}

// ResetSettingsDraft discards unsaved draft edits and reloads from Settings.
func (s *ChatStore) ResetSettingsDraft() {
	d := s.EnsureSettingsDraft()
	st := s.Settings.Peek()
	d.Dialect.Set(string(st.Dialect))
	d.BaseURL.Set(st.BaseURL)
	d.ModelID.Set(st.ModelID)
	d.FailoverModel.Set(st.FailoverModel)
	d.APIKeySet.Set(st.APIKeySet)
	d.APIKeyDraft.Set("")
	d.TranscriptMode.Set(string(st.TranscriptMode))
	d.CollapseTiming.Set(string(st.CollapseTiming))
	d.UsageMode.Set(string(st.UsageMode))
	d.MaxToolSteps.Set(float64(st.MaxToolSteps))
	d.CompactAfterMsgs.Set(float64(st.CompactAfterMsgs))
	d.SearchProvider.Set(st.SearchProvider)
	d.EnablePubMed.Set(st.EnablePubMed)
	d.EnableLazyMCP.Set(st.EnableLazyMCP)
	d.ExaKeySet.Set(st.ExaKeySet)
	d.ExaKeyDraft.Set("")
	d.ModeLabShield.Set(st.ModeLabShield)
	appMode := string(st.ApprovalMode)
	if appMode == "" {
		appMode = string(asternous.ApprovalAutoEdit)
	}
	d.ApprovalMode.Set(appMode)
	d.AlwaysAskEdit.Set(st.AlwaysAskEdit)
	d.MaskSecrets.Set(st.MaskSecrets)
}

// CommitSettingsDraft flushes all persistent settings draft signals into Settings
// and returns the committed SettingsState.
func (s *ChatStore) CommitSettingsDraft() SettingsState {
	d := s.EnsureSettingsDraft()
	if rawKey := strings.TrimSpace(d.APIKeyDraft.Peek()); rawKey != "" {
		s.SetAPIKey(rawKey)
		d.APIKeyDraft.Set("")
	}
	if rawExa := strings.TrimSpace(d.ExaKeyDraft.Peek()); rawExa != "" {
		s.SetExaKey(rawExa)
		d.ExaKeyDraft.Set("")
	}
	next := s.Settings.Peek()
	next.Dialect = asternous.ModelDialect(d.Dialect.Peek())
	next.BaseURL = d.BaseURL.Peek()
	next.ModelID = d.ModelID.Peek()
	next.FailoverModel = d.FailoverModel.Peek()
	next.TranscriptMode = agent.TranscriptViewMode(d.TranscriptMode.Peek())
	next.CollapseTiming = agent.CollapseTiming(d.CollapseTiming.Peek())
	next.UsageMode = agent.PerformanceUsageMode(d.UsageMode.Peek())
	next.MaxToolSteps = int(d.MaxToolSteps.Peek())
	next.CompactAfterMsgs = int(d.CompactAfterMsgs.Peek())
	next.SearchProvider = d.SearchProvider.Peek()
	next.EnablePubMed = d.EnablePubMed.Peek()
	next.EnableLazyMCP = d.EnableLazyMCP.Peek()
	next.ModeLabShield = d.ModeLabShield.Peek()
	next.ApprovalMode = asternous.ApprovalMode(d.ApprovalMode.Peek())
	if next.ApprovalMode == "" {
		next.ApprovalMode = asternous.ApprovalAutoEdit
	}
	next.AlwaysAskEdit = next.ApprovalMode == asternous.ApprovalAskEveryTime
	next.MaskSecrets = true // security invariant: always enabled
	s.Settings.Set(next)
	s.ModeLab.Set(next.ModeLabShield)
	s.SelectedModel.Set(next.ModelID)
	u := s.Usage.Peek()
	u.MaxToolSteps = next.MaxToolSteps
	s.Usage.Set(u)
	return next
}

// SetAPIKey stores the model credential write-only without echoing raw text in Settings.
func (s *ChatStore) SetAPIKey(raw string) {
	trimmed := strings.TrimSpace(raw)
	s.mu.Lock()
	s.apiKey = trimmed
	draft := s.settingsDraft
	s.mu.Unlock()
	st := s.Settings.Peek()
	st.APIKeySet = trimmed != ""
	st.APIKeyMasked = agent.MaskSecret(trimmed)
	s.Settings.Set(st)
	if draft != nil {
		draft.APIKeySet.Set(st.APIKeySet)
	}
	s.BumpAuthVersion()
}

// APIKey returns the stored model credential for in-process model wiring.
func (s *ChatStore) APIKey() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.apiKey
}

// ExaKey returns the stored Exa credential for in-process router wiring.
func (s *ChatStore) ExaKey() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exaKey
}

// ClearAPIKey removes the stored model credential.
func (s *ChatStore) ClearAPIKey() {
	s.mu.Lock()
	s.apiKey = ""
	draft := s.settingsDraft
	s.mu.Unlock()
	st := s.Settings.Peek()
	st.APIKeySet = false
	st.APIKeyMasked = ""
	s.Settings.Set(st)
	if draft != nil {
		draft.APIKeySet.Set(false)
	}
	s.BumpAuthVersion()
}

// SetExaKey stores the Exa search credential write-only.
func (s *ChatStore) SetExaKey(raw string) {
	trimmed := strings.TrimSpace(raw)
	s.mu.Lock()
	s.exaKey = trimmed
	draft := s.settingsDraft
	s.mu.Unlock()
	st := s.Settings.Peek()
	st.ExaKeySet = trimmed != ""
	st.ExaKeyMasked = agent.MaskSecret(trimmed)
	s.Settings.Set(st)
	if draft != nil {
		draft.ExaKeySet.Set(st.ExaKeySet)
	}
}

// ClearExaKey removes the stored Exa search credential.
func (s *ChatStore) ClearExaKey() {
	s.mu.Lock()
	s.exaKey = ""
	draft := s.settingsDraft
	s.mu.Unlock()
	st := s.Settings.Peek()
	st.ExaKeySet = false
	st.ExaKeyMasked = ""
	s.Settings.Set(st)
	if draft != nil {
		draft.ExaKeySet.Set(false)
	}
}

// SelectModel updates SelectedModel, pushes it into RecentModels, and aligns
// Settings.Dialect/BaseURL/ModelID using the single-source pkg/model registry.
func (s *ChatStore) SelectModel(modelID string) {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return
	}
	s.SelectedModel.Set(modelID)
	// Update recent list (MRU, cap 5).
	cur := s.RecentModels.Peek()
	nextRecent := []string{modelID}
	for _, id := range cur {
		if id != "" && id != modelID && len(nextRecent) < 5 {
			nextRecent = append(nextRecent, id)
		}
	}
	s.RecentModels.Set(nextRecent)

	st := ApplyModelPreset(s.Settings.Peek(), modelID)
	// Also apply probed local model URL if present.
	for _, pm := range s.ProbedModels.Peek() {
		if pm.ID == modelID && pm.BaseURL != "" {
			st.Dialect = pm.Dialect
			st.BaseURL = pm.BaseURL
			break
		}
	}
	s.Settings.Set(st)
	s.mu.Lock()
	draft := s.settingsDraft
	s.mu.Unlock()
	if draft != nil {
		draft.Dialect.Set(string(st.Dialect))
		draft.BaseURL.Set(st.BaseURL)
		draft.ModelID.Set(st.ModelID)
	}
}
