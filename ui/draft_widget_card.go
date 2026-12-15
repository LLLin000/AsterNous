package ui

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/LLLin000/AsterCore/analysis"
	"github.com/LLLin000/AsterCore/scimath"
	"github.com/LLLin000/AsterCore/vizui"
	"github.com/LLLin000/AsterUI/components"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/aci"
)

// DraftWidgetCardState wraps a session-scoped Chat DraftWidget and mounts the
// matching authoritative AsterCore/vizui production component without touching
// the formal .asterml document until explicit user confirmation.
type DraftWidgetCardState struct {
	DraftID   string
	Widget    *ui.Signal[*asternous.DraftWidget]
	ErrMsg    *ui.Signal[string]
	Rev       *ui.Signal[uint64]
	DebugMode *ui.Signal[bool]
	OnPatch   func(draftID string, patch map[string]any) (*asternous.DraftWidget, error)
	OnCommit  func(draftID string) (asternous.ACIResponse, error)

	syncing     bool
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
		DraftID: cp.DraftID,
		Widget:  ui.NewSignal(&cp),
		ErrMsg:  ui.NewSignal(""),
		Rev:     ui.NewSignal(uint64(1)),
	}
	st.hydrateFromWidget(&cp)
	return st
}

// ApplyDraftUpdate refreshes the widget signal and re-syncs the embedded
// AsterCore/vizui component without re-emitting OnPatch.
func (st *DraftWidgetCardState) ApplyDraftUpdate(w *asternous.DraftWidget) {
	if st == nil || w == nil {
		return
	}
	cp := *w
	st.DraftID = cp.DraftID
	st.syncing = true
	st.hydrateFromWidget(&cp)
	st.syncing = false
	st.Widget.Set(&cp)
	st.ErrMsg.Set("")
	st.Rev.Set(st.Rev.Peek() + 1)
}

func (st *DraftWidgetCardState) hydrateFromWidget(w *asternous.DraftWidget) {
	if w == nil {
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
				}
			}
			st.cellSeeding = cs
		} else {
			st.cellSeeding.Title = w.Title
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
				}
			}
			st.ratioPrep = rp
		} else {
			st.ratioPrep.Title = w.Title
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
				}
				if updated, err := st.OnPatch(w.DraftID, patch); err == nil && updated != nil {
					st.Widget.Set(updated)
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
			ic50Text := "N/A"
			if res.DoseResponse.IC50 != nil && !math.IsNaN(*res.DoseResponse.IC50) {
				ic50Text = fmt.Sprintf("%.4g %s", *res.DoseResponse.IC50, res.DoseUnit)
			}
			grp := res.DoseResponse.Group
			if grp == "" {
				grp = "Treatment"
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
					Title:  w.Title,
					Mode:   "dose_response",
					XLabel: "Dose (" + res.DoseUnit + ")",
					YLabel: "Response",
					Arms:   arms,
					Rev:    ui.NewSignal(uint64(1)),
				}
			} else {
				st.doseResp.Title = w.Title
				st.doseResp.Arms = arms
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
			hm := vizui.NewPlateHeatmapState(req.PlateID, w.Title, 96, req.ValueColumn, "")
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

// RenderDraftWidgetCard renders a session-scoped Chat DraftWidget wrapped with a
// crisp scope indicator and explicit confirm-commit CTA over shared AsterCore/vizui.
func RenderDraftWidgetCard(tok tokens.Tokens, st *DraftWidgetCardState, mobile bool) ui.Element {
	if st == nil {
		return ui.Column()
	}
	return ui.Column().Key("draft-widget-card:"+st.DraftID).Style(
		s.Width(s.Fill),
		s.Gap(float32(tok.Spacing8)),
	).Children(func() {
		w := st.Widget.Get()
		if w == nil {
			return
		}
		debugOn := st.DebugMode != nil && st.DebugMode.Get()
		canCommit := !w.Committed && w.Status != aci.StatusDraftWaitingInput && w.Status != "invalid" && st.OnCommit != nil && supportsExplicitCommit(w.Component)
		// Single slim scope bar above the authoritative vizui card (keyed on state so toggles never corrupt MyGo's stack).
		ui.Row().Key(fmt.Sprintf("scope-%v-%s-%v-%v", w.Committed, w.Status, debugOn, canCommit)).Style(
			s.Width(s.Fill),
			s.Wrap(true),
			s.Align(s.Center),
			s.Justify(s.SpaceBetween),
			s.Gap(float32(tok.Spacing8)),
		).Children(func() {
			ui.Row().Style(
				s.Align(s.Center),
				s.Gap(float32(tok.Spacing8)),
				s.Wrap(true),
			).Children(func() {
				badgeText := "试算草案 · 未写入文档"
				badgeBg := tok.WarningBg
				badgeFg := tok.WarningText
				if w.Committed {
					badgeText = "已写入正式文档"
					badgeBg = tok.SuccessBg
					badgeFg = tok.SuccessText
				} else if w.Status == aci.StatusDraftWaitingInput {
					badgeText = "试算草案 · 待补实测值"
				}
				ui.Row().Style(
					s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
					s.Radius(float32(tok.PillRadius)),
					s.Background(badgeBg),
					s.BorderWidth(1),
					s.BorderColor(tok.BorderSubtle),
				).Children(func() {
					ui.Text(badgeText).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.FontWeight(s.Semibold),
						s.TextColor(badgeFg),
						s.SingleLine(true),
					)
				})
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
			})

			if canCommit {
				components.ButtonWith("确认写入文档", components.ButtonOptions{
					Variant: components.ButtonPrimary,
				}).OnClick(func() {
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
							st.ErrMsg.Set("commit blocked")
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
			}
		})

		ui.Show(func() bool { return st.ErrMsg.Get() != "" }, func() {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Padding(float32(tok.Spacing8)),
				s.Radius(float32(tok.ControlRadius)),
				s.Background(tok.DangerBg),
				s.BorderWidth(1),
				s.BorderColor(tok.Danger),
			).Children(func() {
				ui.Text(st.ErrMsg.Get()).Style(
					s.FontSize(float32(tok.TextMeta)),
					s.TextColor(tok.DangerText),
				)
			})
		})

		switch {
		case st.cellSeeding != nil:
			if st.cellSeeding.SeedingInput.ActualStockCellsPerML != nil && len(st.cellSeeding.CountInput.SquareCounts) == 0 {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(float32(tok.Spacing4), float32(tok.Spacing8)),
					s.Radius(float32(tok.ControlRadius)),
					s.Background(tok.InfoBg),
					s.BorderWidth(1),
					s.BorderColor(tok.BorderSubtle),
				).Children(func() {
					ui.Text(fmt.Sprintf("已直接录入活细胞浓度 · %.3g cells/mL（非血球计数板测算）", *st.cellSeeding.SeedingInput.ActualStockCellsPerML)).Style(
						s.FontSize(float32(tok.TextMeta)),
						s.TextColor(tok.InfoText),
					)
				})
			}
			vizui.RenderCellSeedingBlock(tok, st.cellSeeding, mobile)
		case st.ratioPrep != nil:
			vizui.RenderRatioPrepBlock(tok, st.ratioPrep, mobile)
		case st.serialDil != nil:
			vizui.RenderSerialDilutionBlock(tok, st.serialDil, mobile)
		case st.stdCurve != nil:
			vizui.RenderStandardCurveBlock(tok, st.stdCurve, mobile)
		case st.doseResp != nil:
			vizui.RenderDoseResponseBlock(tok, st.doseResp, mobile)
		case st.heatmap != nil:
			vizui.RenderPlateHeatmap(tok, st.heatmap, mobile)
		default:
			renderDraftFallbackSummary(tok, w)
		}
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

func renderDraftFallbackSummary(tok tokens.Tokens, w *asternous.DraftWidget) {
	ui.Column().Style(
		s.Width(s.Fill),
		s.Padding(float32(tok.Spacing12)),
		s.Radius(float32(tok.PanelRadius)),
		s.Background(tok.Surface),
		s.BorderWidth(1),
		s.BorderColor(tok.BorderSubtle),
		s.Gap(float32(tok.Spacing8)),
	).Children(func() {
		ui.Text(w.Title).Style(
			s.FontSize(float32(tok.TextData)),
			s.FontWeight(s.Semibold),
			s.TextColor(tok.Text),
		)
		preview := strings.TrimSpace(w.AsterMLPreview)
		if preview == "" {
			preview = strings.TrimSpace(string(w.ResultJSON))
			if len(preview) > 220 {
				preview = preview[:220] + "..."
			}
		}
		if preview != "" {
			ui.Text(preview).Style(
				s.FontSize(float32(tok.TextMeta)),
				s.TextColor(tok.TextMuted),
			)
		}
	})
}
