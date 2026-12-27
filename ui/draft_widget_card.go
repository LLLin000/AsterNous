package ui

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/LLLin000/AsterCore/analysis"
	"github.com/LLLin000/AsterCore/scimath"
	"github.com/LLLin000/AsterCore/vizui"
	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/geo"
	"github.com/LLLin000/AsterUI/icons/lucide"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/aci"
)

var (
	reDraftTagSC  = regexp.MustCompile(`(?i)\s*[\(\[]?\bSC-\d+[a-z]*\b[\)\]]?\s*`)
	reDraftTagBlk = regexp.MustCompile(`(?i)\s*[\(\[]?\bblk-[a-z0-9_-]+\b[\)\]]?\s*`)
)

// DraftWidgetCardState wraps a session-scoped Chat DraftWidget and mounts the
// matching authoritative AsterCore/vizui production component without touching
// the formal .md document until explicit user confirmation.
type DraftWidgetCardState struct {
	DraftID   string
	Widget    *ui.Signal[*asternous.DraftWidget]
	ErrMsg    *ui.Signal[string]
	Rev       *ui.Signal[uint64]
	Expanded  *ui.Signal[bool]
	Copied    *ui.Signal[bool]
	DebugMode *ui.Signal[bool]
	OnPatch       func(draftID string, patch map[string]any) (*asternous.DraftWidget, error)
	OnCommit      func(draftID string) (asternous.ACIResponse, error)
	OnCopy        func(summary string)
	OnSaveCustom  func()
	OnAskAI       func()
	OnDocIRAction func(actionID string, payload map[string]any)

	syncing     bool
	docIR       *DocumentIRCardState
	cellSeeding *vizui.CellSeedingBlockState
	ratioPrep   *vizui.RatioPrepBlockState
	serialDil   *vizui.SerialDilutionBlockState
	stdCurve    *vizui.StandardCurveBlockState
	doseResp    *vizui.DoseResponseBlockState
	heatmap     *vizui.PlateHeatmapState
}

// NewDraftWidgetCardState creates a DraftWidgetCardState hydrated from w.
func NewDraftWidgetCardState(w *asternous.DraftWidget) *DraftWidgetCardState {
	if w == nil {
		w = &asternous.DraftWidget{}
	}
	cp := *w
	st := &DraftWidgetCardState{
		DraftID:  cp.DraftID,
		Widget:   ui.NewSignal(&cp),
		ErrMsg:   ui.NewSignal(""),
		Rev:      ui.NewSignal(uint64(1)),
		Expanded: ui.NewSignal(false),
		Copied:   ui.NewSignal(false),
	}
	st.hydrateFromWidget(&cp)
	return st
}

// BindDocIRAction connects st.OnDocIRAction onto the embedded DocumentIRCardState
// when present without clobbering test-injected docIR.OnAction handlers.
func (st *DraftWidgetCardState) BindDocIRAction() {
	if st == nil || st.docIR == nil || st.OnDocIRAction == nil {
		return
	}
	st.docIR.OnAction = func(actionID string, payload map[string]any) {
		if st.OnDocIRAction != nil {
			st.OnDocIRAction(actionID, payload)
		}
	}
}

// ApplyDraftUpdate refreshes the widget signal and re-syncs the embedded
// AsterCore/vizui component in-place without re-emitting OnPatch.
func (st *DraftWidgetCardState) ApplyDraftUpdate(w *asternous.DraftWidget) {
	if st == nil || w == nil {
		return
	}
	cp := *w
	st.DraftID = cp.DraftID
	st.ensureSignals()
	if cp.Committed {
		st.Expanded.Set(false)
	}
	st.Copied.Set(false)
	st.syncing = true
	st.hydrateFromWidget(&cp)
	st.syncing = false
	st.Widget.Set(&cp)
	st.ErrMsg.Set("")
	st.Rev.Set(st.Rev.Peek() + 1)
}

func (st *DraftWidgetCardState) ensureSignals() {
	if st.ErrMsg == nil {
		st.ErrMsg = ui.NewSignal("")
	}
	if st.Rev == nil {
		st.Rev = ui.NewSignal(uint64(1))
	}
	if st.Expanded == nil {
		st.Expanded = ui.NewSignal(false)
	}
	if st.Copied == nil {
		st.Copied = ui.NewSignal(false)
	}
}

func (st *DraftWidgetCardState) hydrateFromWidget(w *asternous.DraftWidget) {
	if w == nil {
		return
	}
	st.ensureSignals()
	// Route compiled ir.DocumentIR payloads live through asterviz_atoms BEFORE legacy SC-* switch.
	if docIR := ExtractDocumentIR(w); docIR != nil {
		dbg := st.DebugMode != nil && st.DebugMode.Peek()
		cleanTitle := stripDraftDebugTags(w.Title, dbg)
		if st.docIR == nil {
			st.docIR = NewDocumentIRCardState(w.DraftID, cleanTitle, docIR)
			st.docIR.Expanded = st.Expanded
		} else {
			st.docIR.Expanded = st.Expanded
			st.docIR.SyncDoc(cleanTitle, docIR)
		}
		st.BindDocIRAction()
		return
	}
	switch w.Component {
	case "SC-14":
		var stored struct {
			Count   scimath.CellCountInput   `json:"count"`
			Seeding scimath.CellSeedingInput `json:"seeding"`
		}
		_ = json.Unmarshal(w.InputJSON, &stored)
		if st.cellSeeding == nil {
			cs := vizui.NewCellSeedingBlockState(w.Title, stored.Count, stored.Seeding)
			cs.ID = w.DraftID
			cs.SourceMode = "manual"
			cs.Compact = true
			cs.Expanded = st.Expanded
			cs.ReadOnly = w.Committed
			cs.OnChange = func() {
				if st.syncing || st.OnPatch == nil {
					return
				}
				patch := map[string]any{
					"target_cells_per_well": cs.SeedingInput.TargetCellsPerWell,
					"volume_per_well_ul":    cs.SeedingInput.VolumePerWellUL,
					"overage_pct":           cs.SeedingInput.OveragePct,
					"target_well_count":     cs.SeedingInput.TargetWellCount,
					"dilution_factor":       cs.CountInput.DilutionFactor,
				}
				if len(cs.CountInput.SquareCounts) > 0 {
					patch["square_counts"] = append([]int(nil), cs.CountInput.SquareCounts...)
				}
				if len(cs.CountInput.DeadCounts) > 0 {
					patch["dead_counts"] = append([]int(nil), cs.CountInput.DeadCounts...)
				}
				if cs.SeedingInput.ActualStockCellsPerML != nil {
					patch["actual_stock_cells_per_ml"] = *cs.SeedingInput.ActualStockCellsPerML
				}
				if updated, err := st.OnPatch(w.DraftID, patch); err == nil && updated != nil {
					st.Widget.Set(updated)
					st.Copied.Set(false)
					st.Rev.Set(st.Rev.Peek() + 1)
				}
			}
			st.cellSeeding = cs
		} else {
			st.cellSeeding.Title = w.Title
			st.cellSeeding.Compact = true
			st.cellSeeding.Expanded = st.Expanded
			st.cellSeeding.ReadOnly = w.Committed
			st.cellSeeding.SyncFromExternal(stored.Count, stored.Seeding)
		}

	case "SC-11":
		var stored struct {
			StockLabel   string                     `json:"stock_label"`
			DiluentLabel string                     `json:"diluent_label"`
			Input        scimath.RatioDilutionInput `json:"input"`
		}
		_ = json.Unmarshal(w.InputJSON, &stored)
		if st.ratioPrep == nil {
			rp := vizui.NewRatioPrepBlockState(w.Title, stored.StockLabel, stored.DiluentLabel, stored.Input)
			rp.ID = w.DraftID
			rp.SourceMode = "manual"
			rp.Compact = true
			rp.Expanded = st.Expanded
			rp.ReadOnly = w.Committed
			rp.OnChange = func() {
				if st.syncing || st.OnPatch == nil {
					return
				}
				patch := map[string]any{
					"ratio_denom":          rp.Input.RatioDenom,
					"volume_per_target_ul": rp.Input.VolumePerTargetUL,
					"target_count":         rp.Input.TargetCount,
					"overage_pct":          rp.Input.OveragePct,
				}
				if updated, err := st.OnPatch(w.DraftID, patch); err == nil && updated != nil {
					st.Widget.Set(updated)
					st.Copied.Set(false)
					st.Rev.Set(st.Rev.Peek() + 1)
				}
			}
			st.ratioPrep = rp
		} else {
			st.ratioPrep.Title = w.Title
			st.ratioPrep.Compact = true
			st.ratioPrep.Expanded = st.Expanded
			st.ratioPrep.ReadOnly = w.Committed
			st.ratioPrep.SyncFromExternal(stored.Input)
		}

	case "SC-13":
		var in scimath.SerialDilutionInput
		_ = json.Unmarshal(w.InputJSON, &in)
		if st.serialDil == nil {
			sd := vizui.NewSerialDilutionBlockState(w.Title, in.TopConc, in.DilutionFactor, in.Steps, in.TargetStepVolumeUL)
			if in.ConcUnit != "" {
				sd.ConcUnit = in.ConcUnit
			}
			sd.DeadVolumeUL = in.DeadVolumeUL
			sd.IncludeZero = in.IncludeZero
			sd.Compact = true
			sd.Expanded = st.Expanded
			sd.ReadOnly = w.Committed
			sd.Recompute()
			sd.OnChange = func() {
				if st.syncing || st.OnPatch == nil {
					return
				}
				patch := map[string]any{
					"top_conc":              sd.TopConc,
					"dilution_factor":       sd.DilutionFactor,
					"steps":                 sd.StepCount,
					"target_step_volume_ul": sd.StepVolumeUL,
					"dead_volume_ul":        sd.DeadVolumeUL,
					"include_zero":          sd.IncludeZero,
				}
				if updated, err := st.OnPatch(w.DraftID, patch); err == nil && updated != nil {
					st.Widget.Set(updated)
					st.Copied.Set(false)
					st.Rev.Set(st.Rev.Peek() + 1)
				}
			}
			st.serialDil = sd
		} else {
			st.serialDil.Title = w.Title
			st.serialDil.TopConc = in.TopConc
			if in.ConcUnit != "" {
				st.serialDil.ConcUnit = in.ConcUnit
			}
			st.serialDil.DilutionFactor = in.DilutionFactor
			st.serialDil.StepCount = in.Steps
			st.serialDil.StepVolumeUL = in.TargetStepVolumeUL
			st.serialDil.DeadVolumeUL = in.DeadVolumeUL
			st.serialDil.IncludeZero = in.IncludeZero
			st.serialDil.Compact = true
			st.serialDil.Expanded = st.Expanded
			st.serialDil.ReadOnly = w.Committed
			st.serialDil.Recompute()
			st.serialDil.Rev.Set(st.serialDil.Rev.Peek() + 1)
		}

	case "SC-25":
		var req aci.FitStandardCurveReq
		_ = json.Unmarshal(w.InputJSON, &req)
		var res struct {
			Fit         analysis.StandardCurveFitResult `json:"fit"`
			Unknowns    []analysis.UnknownSampleResult  `json:"unknowns"`
			ConcUnit    string                          `json:"conc_unit"`
			SignalLabel string                          `json:"signal_label"`
		}
		_ = json.Unmarshal(w.ResultJSON, &res)
		pts := make([]vizui.StandardPointSpec, 0, len(req.Standards))
		for i, p := range req.Standards {
			pts = append(pts, vizui.StandardPointSpec{
				Label:    fmt.Sprintf("S%d", i+1),
				X:        p.Conc,
				Y:        p.Signal,
				Included: !p.Excluded,
				Excluded: p.Excluded,
			})
		}
		unks := make([]vizui.UnknownReadoutSpec, 0, len(res.Unknowns))
		for _, u := range res.Unknowns {
			unks = append(unks, vizui.UnknownReadoutSpec{
				Label:  u.SampleID,
				Signal: u.Signal,
				Conc:   u.UndilutedConc,
				Flag:   u.RangeFlag,
			})
		}
		hasAccepted := res.Fit.HasAcceptedRange
		eq := formatCurveEquation(res.Fit)
		if st.stdCurve == nil {
			sc := &vizui.StandardCurveBlockState{
				Title:            w.Title,
				Metric:           res.SignalLabel,
				Unit:             res.ConcUnit,
				Model:            string(res.Fit.Model),
				Converged:        res.Fit.Converged,
				ConvergenceErr:   res.Fit.ErrorMsg,
				R2:               res.Fit.R2,
				RMSE:             res.Fit.RMSE,
				CalibrationMin:   res.Fit.CalibrationMin,
				CalibrationMax:   res.Fit.CalibrationMax,
				HasAcceptedRange: &hasAccepted,
				LLOQ:             res.Fit.LLOQ,
				ULOQ:             res.Fit.ULOQ,
				EquationText:     eq,
				Points:           pts,
				Unknowns:         unks,
				Compact:          true,
				Expanded:         st.Expanded,
				ReadOnly:         w.Committed,
				Rev:              ui.NewSignal(uint64(1)),
			}
			sc.OnModelChange = func(nextModel string) {
				if st.syncing || st.OnPatch == nil {
					return
				}
				if updated, err := st.OnPatch(w.DraftID, map[string]any{"model": nextModel}); err == nil && updated != nil {
					st.ApplyDraftUpdate(updated)
				}
			}
			st.stdCurve = sc
		} else {
			sc := st.stdCurve
			sc.Title = w.Title
			sc.Metric = res.SignalLabel
			sc.Unit = res.ConcUnit
			sc.Model = string(res.Fit.Model)
			sc.Converged = res.Fit.Converged
			sc.ConvergenceErr = res.Fit.ErrorMsg
			sc.R2 = res.Fit.R2
			sc.RMSE = res.Fit.RMSE
			sc.CalibrationMin = res.Fit.CalibrationMin
			sc.CalibrationMax = res.Fit.CalibrationMax
			sc.HasAcceptedRange = &hasAccepted
			sc.LLOQ = res.Fit.LLOQ
			sc.ULOQ = res.Fit.ULOQ
			sc.EquationText = eq
			sc.Points = pts
			sc.Unknowns = unks
			sc.Compact = true
			sc.Expanded = st.Expanded
			sc.ReadOnly = w.Committed
			sc.Rev.Set(sc.Rev.Peek() + 1)
		}

	case "SC-26":
		var req aci.AnalyzeReadoutReq
		_ = json.Unmarshal(w.InputJSON, &req)
		var res struct {
			Kind         string                      `json:"kind"`
			DoseUnit     string                      `json:"dose_unit"`
			DoseResponse analysis.DoseResponseResult `json:"dose_response"`
		}
		_ = json.Unmarshal(w.ResultJSON, &res)
		if res.Kind == "dose_response" || len(res.DoseResponse.Summary) > 0 {
			pts := make([]vizui.DoseSummarySpec, 0, len(res.DoseResponse.Summary))
			for _, sp := range res.DoseResponse.Summary {
				pts = append(pts, vizui.DoseSummarySpec{
					XLabel:  fmt.Sprintf("%.4g", sp.Dose),
					XVal:    sp.Dose,
					N:       sp.N,
					Mean:    sp.Mean,
					SD:      sp.SD,
					SEM:     sp.SEM,
					FittedY: sp.FittedResponse,
				})
			}
			ic50Text := "—"
			if res.DoseResponse.IC50 != nil && !math.IsNaN(*res.DoseResponse.IC50) {
				ic50Text = fmt.Sprintf("%.4g %s", *res.DoseResponse.IC50, res.DoseUnit)
			}
			grp := res.DoseResponse.Group
			if grp == "" {
				grp = "给药组"
			}
			arms := []vizui.DoseResponseArm{{
				GroupName:      grp,
				ColorIdx:       0,
				Converged:      res.DoseResponse.Converged,
				ConvergenceErr: res.DoseResponse.ConvergenceError,
				IC50Text:       ic50Text,
				R2:             res.DoseResponse.R2,
				Points:         pts,
			}}
			if st.doseResp == nil {
				st.doseResp = &vizui.DoseResponseBlockState{
					Title:    w.Title,
					Mode:     "dose_response",
					XLabel:   "浓度 (" + res.DoseUnit + ")",
					YLabel:   "响应",
					Arms:     arms,
					Compact:  true,
					Expanded: st.Expanded,
					ReadOnly: w.Committed,
					Rev:      ui.NewSignal(uint64(1)),
				}
			} else {
				st.doseResp.Title = w.Title
				st.doseResp.Arms = arms
				st.doseResp.Compact = true
				st.doseResp.Expanded = st.Expanded
				st.doseResp.ReadOnly = w.Committed
				st.doseResp.Rev.Set(st.doseResp.Rev.Peek() + 1)
			}
		}

	case "SC-24":
		var req aci.AnalyzeReadoutReq
		_ = json.Unmarshal(w.InputJSON, &req)
		var res struct {
			Kind  string          `json:"kind"`
			Cells []analysis.Cell `json:"cells"`
		}
		_ = json.Unmarshal(w.ResultJSON, &res)
		if len(res.Cells) > 0 || len(req.Cells) > 0 {
			dbg := st.DebugMode != nil && st.DebugMode.Peek()
			hm := vizui.NewPlateHeatmapState(req.PlateID, stripDraftDebugTags(w.Title, dbg), 96, req.ValueColumn, "")
			hm.ReadOnly = true
			for i, rc := range req.Cells {
				wid := strings.ToUpper(strings.TrimSpace(rc.Well))
				if wid == "" {
					row := i / 12
					col := i % 12
					wid = fmt.Sprintf("%c%d", 'A'+row, col+1)
				}
				hm.Wells[wid] = vizui.PlateHeatmapWell{
					WellID:    wid,
					GroupName: rc.Group,
					SampleID:  rc.SampleID,
					Value:     rc.Value,
					Status:    rc.Status,
				}
			}
			st.heatmap = hm
		}
	}
}

func formatCurveEquation(fit analysis.StandardCurveFitResult) string {
	if !fit.Converged {
		return ""
	}
	if fit.Model == analysis.StandardCurve4PL {
		return fmt.Sprintf("y = %.3g + (%.3g-%.3g)/(1+(x/%.3g)^%.3g)", fit.Bottom, fit.Top, fit.Bottom, fit.EC50, fit.HillSlope)
	}
	return fmt.Sprintf("y = %.4gx + %.4g", fit.Slope, fit.Intercept)
}

func stripDraftDebugTags(raw string, debugMode bool) string {
	if debugMode || raw == "" {
		return raw
	}
	cleaned := reDraftTagSC.ReplaceAllString(raw, " ")
	cleaned = reDraftTagBlk.ReplaceAllString(cleaned, " ")
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	return strings.TrimSpace(cleaned)
}

// RenderDraftWidgetCard renders a session-scoped Chat DraftWidget as ONE unified
// Leica Monochrome surface (tok.Surface, PanelRadius, top-lit hairline border,
// concentric inner well) with compact-by-default semantic zoom and in-card footer.
func RenderDraftWidgetCard(tok tokens.Tokens, st *DraftWidgetCardState, mobile bool) ui.Element {
	if st == nil {
		return ui.Column()
	}
	st.ensureSignals()

	return ui.Column().Key("draft-widget-card:"+st.DraftID).Style(
		craft.ElevationStyle(tok, craft.LevelCard),
		s.Width(s.Fill),
		s.Padding(float32(tok.Spacing12)),
		s.Gap(float32(tok.Spacing8)),
	).Children(func() {
		ui.Dynamic(func() {
			_ = st.Rev.Get()
			w := st.Widget.Get()
			if w == nil {
				return
			}
			debugOn := st.DebugMode != nil && st.DebugMode.Get()
		if !debugOn && w.Title != "" {
			cleanedTitle := stripDraftDebugTags(w.Title, false)
			switch {
			case st.docIR != nil:
				st.docIR.Title = cleanedTitle
			case st.cellSeeding != nil:
				st.cellSeeding.Title = cleanedTitle
			case st.ratioPrep != nil:
				st.ratioPrep.Title = cleanedTitle
			case st.serialDil != nil:
				st.serialDil.Title = cleanedTitle
			case st.stdCurve != nil:
				st.stdCurve.Title = cleanedTitle
			case st.doseResp != nil:
				st.doseResp.Title = cleanedTitle
			case st.heatmap != nil:
				st.heatmap.PlateTitle = cleanedTitle
			}
		}
		canCommit := !w.Committed && w.Status != aci.StatusDraftWaitingInput && w.Status != "invalid" && st.OnCommit != nil && supportsExplicitCommit(w.Component)

		headerExtraFn := func() {
			renderDraftStatusPill(tok, w)
			if w.Revision > 1 {
				ui.Row().Style(
					s.Align(s.Center),
					s.Padding(0, float32(tok.Spacing8)),
					s.MinHeight(float32(tok.Spacing24)),
					s.Radius(float32(tok.PillRadius)),
					s.Background(tok.Elevated),
					s.BorderWidth(0),
				).Children(func() {
					ui.Text(fmt.Sprintf("第 %d 版", w.Revision)).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontWeight(s.Medium),
						s.FontFeatures("tnum"),
						s.TextColor(tok.TextMuted),
						s.SingleLine(true),
					)
				})
			}
			if debugOn {
				meta := w.Component
				if w.CommitModuleID != "" {
					meta += " · " + w.CommitModuleID
				}
				ui.Text(meta).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(tok.TextMuted),
					s.SingleLine(true),
				)
			}
		}

		ui.Show(func() bool { return st.ErrMsg.Get() != "" }, func() {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing8), float32(tok.Spacing12)),
				s.Radius(tok.InnerPanelRadius(tok.Spacing4)),
				s.Background(tok.DangerBg),
				s.BorderWidth(0),
			).Children(func() {
				ui.Text(st.ErrMsg).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(tok.DangerText),
				)
			})
		})

		footerFn := func() {
			renderDraftCardFooter(tok, st, w, canCommit, mobile)
		}

		stripInnerCardChrome := func(el ui.Element) {
			el.Style(
				s.BorderWidth(0),
				s.Background(s.Transparent),
				s.Padding(0),
				s.Radius(0),
			)
		}

		switch {
		case st.docIR != nil:
			st.docIR.Expanded = st.Expanded
			RenderDocumentIRBody(tok, st.docIR, mobile, headerExtraFn)
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(tok.HairlineDivider))
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(float32(tok.Spacing8))).Children(func() {
				renderCalmExpandToggle(tok, st.Expanded, "展开视图 ▾", "收起视图 ▴", "切换视图密度", mobile)
				footerFn()
			})
		case st.cellSeeding != nil:
			st.cellSeeding.Compact = true
			st.cellSeeding.HideHeaderToggle = true
			st.cellSeeding.ReplaceCompactBadge = true
			st.cellSeeding.CompactHeaderExtra = headerExtraFn
			st.cellSeeding.Expanded = st.Expanded
			st.cellSeeding.DebugMode = debugOn
			st.cellSeeding.CompactFooter = footerFn
			stripInnerCardChrome(vizui.RenderCellSeedingBlock(tok, st.cellSeeding, mobile))
		case st.ratioPrep != nil:
			st.ratioPrep.Compact = true
			st.ratioPrep.HideHeaderToggle = true
			st.ratioPrep.ReplaceCompactBadge = true
			st.ratioPrep.CompactHeaderExtra = headerExtraFn
			st.ratioPrep.Expanded = st.Expanded
			st.ratioPrep.DebugMode = debugOn
			st.ratioPrep.CompactFooter = footerFn
			stripInnerCardChrome(vizui.RenderRatioPrepBlock(tok, st.ratioPrep, mobile))
		case st.serialDil != nil:
			st.serialDil.Compact = true
			st.serialDil.HideHeaderToggle = true
			st.serialDil.ReplaceCompactBadge = true
			st.serialDil.CompactHeaderExtra = headerExtraFn
			st.serialDil.Expanded = st.Expanded
			st.serialDil.DebugMode = debugOn
			st.serialDil.CompactFooter = footerFn
			stripInnerCardChrome(vizui.RenderSerialDilutionBlock(tok, st.serialDil, mobile))
		case st.stdCurve != nil:
			st.stdCurve.Compact = true
			st.stdCurve.HideHeaderToggle = true
			st.stdCurve.ReplaceCompactBadge = true
			st.stdCurve.CompactHeaderExtra = headerExtraFn
			st.stdCurve.Expanded = st.Expanded
			st.stdCurve.DebugMode = debugOn
			st.stdCurve.CompactFooter = footerFn
			stripInnerCardChrome(vizui.RenderStandardCurveBlock(tok, st.stdCurve, mobile))
		case st.doseResp != nil:
			st.doseResp.Compact = true
			st.doseResp.HideHeaderToggle = true
			st.doseResp.ReplaceCompactBadge = true
			st.doseResp.CompactHeaderExtra = headerExtraFn
			st.doseResp.Expanded = st.Expanded
			st.doseResp.DebugMode = debugOn
			st.doseResp.CompactFooter = footerFn
			stripInnerCardChrome(vizui.RenderDoseResponseBlock(tok, st.doseResp, mobile))
		case st.heatmap != nil:
			if st.Expanded.Get() {
				stripInnerCardChrome(vizui.RenderPlateHeatmap(tok, st.heatmap, mobile))
			} else {
				renderCompactHeatmapSummary(tok, st.heatmap)
			}
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(tok.HairlineDivider))
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(float32(tok.Spacing8))).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8)), s.Wrap(true)).Children(func() {
					renderCalmExpandToggle(tok, st.Expanded, "展开视图 ▾", "收起视图 ▴", "切换视图密度", mobile)
					headerExtraFn()
				})
				footerFn()
			})
		default:
			renderDraftFallbackSummary(tok, w, debugOn, headerExtraFn)
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(tok.HairlineDivider))
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(float32(tok.Spacing8))).Children(footerFn)
		}
		})
	})
}

func renderDraftStatusPill(tok tokens.Tokens, w *asternous.DraftWidget) {
	label := "试算草案"
	fg := tok.TextMuted
	state := geo.StatusDraft
	opts := []geo.StatusOption{
		geo.WithStatusBoxSize(float32(tok.IconSm)),
		geo.WithStatusLabel(label),
	}
	if w.Committed {
		label = "已写入文档"
		fg = tok.SuccessText
		state = geo.StatusDone
		opts = []geo.StatusOption{
			geo.WithStatusBoxSize(float32(tok.IconSm)),
			geo.WithSignalDone(),
			geo.WithStatusLabel(label),
		}
	} else if w.Status == aci.StatusDraftWaitingInput {
		label = "待补实测"
		fg = tok.InfoText
		state = geo.StatusPlanned
		opts = []geo.StatusOption{
			geo.WithStatusBoxSize(float32(tok.IconSm)),
			geo.WithStatusLabel(label),
		}
	}
	ui.Row().Style(
		s.Align(s.Center),
		s.AlignSelf(s.Center),
		s.Gap(float32(tok.Spacing4)),
		s.MinHeight(float32(tok.Spacing24)),
	).Children(func() {
		geo.StatusGlyph(tok, state, opts...)
		ui.Text(label).Style(
			s.FontSize(float32(tok.TextMeta)),
			s.FontWeight(s.Medium),
			s.TextColor(fg),
			s.SingleLine(true),
		)
	})
}

func renderDraftCardFooter(tok tokens.Tokens, st *DraftWidgetCardState, w *asternous.DraftWidget, canCommit, mobile bool) {
	if st == nil || w == nil {
		return
	}
	touchH := float32(tok.ButtonHeight)
	if mobile && float32(tok.Spacing48) > touchH {
		touchH = float32(tok.Spacing48) - float32(tok.Spacing4) // 44dp mobile hit target
	}

	renderSecondaryActions := func(fillRow bool) {
		row := ui.Row().Style(
			s.Align(s.Center),
			s.Gap(float32(tok.Spacing8)),
			s.Wrap(true),
		)
		if fillRow {
			row.Style(s.Width(s.Fill), s.Justify(s.SpaceBetween))
		}
		row.Children(func() {
			if !w.Committed && supportsParamExpand(w.Component) {
				ui.ButtonBase().
					Label("调整参数").
					Style(
						motion.TactilePress(),
						ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
						s.Direction(s.Horizontal),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.MinHeight(touchH),
						s.Padding(0, float32(tok.Spacing12)),
						s.Radius(float32(tok.ControlRadius)),
						s.Dynamic(func() s.Attr {
							if st.Expanded.Get() {
								return s.Background(tok.GhostSelected)
							}
							return s.Background(s.Transparent)
						}),
						s.BorderWidth(0),
						s.Hover(s.Background(tok.GhostHover)),
						s.Pressed(s.Background(tok.GhostActive)),
						s.FocusVisible(s.BorderWidth(1), s.BorderColor(tok.InfoText)),
						s.Cursor(s.CursorPointer),
						s.NoShrink(true),
					).
					Children(func() {
						ui.Text(func() string {
							if st.Expanded.Get() {
								return "收起参数 ▴"
							}
							return "调整参数 ▾"
						}).Style(
							s.FontSize(float32(tok.TextMeta)),
							s.FontWeight(s.Medium),
							s.Dynamic(func() s.Attr {
								if st.Expanded.Get() {
									return s.TextColor(tok.Text)
								}
								return s.TextColor(tok.TextMuted)
							}),
							s.SingleLine(true),
						)
					}).
					OnClick(func() {
						st.Expanded.Set(!st.Expanded.Peek())
					})
			}

			ui.Show(st.Copied, func() {
				ui.Row().Style(
					s.Align(s.Center),
					s.Gap(float32(tok.Spacing4)),
					s.Padding(0, float32(tok.Spacing8)),
					s.MinHeight(float32(tok.Spacing24)),
					s.Radius(float32(tok.ControlRadius)),
					s.Background(tok.SuccessBg),
					s.NoShrink(true),
				).Children(func() {
					ui.Icon(lucide.Check()).Style(
						s.Width(float32(tok.IconSm)),
						s.Height(float32(tok.IconSm)),
						s.TextColor(tok.SuccessText),
						s.NoShrink(true),
					)
					ui.Text("已复制").Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontWeight(s.Medium),
						s.TextColor(tok.SuccessText),
						s.SingleLine(true),
					)
				})
			})

			moreBtn := ui.ButtonBase().
				Label("更多操作").
				Style(
					motion.TactilePress(),
					ui.Animate(&ui.Transition{Animation: motion.Effective(motion.Micro), Colors: true}),
					s.Direction(s.Horizontal),
					s.Align(s.Center),
					s.Justify(s.Center),
					s.MinHeight(touchH),
					s.MinWidth(touchH),
					s.Padding(0, float32(tok.Spacing8)),
					s.Radius(float32(tok.ControlRadius)),
					s.Background(s.Transparent),
					s.Hover(s.Background(tok.GhostHover)),
					s.Pressed(s.Background(tok.GhostActive)),
					s.FocusVisible(s.BorderWidth(1), s.BorderColor(tok.InfoText)),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
				).
				Children(func() {
					ui.Icon(lucide.Ellipsis()).Style(
						s.Width(float32(tok.IconSm)),
						s.Height(float32(tok.IconSm)),
						s.TextColor(tok.TextMuted),
						s.NoShrink(true),
					)
				})
			moreBtn.PopoverMenuButton(func(m *ui.Menu) {
				m.Style(
					craft.ElevationStyle(tok, craft.LevelFloating),
					motion.AnchoredPopoverTransition(),
					s.Background(tok.Surface),
					s.BorderWidth(1),
					s.BorderColor(tok.Line2),
					s.Radius(float32(tok.PanelRadius)),
					s.Padding(float32(tok.Spacing4)),
					s.TextColor(tok.Text),
				)
				m.ItemStyle(
					s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
					s.Radius(tok.InnerPanelRadius(tok.Spacing4)),
					s.FontSize(float32(tok.TextData)),
					s.Hover(s.Background(tok.ElementHover)),
				)
				m.SeparatorStyle(
					s.Height(1),
					s.Margin(float32(tok.Spacing4), float32(tok.Spacing8)),
					s.Background(tok.HairlineDivider),
				)
				copyLabel := "复制结果"
				if st.Copied.Peek() {
					copyLabel = "已复制"
				}
				m.Item(copyLabel).OnClick(func() {
					summary := FormatDraftSummary(st, w)
					if c := tryCurrentUIContext(); c != nil {
						c.WriteClipboard(summary)
					}
					if st.OnCopy != nil {
						st.OnCopy(summary)
					}
					st.Copied.Set(true)
				})
				if st.OnSaveCustom != nil || st.OnAskAI != nil {
					m.Separator()
				}
				if st.OnSaveCustom != nil {
					m.Item("保存为组件").OnClick(st.OnSaveCustom)
				}
				if st.OnAskAI != nil {
					m.Item("让 AI 修改").OnClick(st.OnAskAI)
				}
			})
		})
	}

	renderCommitAction := func(fullWidth bool) {
		if canCommit {
			btn := components.ButtonWith("确认写入文档", components.ButtonOptions{
				Variant: components.ButtonPrimary,
			}).Style(
				motion.TactilePress(),
				s.MinHeight(touchH),
				s.FocusVisible(s.BorderColor(tok.InfoText)),
			)
			if fullWidth {
				btn.Style(s.Width(s.Fill))
			}
			btn.OnClick(func() {
				cur := st.Widget.Peek()
				if cur == nil || st.OnCommit == nil {
					return
				}
				resp, err := st.OnCommit(cur.DraftID)
				if err != nil {
					st.ErrMsg.Set(err.Error())
					return
				}
				if !resp.OK {
					if resp.Error != nil && resp.Error.Message != "" {
						st.ErrMsg.Set(resp.Error.Message)
					} else {
						st.ErrMsg.Set("写入文档被拦截，请检查实验状态与参数")
					}
					return
				}
				if resp.DraftWidget != nil {
					st.ApplyDraftUpdate(resp.DraftWidget)
				} else {
					cp := *cur
					cp.Committed = true
					cp.Status = aci.StatusCommitted
					if len(resp.ObjectRefs) > 0 {
						cp.CommitModuleID = resp.ObjectRefs[0]
					}
					st.ApplyDraftUpdate(&cp)
				}
			})
		} else if w.Committed {
			ui.Row().Style(
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing4)),
				s.MinHeight(touchH),
				s.Padding(0, float32(tok.Spacing8)),
			).Children(func() {
				ui.Icon(lucide.Check()).Style(
					s.Width(float32(tok.IconSm)),
					s.Height(float32(tok.IconSm)),
					s.TextColor(tok.SuccessText),
					s.NoShrink(true),
				)
				ui.Text("已写入").Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontWeight(s.Medium),
					s.TextColor(tok.SuccessText),
					s.SingleLine(true),
				)
			})
		}
	}

	if mobile {
		ui.Column().Style(
			s.Width(s.Fill),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			renderSecondaryActions(true)
			renderCommitAction(true)
		})
		return
	}

	ui.Row().Style(
		s.Width(s.Fill),
		s.Wrap(true),
		s.Align(s.Center),
		s.Justify(s.SpaceBetween),
		s.Gap(float32(tok.Spacing8)),
	).Children(func() {
		renderSecondaryActions(false)
		renderCommitAction(false)
	})
}

func supportsExplicitCommit(component string) bool {
	switch component {
	case "SC-14", "SC-11", "SC-13", "SC-25":
		return true
	default:
		return false
	}
}

func supportsParamExpand(component string) bool {
	switch component {
	case "SC-14", "SC-11", "SC-13", "SC-25", "SC-26":
		return true
	default:
		return false
	}
}

// FormatDraftSummary builds a clean plain-text scientific summary suitable for
// clipboard export without exposing internal SC-*/blk-* IDs.
func FormatDraftSummary(st *DraftWidgetCardState, w *asternous.DraftWidget) string {
	if w == nil {
		return ""
	}
	title := stripDraftDebugTags(strings.TrimSpace(w.Title), false)
	if title == "" {
		title = "科学试算结果"
	}
	var lines []string
	lines = append(lines, title)

	switch {
	case st != nil && st.cellSeeding != nil:
		cRes, sRes, wells, errMsg := st.cellSeeding.Evaluate()
		if errMsg != "" {
			lines = append(lines, "状态: 参数异常 — "+errMsg)
		} else if sRes.StockSuspensionUL != nil && sRes.MediaVolumeUL != nil {
			conc := 0.0
			src := "血球计数测算"
			if st.cellSeeding.SeedingInput.ActualStockCellsPerML != nil && *st.cellSeeding.SeedingInput.ActualStockCellsPerML > 0 {
				conc = *st.cellSeeding.SeedingInput.ActualStockCellsPerML
				src = "直接录入"
			} else if cRes.HasCount {
				conc = cRes.ViableCellsPerML
			}
			lines = append(lines,
				fmt.Sprintf("规模: %d 孔 · %.0f cells/孔 · %.1f µL/孔 · %.0f%% 余量",
					wells, st.cellSeeding.SeedingInput.TargetCellsPerWell, st.cellSeeding.SeedingInput.VolumePerWellUL, st.cellSeeding.SeedingInput.OveragePct),
				fmt.Sprintf("活细胞浓度 (%s): %.3e cells/mL", src, conc),
				fmt.Sprintf("原细胞悬液: %.1f µL | 培养基: %.1f µL | 总混悬液: %.1f µL",
					*sRes.StockSuspensionUL, *sRes.MediaVolumeUL, sRes.TotalSuspensionUL),
			)
		} else {
			lines = append(lines,
				fmt.Sprintf("规模: %d 孔 · %.0f cells/孔 · %.1f µL/孔 · %.0f%% 余量",
					wells, st.cellSeeding.SeedingInput.TargetCellsPerWell, st.cellSeeding.SeedingInput.VolumePerWellUL, st.cellSeeding.SeedingInput.OveragePct),
				"原细胞悬液: 待计算（等待活细胞浓度或血球计数结果）",
			)
		}

	case st != nil && st.ratioPrep != nil:
		res, cnt, _ := st.ratioPrep.Evaluate()
		if res.Valid {
			lines = append(lines,
				fmt.Sprintf("配比 1:%.4g · %d 孔 · %.1f µL/孔 · %.0f%% 余量",
					st.ratioPrep.Input.RatioDenom, cnt, st.ratioPrep.Input.VolumePerTargetUL, st.ratioPrep.Input.OveragePct),
				fmt.Sprintf("%s: %.1f µL | %s: %.1f µL | 总工作液: %.1f µL",
					st.ratioPrep.StockLabel, res.StockVolumeUL, st.ratioPrep.DiluentLabel, res.DiluentVolumeUL, res.TotalVolumeUL),
			)
		} else {
			lines = append(lines, "配比参数无效: "+res.ErrorMsg)
		}

	case st != nil && st.serialDil != nil:
		sd := st.serialDil
		unit := sd.ConcUnit
		if unit == "" {
			unit = "ng/mL"
		}
		lines = append(lines,
			fmt.Sprintf("起始浓度 %.4g %s · 1:%.4g · %d 级 · 每步 %.1f µL",
				sd.TopConc, unit, sd.DilutionFactor, sd.StepCount, sd.StepVolumeUL),
		)
		if len(sd.Steps) > 1 {
			lines = append(lines, fmt.Sprintf("单级移液: %.1f µL + 稀释液 %.1f µL", sd.Steps[1].TransferUL, sd.Steps[1].DiluentUL))
		}

	case st != nil && st.stdCurve != nil:
		sc := st.stdCurve
		lines = append(lines, fmt.Sprintf("模型: %s · R² = %.4f · RMSE = %.4g", strings.ToUpper(sc.Model), sc.R2, sc.RMSE))
		if sc.EquationText != "" {
			lines = append(lines, "方程: "+sc.EquationText)
		}
		for _, u := range sc.Unknowns {
			if u.Conc != nil {
				lines = append(lines, fmt.Sprintf("未知样 %s: %.4g %s", u.Label, *u.Conc, sc.Unit))
			}
		}

	case st != nil && st.doseResp != nil:
		for _, arm := range st.doseResp.Arms {
			lines = append(lines, fmt.Sprintf("%s: IC50 = %s · R² = %.3f", arm.GroupName, arm.IC50Text, arm.R2))
		}

	default:
		if p := stripDraftDebugTags(strings.TrimSpace(w.AsterMLPreview), false); p != "" {
			lines = append(lines, p)
		}
	}

	return strings.Join(lines, "\n")
}

func renderCompactHeatmapSummary(tok tokens.Tokens, hm *vizui.PlateHeatmapState) {
	if hm == nil {
		return
	}
	okCnt, missingCnt, overflowCnt, excludedCnt := hm.Counts()
	title := strings.TrimSpace(hm.PlateTitle)
	if title == "" {
		title = fmt.Sprintf("%d 孔板热图", hm.Format)
	}
	var lo, hi float64
	hasRange := false
	for _, w := range hm.Wells {
		if w.Status == "ok" && w.Value != nil {
			v := *w.Value
			if !hasRange || v < lo {
				lo = v
			}
			if !hasRange || v > hi {
				hi = v
			}
			hasRange = true
		}
	}
	ui.Column().Key("sc24-compact-summary").Style(
		s.Width(s.Fill),
		s.Gap(float32(tok.Spacing8)),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(float32(tok.Spacing8))).Children(func() {
			ui.Text(title).Style(
				s.FontSize(float32(tok.TextData)),
				s.FontWeight(s.Semibold),
				s.TextColor(tok.Text),
				s.SingleLine(true),
				s.Ellipsis("…"),
			)
			if hm.Metric != "" {
				lbl := hm.Metric
				if hm.Unit != "" {
					lbl += " (" + hm.Unit + ")"
				}
				ui.Text(lbl).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(tok.TextMuted),
					s.SingleLine(true),
				)
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Center), s.Gap(float32(tok.Spacing12))).Children(func() {
			renderStatusCount := func(state geo.StatusState, label string, fg s.Color, done bool) {
				opts := []geo.StatusOption{geo.WithStatusSize(float32(tok.IconSm) - float32(tok.Spacing4)), geo.WithStatusLabel(label)}
				if done {
					opts = append(opts, geo.WithSignalDone())
				}
				ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing4)), s.NoShrink(true)).Children(func() {
					geo.StatusGlyph(tok, state, opts...)
					ui.Text(label).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontFeatures("tnum"),
						s.TextColor(fg),
						s.SingleLine(true),
					)
				})
			}
			renderStatusCount(geo.StatusDone, fmt.Sprintf("ok %d", okCnt), tok.SuccessText, true)
			renderStatusCount(geo.StatusPlanned, fmt.Sprintf("missing %d", missingCnt), tok.NeutralText, false)
			renderStatusCount(geo.StatusBlocked, fmt.Sprintf("overflow %d", overflowCnt), tok.DangerText, false)
			renderStatusCount(geo.StatusExcluded, fmt.Sprintf("excluded %d", excludedCnt), tok.WarningText, false)
			ui.Spacer()
			if hasRange {
				ui.Text(fmt.Sprintf("%.3g – %.3g", lo, hi)).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.FontFeatures("tnum"),
					s.TextColor(tok.TextMuted),
					s.SingleLine(true),
				)
			}
		})
	})
}

func renderDraftFallbackSummary(tok tokens.Tokens, w *asternous.DraftWidget, debugOn bool, headerExtra func()) {
	title := stripDraftDebugTags(strings.TrimSpace(w.Title), debugOn)
	if title == "" {
		title = "试算对象"
	}
	ui.Column().Style(
		s.Width(s.Fill),
		s.Gap(float32(tok.Spacing8)),
	).Children(func() {
		ui.Row().Style(
			s.Width(s.Fill),
			s.Wrap(true),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			ui.Text(title).Style(
				s.FontSize(float32(tok.TextSection)),
				s.FontWeight(s.Semibold),
				s.TextColor(tok.Text),
			)
			if headerExtra != nil {
				ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8)), s.NoShrink(true)).Children(headerExtra)
			}
		})
		preview := stripDraftDebugTags(strings.TrimSpace(w.AsterMLPreview), debugOn)
		if preview == "" {
			preview = stripDraftDebugTags(strings.TrimSpace(string(w.ResultJSON)), debugOn)
			if r := []rune(preview); len(r) > 220 {
				preview = string(r[:220]) + "…"
			}
		}
		if preview != "" {
			ui.Box().Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing12)),
				s.Radius(tok.InnerPanelRadius(tok.Spacing4)),
				s.Background(tok.Canvas),
				s.BorderWidth(1),
				s.BorderColor(tok.BorderSubtle),
			).Children(func() {
				ui.Text(preview).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(tok.TextMuted),
				)
			})
		}
	})
}
