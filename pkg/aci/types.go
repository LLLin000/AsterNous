package aci

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/LLLin000/AsterCore/analysis"
	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterCore/scimath"
)

// Status constants returned in every ACI Response envelope.
const (
	StatusCommitted         = "committed"
	StatusDraft             = "draft"
	StatusDraftWaitingInput = "draft_waiting_input"
	StatusBlocked           = "blocked"
	StatusError             = "error"
)

// Scope constants separating Chat trial widgets from formal .md documents.
const (
	ScopeChatDraft = "chat_draft"
	ScopeDocument  = "document"
)

// DeltaSummary reports document mutations performed by an atomic commit.
type DeltaSummary struct {
	CreatedIDs  map[string]string `json:"created_ids,omitempty"`
	AffectedIDs []string          `json:"affected_ids,omitempty"`
	DiffSummary []string          `json:"diff_summary,omitempty"`
}

// DiagnosticItem mirrors AsterCore/asterdoc.ScientificDiagnostic for JSON telemetry.
type DiagnosticItem struct {
	Code       string `json:"code"`
	TargetID   string `json:"target_id,omitempty"`
	Severity   string `json:"severity"`
	Summary    string `json:"summary"`
	NextAction string `json:"next_action,omitempty"`
}

// ErrorDetail provides a machine-readable code and actionable recovery hint.
type ErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

// DraftWidget represents a session-scoped interactive trial scientific object
// rendered in Chat via AsterCore/vizui (B4), strictly isolated from formal .md
// until explicitly confirmed by the user.
type DraftWidget struct {
	DraftID        string                       `json:"draft_id"`
	Revision       int                          `json:"revision,omitempty"`
	Component      string                       `json:"component"` // SC-14 | SC-11 | SC-13 | SC-25 | SC-26 | SC-24 | SC-01 | SC-07
	Title          string                       `json:"title"`
	Status         string                       `json:"status"` // draft | draft_waiting_input | invalid | committed
	InputJSON      json.RawMessage              `json:"input_json"`
	ResultJSON     json.RawMessage              `json:"result_json"`
	AsterMLPreview string                       `json:"asterml_preview,omitempty"`
	TargetStepID   string                       `json:"target_step_id,omitempty"`
	TargetRef      *asterdoc.OperationTargetRef `json:"target_ref,omitempty"`
	Committed      bool                         `json:"committed"`
	CommitModuleID string                       `json:"commit_module_id,omitempty"`
	UpdatedAt      string                       `json:"updated_at"`
}

// Response is the standardized Observation & Feedback envelope returned by
// every Scientific ACI action.
type Response struct {
	OK            bool             `json:"ok"`
	Status        string           `json:"status"`
	Action        string           `json:"action"`
	Scope         string           `json:"scope"`
	DocHash       string           `json:"doc_hash,omitempty"`
	DraftID       string           `json:"draft_id,omitempty"`
	Revision      int              `json:"revision,omitempty"`
	DraftStatus   string           `json:"draft_status,omitempty"`
	ObjectRefs    []string         `json:"object_refs,omitempty"`
	Result        any              `json:"result,omitempty"`
	Delta         *DeltaSummary    `json:"delta,omitempty"`
	Diagnostics   []DiagnosticItem `json:"diagnostics,omitempty"`
	MissingParams []string         `json:"missing_params,omitempty"`
	NextSteps     []string         `json:"next_steps,omitempty"`
	DraftWidget   *DraftWidget     `json:"draft_widget,omitempty"`
	Error         *ErrorDetail     `json:"error,omitempty"`
}

func (r Response) JSON() string {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return `{"ok":false,"status":"error","error":{"code":"MARSHAL_ERROR","message":"failed to encode response"}}`
	}
	return string(b)
}

// CompactJSON encodes the response without whitespace for token-efficient LLM context.
func (r Response) CompactJSON() string {
	b, err := json.Marshal(r)
	if err != nil {
		return `{"ok":false,"status":"error","error":{"code":"MARSHAL_ERROR","message":"failed to encode response"}}`
	}
	return string(b)
}

// ToModelResult returns a concise dual-channel LLM projection of Response:
// full DraftWidget payloads (input_json, result_json, asterml_preview) stay
// persisted in DraftStore and emitted to UI callbacks, while LLM context
// receives only status, draft_id, revision, key computed numbers, missing
// fields, diagnostics, and object_refs.
func (r Response) ToModelResult() Response {
	out := r
	if r.DraftWidget != nil {
		if out.DraftID == "" {
			out.DraftID = r.DraftWidget.DraftID
		}
		if out.Revision == 0 {
			out.Revision = r.DraftWidget.Revision
		}
		if out.DraftStatus == "" {
			out.DraftStatus = r.DraftWidget.Status
		}
		out.DraftWidget = nil
	}
	out.Result = condenseResultForModel(r.Action, r.Result)
	return out
}

func condenseResultForModel(action string, raw any) any {
	m, ok := raw.(map[string]any)
	if !ok || m == nil {
		return raw
	}
	switch action {
	case "prepare_solution":
		if calc, hasCalc := m["calculation"].(scimath.RatioDilutionResult); hasCalc {
			out := map[string]any{
				"mode":              m["mode"],
				"stock_name":        m["stock_name"],
				"diluent_name":      m["diluent_name"],
				"total_volume_ul":   calc.TotalVolumeUL,
				"stock_volume_ul":   calc.StockVolumeUL,
				"diluent_volume_ul": calc.DiluentVolumeUL,
				"valid":             calc.Valid,
			}
			if calc.MicroPipetteWarn {
				out["micro_pipette_warn"] = true
			}
			if calc.ErrorMsg != "" {
				out["error_msg"] = calc.ErrorMsg
			}
			if rw, ok := m["resolved_wells"].([]string); ok && len(rw) > 0 {
				out["resolved_well_count"] = len(rw)
			}
			return out
		}
		return m

	case "serial_dilution":
		out := map[string]any{
			"mode":                         m["mode"],
			"top_concentration":            m["top_concentration"],
			"concentration_unit":           m["concentration_unit"],
			"volume_per_well_ul":           m["volume_per_well_ul"],
			"replicates_per_concentration": m["replicates_per_concentration"],
			"dead_volume_per_step_ul":      m["dead_volume_per_step_ul"],
			"include_zero":                 m["include_zero"],
			"retained_per_step_ul":         m["retained_per_step_ul"],
			"total_final_retained_ul":      m["total_final_retained_ul"],
			"initial_stock_needed_ul":      m["initial_stock_needed_ul"],
			"total_diluent_ul":             m["total_diluent_ul"],
		}
		if sd, ok := m["serial_dilution"].(scimath.SerialDilutionResult); ok {
			out["total_discard_ul"] = sd.TotalDiscardUL
			if len(sd.Warnings) > 0 {
				out["warnings"] = sd.Warnings
			}
			concs := make([]float64, 0, len(sd.Steps))
			for _, st := range sd.Steps {
				concs = append(concs, st.Concentration)
			}
			out["step_concentrations"] = concs
		}
		return out

	case "fit_standard_curve":
		out := map[string]any{
			"conc_unit":    m["conc_unit"],
			"signal_label": m["signal_label"],
		}
		if warn, ok := m["out_of_range_warnings"].([]string); ok && len(warn) > 0 {
			out["out_of_range_warnings"] = warn
		}
		if fitMap, ok := m["fit"].(map[string]any); ok {
			out["fit"] = map[string]any{
				"model":              fitMap["Model"],
				"converged":          fitMap["Converged"],
				"r2":                 fitMap["R2"],
				"rmse":               fitMap["RMSE"],
				"calibration_min":    fitMap["CalibrationMin"],
				"calibration_max":    fitMap["CalibrationMax"],
				"has_accepted_range": fitMap["HasAcceptedRange"],
				"lloq":               fitMap["LLOQ"],
				"uloq":               fitMap["ULOQ"],
			}
		} else if m["fit"] != nil {
			out["fit"] = m["fit"]
		}
		if unks, ok := m["unknowns"].([]analysis.UnknownSampleResult); ok {
			compact := make([]map[string]any, 0, len(unks))
			for _, u := range unks {
				item := map[string]any{
					"sample_id":  u.SampleID,
					"signal":     u.Signal,
					"range_flag": u.RangeFlag,
				}
				if u.UndilutedConc != nil {
					item["undiluted_conc"] = *u.UndilutedConc
				}
				if u.StockConc != nil {
					item["stock_conc"] = *u.StockConc
				}
				compact = append(compact, item)
			}
			out["unknowns"] = compact
		}
		return out

	case "centrifuge", "reagent_budget", "aliquot_transfer":
		return m
	case "group_mastermix":
		return map[string]any{
			"reaction_count":      m["reaction_count"],
			"reaction_vol_ul":     m["reaction_vol_ul"],
			"overage_pct":         m["overage_pct"],
			"master_mix_per_well": m["master_mix_per_well"],
			"master_mix_total_ul": m["master_mix_total_ul"],
			"low_volume_warn":     m["low_volume_warn"],
			"component_count":     m["component_count"],
		}
	case "calculate_seeding":
		out := map[string]any{
			"target_wells": m["target_wells"],
		}
		if rw, ok := m["resolved_wells"].([]string); ok && len(rw) > 0 {
			out["resolved_well_count"] = len(rw)
		}
		if cc, ok := m["cell_count"].(*scimath.CellCountResult); ok && cc != nil {
			ccOut := map[string]any{
				"viable_cells_per_ml": cc.ViableCellsPerML,
			}
			if cc.ViabilityPct != nil {
				ccOut["viability_pct"] = *cc.ViabilityPct
			}
			if len(cc.Warnings) > 0 {
				ccOut["warnings"] = cc.Warnings
			}
			out["cell_count"] = ccOut
		}
		if sr, ok := m["seeding"].(scimath.CellSeedingResult); ok {
			sOut := map[string]any{
				"readiness":           sr.Readiness,
				"total_cells_needed":  sr.TotalCellsNeeded,
				"total_suspension_ul": sr.TotalSuspensionUL,
			}
			if sr.StockSuspensionUL != nil {
				sOut["stock_suspension_ul"] = *sr.StockSuspensionUL
			}
			if sr.MediaVolumeUL != nil {
				sOut["media_volume_ul"] = *sr.MediaVolumeUL
			}
			if sr.MicroPipetteWarn {
				sOut["micro_pipette_warn"] = true
			}
			if sr.InsufficientStockVolume {
				sOut["insufficient_stock_volume"] = true
			}
			if len(sr.Warnings) > 0 {
				sOut["warnings"] = sr.Warnings
			}
			out["seeding"] = sOut
		}
		return out

	case "analyze_readout":
		if kind, _ := m["kind"].(string); kind == "plate_heatmap" {
			return map[string]any{
				"kind":          kind,
				"data_table_id": m["data_table_id"],
				"summary":       m["summary"],
			}
		}
		return m
	default:
		return raw
	}
}

// DraftStore persists session-scoped Chat trial widgets under
// <vaultRoot>/.asterlab/sessions/<sessionID>.drafts.json, completely separate
// from formal .md documents (B4 scope isolation).
type DraftStore struct {
	mu      sync.Mutex
	path    string
	Widgets map[string]*DraftWidget `json:"widgets"`
	seq     int
}

// OpenDraftStore loads or initializes an isolated DraftStore for sessionID.
func OpenDraftStore(vaultRoot, sessionID string) (*DraftStore, error) {
	if sessionID == "" {
		sessionID = "default"
	}
	var path string
	if vaultRoot != "" {
		path = filepath.Join(vaultRoot, ".asterlab", "sessions", sessionID+".drafts.json")
	}
	ds := &DraftStore{
		path:    path,
		Widgets: map[string]*DraftWidget{},
	}
	if path != "" {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			var loaded struct {
				Widgets map[string]*DraftWidget `json:"widgets"`
			}
			if json.Unmarshal(b, &loaded) == nil && loaded.Widgets != nil {
				ds.Widgets = loaded.Widgets
				ds.seq = len(ds.Widgets)
			}
		}
	}
	return ds, nil
}

func (ds *DraftStore) NextID(prefix string) string {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	ds.seq++
	if prefix == "" {
		prefix = "draft"
	}
	return prefix + "-" + time.Now().UTC().Format("150405") + "-" + itoa(ds.seq)
}

func (ds *DraftStore) Upsert(w *DraftWidget) error {
	if ds == nil || w == nil {
		return nil
	}
	ds.mu.Lock()
	defer ds.mu.Unlock()
	if w.DraftID == "" {
		ds.seq++
		w.DraftID = "draft-" + itoa(ds.seq)
	}
	w.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	cp := *w
	ds.Widgets[w.DraftID] = &cp
	return ds.saveLocked()
}

func (ds *DraftStore) Get(draftID string) (*DraftWidget, bool) {
	if ds == nil {
		return nil, false
	}
	ds.mu.Lock()
	defer ds.mu.Unlock()
	w, ok := ds.Widgets[draftID]
	if !ok || w == nil {
		return nil, false
	}
	cp := *w
	return &cp, true
}

func (ds *DraftStore) List() []*DraftWidget {
	if ds == nil {
		return nil
	}
	ds.mu.Lock()
	defer ds.mu.Unlock()
	keys := make([]string, 0, len(ds.Widgets))
	for k := range ds.Widgets {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]*DraftWidget, 0, len(keys))
	for _, k := range keys {
		cp := *ds.Widgets[k]
		out = append(out, &cp)
	}
	return out
}

func (ds *DraftStore) saveLocked() error {
	if ds.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(ds.path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(struct {
		Widgets map[string]*DraftWidget `json:"widgets"`
	}{Widgets: ds.Widgets}, "", "  ")
	if err != nil {
		return err
	}
	tmp := ds.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, ds.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
