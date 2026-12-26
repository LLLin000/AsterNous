package aci

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"

	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterNous/pkg/host"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

// Config configures a Scientific ACI Service over an existing Host/Doc/Gate.
type Config struct {
	Host            *host.Host
	Doc             *tx.LiveDocument
	Gate            *tx.HarnessGate
	Drafts          *DraftStore
	Advisor         SemanticAdvisor
	ActiveSelection string
	SessionID       string
	AlwaysAskEdit   bool
	AutoApproveEdit bool
	OnDraftUpdated  func(*DraftWidget)
}

// Service implements the 13 Scientific ACI actions strictly backed by
// AsterCore (asterdoc/astercmd/scimath/analysis), Host, and HarnessGate.
type Service struct {
	cfg   Config
	selMu sync.RWMutex
}

// NewService constructs a Scientific ACI Service.
func NewService(cfg Config) *Service {
	if cfg.Drafts == nil {
		cfg.Drafts, _ = OpenDraftStore("", cfg.SessionID)
	}
	return &Service{cfg: cfg}
}

func (s *Service) Advisor() SemanticAdvisor { return s.cfg.Advisor }

func (s *Service) SetAdvisor(a SemanticAdvisor) { s.cfg.Advisor = a }

func (s *Service) SetActiveSelection(id string) {
	s.selMu.Lock()
	s.cfg.ActiveSelection = strings.TrimSpace(id)
	s.selMu.Unlock()
}

func (s *Service) ActiveSelection() string {
	s.selMu.RLock()
	out := strings.TrimSpace(s.cfg.ActiveSelection)
	s.selMu.RUnlock()
	return out
}

func (s *Service) Drafts() *DraftStore { return s.cfg.Drafts }

func (s *Service) modeLab() bool {
	if s.cfg.Host != nil && s.cfg.Host.Docs != nil {
		return s.cfg.Host.Docs.ModeLab()
	}
	return s.cfg.Gate != nil && s.cfg.Gate.ModeLab
}

func (s *Service) dirty() bool {
	if s.cfg.Host != nil && s.cfg.Host.Docs != nil {
		return s.cfg.Host.Docs.Dirty()
	}
	return s.cfg.Doc != nil && s.cfg.Doc.Dirty
}

func (s *Service) diskHash() string {
	if s.cfg.Host != nil && s.cfg.Host.Docs != nil {
		return s.cfg.Host.Docs.DiskHash()
	}
	if s.cfg.Doc != nil {
		return s.cfg.Doc.DiskHash
	}
	return ""
}

var reHashlinePrefix = regexp.MustCompile(`^\d+:[0-9a-fA-F]{4} \| `)

func stripHashlinePrefixes(src string) string {
	lines := strings.Split(src, "\n")
	if len(lines) == 0 || !reHashlinePrefix.MatchString(lines[0]) {
		return src
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = reHashlinePrefix.ReplaceAllString(line, "")
	}
	return strings.Join(out, "\n")
}

func (s *Service) readSourceAndDoc() (string, *asterdoc.Document, *asterdoc.SciGraph, string, error) {
	var src string
	if s.cfg.Host != nil && s.cfg.Host.Docs != nil {
		_, _ = s.cfg.Host.Docs.RefreshContext()
		if p := s.cfg.Host.Docs.Path(); p != "" && !s.cfg.Host.Docs.Dirty() {
			if b, err := os.ReadFile(p); err == nil {
				src = string(b)
			}
		}
		if src == "" {
			raw, err := s.cfg.Host.Docs.Inspect("asterml://current/raw")
			if err != nil {
				return "", nil, nil, "", err
			}
			src = stripHashlinePrefixes(raw)
		}
	} else if s.cfg.Doc != nil {
		_, _ = s.cfg.Doc.RefreshContext()
		src = s.cfg.Doc.Buffer
	} else {
		return "", nil, nil, "", fmt.Errorf("no active document host")
	}
	hash := s.diskHash()
	if hash == "" && src != "" {
		hash = tx.SHA256Hex([]byte(src))
	}
	doc, err := asterdoc.Parse(src)
	if err != nil {
		return src, nil, nil, hash, err
	}
	graph := asterdoc.BuildSciGraph(doc)
	return src, doc, graph, hash, nil
}

func (s *Service) previewOps(expectedHash string, ops []tx.EditOp) (string, error) {
	if expectedHash == "" {
		expectedHash = s.diskHash()
	}
	if s.cfg.Host != nil && s.cfg.Host.Docs != nil {
		return s.cfg.Host.Docs.PreviewEdit(expectedHash, ops)
	}
	if s.cfg.Doc == nil || s.cfg.Gate == nil {
		return "", fmt.Errorf("no active document/gate")
	}
	if s.cfg.Gate.ModeLab && s.cfg.Gate.ApplyFn == nil {
		return "", tx.ErrModeLabShield
	}
	if s.cfg.Doc.Dirty {
		return "", tx.ErrUnsavedDraft
	}
	if tx.NormalizeHash(s.cfg.Doc.DiskHash) != tx.NormalizeHash(expectedHash) {
		return "", fmt.Errorf("%w: disk=%s expected=%s", tx.ErrConflict, shortHashStr(s.cfg.Doc.DiskHash), shortHashStr(expectedHash))
	}
	var next string
	var err error
	if s.cfg.Gate.ApplyFn != nil {
		next, err = s.cfg.Gate.ApplyFn(s.cfg.Doc.Buffer, ops, s.cfg.Gate.ModeLab)
	} else {
		next, err = tx.ApplyHybridEdit(s.cfg.Doc.Buffer, ops)
	}
	if err != nil {
		return "", err
	}
	return tx.UnifiedDiff(s.cfg.Doc.Buffer, next, s.cfg.Doc.Path), nil
}

type ctxKeyApprovedCommit struct{}

func withApprovedCommit(ctx context.Context) context.Context {
	return context.WithValue(ctx, ctxKeyApprovedCommit{}, true)
}

func isApprovedCommit(ctx context.Context) bool {
	v, _ := ctx.Value(ctxKeyApprovedCommit{}).(bool)
	return v
}

func (s *Service) commitOps(expectedHash, idempotencyKey string, ops []tx.EditOp) (tx.CommitResult, error) {
	return s.commitOpsInternal(expectedHash, idempotencyKey, ops, false)
}

func (s *Service) commitOpsCtx(ctx context.Context, expectedHash, idempotencyKey string, ops []tx.EditOp) (tx.CommitResult, error) {
	return s.commitOpsInternal(expectedHash, idempotencyKey, ops, isApprovedCommit(ctx))
}

func (s *Service) commitOpsApproved(expectedHash, idempotencyKey string, ops []tx.EditOp) (tx.CommitResult, error) {
	return s.commitOpsInternal(expectedHash, idempotencyKey, ops, true)
}

func (s *Service) commitOpsInternal(expectedHash, idempotencyKey string, ops []tx.EditOp, preApproved bool) (tx.CommitResult, error) {
	if expectedHash == "" {
		expectedHash = s.diskHash()
	}
	if idempotencyKey == "" {
		idempotencyKey = newIdempotencyKey("aci")
	}
	if s.cfg.Host != nil && s.cfg.Host.Docs != nil {
		return s.cfg.Host.Docs.CommitEdit(expectedHash, idempotencyKey, ops)
	}
	if s.cfg.Doc == nil || s.cfg.Gate == nil {
		return tx.CommitResult{}, fmt.Errorf("no active document/gate")
	}
	if preApproved || !s.cfg.AlwaysAskEdit || s.cfg.Gate.ApproveFn == nil {
		prev := s.cfg.Gate.ApproveFn
		s.cfg.Gate.ApproveFn = func(string) bool { return true }
		defer func() { s.cfg.Gate.ApproveFn = prev }()
	}
	return s.cfg.Gate.ExecuteEdit(s.cfg.Doc, expectedHash, idempotencyKey, ops)
}

func newIdempotencyKey(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func shortHashStr(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func collectDiagnostics(doc *asterdoc.Document, graph *asterdoc.SciGraph) []DiagnosticItem {
	if doc == nil {
		return nil
	}
	if graph == nil {
		graph = asterdoc.BuildSciGraph(doc)
	}
	raw := asterdoc.DiagnoseDocument(doc, graph)
	out := make([]DiagnosticItem, 0, len(raw))
	for _, d := range raw {
		out = append(out, DiagnosticItem{
			Code:       d.Code,
			TargetID:   d.TargetID,
			Severity:   string(d.Severity),
			Summary:    d.Summary,
			NextAction: d.NextAction,
		})
	}
	return out
}

func flattenModules(mods []asterdoc.Module) []asterdoc.Module {
	var out []asterdoc.Module
	for _, m := range mods {
		out = append(out, m)
		if m.Kind == "step" {
			if blks, ok := m.Data["blocks"].([]any); ok {
				for _, raw := range blks {
					if bm, ok := raw.(map[string]any); ok {
						k, _ := bm["kind"].(string)
						id, _ := bm["id"].(string)
						out = append(out, asterdoc.Module{Kind: k, ID: id, Data: bm})
					}
				}
			}
		}
	}
	return out
}

func plateFromModule(m asterdoc.Module) asterdoc.Plate {
	if m.Plate != nil {
		return *m.Plate
	}
	p := asterdoc.Plate{
		ID:         m.ID,
		Groups:     map[string][]string{},
		Roles:      map[string]string{},
		Samples:    map[string]string{},
		Replicates: map[string]int{},
		Factors:    map[string]map[string]string{},
	}
	p.Title, _ = m.Data["title"].(string)
	p.Topology, _ = m.Data["topology"].(string)
	p.SampleLinkage, _ = m.Data["sample_linkage"].(string)
	switch fv := m.Data["format"].(type) {
	case int:
		p.Format = fv
	case float64:
		p.Format = int(fv)
	}
	if gm, ok := m.Data["groups"].(map[string]any); ok {
		for g, raw := range gm {
			if arr, ok := raw.([]any); ok {
				for _, w := range arr {
					p.Groups[g] = append(p.Groups[g], strings.ToUpper(strings.TrimSpace(fmt.Sprint(w))))
				}
			}
		}
	}
	if rm, ok := m.Data["roles"].(map[string]any); ok {
		for w, r := range rm {
			p.Roles[strings.ToUpper(strings.TrimSpace(w))] = fmt.Sprint(r)
		}
	}
	if sm, ok := m.Data["samples"].(map[string]any); ok {
		for w, v := range sm {
			p.Samples[strings.ToUpper(strings.TrimSpace(w))] = fmt.Sprint(v)
		}
	}
	if rpm, ok := m.Data["replicates"].(map[string]any); ok {
		for w, v := range rpm {
			switch rv := v.(type) {
			case int:
				p.Replicates[strings.ToUpper(strings.TrimSpace(w))] = rv
			case float64:
				p.Replicates[strings.ToUpper(strings.TrimSpace(w))] = int(rv)
			}
		}
	}
	if ex, ok := m.Data["excluded_wells"].([]any); ok {
		for _, w := range ex {
			p.ExcludedWells = append(p.ExcludedWells, strings.ToUpper(strings.TrimSpace(fmt.Sprint(w))))
		}
	}
	if pw, ok := m.Data["pinned_wells"].([]any); ok {
		for _, w := range pw {
			p.PinnedWells = append(p.PinnedWells, strings.ToUpper(strings.TrimSpace(fmt.Sprint(w))))
		}
	}
	return p
}

func findPlateModule(doc *asterdoc.Document, plateID string) (*asterdoc.Module, *asterdoc.Plate) {
	if doc == nil {
		return nil, nil
	}
	for _, m := range flattenModules(doc.Modules) {
		if m.Kind == "plate" && strings.EqualFold(m.ID, strings.TrimSpace(plateID)) {
			cp := m
			p := plateFromModule(m)
			return &cp, &p
		}
	}
	return nil, nil
}

// resolveStepContainerID keeps real `kind: step` module IDs intact, maps flat
// AsterML v2 heading-step anchors (`#@ ... {#step-1}`) to top-level insertion (""),
// and preserves unknown step IDs so genuinely nonexistent targets still fail validation.
func resolveStepContainerID(doc *asterdoc.Document, graph *asterdoc.SciGraph, stepID string) string {
	id := strings.TrimSpace(stepID)
	if id == "" || doc == nil {
		return id
	}
	for _, m := range doc.Modules {
		if m.Kind == "step" && strings.EqualFold(m.ID, id) {
			return id
		}
	}
	if graph != nil && graph.Steps != nil {
		for _, st := range graph.Steps.Flat {
			if strings.EqualFold(st.ID, id) {
				return ""
			}
		}
	}
	return id
}

func resolvePlateTargetWells(doc *asterdoc.Document, plateID, scope string, groupIDs, explicitWells []string) ([]string, error) {
	if doc == nil {
		return nil, fmt.Errorf("no parsed document")
	}
	_, p := findPlateModule(doc, plateID)
	if p == nil {
		return nil, fmt.Errorf("plate %q not found", plateID)
	}
	wg := p.WellGroups()
	states := make([]asterdoc.PlateWellState, 0, len(wg))
	excluded := map[string]bool{}
	for _, ew := range p.ExcludedWells {
		excluded[strings.ToUpper(strings.TrimSpace(ew))] = true
	}
	pinned := map[string]bool{}
	for _, pw := range p.PinnedWells {
		pinned[strings.ToUpper(strings.TrimSpace(pw))] = true
	}
	for w, gid := range wg {
		nw := strings.ToUpper(strings.TrimSpace(w))
		if excluded[nw] {
			continue
		}
		role := p.Roles[nw]
		if role == "" {
			role = "sample"
		}
		states = append(states, asterdoc.PlateWellState{
			Well:    nw,
			GroupID: gid,
			Role:    role,
			Pinned:  pinned[nw],
		})
	}
	s := asterdoc.OperationTargetScope(strings.TrimSpace(scope))
	if s == "" {
		s = asterdoc.ScopeCellSeededWells
	}
	return asterdoc.ResolveOperationTargetWells(states, asterdoc.OperationTargetRef{
		ContainerID:   plateID,
		Scope:         s,
		GroupIDs:      groupIDs,
		ExplicitWells: explicitWells,
	})
}

func normUnit(u string) string {
	u = strings.TrimSpace(u)
	u = strings.ReplaceAll(u, "μ", "u")
	u = strings.ReplaceAll(u, "µ", "u")
	return u
}

func normWells(ws []string) []string {
	out := make([]string, 0, len(ws))
	seen := map[string]bool{}
	for _, w := range ws {
		nw := strings.ToUpper(strings.TrimSpace(w))
		if nw != "" && !seen[nw] {
			seen[nw] = true
			out = append(out, nw)
		}
	}
	return out
}

func (s *Service) saveDraftWidget(w *DraftWidget) {
	if s.cfg.Drafts != nil && w != nil {
		_ = s.cfg.Drafts.Upsert(w)
	}
	if s.cfg.OnDraftUpdated != nil && w != nil {
		cp := *w
		s.cfg.OnDraftUpdated(&cp)
	}
}

func marshalRaw(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

func errorResp(action, code, msg, hint string) Response {
	return Response{
		OK:     false,
		Status: StatusError,
		Action: action,
		Scope:  ScopeDocument,
		Error:  &ErrorDetail{Code: code, Message: msg, Hint: hint},
	}
}

func blockedResp(action, code, msg, hint string) Response {
	return Response{
		OK:     false,
		Status: StatusBlocked,
		Action: action,
		Scope:  ScopeDocument,
		Error:  &ErrorDetail{Code: code, Message: msg, Hint: hint},
	}
}
