package runtime

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino/schema"

	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type InfoStateKind string

const (
	StateConfirmedFact     InfoStateKind = "ConfirmedFact"
	StateUserConstraint    InfoStateKind = "UserConstraint"
	StateCandidateOption   InfoStateKind = "CandidateOption"
	StateEvidenceRef       InfoStateKind = "EvidenceRef"
	StateAISuggestion      InfoStateKind = "AISuggestion"
	StateConfirmedDecision InfoStateKind = "ConfirmedDecision"
	StateOpenQuestion      InfoStateKind = "OpenQuestion"
	StateRejectedOption    InfoStateKind = "RejectedOption"
)

type WorkspaceEntry struct {
	ID            string        `json:"id"`
	Kind          InfoStateKind `json:"kind"`
	Summary       string        `json:"summary"`
	SourceURI     string        `json:"source_uri,omitempty"`
	LinkedBlockID string        `json:"linked_block_id,omitempty"`
	Resolved      bool          `json:"resolved,omitempty"`
	UpdatedAt     string        `json:"updated_at"`
}

// WorkspaceLedger persists the 8 scientific design states per document under
// .asterlab/workspaces/<doc_id>.json without polluting the formal .md note.
type WorkspaceLedger struct {
	DocID   string           `json:"doc_id"`
	Goal    string           `json:"goal"`
	Entries []WorkspaceEntry `json:"entries"`
	path    string
}

func OpenWorkspaceLedger(vaultRoot, docID, goal string) (*WorkspaceLedger, error) {
	path := filepath.Join(vaultRoot, ".asterlab", "workspaces", docID+".json")
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return &WorkspaceLedger{DocID: docID, Goal: goal, path: path}, nil
	}
	if err != nil {
		return nil, err
	}
	var wl WorkspaceLedger
	if err := json.Unmarshal(b, &wl); err != nil {
		return nil, err
	}
	wl.path = path
	if goal != "" && wl.Goal == "" {
		wl.Goal = goal
	}
	return &wl, nil
}

func (wl *WorkspaceLedger) Upsert(entry WorkspaceEntry) error {
	if wl == nil {
		return fmt.Errorf("workspace ledger is nil")
	}
	entry.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	replaced := false
	for i := range wl.Entries {
		if wl.Entries[i].ID == entry.ID {
			wl.Entries[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		wl.Entries = append(wl.Entries, entry)
	}
	return wl.save()
}

func (wl *WorkspaceLedger) Remove(id string) error {
	if wl == nil {
		return fmt.Errorf("workspace ledger is nil")
	}
	if id == "" {
		return fmt.Errorf("entry id is required")
	}
	next := make([]WorkspaceEntry, 0, len(wl.Entries))
	removed := false
	for _, e := range wl.Entries {
		if e.ID == id {
			removed = true
			continue
		}
		next = append(next, e)
	}
	if !removed {
		return nil
	}
	wl.Entries = next
	return wl.save()
}

func (wl *WorkspaceLedger) Filter(kind InfoStateKind) []WorkspaceEntry {
	if wl == nil {
		return nil
	}
	var out []WorkspaceEntry
	for _, e := range wl.Entries {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func (wl *WorkspaceLedger) SnapshotJSON() ([]byte, error) {
	if wl == nil {
		return []byte("{}"), nil
	}
	return json.MarshalIndent(wl, "", "  ")
}

func (wl *WorkspaceLedger) save() error {
	if wl.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(wl.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(wl, "", "  ")
	if err != nil {
		return err
	}
	tmp := wl.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, wl.path)
}

// MaxVaultInstructionsBytes caps <VaultRoot>/.asterlab/instructions.md loaded
// into the frozen L0 static prefix so KV-cache prefixes remain lean and bounded.
const MaxVaultInstructionsBytes = 8 * 1024

// ActivePageContext captures the user's currently active AsterLab page/view
// state. It is injected strictly via append-only <system-reminder> when its
// SHA-256 fingerprint changes — never mutating the L0 cold prefix.
type ActivePageContext struct {
	PageKind        string   `json:"page_kind,omitempty"`
	PageTitle       string   `json:"page_title,omitempty"`
	DocPath         string   `json:"doc_path,omitempty"`
	ModeLab         bool     `json:"mode_lab,omitempty"`
	SelectedURIs    []string `json:"selected_uris,omitempty"`
	SelectedSummary string   `json:"selected_summary,omitempty"`
	FocusStep       string   `json:"focus_step,omitempty"`
}

func (c ActivePageContext) IsZero() bool {
	return strings.TrimSpace(c.PageKind) == "" &&
		strings.TrimSpace(c.PageTitle) == "" &&
		strings.TrimSpace(c.DocPath) == "" &&
		!c.ModeLab &&
		len(c.SelectedURIs) == 0 &&
		strings.TrimSpace(c.SelectedSummary) == "" &&
		strings.TrimSpace(c.FocusStep) == ""
}

func (c ActivePageContext) clone() ActivePageContext {
	cp := c
	if len(c.SelectedURIs) > 0 {
		cp.SelectedURIs = append([]string(nil), c.SelectedURIs...)
	}
	return cp
}

// LoadVaultInstructions loads optional <vaultRoot>/.asterlab/instructions.md
// capped safely at MaxVaultInstructionsBytes (8 KB) on a valid UTF-8 boundary.
func LoadVaultInstructions(vaultRoot string) string {
	if strings.TrimSpace(vaultRoot) == "" {
		return ""
	}
	p := filepath.Join(vaultRoot, ".asterlab", "instructions.md")
	data, err := os.ReadFile(p)
	if err != nil || len(data) == 0 {
		return ""
	}
	txt := strings.TrimSpace(string(data))
	if txt == "" {
		return ""
	}
	if len(txt) > MaxVaultInstructionsBytes {
		cut := MaxVaultInstructionsBytes
		for cut > 0 && (txt[cut]&0xC0) == 0x80 {
			cut--
		}
		txt = strings.TrimRight(txt[:cut], " \t\r\n") + "\n... [instructions.md truncated at 8 KB]"
	}
	return txt
}

// BuildStaticPrefix constructs the byte-immutable cold system prefix for
// KV-cache stability. Unified 5-primitive guidance is now the sole prefix path.
func BuildStaticPrefix(skillIndex string) string {
	return BuildStaticPrefixWithACI(skillIndex)
}

// BuildStaticPrefixWithInstructions constructs the byte-immutable cold L0
// prefix with optional vault-scoped .asterlab/instructions.md appended.
func BuildStaticPrefixWithInstructions(skillIndex, vaultInstructions string) string {
	base := BuildStaticPrefixWithACI(skillIndex)
	vi := strings.TrimSpace(vaultInstructions)
	if vi == "" {
		return base
	}
	var b strings.Builder
	b.WriteString(base)
	if !strings.HasSuffix(base, "\n") {
		b.WriteByte('\n')
	}
	b.WriteString("\n## L0 · Vault Instructions (.asterlab/instructions.md)\n")
	b.WriteString(vi)
	b.WriteByte('\n')
	return b.String()
}

// BuildStaticPrefixWithACI constructs the byte-immutable cold prefix for the
// converged 6 minimal scientific primitives (Read / Edit / Act / Eval /
// Delegate / AskUser) so KV-cache stability and tool descriptions stay lean.
func BuildStaticPrefixWithACI(skillIndex string) string {
	var b strings.Builder
	b.WriteString("## L0 · AsterNous Scientific Harness\n")
	b.WriteString("Primitives: read(uri), edit(uri,...), act(action,target,params), eval(code,runtime), delegate(task), ask_user(question,options).\n")
	b.WriteString("Notebooks (.md): #/##/### are outline only (no heading-kb); executable steps use <step day=\"0\" at=\"09:00\" duration=\"30m\" mode=\"hands_on|wait\">...</step> (attrs optional; inherit day); frontmatter date/start_time/duration (e.g. 14d). calendar.create_event+experiment_ref appends <step> in-place (0 stray files).\n")
	b.WriteString("Progressive disclosure:\n")
	b.WriteString("- read(\"help://cards\") / read(\"help://cards/<kind>\"): chat ```asterlab (protocol_brief/vivarium/krt_table/antibody/calendar_agenda/mass_volume/ratio_dilution/timer_plan are CHAT-ONLY; doc needs id:+schema: 1); ```mermaid (22+ static/CONSORT/radar; check act mermaid.validate, never stats; use workflow_dag/qc_gate if executable), ```svg/```diff/```csv/LaTeX.\n")
	b.WriteString("- read(\"help://actions/<domain>\"), read(\"help://uris\"), read(\"help://edit\"), read(\"scheme://index\").\n")
	b.WriteString("- eval() artifacts[] auto-render inline (save tables to .csv/.tsv; never re-embed with ![](...)).\n")
	b.WriteString("Safety Rules:\n")
	b.WriteString("1. Never fabricate numbers, cages, citations, DOIs, RRIDs, or missing inputs; use ask_user.\n")
	b.WriteString("2. Never clamp negative diluent volumes or out-of-range curves; report diagnostics.\n")
	b.WriteString("3. Never zero missing wells, mix edge_pbs into blanks, blend wait into hands-on, or equate repeats with n.\n")
	b.WriteString("4. Respect LOCKED_RECORDED_DATA, PINNED_WELLS_LOCKED, AMBIGUOUS_OBJECT, ModeLab.\n")
	b.WriteString("5. Never leak internal tokens (step-*, it-*, att-*, agent://sub-*, stdout, MODE_LAB_WRITE_SHIELD, INVALID_FILTER) in prose.\n")
	if strings.TrimSpace(skillIndex) != "" {
		b.WriteString("\n")
		b.WriteString(strings.TrimSpace(skillIndex))
		b.WriteByte('\n')
	}
	return b.String()
}

// BuildTailReminder constructs the hot tail <system-reminder> appended to the
// latest user turn so KV-cache prefixes remain intact while keeping L1 invariants
// and L2 LiveDocument status salient.
func BuildTailReminder(wl *WorkspaceLedger, doc *tx.LiveDocument, focusStep string) (string, tx.ContextNotice, error) {
	return BuildTailReminderWithPage(wl, doc, focusStep, ActivePageContext{})
}

// BuildTailReminderWithPage constructs the hot tail <system-reminder> including
// L1 WorkspaceLedger, L2 LiveDocument status, and L3 ActivePageContext / focus.
func BuildTailReminderWithPage(wl *WorkspaceLedger, doc *tx.LiveDocument, focusStep string, page ActivePageContext) (string, tx.ContextNotice, error) {
	var notice tx.ContextNotice
	if doc != nil {
		var err error
		notice, err = doc.RefreshContext()
		if err != nil {
			return "", notice, err
		}
	}

	var b strings.Builder
	b.WriteString("<system-reminder>\n")
	if wl != nil {
		b.WriteString(fmt.Sprintf("## L1 · Scientific Design Workspace (%s)\n", wl.DocID))
		if wl.Goal != "" {
			b.WriteString(fmt.Sprintf("- Goal: %s\n", wl.Goal))
		}
		for _, e := range wl.Entries {
			if e.Resolved {
				continue
			}
			switch e.Kind {
			case StateConfirmedFact, StateUserConstraint, StateEvidenceRef, StateCandidateOption, StateConfirmedDecision, StateOpenQuestion, StateRejectedOption:
				b.WriteString(fmt.Sprintf("- [%s] (%s) %s", e.Kind, e.ID, e.Summary))
				if e.SourceURI != "" {
					b.WriteString(fmt.Sprintf(" (%s)", e.SourceURI))
				}
				if e.LinkedBlockID != "" {
					b.WriteString(fmt.Sprintf(" [block:%s]", e.LinkedBlockID))
				}
				b.WriteByte('\n')
			}
		}
	}
	if doc != nil {
		b.WriteString("## L2 · LiveDocument State\n")
		b.WriteString(fmt.Sprintf("- Path: %s\n- DiskHash: %s\n- Dirty: %v\n", doc.Path, doc.DiskHash, doc.Dirty))
		if notice.Message != "" {
			b.WriteString(fmt.Sprintf("- Notice: %s\n", notice.Message))
		}
	}
	if !page.IsZero() {
		b.WriteString("## L3 · Active Page Context\n")
		if v := strings.TrimSpace(page.PageKind); v != "" {
			b.WriteString("- PageKind: " + v + "\n")
		}
		if v := strings.TrimSpace(page.PageTitle); v != "" {
			b.WriteString("- PageTitle: " + v + "\n")
		}
		if v := strings.TrimSpace(page.DocPath); v != "" {
			b.WriteString("- DocPath: " + v + "\n")
		}
		if page.ModeLab {
			b.WriteString("- ModeLab: true\n")
		}
		if len(page.SelectedURIs) > 0 {
			uris := page.SelectedURIs
			if len(uris) > 12 {
				uris = uris[:12]
			}
			b.WriteString("- SelectedURIs: " + strings.Join(uris, ", ") + "\n")
		}
		if v := strings.TrimSpace(page.SelectedSummary); v != "" {
			b.WriteString("- SelectedSummary: " + truncateRunes(strings.ReplaceAll(v, "\n", " "), 500) + "\n")
		}
		if v := strings.TrimSpace(page.FocusStep); v != "" && strings.TrimSpace(focusStep) == "" {
			b.WriteString("- FocusStep: " + v + "\n")
		}
	}
	if focusStep != "" {
		b.WriteString("## L3 · Focus\n")
		b.WriteString(focusStep + "\n")
	}
	b.WriteString("</system-reminder>")
	return b.String(), notice, nil
}

// AssembleContext combines the cold prefix and hot tail reminder for callers
// inspecting the full effective context.
func AssembleContext(wl *WorkspaceLedger, doc *tx.LiveDocument, focusStep string) (string, tx.ContextNotice, error) {
	tail, notice, err := BuildTailReminder(wl, doc, focusStep)
	if err != nil {
		return "", notice, err
	}
	return BuildStaticPrefix("") + "\n" + tail, notice, nil
}

const (
	systemReminderOpenTag  = "<system-reminder>"
	systemReminderCloseTag = "</system-reminder>"
)

// StripSystemReminders removes <system-reminder>, <semantic-assist>, and
// <referenced_objects> blocks for clean user bubble display on reload.
func StripSystemReminders(s string) string {
	return tx.StripSystemReminders(s)
}

// StripSystemReminderBlocks removes all <system-reminder>...</system-reminder>
// spans from s while preserving surrounding user text cleanly.
func StripSystemReminderBlocks(s string) string {
	if !strings.Contains(s, systemReminderOpenTag) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	rest := s
	for {
		start := strings.Index(rest, systemReminderOpenTag)
		if start < 0 {
			b.WriteString(rest)
			break
		}
		b.WriteString(rest[:start])
		afterOpen := rest[start+len(systemReminderOpenTag):]
		end := strings.Index(afterOpen, systemReminderCloseTag)
		if end < 0 {
			// Unclosed tag: drop from tag to end.
			break
		}
		rest = afterOpen[end+len(systemReminderCloseTag):]
	}
	return strings.TrimRight(b.String(), " \t\r\n")
}

// PruneStaleSystemReminders strips superseded <system-reminder> blocks from
// user messages so multi-turn conversations and compactions never accumulate
// duplicate reminders. System messages (including the L0 cold prefix) are never
// modified. When keepLastUser is true, the latest user message is left intact.
func PruneStaleSystemReminders(msgs []*schema.Message, keepLastUser bool) []*schema.Message {
	if len(msgs) == 0 {
		return msgs
	}
	lastUserIdx := -1
	if keepLastUser {
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i] != nil && msgs[i].Role == schema.User {
				lastUserIdx = i
				break
			}
		}
	}
	out := make([]*schema.Message, 0, len(msgs))
	for i, m := range msgs {
		if m == nil || m.Role != schema.User || (keepLastUser && i == lastUserIdx) {
			out = append(out, m)
			continue
		}
		hasContentRem := strings.Contains(m.Content, systemReminderOpenTag)
		hasPartRem := false
		for _, p := range m.UserInputMultiContent {
			if p.Type == schema.ChatMessagePartTypeText && strings.Contains(p.Text, systemReminderOpenTag) {
				hasPartRem = true
				break
			}
		}
		if !hasContentRem && !hasPartRem {
			out = append(out, m)
			continue
		}
		cp := *m
		if hasContentRem {
			cp.Content = StripSystemReminderBlocks(cp.Content)
		}
		if hasPartRem {
			parts := make([]schema.MessageInputPart, 0, len(m.UserInputMultiContent))
			for _, p := range m.UserInputMultiContent {
				if p.Type == schema.ChatMessagePartTypeText {
					p.Text = StripSystemReminderBlocks(p.Text)
					if strings.TrimSpace(p.Text) == "" {
						continue
					}
				}
				parts = append(parts, p)
			}
			cp.UserInputMultiContent = parts
		}
		if strings.TrimSpace(cp.Content) == "" && len(cp.UserInputMultiContent) == 0 {
			continue
		}
		out = append(out, &cp)
	}
	return out
}

// EventCacheInvalidated is emitted on EventBus whenever PrefixEpochGuard detects
// an unsanctioned wire-prefix drift or DetectCacheInvalidation observes a
// warm->cold prompt cache drop.
const EventCacheInvalidated control.EventKind = "CacheInvalidated"

// ReminderFingerprint computes a deterministic SHA-256 hex digest of a
// <system-reminder> payload so append-only pinning only injects a new reminder
// on the first turn or when L1/L2/L3 state actually changed.
func ReminderFingerprint(reminder string) string {
	trimmed := strings.TrimSpace(reminder)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:])
}

// ExtractLastReminderFingerprint scans msgs backward for the most recent
// pinned L1/L2/L3 <system-reminder> block on a user message (ignoring one-shot
// post-compaction reminders) and returns its SHA-256 fingerprint.
func ExtractLastReminderFingerprint(msgs []*schema.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m == nil || m.Role != schema.User {
			continue
		}
		if blk := lastStateReminderBlock(m.Content); blk != "" {
			return ReminderFingerprint(blk)
		}
	}
	return ""
}

func lastStateReminderBlock(s string) string {
	if !strings.Contains(s, systemReminderOpenTag) {
		return ""
	}
	var last string
	rest := s
	for {
		start := strings.Index(rest, systemReminderOpenTag)
		if start < 0 {
			break
		}
		afterOpen := rest[start+len(systemReminderOpenTag):]
		end := strings.Index(afterOpen, systemReminderCloseTag)
		if end < 0 {
			break
		}
		block := rest[start : start+len(systemReminderOpenTag)+end+len(systemReminderCloseTag)]
		// Skip one-shot post-compaction reminders so L1/L2 state pinning tracks
		// actual workspace/document state blocks.
		if !strings.Contains(block, "Conversation history was compacted") {
			last = block
		}
		rest = afterOpen[end+len(systemReminderCloseTag):]
	}
	return last
}

// CacheUsageSample records prompt cache counters from a single LLM invocation.
type CacheUsageSample struct {
	PromptTokens int
	CachedTokens int
	CacheWrite   int
}

// CacheInvalidationReport describes either a warm->cold KV-cache drop or an
// unsanctioned wire-prefix drift within the same PrefixEpochGuard epoch.
type CacheInvalidationReport struct {
	Reason           string // "warm_to_cold_drop" | "prefix_drift"
	PrevCachedTokens int
	CurCachedTokens  int
	CurCacheWrite    int
	PrevPrefixHash   string
	CurPrefixHash    string
	DriftIndex       int
	Epoch            int
}

// FormatSummary renders a concise single-line diagnostic string for telemetry events.
func (r *CacheInvalidationReport) FormatSummary() string {
	if r == nil {
		return ""
	}
	if r.Reason == "prefix_drift" {
		return fmt.Sprintf("prefix_drift epoch=%d index=%d prev=%s cur=%s", r.Epoch, r.DriftIndex, shortHash(r.PrevPrefixHash), shortHash(r.CurPrefixHash))
	}
	return fmt.Sprintf("warm_to_cold_drop epoch=%d prev_cached=%d cur_cached=%d cache_write=%d", r.Epoch, r.PrevCachedTokens, r.CurCachedTokens, r.CurCacheWrite)
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

// DetectCacheInvalidation flags warm->cold prompt cache drops:
// prev.CachedTokens >= 2048 && cur.CachedTokens*2 < prev.CachedTokens && cur.CacheWrite > 0.
func DetectCacheInvalidation(prev, cur CacheUsageSample) (*CacheInvalidationReport, bool) {
	if prev.CachedTokens >= 2048 && cur.CachedTokens*2 < prev.CachedTokens && cur.CacheWrite > 0 {
		return &CacheInvalidationReport{
			Reason:           "warm_to_cold_drop",
			PrevCachedTokens: prev.CachedTokens,
			CurCachedTokens:  cur.CachedTokens,
			CurCacheWrite:    cur.CacheWrite,
		}, true
	}
	return nil, false
}

// PrefixEpochGuard tracks append-only wire-prefix immutability and prompt cache
// usage across LLM calls inside a session. Sanctioned history rewrites
// (compaction, toolclear, duplicate-read superseding, rewind) call AdvanceEpoch
// so only unsanctioned mid-history mutations or warm->cold cache drops fire alerts.
type PrefixEpochGuard struct {
	mu             sync.Mutex
	epoch          int
	lastReason     string
	prevSystemHash string
	prevMsgHashes  []string
	lastSample     CacheUsageSample
	hasSample      bool
	events         []CacheInvalidationReport
}

func NewPrefixEpochGuard() *PrefixEpochGuard {
	return &PrefixEpochGuard{}
}

// AdvanceEpoch marks a sanctioned prefix reset (e.g. compaction or toolclear).
func (g *PrefixEpochGuard) AdvanceEpoch(reason string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.epoch++
	g.lastReason = reason
	g.prevSystemHash = ""
	g.prevMsgHashes = nil
	g.hasSample = false
	g.lastSample = CacheUsageSample{}
	g.mu.Unlock()
}

// Epoch returns the current prefix epoch counter.
func (g *PrefixEpochGuard) Epoch() int {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.epoch
}

// Reports returns a snapshot copy of all cache invalidation reports observed.
func (g *PrefixEpochGuard) Reports() []CacheInvalidationReport {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]CacheInvalidationReport, len(g.events))
	copy(out, g.events)
	return out
}

// CheckPrefix verifies that systemPrompt and all previously sent message
// prefixes remained byte-identical within the current epoch.
func (g *PrefixEpochGuard) CheckPrefix(systemPrompt string, msgs []*schema.Message) (*CacheInvalidationReport, bool) {
	if g == nil {
		return nil, false
	}
	sysHash := hashText(systemPrompt)
	curHashes := make([]string, len(msgs))
	for i, m := range msgs {
		curHashes[i] = hashMessageWire(m)
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	var rep *CacheInvalidationReport
	if g.prevSystemHash != "" && sysHash != g.prevSystemHash {
		rep = &CacheInvalidationReport{
			Reason:         "prefix_drift",
			PrevPrefixHash: g.prevSystemHash,
			CurPrefixHash:  sysHash,
			DriftIndex:     -1,
			Epoch:          g.epoch,
		}
	} else if len(g.prevMsgHashes) > 0 {
		if len(curHashes) < len(g.prevMsgHashes) {
			rep = &CacheInvalidationReport{
				Reason:         "prefix_drift",
				PrevPrefixHash: g.prevMsgHashes[len(curHashes)],
				CurPrefixHash:  "<truncated>",
				DriftIndex:     len(curHashes),
				Epoch:          g.epoch,
			}
		} else {
			for i, prevH := range g.prevMsgHashes {
				if curHashes[i] != prevH {
					rep = &CacheInvalidationReport{
						Reason:         "prefix_drift",
						PrevPrefixHash: prevH,
						CurPrefixHash:  curHashes[i],
						DriftIndex:     i,
						Epoch:          g.epoch,
					}
					break
				}
			}
		}
	}

	g.prevSystemHash = sysHash
	g.prevMsgHashes = curHashes
	if rep != nil {
		g.events = append(g.events, *rep)
		return rep, true
	}
	return nil, false
}

// ObserveUsage compares cur against the previous LLM call's cache usage within
// the current epoch and reports warm->cold drops via DetectCacheInvalidation.
func (g *PrefixEpochGuard) ObserveUsage(cur CacheUsageSample) (*CacheInvalidationReport, bool) {
	if g == nil {
		return nil, false
	}
	if cur.PromptTokens <= 0 && cur.CachedTokens <= 0 && cur.CacheWrite <= 0 {
		return nil, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	var rep *CacheInvalidationReport
	if g.hasSample {
		if r, hit := DetectCacheInvalidation(g.lastSample, cur); hit {
			r.Epoch = g.epoch
			rep = r
			g.events = append(g.events, *r)
		}
	}
	g.lastSample = cur
	g.hasSample = true
	return rep, rep != nil
}

func hashText(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func hashMessageWire(m *schema.Message) string {
	if m == nil {
		return "nil"
	}
	h := sha256.New()
	_, _ = h.Write([]byte(m.Role))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(m.ToolCallID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(m.ToolName))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(m.Content))
	for _, tc := range m.ToolCalls {
		_, _ = h.Write([]byte{1})
		_, _ = h.Write([]byte(tc.ID))
		_, _ = h.Write([]byte{2})
		_, _ = h.Write([]byte(tc.Function.Name))
		_, _ = h.Write([]byte{2})
		_, _ = h.Write([]byte(tc.Function.Arguments))
	}
	for _, p := range m.UserInputMultiContent {
		_, _ = h.Write([]byte{3})
		_, _ = h.Write([]byte(p.Type))
		_, _ = h.Write([]byte{4})
		_, _ = h.Write([]byte(p.Text))
	}
	return hex.EncodeToString(h.Sum(nil))
}
