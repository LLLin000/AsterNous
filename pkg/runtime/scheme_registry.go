package runtime

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
)

// WriteTier classifies the approval policy for mutating a URI scheme
// (modeled on oh-my-pi internal-urls SchemeSpec).
type WriteTier string

const (
	WriteTierReadOnly WriteTier = "read_only"
	WriteTierAuto     WriteTier = "auto"     // safe lightweight state (e.g. ledger://, timer://)
	WriteTierApproval WriteTier = "approval" // persisted notebook/inventory/config writes governed by ApprovalMode
)

// SchemeSpec declaratively describes one AsterLab URI scheme for symmetric
// read(uri) / edit(uri, ...) routing, concurrency locking, and read-supersede.
type SchemeSpec struct {
	Scheme        string    `json:"scheme"`
	Backing       string    `json:"backing"`        // docengine | vault | workspace | ledger | network | runtime | ui
	WriteTier     WriteTier `json:"write_tier"`     // read_only | auto | approval
	ReadSupersede bool      `json:"read_supersede"` // re-reading same URI supersedes stale copies
	Description   string    `json:"description,omitempty"`

	ReadHandler   func(ctx context.Context, uri string, argsJSON string) (string, error)       `json:"-"`
	EditPrepare   func(ctx context.Context, callID, uri, argsJSON string) (*PendingWrite, error) `json:"-"`
	EditCommit    func(ctx context.Context, pw *PendingWrite) (string, error)                  `json:"-"`
}

// SchemeRegistry is the single declarative table mapping every AsterLab URI
// scheme to its backing subsystem, write tier, and per-URI rewrite lock.
type SchemeRegistry struct {
	mu      sync.RWMutex
	specs   map[string]SchemeSpec
	locksMu sync.Mutex
	locks   map[string]*sync.Mutex
}

// NewSchemeRegistry constructs an empty registry.
func NewSchemeRegistry() *SchemeRegistry {
	return &SchemeRegistry{
		specs: make(map[string]SchemeSpec),
		locks: make(map[string]*sync.Mutex),
	}
}

// NewDefaultSchemeRegistry pre-registers the canonical AsterLab URI namespaces
// so read(uri) and edit(uri) share one authoritative scheme table.
func NewDefaultSchemeRegistry() *SchemeRegistry {
	r := NewSchemeRegistry()
	defaults := []SchemeSpec{
		{Scheme: "asterml", Backing: "docengine", WriteTier: WriteTierApproval, ReadSupersede: true, Description: "Current .asterml scientific notebook (raw/outline/objects/graph/schedule/assess)"},
		{Scheme: "vault", Backing: "vault", WriteTier: WriteTierApproval, ReadSupersede: true, Description: "Workspace files, notes, CSV/TSV datasets, and vault index"},
		{Scheme: "pantry", Backing: "workspace", WriteTier: WriteTierApproval, ReadSupersede: true, Description: "Reagent inventory, stock concentrations, and KRT records"},
		{Scheme: "vivarium", Backing: "workspace", WriteTier: WriteTierApproval, ReadSupersede: true, Description: "Animal cages, cohorts, and vivarium records"},
		{Scheme: "calendar", Backing: "workspace", WriteTier: WriteTierApproval, ReadSupersede: true, Description: "Multi-day lab schedule and calendar events"},
		{Scheme: "timer", Backing: "workspace", WriteTier: WriteTierAuto, ReadSupersede: true, Description: "Active benchtop timers and step countdowns"},
		{Scheme: "run", Backing: "workspace", WriteTier: WriteTierApproval, ReadSupersede: true, Description: "Benchtop Run state, step checkboxes, actuals, and readouts"},
		{Scheme: "labguide", Backing: "workspace", WriteTier: WriteTierReadOnly, ReadSupersede: false, Description: "Built-in experimental troubleshooting and bench guide"},
		{Scheme: "gallery", Backing: "workspace", WriteTier: WriteTierApproval, ReadSupersede: true, Description: "Native lab image gallery and figure attachments"},
		{Scheme: "krt", Backing: "workspace", WriteTier: WriteTierApproval, ReadSupersede: true, Description: "Key Resources Table (STAR Methods / RRID) entries"},
		{Scheme: "app", Backing: "ui", WriteTier: WriteTierAuto, ReadSupersede: false, Description: "App navigation, focus block, view switching, and export commands"},
		{Scheme: "ui", Backing: "ui", WriteTier: WriteTierAuto, ReadSupersede: false, Description: "Live GUI state, view navigation, and active selection"},
		{Scheme: "cfg", Backing: "workspace", WriteTier: WriteTierApproval, ReadSupersede: true, Description: "AsterLab/AsterNous user configuration"},
		{Scheme: "ledger", Backing: "ledger", WriteTier: WriteTierAuto, ReadSupersede: true, Description: "Session working memory (constraints, decisions, open questions)"},
		{Scheme: "obj", Backing: "docengine", WriteTier: WriteTierReadOnly, ReadSupersede: true, Description: "Inspect specific scientific block/object in active notebook"},
		{Scheme: "help", Backing: "runtime", WriteTier: WriteTierReadOnly, ReadSupersede: false, Description: "Progressive-disclosure docs (help://cards[/<kind>], help://actions[/<domain>], help://uris)"},
		{Scheme: "skill", Backing: "runtime", WriteTier: WriteTierReadOnly, ReadSupersede: false, Description: "On-demand SOP & workflow skill definitions"},
		{Scheme: "agent", Backing: "runtime", WriteTier: WriteTierReadOnly, ReadSupersede: false, Description: "Delegated subagent structured outputs"},
		{Scheme: "cmd", Backing: "docengine", WriteTier: WriteTierReadOnly, ReadSupersede: false, Description: "Discover deterministic astercmd/docengine commands"},
		{Scheme: "capability", Backing: "runtime", WriteTier: WriteTierReadOnly, ReadSupersede: false, Description: "Discover AsterLab scientific capabilities & scheme registry"},
		{Scheme: "source", Backing: "network", WriteTier: WriteTierReadOnly, ReadSupersede: false, Description: "Web & academic literature search"},
		{Scheme: "doi", Backing: "network", WriteTier: WriteTierReadOnly, ReadSupersede: false, Description: "Resolve DOI metadata & abstract"},
		{Scheme: "pmid", Backing: "network", WriteTier: WriteTierReadOnly, ReadSupersede: false, Description: "Resolve PubMed record"},
		{Scheme: "pmc", Backing: "network", WriteTier: WriteTierReadOnly, ReadSupersede: false, Description: "Resolve PubMed Central full text"},
		{Scheme: "rrid", Backing: "network", WriteTier: WriteTierReadOnly, ReadSupersede: false, Description: "Resolve SciCrunch RRID resource"},
		{Scheme: "pubchem", Backing: "network", WriteTier: WriteTierReadOnly, ReadSupersede: false, Description: "Resolve PubChem compound MW/formula"},
		{Scheme: "reagent", Backing: "network", WriteTier: WriteTierReadOnly, ReadSupersede: false, Description: "Vendor reagent lookup + KB extractor"},
		{Scheme: "mcp", Backing: "network", WriteTier: WriteTierReadOnly, ReadSupersede: false, Description: "Lazy MCP extension resources"},
		{Scheme: "https", Backing: "network", WriteTier: WriteTierReadOnly, ReadSupersede: false, Description: "Fetch public HTTPS resource"},
		{Scheme: "http", Backing: "network", WriteTier: WriteTierReadOnly, ReadSupersede: false, Description: "Fetch HTTP resource"},
		{Scheme: "scheme", Backing: "runtime", WriteTier: WriteTierReadOnly, ReadSupersede: false, Description: "Inspect registered URI scheme specifications"},
	}
	for _, sp := range defaults {
		r.Register(sp)
	}
	return r
}

// Register adds or updates a SchemeSpec (normalized to lowercase scheme name).
func (r *SchemeRegistry) Register(spec SchemeSpec) {
	name := normalizeSchemeName(spec.Scheme)
	if name == "" {
		return
	}
	spec.Scheme = name
	r.mu.Lock()
	if r.specs == nil {
		r.specs = make(map[string]SchemeSpec)
	}
	r.specs[name] = spec
	r.mu.Unlock()
}

// ParseScheme extracts the lowercase URI scheme from uri (e.g. "pantry://pbs" -> "pantry").
func ParseScheme(uri string) string {
	idx := strings.Index(uri, "://")
	if idx <= 0 {
		return ""
	}
	return normalizeSchemeName(uri[:idx])
}

func normalizeSchemeName(s string) string {
	return strings.ToLower(strings.TrimSpace(strings.TrimSuffix(s, "://")))
}

// Resolve looks up the SchemeSpec for a full URI or bare scheme name.
func (r *SchemeRegistry) Resolve(uri string) (SchemeSpec, bool) {
	if r == nil {
		return SchemeSpec{}, false
	}
	scheme := ParseScheme(uri)
	if scheme == "" {
		scheme = normalizeSchemeName(uri)
	}
	r.mu.RLock()
	sp, ok := r.specs[scheme]
	r.mu.RUnlock()
	return sp, ok
}

// List returns all registered schemes sorted by name.
func (r *SchemeRegistry) List() []SchemeSpec {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	out := make([]SchemeSpec, 0, len(r.specs))
	for _, sp := range r.specs {
		out = append(out, sp)
	}
	r.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Scheme < out[j].Scheme })
	return out
}

// SummaryJSON returns a compact JSON index of registered URI schemes for
// read("scheme://index").
func (r *SchemeRegistry) SummaryJSON() string {
	b, _ := json.Marshal(map[string]any{"schemes": r.List()})
	return string(b)
}

// LockRewrite acquires a per-URI mutex to serialize concurrent mutations on the
// same target resource (matching oh-my-pi rewrites concurrency lock).
func (r *SchemeRegistry) LockRewrite(uri string) func() {
	if r == nil {
		return func() {}
	}
	key := strings.TrimSpace(uri)
	if key == "" {
		key = "_default"
	}
	r.locksMu.Lock()
	if r.locks == nil {
		r.locks = make(map[string]*sync.Mutex)
	}
	mu, ok := r.locks[key]
	if !ok {
		mu = &sync.Mutex{}
		r.locks[key] = mu
	}
	r.locksMu.Unlock()

	mu.Lock()
	return mu.Unlock
}
