package ui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/geo"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/AsterNous/pkg/runtime"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

// MaxVisibleSessionTabs caps simultaneous active tabs in the Alma-style drawer strip.
const MaxVisibleSessionTabs = 5

// AttentionState represents Tern's calm 5-state per-session lifecycle indicator.
type AttentionState uint8

const (
	AttentionIdle AttentionState = iota
	AttentionWorking
	AttentionWaiting
	AttentionDone
	AttentionError
)

// LabelZH returns a pure Chinese researcher-facing accessibility label.
func (a AttentionState) LabelZH() string {
	switch a {
	case AttentionWaiting:
		return "等待确认"
	case AttentionWorking:
		return "分析中"
	case AttentionError:
		return "发生异常"
	case AttentionDone:
		return "有新回复"
	default:
		return "空闲"
	}
}

func attentionPriority(a AttentionState) int {
	switch a {
	case AttentionWaiting:
		return 5
	case AttentionWorking:
		return 4
	case AttentionError:
		return 3
	case AttentionDone:
		return 2
	default:
		return 1
	}
}

// ManagedSession holds one isolated conversation runtime (ChatStore, LiveController,
// composer draft, scroll offset, and live AttentionState) inside SessionManager.
type ManagedSession struct {
	ID           string
	Title        *ui.Signal[string]
	TitleSource  string
	DocID        string
	Store        *ChatStore
	Controller   *LiveController
	Draft        *ui.Signal[string]
	ScrollOffset *ui.Signal[float32]
	Attention    *ui.Signal[AttentionState]
	Unread       bool
	CreatedAt    time.Time
	UpdatedAt    time.Time

	wasWorking bool
}

// SessionManager coordinates multiple isolated AsterNous sessions with Alma-style
// tab strip ergonomics and non-destructive background streaming/approval lifecycle.
type SessionManager struct {
	mu      sync.Mutex
	uiCtx   atomic.Pointer[ui.Context]
	baseCfg ControllerConfig
	maxTabs     int
	nextSeq     int
	sessions    map[string]*ManagedSession
	openOrder   []string
	activeID    string
	sharedPrefs SettingsState
	hasShared   bool

	OpenTabIDs     *ui.Signal[[]string]
	ActiveID       *ui.Signal[string]
	AggregateState *ui.Signal[AttentionState]
	Version        *ui.Signal[int]
	renamingID     *ui.Signal[string]
	renameDraft    *ui.Signal[string]
}

// NewSessionManager creates a multi-session manager anchored to baseCfg.
// It initializes one default session tab immediately so ActiveStore/ActiveController
// are always non-nil.
func NewSessionManager(baseCfg ControllerConfig) *SessionManager {
	if strings.TrimSpace(baseCfg.VaultRoot) == "" {
		baseCfg.VaultRoot = "."
	}
	initialID := strings.TrimSpace(baseCfg.SessionID)
	if initialID == "" {
		initialID = "default"
	}
	m := &SessionManager{
		baseCfg:     baseCfg,
		maxTabs:     MaxVisibleSessionTabs,
		sessions:    make(map[string]*ManagedSession),
		renamingID:  ui.NewSignal(""),
		renameDraft: ui.NewSignal(""),
	}
	ms := m.createSessionLocked(initialID, "")
	m.activeID = initialID
	ms.Unread = false
	m.ensureInOpenOrderLocked(initialID)
	tabs := append([]string(nil), m.openOrder...)
	m.OpenTabIDs = ui.NewSignalFunc(tabs, nil)
	m.ActiveID = ui.NewSignal(initialID)
	m.AggregateState = ui.NewSignal(m.computeAggregateLocked())
	m.Version = ui.NewSignal(1)
	return m
}

// AttachExistingSession adopts an already-created ChatStore + LiveController
// into the SessionManager (for seamless single-to-multi-session migration).
func (m *SessionManager) AttachExistingSession(sessionID string, store *ChatStore, ctrl *LiveController) *ManagedSession {
	if m == nil || store == nil {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = strings.TrimSpace(store.ActiveSessionID.Peek())
	}
	if sid == "" {
		sid = "default"
	}
	now := time.Now()
	title := m.resolveInitialTitleLocked(sid, store)
	ms := &ManagedSession{
		ID:           sid,
		Title:        ui.NewSignal(title),
		DocID:        m.baseCfg.DocID,
		Store:        store,
		Controller:   ctrl,
		Draft:        store.Input,
		ScrollOffset: ui.NewSignal[float32](0),
		Attention:    ui.NewSignal(AttentionIdle),
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	m.wireSessionHooks(ms)

	m.mu.Lock()
	m.sessions[sid] = ms
	m.ensureInOpenOrderLocked(sid)
	m.activeID = sid
	m.sharedPrefs = store.Settings.Peek()
	m.hasShared = true
	tabs := append([]string(nil), m.openOrder...)
	m.mu.Unlock()

	m.captureUIContext()
	m.postUI(func() {
		m.OpenTabIDs.Set(tabs)
		m.ActiveID.Set(sid)
		m.RefreshAttention(sid)
		m.Version.Set(m.Version.Peek() + 1)
	})
	return ms
}

func (m *SessionManager) captureUIContext() {
	if m == nil {
		return
	}
	if c := tryCurrentUIContext(); c != nil {
		m.uiCtx.Store(c)
	}
}

func (m *SessionManager) postUI(fn func()) {
	if fn == nil {
		return
	}
	if m.baseCfg.PostFn != nil {
		m.baseCfg.PostFn(fn)
		return
	}
	if c := m.uiCtx.Load(); c != nil {
		c.Post(fn)
		return
	}
	fn()
}

func (m *SessionManager) resolveInitialTitleLocked(sid string, store *ChatStore) string {
	if store != nil && store.Sessions != nil {
		for _, sm := range store.Sessions.Peek() {
			if sm.ID == sid && strings.TrimSpace(sm.Title) != "" {
				return sm.Title
			}
		}
	}
	if sid == "default" {
		return "当前会话"
	}
	return "新对话"
}

func (m *SessionManager) wireSessionHooks(ms *ManagedSession) {
	if ms == nil || ms.Store == nil {
		return
	}
	sid := ms.ID
	ms.Store.mu.Lock()
	ms.Store.onAttentionChange = func() {
		m.RefreshAttention(sid)
	}
	ms.Store.mu.Unlock()

	if ms.Controller != nil {
		ms.Controller.mu.Lock()
		ms.Controller.onTitleChange = func(targetID, title, src string) {
			m.updateSessionTitle(targetID, title, src)
		}
		ms.Controller.mu.Unlock()
	}

	// Route session switching, creation, deletion, and renaming through SessionManager
	// so switching tabs or opening history NEVER kills in-flight background turns!
	ms.Store.Hooks.OnNewSession = func() {
		m.NewSessionTab()
	}
	ms.Store.Hooks.OnSwitchSession = func(targetID string) error {
		m.OpenOrActivateSession(targetID)
		return nil
	}
	ms.Store.Hooks.OnDeleteSession = func(targetID string) error {
		return m.DeleteSession(targetID)
	}
	ms.Store.Hooks.OnRenameSession = func(targetID, title string) error {
		return m.RenameSession(targetID, title)
	}
}

func (m *SessionManager) createSessionLocked(sid, customTitle string) *ManagedSession {
	cfg := m.baseCfg
	cfg.SessionID = sid
	if cfg.PostFn == nil {
		cfg.PostFn = m.postUI
	}

	st := NewChatStore()
	st.initializing = true
	defer func() { st.initializing = false }()
	st.VaultRoot = cfg.VaultRoot
	setStoreSignal(st, &st.ActiveSessionID, sid)
	if m.hasShared {
		setStoreSignal(st, &st.Settings, m.sharedPrefs)
		setStoreSignal(st, &st.ModeLab, m.sharedPrefs.ModeLabShield)
		setStoreSignal(st, &st.SelectedModel, m.sharedPrefs.ModelID)
		setStoreSignal(st, &st.Effort, m.sharedPrefs.Effort)
	} else if loaded, err := LoadSettingsFile(cfg.VaultRoot); err == nil {
		setStoreSignal(st, &st.Settings, loaded)
		setStoreSignal(st, &st.ModeLab, loaded.ModeLabShield)
		setStoreSignal(st, &st.SelectedModel, loaded.ModelID)
		setStoreSignal(st, &st.Effort, loaded.Effort)
	}
	// Preserve active session's shared flags (AuthStore, RootOverlayMounted, HideSessionHeader, etc.)
	prev := m.sessions[m.activeID]
	if prev == nil {
		for _, cand := range m.sessions {
			if cand != nil && cand.Store != nil {
				prev = cand
				break
			}
		}
	}
	if prev != nil && prev.Store != nil {
		st.RootOverlayMounted = prev.Store.RootOverlayMounted
		st.HideSessionHeader = prev.Store.HideSessionHeader
		st.OnRequestCloseHostSettings = prev.Store.OnRequestCloseHostSettings
		st.OnInsertAsterML = prev.Store.OnInsertAsterML
		st.OnInsertAsterMLChecked = prev.Store.OnInsertAsterMLChecked
		st.DraftStoragePath = prev.Store.DraftStoragePath
		st.OnSaveDraft = prev.Store.OnSaveDraft
		setStoreSignal(st, &st.MobilePreview, prev.Store.MobilePreview.Peek())
		setStoreSignal(st, &st.DebugMode, prev.Store.DebugMode.Peek())
		st.SetActivePageContext(prev.Store.ActivePageContext.Peek())
		if prev.Store.APIKey() != "" {
			st.SetAPIKey(prev.Store.APIKey())
		}
		if prev.Store.ExaKey() != "" {
			st.SetExaKey(prev.Store.ExaKey())
		}
		if cfg.AuthStore == nil {
			cfg.AuthStore = prev.Store.AuthStore()
		}
		if cfg.SkillsRegistry == nil {
			cfg.SkillsRegistry = prev.Store.SkillsRegistry()
		}
		if cfg.MCPRegistry == nil {
			cfg.MCPRegistry = prev.Store.MCPRegistry()
		}
	}

	ctrl := NewLiveController(st, cfg)
	// Copy host-provided optional hooks AFTER NewLiveController so they are never wiped.
	if prev != nil && prev.Store != nil {
		if prev.Store.Hooks.OnQueryReferences != nil {
			st.Hooks.OnQueryReferences = prev.Store.Hooks.OnQueryReferences
		}
		if prev.Store.Hooks.OnOpenMediaArtifact != nil {
			st.Hooks.OnOpenMediaArtifact = prev.Store.Hooks.OnOpenMediaArtifact
		}
	}
	// Restore persisted history & subagents if this session exists on disk.
	_ = st.SwitchSessionReload(cfg.VaultRoot, sid)
	// Explicitly restore saved draft since ActiveSessionID was pre-populated before SwitchSessionReload.
	st.SetComposerDraft(st.LoadSessionDraft(sid))

	title := strings.TrimSpace(customTitle)
	titleSrc := ""
	if title == "" {
		if t, src, _, err := tx.ReadSessionMeta(cfg.VaultRoot, sid); err == nil && strings.TrimSpace(t) != "" {
			title = strings.TrimSpace(t)
			titleSrc = src
		}
	}
	if title == "" {
		title = m.resolveInitialTitleLocked(sid, st)
	}
	if st.ActiveSessionTitle != nil && title != "" {
		setStoreSignal(st, &st.ActiveSessionTitle, title)
	}

	// Finalize initial signal instances before exposing st/ms to callers and reactive views.
	st.initializing = false

	now := time.Now()
	ms := &ManagedSession{
		ID:           sid,
		Title:        ui.NewSignal(title),
		TitleSource:  titleSrc,
		DocID:        cfg.DocID,
		Store:        st,
		Controller:   ctrl,
		Draft:        st.Input,
		ScrollOffset: ui.NewSignal[float32](0),
		Attention:    ui.NewSignal(AttentionIdle),
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	m.wireSessionHooks(ms)
	m.sessions[sid] = ms
	return ms
}

func (m *SessionManager) ensureInOpenOrderLocked(sid string) {
	for _, id := range m.openOrder {
		if id == sid {
			return
		}
	}
	m.openOrder = append(m.openOrder, sid)
	limit := m.maxTabs
	if limit <= 0 {
		limit = MaxVisibleSessionTabs
	}
	for len(m.openOrder) > limit {
		// Evict the oldest non-active, idle tab from the visible tab bar only.
		// NEVER close or cancel the underlying ManagedSession!
		evictIdx := -1
		for i, id := range m.openOrder {
			if id == sid || id == m.activeID {
				continue
			}
			ms := m.sessions[id]
			if ms == nil || (ms.Attention.Peek() != AttentionWorking && ms.Attention.Peek() != AttentionWaiting) {
				evictIdx = i
				break
			}
		}
		if evictIdx < 0 {
			// All other tabs are active; fold oldest non-active tab into History (still running!).
			for i, id := range m.openOrder {
				if id != sid {
					evictIdx = i
					break
				}
			}
		}
		if evictIdx < 0 {
			break
		}
		m.openOrder = append(m.openOrder[:evictIdx], m.openOrder[evictIdx+1:]...)
	}
}

// OpenOrActivateSession switches to sessionID (reopening from disk if needed)
// without cancelling or interrupting any other session's stream or approval.
func (m *SessionManager) OpenOrActivateSession(sessionID string) *ManagedSession {
	if m == nil {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return m.ActiveSession()
	}

	m.mu.Lock()
	ms, exists := m.sessions[sid]
	if !exists {
		ms = m.createSessionLocked(sid, "")
	}
	m.activeID = sid
	ms.Unread = false
	m.ensureInOpenOrderLocked(sid)
	tabs := append([]string(nil), m.openOrder...)
	m.mu.Unlock()

	m.postUI(func() {
		m.OpenTabIDs.Set(tabs)
		m.ActiveID.Set(sid)
		m.MarkSessionRead(sid)
		if ms != nil && ms.Store != nil {
			ss := ms.Store.ChatScrollState()
			curY := ui.Untrack(ss.Y)
			maxY := ui.Untrack(ss.MaxY)
			if curY <= 0 || (maxY > 0 && curY >= maxY-32) {
				ms.Store.RequestScrollToBottom()
			}
		}
		m.Version.Set(m.Version.Peek() + 1)
	})
	return ms
}

// NewSessionTab creates a fresh isolated session tab and activates it without
// cancelling or tearing down any in-flight stream or pending approval in other tabs.
func (m *SessionManager) NewSessionTab(title ...string) *ManagedSession {
	if m == nil {
		return nil
	}
	customTitle := ""
	if len(title) > 0 {
		customTitle = strings.TrimSpace(title[0])
	}

	m.mu.Lock()
	m.nextSeq++
	sid := fmt.Sprintf("sess-%d-%d", time.Now().Unix(), m.nextSeq)
	for {
		if _, dup := m.sessions[sid]; !dup {
			break
		}
		m.nextSeq++
		sid = fmt.Sprintf("sess-%d-%d", time.Now().Unix(), m.nextSeq)
	}
	if customTitle == "" {
		customTitle = fmt.Sprintf("新对话 %d", m.nextSeq)
	}
	ms := m.createSessionLocked(sid, customTitle)
	m.activeID = sid
	m.ensureInOpenOrderLocked(sid)
	tabs := append([]string(nil), m.openOrder...)
	m.mu.Unlock()

	m.captureUIContext()
	m.postUI(func() {
		m.OpenTabIDs.Set(tabs)
		m.ActiveID.Set(sid)
		m.RefreshAttention(sid)
		m.Version.Set(m.Version.Peek() + 1)
	})
	return ms
}

// CloseTab hides sessionID from the active tab strip. It NEVER cancels an
// in-flight stream or pending ask_user / approval — the session keeps running
// cleanly in the background and remains accessible via History / OpenOrActivateSession.
func (m *SessionManager) CloseTab(sessionID string) {
	if m == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}

	m.mu.Lock()
	idx := -1
	for i, id := range m.openOrder {
		if id == sid {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return
	}
	m.openOrder = append(m.openOrder[:idx], m.openOrder[idx+1:]...)
	nextActive := m.activeID
	if m.activeID == sid {
		if len(m.openOrder) > 0 {
			pick := idx - 1
			if pick < 0 {
				pick = 0
			}
			nextActive = m.openOrder[pick]
			m.activeID = nextActive
		} else {
			// Always keep at least one fresh tab ready for input.
			m.nextSeq++
			freshID := fmt.Sprintf("sess-%d-%d", time.Now().Unix(), m.nextSeq)
			m.createSessionLocked(freshID, fmt.Sprintf("新对话 %d", m.nextSeq))
			m.openOrder = []string{freshID}
			nextActive = freshID
			m.activeID = freshID
		}
	}
	tabs := append([]string(nil), m.openOrder...)
	m.mu.Unlock()

	m.postUI(func() {
		m.OpenTabIDs.Set(tabs)
		m.ActiveID.Set(nextActive)
		m.MarkSessionRead(nextActive)
		m.RefreshAttention(sid)
		m.Version.Set(m.Version.Peek() + 1)
	})
}

// ActiveSession returns the currently active ManagedSession.
func (m *SessionManager) ActiveSession() *ManagedSession {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[m.activeID]
}

// ActiveStore returns the active session's ChatStore.
func (m *SessionManager) ActiveStore() *ChatStore {
	if ms := m.ActiveSession(); ms != nil {
		return ms.Store
	}
	return nil
}

// ActiveController returns the active session's LiveController.
func (m *SessionManager) ActiveController() *LiveController {
	if ms := m.ActiveSession(); ms != nil {
		return ms.Controller
	}
	return nil
}

// GetSession returns the ManagedSession for sessionID (including background tabs).
func (m *SessionManager) GetSession(sessionID string) *ManagedSession {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[strings.TrimSpace(sessionID)]
}

// OpenSessions returns all sessions currently displayed in the tab strip in order.
func (m *SessionManager) OpenSessions() []*ManagedSession {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*ManagedSession, 0, len(m.openOrder))
	for _, id := range m.openOrder {
		if ms := m.sessions[id]; ms != nil {
			out = append(out, ms)
		}
	}
	return out
}

// AllSessions returns every live ManagedSession (visible tabs + background runs).
func (m *SessionManager) AllSessions() []*ManagedSession {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*ManagedSession, 0, len(m.sessions))
	for _, ms := range m.sessions {
		if ms != nil {
			out = append(out, ms)
		}
	}
	return out
}

// computeSessionAttention derives the current AttentionState for ms.
func computeSessionAttention(ms *ManagedSession, isActive bool) AttentionState {
	if ms == nil || ms.Store == nil {
		return AttentionIdle
	}
	st := ms.Store
	if st.HasPendingApproval() {
		ms.wasWorking = false
		return AttentionWaiting
	}
	if st.Streaming.Peek() || st.HasActiveSubagents() {
		ms.wasWorking = true
		return AttentionWorking
	}
	if st.LastError.Peek() != nil {
		ms.wasWorking = false
		return AttentionError
	}
	if ms.wasWorking {
		ms.wasWorking = false
		if !isActive {
			ms.Unread = true
		}
	}
	if ms.Unread {
		return AttentionDone
	}
	return AttentionIdle
}

// RefreshAttention recalculates sessionID's AttentionState and the aggregate state.
func (m *SessionManager) RefreshAttention(sessionID string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	ms := m.sessions[sessionID]
	isActive := m.activeID == sessionID
	var next AttentionState
	if ms != nil {
		next = computeSessionAttention(ms, isActive)
		ms.UpdatedAt = time.Now()
	}
	agg := m.computeAggregateLocked()
	m.mu.Unlock()

	m.postUI(func() {
		if ms != nil && ms.Attention != nil {
			ms.Attention.Set(next)
		}
		if m.AggregateState != nil {
			m.AggregateState.Set(agg)
		}
	})
}

func (m *SessionManager) computeAggregateLocked() AttentionState {
	best := AttentionIdle
	bestPrio := attentionPriority(best)
	for id, ms := range m.sessions {
		if ms == nil {
			continue
		}
		st := computeSessionAttention(ms, id == m.activeID)
		if p := attentionPriority(st); p > bestPrio {
			best = st
			bestPrio = p
		}
	}
	return best
}

// AggregateAttention returns the highest-priority AttentionState across ALL
// managed sessions (including background tabs):
// AttentionWaiting > AttentionWorking > AttentionError > AttentionDone > AttentionIdle.
func (m *SessionManager) AggregateAttention() AttentionState {
	if m == nil {
		return AttentionIdle
	}
	m.mu.Lock()
	agg := m.computeAggregateLocked()
	m.mu.Unlock()
	return agg
}

// OrbState maps AggregateAttention() directly onto AsterUI's 5-state AsterOrb.
func (m *SessionManager) OrbState(drawerOpen bool) agent.OrbState {
	switch m.AggregateAttention() {
	case AttentionWaiting:
		return agent.OrbApproval
	case AttentionWorking:
		return agent.OrbThinking
	case AttentionError, AttentionDone:
		return agent.OrbUnread
	default:
		if drawerOpen {
			return agent.OrbOpen
		}
		return agent.OrbIdle
	}
}

// MarkSessionRead clears unread AttentionDone on sessionID and refreshes AggregateState.
func (m *SessionManager) MarkSessionRead(sessionID string) {
	if m == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	m.mu.Lock()
	ms := m.sessions[sid]
	var next AttentionState
	if ms != nil {
		ms.Unread = false
		next = computeSessionAttention(ms, m.activeID == sid)
	}
	agg := m.computeAggregateLocked()
	m.mu.Unlock()

	m.postUI(func() {
		if ms != nil && ms.Attention != nil {
			ms.Attention.Set(next)
		}
		if m.AggregateState != nil {
			m.AggregateState.Set(agg)
		}
	})
}

func (m *SessionManager) updateSessionTitle(sessionID, title, src string) {
	clean := strings.TrimSpace(title)
	if clean == "" {
		return
	}
	m.mu.Lock()
	ms := m.sessions[sessionID]
	if ms != nil {
		if strings.EqualFold(ms.TitleSource, "user") && !strings.EqualFold(src, "user") {
			m.mu.Unlock()
			return
		}
		ms.TitleSource = src
	}
	m.mu.Unlock()
	if ms != nil {
		m.postUI(func() {
			if ms.Title != nil {
				ms.Title.Set(clean)
			}
			if ms.Store != nil && ms.Store.ActiveSessionTitle != nil {
				ms.Store.ActiveSessionTitle.Set(clean)
			}
			m.Version.Set(m.Version.Peek() + 1)
		})
	}
}

// RenameSession sets a user-locked title on sessionID across disk and live tabs.
func (m *SessionManager) RenameSession(sessionID, title string) error {
	if m == nil {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	clean := strings.TrimSpace(title)
	if sid == "" || clean == "" {
		return fmt.Errorf("会话名称不能为空")
	}
	m.mu.Lock()
	vaultRoot := m.baseCfg.VaultRoot
	ms := m.sessions[sid]
	m.mu.Unlock()
	if err := runtime.RenameSession(vaultRoot, sid, clean, "user"); err != nil {
		return err
	}
	m.updateSessionTitle(sid, clean, "user")
	if ms != nil && ms.Controller != nil {
		_, _ = ms.Controller.RefreshSessions()
	} else if act := m.ActiveController(); act != nil {
		_, _ = act.RefreshSessions()
	}
	return nil
}

// DeleteSession permanently deletes sessionID (cancelling/closing it if live)
// and removes it from both the tab strip and disk.
func (m *SessionManager) DeleteSession(sessionID string) error {
	if m == nil {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return fmt.Errorf("session id is required")
	}
	m.mu.Lock()
	vaultRoot := m.baseCfg.VaultRoot
	ms := m.sessions[sid]
	delete(m.sessions, sid)
	for i, id := range m.openOrder {
		if id == sid {
			m.openOrder = append(m.openOrder[:i], m.openOrder[i+1:]...)
			break
		}
	}
	nextActive := m.activeID
	if m.activeID == sid {
		if len(m.openOrder) > 0 {
			nextActive = m.openOrder[0]
			m.activeID = nextActive
		} else {
			m.nextSeq++
			freshID := fmt.Sprintf("sess-%d-%d", time.Now().Unix(), m.nextSeq)
			m.createSessionLocked(freshID, fmt.Sprintf("新对话 %d", m.nextSeq))
			m.openOrder = []string{freshID}
			nextActive = freshID
			m.activeID = freshID
		}
	}
	tabs := append([]string(nil), m.openOrder...)
	agg := m.computeAggregateLocked()
	m.mu.Unlock()

	if ms != nil && ms.Controller != nil {
		_ = ms.Controller.Close()
	}
	err := runtime.DeleteSession(vaultRoot, sid)

	m.postUI(func() {
		m.OpenTabIDs.Set(tabs)
		m.ActiveID.Set(nextActive)
		m.AggregateState.Set(agg)
		m.Version.Set(m.Version.Peek() + 1)
	})
	if act := m.ActiveController(); act != nil {
		_, _ = act.RefreshSessions()
	}
	return err
}

// SetActivePageContext propagates the current AsterLab page context to all
// managed sessions (KV-cache-safe append-only <system-reminder>).
func (m *SessionManager) SetActivePageContext(page runtime.ActivePageContext) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.baseCfg.ActivePageContext = page
	list := make([]*ManagedSession, 0, len(m.sessions))
	for _, ms := range m.sessions {
		list = append(list, ms)
	}
	m.mu.Unlock()
	for _, ms := range list {
		if ms.Controller != nil {
			ms.Controller.SetActivePageContext(page)
		} else if ms.Store != nil {
			st := ms.Store
			p := page
			m.postUI(func() {
				st.SetActivePageContext(p)
			})
		}
	}
}

// UpdateContext updates base Vault/Doc context across managed sessions safely.
func (m *SessionManager) UpdateContext(ctx LiveContext) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if strings.TrimSpace(ctx.VaultRoot) != "" {
		m.baseCfg.VaultRoot = strings.TrimSpace(ctx.VaultRoot)
	}
	m.baseCfg.DocID = strings.TrimSpace(ctx.DocID)
	m.baseCfg.DocPath = strings.TrimSpace(ctx.DocPath)
	m.baseCfg.ActiveSelection = strings.TrimSpace(ctx.ActiveSelection)
	list := make([]*ManagedSession, 0, len(m.sessions))
	for _, ms := range m.sessions {
		list = append(list, ms)
	}
	m.mu.Unlock()
	for _, ms := range list {
		if ms.Controller != nil {
			ms.Controller.UpdateContext(ctx)
		}
	}
}

// ApplySettingsAll updates settings across all idle managed sessions and stores
// without aborting in-flight background streams.
func (m *SessionManager) ApplySettingsAll(ctx context.Context, st SettingsState) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.sharedPrefs = st
	m.hasShared = true
	list := make([]*ManagedSession, 0, len(m.sessions))
	for _, ms := range m.sessions {
		list = append(list, ms)
	}
	m.mu.Unlock()
	for _, ms := range list {
		if ms.Store != nil && ms.Store.Streaming.Peek() {
			// Avoid disrupting active streaming turn; update UI metadata only.
			sCopy := st
			m.postUI(func() {
				ms.Store.Settings.Set(sCopy)
				ms.Store.SelectedModel.Set(sCopy.ModelID)
				ms.Store.ModeLab.Set(sCopy.ModeLabShield)
			})
			continue
		}
		if ms.Controller != nil {
			_ = ms.Controller.ApplySettings(ctx, st)
		}
	}
}

// CloseAll shuts down all live managed session controllers cleanly.
func (m *SessionManager) CloseAll() error {
	if m == nil {
		return nil
	}
	m.uiCtx.Store(nil)
	m.mu.Lock()
	list := make([]*ManagedSession, 0, len(m.sessions))
	for _, ms := range m.sessions {
		list = append(list, ms)
	}
	m.sessions = make(map[string]*ManagedSession)
	m.openOrder = nil
	m.mu.Unlock()
	for _, ms := range list {
		if ms.Controller != nil {
			_ = ms.Controller.Close()
		}
	}
	return nil
}

// RenderSessionTabBar renders Alma's calm multi-session tab strip for AsterLab's
// drawer header: up to 5 active tabs with Tern's 5-state attention indicator +
// `+` new tab button + History clock button + optional `"展开标签页"` button.
func RenderSessionTabBar(tok tokens.Tokens, mgr *SessionManager, cb ChatCallbacks) ui.Element {
	if mgr == nil {
		return ui.Box()
	}
	mgr.captureUIContext()
	return ui.Column().Style(
		s.Width(s.Fill),
		s.NoShrink(true),
		s.Background(tok.Surface),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.MinHeight(float32(tok.Spacing32+tok.Spacing4)),
			s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing4)),
		).Children(func() {
			// Active tabs strip (max 5 visible tabs, scrollable fallback on narrow width).
			ui.Row().Style(
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing4)),
				s.Grow(1),
				s.MinWidth(0),
				s.Overflow(s.Clip),
			).Children(func() {
				ui.Dynamic(func() {
					_ = mgr.Version.Get()
					ids := mgr.OpenTabIDs.Get()
					activeID := mgr.ActiveID.Get()
					if len(ids) > MaxVisibleSessionTabs {
						ids = ids[:MaxVisibleSessionTabs]
					}
					for _, rawID := range ids {
						sid := rawID
						ms := mgr.GetSession(sid)
						if ms == nil {
							continue
						}
						isActive := sid == activeID
						renderSessionTabItem(tok, mgr, ms, isActive, len(ids) > 1, cb)
					}
				})
			})

			// Right controls: + new tab, History clock, optional "展开标签页".
			ui.Row().Style(
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing4)),
				s.NoShrink(true),
			).Children(func() {
				components.IconButton(lucide.Plus(), "新建会话标签", components.ButtonGhost).
					OnClick(func() {
						mgr.NewSessionTab()
					})

				components.IconButton(lucide.Clock(), "历史会话", components.ButtonGhost).
					OnClick(func() {
						store := mgr.ActiveStore()
						if store == nil {
							return
						}
						if store.Hooks.OnRefreshList != nil {
							go func() {
								_, _ = store.Hooks.OnRefreshList()
							}()
						}
						store.OpenOverlay(OverlaySessions)
					})

				if cb.OnExpandSessionTab != nil {
					components.IconButton(lucide.Maximize2(), "展开标签页", components.ButtonGhost).
						OnClick(func() {
							cb.OnExpandSessionTab(mgr.ActiveID.Peek())
						})
				}
			})
		})
		ui.Show(func() bool { return mgr.renamingID != nil && mgr.renamingID.Get() != "" }, func() {
			renderSessionTabInlineRename(tok, mgr)
		})
		components.HairlineDivider()
	})
}

func renderSessionTabInlineRename(tok tokens.Tokens, mgr *SessionManager) {
	if mgr == nil || mgr.renamingID == nil || mgr.renameDraft == nil {
		return
	}
	commit := func() {
		sid := strings.TrimSpace(mgr.renamingID.Peek())
		next := strings.TrimSpace(mgr.renameDraft.Peek())
		mgr.renamingID.Set("")
		if sid == "" || next == "" {
			return
		}
		if err := mgr.RenameSession(sid, next); err != nil {
			mgr.updateSessionTitle(sid, next, "user")
		}
	}
	cancel := func() {
		mgr.renamingID.Set("")
	}
	ui.Row().Style(
		s.Width(s.Fill),
		s.Align(s.Center),
		s.Gap(float32(tok.Spacing4)),
		s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
		s.Background(tok.Fill1),
	).Children(func() {
		tb := components.TextBox(mgr.renameDraft, components.TextBoxOptions{
			Placeholder: "输入会话名称…",
		}).Style(s.Grow(1), s.MinWidth(0))
		tb.OnShortcut(0, ui.KeyEnter, commit)
		tb.OnShortcut(0, ui.KeyEscape, cancel)

		components.ButtonWith("保存", components.ButtonOptions{
			Variant: components.ButtonPrimary,
		}).Style(s.Radius(float32(tok.ControlRadius))).OnClick(commit)
		components.ButtonWith("取消", components.ButtonOptions{
			Variant: components.ButtonGhost,
		}).Style(s.Radius(float32(tok.ControlRadius))).OnClick(cancel)
	})
}

func clearManagedSession(mgr *SessionManager, ms *ManagedSession) {
	if ms == nil || ms.Store == nil {
		return
	}
	store := ms.Store
	sid := ms.ID
	if mgr != nil {
		mgr.captureUIContext()
	}
	var uiCtx *ui.Context
	if mgr == nil {
		uiCtx = tryCurrentUIContext()
	}
	post := func(fn func()) {
		if fn == nil {
			return
		}
		if mgr != nil {
			mgr.postUI(fn)
			return
		}
		if store.PostFn != nil {
			store.PostFn(fn)
			return
		}
		if uiCtx != nil {
			uiCtx.Post(fn)
			return
		}
		fn()
	}
	if store.Hooks.OnClearHistory != nil {
		go func() {
			err := store.Hooks.OnClearHistory()
			post(func() {
				if err != nil {
					store.SetLastError("CLEAR", err.Error())
					return
				}
				if store.GlobalStatus != nil {
					store.GlobalStatus.Set("已清空当前会话及上下文历史")
				}
				if mgr != nil {
					mgr.RefreshAttention(sid)
				}
			})
		}()
		return
	}
	if ms.Controller != nil {
		ctrl := ms.Controller
		go func() {
			err := ctrl.ClearHistory(context.Background())
			post(func() {
				if err != nil {
					store.SetLastError("CLEAR", err.Error())
					return
				}
				if store.GlobalStatus != nil {
					store.GlobalStatus.Set("已清空当前会话及上下文历史")
				}
				if mgr != nil {
					mgr.RefreshAttention(sid)
				}
			})
		}()
		return
	}
	store.ClearTurns()
	if store.GlobalStatus != nil {
		store.GlobalStatus.Set("已清空当前会话显示")
	}
	if mgr != nil {
		mgr.RefreshAttention(sid)
	}
}

func renderSessionTabItem(tok tokens.Tokens, mgr *SessionManager, ms *ManagedSession, isActive, showClose bool, cb ChatCallbacks) {
	bg := s.Transparent
	fg := tok.TextMuted
	weight := s.Medium
	if isActive {
		bg = tok.ElementSelected
		fg = tok.Text
		weight = s.Semibold
	}
	tabEl := ui.Row().Key("sess-tab:" + ms.ID).Style(
		motion.TactilePress(),
		ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
		s.Align(s.Center),
		s.MinHeight(float32(tok.Spacing24+tok.Spacing4)),
		s.MaxWidth(float32(tok.Spacing48*3)),
		s.Padding(0, float32(tok.Spacing4), 0, float32(tok.Spacing8)),
		s.Gap(float32(tok.Spacing4)),
		s.Radius(float32(tok.ControlRadius)),
		s.Background(bg),
		s.Hover(s.Background(tok.ElementHover)),
		s.Shrink(1),
		s.MinWidth(0),
	)
	craft.ContextMenu(tok, tabEl, func(m *craft.Menu) {
		m.Item("新建会话").OnClick(func() {
			mgr.NewSessionTab()
		})
		m.Item("重命名会话").OnClick(func() {
			if mgr.renameDraft == nil {
				mgr.renameDraft = ui.NewSignal("")
			}
			if mgr.renamingID == nil {
				mgr.renamingID = ui.NewSignal("")
			}
			mgr.renameDraft.Set(ms.Title.Peek())
			mgr.renamingID.Set(ms.ID)
		})
		if cb.OnExpandSessionTab != nil {
			m.Item("在新标签页展开").OnClick(func() {
				cb.OnExpandSessionTab(ms.ID)
			})
		}
		if ms.Store != nil {
			m.Item("清空当前会话").OnClick(func() {
				clearManagedSession(mgr, ms)
			})
		}
		if showClose {
			m.Separator()
			m.Item("关闭会话").OnClick(func() {
				mgr.CloseTab(ms.ID)
			})
		}
	})
	tabEl.Children(func() {
		ui.ButtonBase().
			Label("切换到会话 " + ms.Title.Peek()).
			Style(
				s.Direction(s.Horizontal),
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing4)),
				s.Background(s.Transparent),
				s.BorderWidth(0),
				s.Padding(0),
				s.Cursor(s.CursorPointer),
				s.Shrink(1),
				s.MinWidth(0),
			).
			Children(func() {
				renderAttentionDot(tok, ms.Attention)
				ui.Text(ms.Title).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontWeight(weight),
					s.TextColor(fg),
					s.SingleLine(true),
					s.Ellipsis("…"),
					s.MinWidth(0),
				)
			}).
			OnClick(func() {
				mgr.OpenOrActivateSession(ms.ID)
			})

		if showClose {
			ui.ButtonBase().
				Label("关闭标签页").
				Style(
					s.Padding(float32(tok.Spacing4)*0.5),
					s.Radius(float32(tok.ControlRadius)),
					s.Background(s.Transparent),
					s.BorderWidth(0),
					s.Hover(s.Background(tok.GhostHover)),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
				).
				Children(func() {
					components.IconBoxSized(lucide.X(), tok.IconSm, tok.TextPlaceholder)
				}).
				OnClick(func() {
					mgr.CloseTab(ms.ID)
				})
		}
	})
}

func renderAttentionDot(tok tokens.Tokens, stateSig *ui.Signal[AttentionState]) {
	if stateSig == nil {
		return
	}
	ui.Dynamic(func() {
		st := stateSig.Get()
		switch st {
		case AttentionWorking:
			geo.ProgressRing(
				tok,
				0.65,
				geo.WithProgressStyle(geo.StyleRing),
				geo.WithProgressSize(float32(tok.Spacing12)),
				geo.WithProgressColor(tok.TextMuted),
				geo.WithProgressLabel(st.LabelZH()),
			)
		case AttentionWaiting:
			ui.Box().Style(
				s.Width(float32(tok.Spacing8)),
				s.Height(float32(tok.Spacing8)),
				s.Radius(float32(tok.PillRadius)),
				s.Background(tok.Warning),
				s.NoShrink(true),
			)
		case AttentionError:
			ui.Box().Style(
				s.Width(float32(tok.Spacing8)),
				s.Height(float32(tok.Spacing8)),
				s.Radius(float32(tok.PillRadius)),
				s.Background(tok.Danger),
				s.NoShrink(true),
			)
		case AttentionDone:
			ui.Box().Style(
				s.Width(float32(tok.Spacing8)),
				s.Height(float32(tok.Spacing8)),
				s.Radius(float32(tok.PillRadius)),
				s.Background(tok.Success),
				s.NoShrink(true),
			)
		default:
			// Calm idle state: quiet neutral micro-dot.
			ui.Box().Style(
				s.Width(float32(tok.Spacing4)),
				s.Height(float32(tok.Spacing4)),
				s.Radius(float32(tok.PillRadius)),
				s.Background(tok.Line3),
				s.NoShrink(true),
			)
		}
	})
}
