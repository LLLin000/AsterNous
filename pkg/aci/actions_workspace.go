package aci

import (
	"context"
	"fmt"
	"strings"

	"github.com/LLLin000/AsterCore/asterdoc"
)

// ObserveWorkspaceReq requests a document & scientific graph overview.
type ObserveWorkspaceReq struct {
	IncludeRaw bool `json:"include_raw,omitempty"`
}

// InspectObjectReq locates and inspects a specific scientific object.
type InspectObjectReq struct {
	ObjectID string `json:"object_id,omitempty"`
	Query    string `json:"query,omitempty"`
}

// DiscoverToolsReq queries Wave 1-2 capabilities and real examples.
type DiscoverToolsReq struct {
	Query string `json:"query,omitempty"`
	TopK  int    `json:"top_k,omitempty"`
}

// DiscoverCapabilitiesReq queries Wave 1-6 capabilities, AsterML schema_refs, and presets on demand.
type DiscoverCapabilitiesReq struct {
	Query     string `json:"query,omitempty"`
	Wave      string `json:"wave,omitempty"`      // "" | "1-2" | "3" | "4" | "5" | "6" | "all"
	Component string `json:"component,omitempty"` // optional e.g. "SC-04", "SC-30"
	TopK      int    `json:"top_k,omitempty"`
}

type workspaceObjectSummary struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Title      string `json:"title,omitempty"`
	Summary    string `json:"summary,omitempty"`
	Locked     bool   `json:"locked,omitempty"`
	LockReason string `json:"lock_reason,omitempty"`
}

// ObserveWorkspace inspects the active AsterML document structure, scientific
// object inventory, active selection, and SciGraph / SCI-UNIT diagnostics.
func (s *Service) ObserveWorkspace(_ context.Context, req ObserveWorkspaceReq) Response {
	src, doc, graph, hash, err := s.readSourceAndDoc()
	if err != nil && doc == nil {
		return errorResp("observe_workspace", "PARSE_ERROR", err.Error(), "inspect raw asterml or fix syntax")
	}

	var objs []workspaceObjectSummary
	var refs []string
	flat := flattenModules(doc.Modules)
	for _, m := range flat {
		if m.Kind == "experiment" {
			continue
		}
		refs = append(refs, m.ID)
		title, _ := m.Data["title"].(string)
		item := workspaceObjectSummary{
			ID:    m.ID,
			Kind:  m.Kind,
			Title: title,
		}
		switch m.Kind {
		case "plate":
			p := plateFromModule(m)
			locked, reason := asterdoc.PlateHasRecordedData(doc, &p)
			item.Locked = locked
			item.LockReason = reason
			item.Summary = fmt.Sprintf("format=%d topology=%s assigned_wells=%d pinned=%d excluded=%d",
				p.Format, firstNonEmptyStr(p.Topology, "plate"), len(p.WellGroups()), len(p.PinnedWells), len(p.ExcludedWells))
		case "group_table":
			rows := doc.GroupList()
			item.Summary = fmt.Sprintf("groups=%d", len(rows))
		case "calculator":
			res := asterdoc.EvalCalculator(doc, m.Data)
			mode, _ := m.Data["mode"].(string)
			item.Summary = fmt.Sprintf("mode=%s summary=%s", mode, res.Summary)
		case "data_table":
			rows, _ := m.Data["rows"].([]any)
			cref, _ := m.Data["container_ref"].(string)
			item.Summary = fmt.Sprintf("rows=%d container_ref=%s", len(rows), cref)
		}
		objs = append(objs, item)
	}

	var stepContainers []string
	for _, m := range doc.Modules {
		if m.Kind == "step" {
			stTitle, _ := m.Data["title"].(string)
			stepContainers = append(stepContainers, fmt.Sprintf("%s: %s", m.ID, stTitle))
		}
	}
	var headingSteps []string
	if graph != nil && graph.Steps != nil {
		for _, st := range graph.Steps.Flat {
			headingSteps = append(headingSteps, fmt.Sprintf("%s: %s", st.ID, st.Title))
		}
	}

	diags := collectDiagnostics(doc, graph)
	meta := asterdoc.InspectExperiment(src, nil)
	fm, _, _ := asterdoc.ScanFrontmatter(src)
	docTitle := firstNonEmptyStr(meta.Title, fm.Title)
	readinessComplete := meta.Complete
	readinessReason := meta.IncompleteReason
	readinessSummary := meta.Summary
	if readinessReason == "待填写实验标题" && docTitle != "" {
		readinessReason = ""
		readinessSummary = strings.TrimSuffix(readinessSummary, " · 待填写实验标题")
		readinessSummary = strings.TrimSuffix(readinessSummary, "待填写实验标题")
		if len(headingSteps) > 0 || len(stepContainers) > 0 || len(doc.GroupList()) > 0 || len(objs) > 0 {
			readinessComplete = true
		}
	}
	if readinessReason == "待添加实验步骤" && len(headingSteps) > 0 {
		readinessReason = ""
		readinessSummary = strings.TrimSuffix(readinessSummary, " · 待添加实验步骤")
		readinessSummary = strings.TrimSuffix(readinessSummary, "待添加实验步骤")
		if docTitle != "" {
			readinessComplete = true
		}
	}
	resMap := map[string]any{
		"title":            docTitle,
		"mode_lab":         s.modeLab(),
		"dirty":            s.dirty(),
		"active_selection": s.ActiveSelection(),
		"step_containers":  stepContainers,
		"heading_steps":    headingSteps,
		"objects":          objs,
		"groups":           doc.GroupList(),
		"readiness": map[string]any{
			"complete":          readinessComplete,
			"incomplete_reason": readinessReason,
			"summary":           readinessSummary,
		},
	}
	if graph != nil {
		resMap["unit_independence"] = map[string]any{
			"status":               graph.UnitStatus,
			"independence":         graph.ExperimentalUnitIndependence,
			"independent_n":        graph.IndependentN,
			"independent_n_known":  graph.IndependentNKnown,
		}
	}
	if req.IncludeRaw {
		resMap["raw_asterml"] = src
	}

	return Response{
		OK:          true,
		Status:      StatusCommitted,
		Action:      "observe_workspace",
		Scope:       ScopeDocument,
		DocHash:     hash,
		ObjectRefs:  refs,
		Result:      resMap,
		Diagnostics: diags,
		NextSteps: []string{
			"Use inspect_object(object_id=...) for full parameters, bindings, and lock status.",
			"Use create_plate, assign_samples, or calculate_*/prepare_*/fit_* for deterministic scientific actions.",
		},
	}
}

// InspectObject inspects one scientific object by exact ID or unambiguous query.
func (s *Service) InspectObject(ctx context.Context, req InspectObjectReq) Response {
	_, doc, graph, hash, err := s.readSourceAndDoc()
	if err != nil && doc == nil {
		return errorResp("inspect_object", "PARSE_ERROR", err.Error(), "fix document syntax first")
	}
	flat := flattenModules(doc.Modules)

	idQuery := strings.TrimSpace(req.ObjectID)
	textQuery := strings.TrimSpace(req.Query)
	if idQuery == "" && textQuery == "" && s.ActiveSelection() != "" {
		idQuery = s.ActiveSelection()
	}
	if idQuery == "" && textQuery == "" {
		return errorResp("inspect_object", "INVALID_ARGS", "object_id or query is required", "call observe_workspace first to list available object IDs")
	}

	// Exact ID match first (never ambiguous).
	if idQuery != "" {
		for _, m := range flat {
			if strings.EqualFold(m.ID, idQuery) {
				return s.buildInspectResponse(doc, graph, hash, m)
			}
		}
	}

	// Check if query explicitly asks for the active selection.
	q := firstNonEmptyStr(textQuery, idQuery)
	qLow := strings.ToLower(q)
	if s.ActiveSelection() != "" && (strings.Contains(qLow, "selected") || strings.Contains(qLow, "current") || strings.Contains(qLow, "当前") || strings.Contains(qLow, "选中")) {
		for _, m := range flat {
			if strings.EqualFold(m.ID, s.ActiveSelection()) {
				return s.buildInspectResponse(doc, graph, hash, m)
			}
		}
	}

	// Candidate matching across non-experiment modules.
	var hints []ObjectLocateHint
	byID := map[string]asterdoc.Module{}
	for _, m := range flat {
		if m.Kind == "experiment" {
			continue
		}
		title, _ := m.Data["title"].(string)
		byID[m.ID] = m
		hay := strings.ToLower(m.ID + " " + m.Kind + " " + title)
		if matchesQuery(hay, qLow) {
			hints = append(hints, ObjectLocateHint{
				ObjectID: m.ID,
				Kind:     m.Kind,
				Title:    title,
				Score:    1.0,
			})
		}
	}
	if len(hints) == 0 {
		for _, m := range flat {
			if m.Kind == "experiment" {
				continue
			}
			title, _ := m.Data["title"].(string)
			hints = append(hints, ObjectLocateHint{ObjectID: m.ID, Kind: m.Kind, Title: title})
		}
	}

	if s.cfg.Advisor != nil && s.cfg.Advisor.Available() {
		hints = s.cfg.Advisor.LocateObjects(ctx, q, s.ActiveSelection(), hints, 5)
	} else {
		hints = (KeywordAdvisor{}).LocateObjects(ctx, q, s.ActiveSelection(), hints, 5)
	}

	// Filter to plausible matches.
	var matched []ObjectLocateHint
	for _, h := range hints {
		title, _ := byID[h.ObjectID].Data["title"].(string)
		hay := strings.ToLower(h.ObjectID + " " + h.Kind + " " + title)
		if matchesQuery(hay, qLow) || h.Score > 0 {
			matched = append(matched, h)
		}
	}

	if len(matched) == 0 {
		return errorResp("inspect_object", "NOT_FOUND", fmt.Sprintf("no scientific object matched %q", q), "call observe_workspace to list all object IDs")
	}
	if len(matched) == 1 {
		return s.buildInspectResponse(doc, graph, hash, byID[matched[0].ObjectID])
	}

	// Multiple matches: NEVER guess silently unless exact ID was provided.
	return Response{
		OK:         false,
		Status:     StatusBlocked,
		Action:     "inspect_object",
		Scope:      ScopeDocument,
		DocHash:    hash,
		ObjectRefs: extractHintIDs(matched),
		Result: map[string]any{
			"candidates":       matched,
			"active_selection": s.ActiveSelection(),
		},
		Error: &ErrorDetail{
			Code:    "AMBIGUOUS_OBJECT",
			Message: fmt.Sprintf("multiple objects match %q (%s); ask user or pass exact object_id", q, strings.Join(extractHintIDs(matched), ", ")),
			Hint:    "do not mutate any candidate until object_id is explicitly disambiguated",
		},
		NextSteps: []string{"Ask user which object_id they mean, or retry inspect_object with the exact object_id."},
	}
}

func (s *Service) buildInspectResponse(doc *asterdoc.Document, graph *asterdoc.SciGraph, hash string, m asterdoc.Module) Response {
	diags := collectDiagnostics(doc, graph)
	var objDiags []DiagnosticItem
	for _, d := range diags {
		if d.TargetID == "" || strings.EqualFold(d.TargetID, m.ID) {
			objDiags = append(objDiags, d)
		}
	}
	payload := map[string]any{
		"id":   m.ID,
		"kind": m.Kind,
		"data": m.Data,
	}
	if m.Kind == "plate" {
		p := plateFromModule(m)
		locked, reason := asterdoc.PlateHasRecordedData(doc, &p)
		payload["recorded_data_locked"] = locked
		payload["recorded_data_reason"] = reason
		payload["pinned_wells"] = p.PinnedWells
		payload["excluded_wells"] = p.ExcludedWells
		payload["assigned_well_count"] = len(p.WellGroups())
	}
	if m.Kind == "calculator" {
		payload["evaluated"] = asterdoc.EvalCalculator(doc, m.Data)
	}
	if m.Kind == "group_table" {
		payload["groups"] = doc.GroupList()
	}
	return Response{
		OK:          true,
		Status:      StatusCommitted,
		Action:      "inspect_object",
		Scope:       ScopeDocument,
		DocHash:     hash,
		ObjectRefs:  []string{m.ID},
		Result:      payload,
		Diagnostics: objDiags,
	}
}

// DiscoverTools searches Wave 1-2 capabilities and returns short real examples.
// Advisory only: never hides or blocks any legal tool.
func (s *Service) DiscoverTools(ctx context.Context, req DiscoverToolsReq) Response {
	q := strings.TrimSpace(req.Query)
	topK := req.TopK
	if topK <= 0 {
		topK = 5
	}

	catalog := ToolCatalog()
	cands := make([]ToolRankItem, 0, len(catalog))
	for _, entry := range catalog {
		cands = append(cands, ToolRankItem{
			ToolName:  entry.ToolName,
			Component: strings.Join(entry.Components, ","),
			Examples:  entry.Examples,
		})
	}

	advisorName := "catalog"
	var ranked []ToolRankItem
	if q == "" {
		ranked = cands
		if topK < len(ranked) {
			ranked = ranked[:topK]
		}
	} else if s.cfg.Advisor != nil && s.cfg.Advisor.Available() {
		advisorName = s.cfg.Advisor.Name()
		ranked = s.cfg.Advisor.RankTools(ctx, q, cands, topK)
		for i := range ranked {
			if len(ranked[i].Examples) == 0 {
				ranked[i].Examples = s.cfg.Advisor.RecommendExamples(ctx, ranked[i].ToolName, q, 2)
			}
		}
	} else {
		advisorName = "keyword"
		ranked = (KeywordAdvisor{}).RankTools(ctx, q, cands, topK)
	}

	return Response{
		OK:     true,
		Status: StatusCommitted,
		Action: "discover_tools",
		Scope:  ScopeDocument,
		Result: map[string]any{
			"advisor":      advisorName,
			"query":        q,
			"top_k":        ranked,
			"capabilities": Wave12Capabilities(),
			"note":         "All Scientific ACI tools and 4 legacy primitives (read/edit/calc/viz) are always callable regardless of ranking.",
		},
	}
}

// DiscoverCapabilities searches Wave 1-6 scientific capabilities (SC-01..SC-34),
// returning matching AsterML schema_refs, presets, and call examples on demand.
func (s *Service) DiscoverCapabilities(_ context.Context, req DiscoverCapabilitiesReq) Response {
	q := strings.ToLower(strings.TrimSpace(req.Query))
	waveFilter := strings.ToLower(strings.TrimSpace(req.Wave))
	compFilter := strings.ToUpper(strings.TrimSpace(req.Component))
	topK := req.TopK
	if topK <= 0 {
		topK = 8
	}

	all := AllCapabilities()
	type scoredCap struct {
		Capability CapabilityEntry `json:"capability"`
		Score      int             `json:"score"`
		Example    string          `json:"example,omitempty"`
	}
	var matches []scoredCap
	for _, cap := range all {
		if waveFilter != "" && waveFilter != "all" && !strings.EqualFold(cap.Wave, waveFilter) {
			continue
		}
		if compFilter != "" && !strings.EqualFold(cap.Component, compFilter) {
			continue
		}
		score := 1
		if q != "" {
			hay := strings.ToLower(cap.ID + " " + cap.Component + " " + cap.SchemaRef + " " + cap.Preset + " " + cap.Description + " " + strings.Join(cap.SearchTerms, " "))
			score = 0
			if strings.Contains(hay, q) {
				score += 10
			}
			for _, tok := range splitSearchTokens(q) {
				if len(tok) >= 2 && strings.Contains(hay, tok) {
					score += 2
				}
			}
			if score == 0 {
				continue
			}
		}
		ex := ""
		if cap.Preset != "" {
			kind := strings.Split(cap.SchemaRef, "@")[0]
			if kind == "plate" {
				ex = fmt.Sprintf(`insert_component({"kind":"plate","preset":%q,"title":%q})`, cap.Preset, cap.ID)
			} else {
				ex = fmt.Sprintf(`insert_component({"kind":%q,"preset":%q,"title":%q})`, kind, cap.Preset, cap.ID)
			}
		} else if len(cap.ToolNames) > 0 {
			if exs := toolExamplesByName(cap.ToolNames[0]); len(exs) > 0 {
				ex = exs[0]
			}
		}
		matches = append(matches, scoredCap{Capability: cap, Score: score, Example: ex})
	}
	// Deterministic descending score sort preserving registry order on ties.
	for i := 1; i < len(matches); i++ {
		for j := i; j > 0 && matches[j].Score > matches[j-1].Score; j-- {
			matches[j], matches[j-1] = matches[j-1], matches[j]
		}
	}
	if topK < len(matches) {
		matches = matches[:topK]
	}

	return Response{
		OK:     true,
		Status: StatusCommitted,
		Action: "discover_capabilities",
		Scope:  ScopeDocument,
		Result: map[string]any{
			"query":        req.Query,
			"wave":         req.Wave,
			"component":    req.Component,
			"total_catalog": len(all),
			"matches":      matches,
			"note":         "Advisory only: core Wave 1-2 ACI tools and all 4 legacy primitives (read, edit, calc, viz) are always directly callable; use insert_component with kind+preset for Wave 3-6 blocks.",
		},
	}
}

func matchesQuery(hay, qLow string) bool {
	if qLow == "" {
		return true
	}
	if strings.Contains(hay, qLow) {
		return true
	}
	for _, tok := range splitSearchTokens(qLow) {
		if len(tok) >= 2 && strings.Contains(hay, tok) {
			return true
		}
	}
	return false
}

func extractHintIDs(hints []ObjectLocateHint) []string {
	out := make([]string, 0, len(hints))
	for _, h := range hints {
		out = append(out, h.ObjectID)
	}
	return out
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
