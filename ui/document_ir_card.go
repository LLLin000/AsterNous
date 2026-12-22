package ui

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/LLLin000/AsterCore/asterviz/ir"
	"github.com/LLLin000/AsterCore/vizui"
	"github.com/LLLin000/AsterCore/vizui/asterviz_atoms"
	"github.com/LLLin000/AsterUI/craft"
	"github.com/LLLin000/AsterUI/geo/interact"
	"github.com/LLLin000/AsterUI/motion"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
)

// DocumentIRCardState wraps a compiled ir.DocumentIR rendered live inside Chat
// via the authoritative AsterCore/vizui/asterviz_atoms.RenderDocumentIR engine.
// Defaults to DensityCompact with a calm toggle to DensityBody.
type DocumentIRCardState struct {
	DraftID       string
	Title         string
	Doc           *ir.DocumentIR
	Rev           *ui.Signal[uint64]
	Expanded      *ui.Signal[bool]
	LastAction    string
	OnAction      func(actionID string, payload map[string]any)
	OnStateChange func(stateID string, value any)

	mu           sync.RWMutex
	state        map[string]any
	ctrl         *interact.SessionController
	l3Renderers  map[string]func(blockID, blockKind string, ctx asterviz_atoms.RenderCtx) ui.Element
	serialStates map[string]*vizui.SerialDilutionBlockState
	seedStates   map[string]*vizui.CellSeedingBlockState
	ratioStates  map[string]*vizui.RatioPrepBlockState
	curveStates  map[string]*vizui.StandardCurveBlockState
	doseStates   map[string]*vizui.DoseResponseBlockState
	heatStates   map[string]*vizui.PlateHeatmapState
}

// NewDocumentIRCardState initializes a Chat DocumentIR card defaulting to DensityCompact.
func NewDocumentIRCardState(draftID, title string, doc *ir.DocumentIR) *DocumentIRCardState {
	st := &DocumentIRCardState{
		DraftID:     draftID,
		Title:       title,
		Doc:         doc,
		Rev:         ui.NewSignal(uint64(1)),
		Expanded:    ui.NewSignal(false),
		state:       map[string]any{},
		ctrl:        interact.NewSessionController(),
		l3Renderers: map[string]func(blockID, blockKind string, ctx asterviz_atoms.RenderCtx) ui.Element{},
	}
	st.seedStateFromDoc(doc)
	return st
}

// SyncDoc updates the active ir.DocumentIR while preserving user-adjusted local state keys
// that still exist in the new declaration set.
func (st *DocumentIRCardState) SyncDoc(title string, doc *ir.DocumentIR) {
	if st == nil || doc == nil {
		return
	}
	st.ensureSignals()
	st.Title = title
	st.Doc = doc
	st.seedStateFromDoc(doc)
	st.Rev.Set(st.Rev.Peek() + 1)
}

func (st *DocumentIRCardState) seedStateFromDoc(doc *ir.DocumentIR) {
	if st == nil || doc == nil {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.state == nil {
		st.state = map[string]any{}
	}
	for _, decl := range doc.StateDecls {
		if _, exists := st.state[decl.ID]; !exists {
			st.state[decl.ID] = decl.Value
		}
	}
}

func (st *DocumentIRCardState) ensureSignals() {
	if st.Rev == nil {
		st.Rev = ui.NewSignal(uint64(1))
	}
	if st.Expanded == nil {
		st.Expanded = ui.NewSignal(false)
	}
	st.mu.Lock()
	if st.state == nil {
		st.state = map[string]any{}
	}
	if st.ctrl == nil {
		st.ctrl = interact.NewSessionController()
	}
	if st.l3Renderers == nil {
		st.l3Renderers = map[string]func(blockID, blockKind string, ctx asterviz_atoms.RenderCtx) ui.Element{}
	}
	st.mu.Unlock()
}

// RegisterL3Block attaches a custom renderer for a native L3 slot inside this DocumentIR card.
func (st *DocumentIRCardState) RegisterL3Block(blockKind string, fn func(blockID, blockKind string, ctx asterviz_atoms.RenderCtx) ui.Element) {
	if st == nil || strings.TrimSpace(blockKind) == "" || fn == nil {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.l3Renderers == nil {
		st.l3Renderers = map[string]func(blockID, blockKind string, ctx asterviz_atoms.RenderCtx) ui.Element{}
	}
	st.l3Renderers[strings.ToLower(strings.TrimSpace(blockKind))] = fn
}

// Density returns DensityCompact by default in Chat and DensityBody when expanded.
func (st *DocumentIRCardState) Density() asterviz_atoms.Density {
	if st != nil && st.Expanded != nil && st.Expanded.Get() {
		return asterviz_atoms.DensityBody
	}
	return asterviz_atoms.DensityCompact
}

// SetStateValue updates a reactive state value in-place and triggers a redraw.
func (st *DocumentIRCardState) SetStateValue(id string, value any) {
	if st == nil || strings.TrimSpace(id) == "" {
		return
	}
	st.ensureSignals()
	st.mu.Lock()
	st.state[id] = value
	cb := st.OnStateChange
	st.mu.Unlock()
	st.Rev.Set(st.Rev.Peek() + 1)
	if cb != nil {
		cb(id, value)
	}
}

// GetStateValue returns a reactive state value from local state or doc.StateDecls.
func (st *DocumentIRCardState) GetStateValue(id string) (any, bool) {
	if st == nil || strings.TrimSpace(id) == "" {
		return nil, false
	}
	st.mu.RLock()
	defer st.mu.RUnlock()
	if v, ok := st.state[id]; ok {
		return v, true
	}
	if st.Doc != nil {
		for _, decl := range st.Doc.StateDecls {
			if decl.ID == id {
				return decl.Value, true
			}
		}
	}
	return nil, false
}

// ExtractDocumentIR extracts a compiled ir.DocumentIR from a Chat DraftWidget when
// Component is "asterviz"/"document_ir" or when ResultJSON/InputJSON carries a
// DocumentIR envelope ("kind":"document_ir", "document_ir", "ir", or "root"+"nodes").
func ExtractDocumentIR(w *asternous.DraftWidget) *ir.DocumentIR {
	if w == nil {
		return nil
	}
	comp := strings.ToLower(strings.TrimSpace(w.Component))
	forceIR := comp == "asterviz" || comp == "document_ir"
	for _, raw := range []json.RawMessage{w.ResultJSON, w.InputJSON} {
		if doc := decodeDocumentIRPayload(raw, forceIR); doc != nil {
			return doc
		}
	}
	return nil
}

func decodeDocumentIRPayload(raw json.RawMessage, forceIR bool) *ir.DocumentIR {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed[0] != '{' {
		return nil
	}
	var env map[string]json.RawMessage
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil
	}
	// Check explicit wrapper keys first.
	for _, key := range []string{"document_ir", "ir"} {
		if nested, ok := env[key]; ok && len(nested) > 0 {
			if doc := decodeDirectDocumentIR(nested); doc != nil {
				return doc
			}
		}
	}
	// Check if raw object itself looks like a DocumentIR.
	if !forceIR {
		kindMatch := false
		if kRaw, ok := env["kind"]; ok {
			var k string
			if json.Unmarshal(kRaw, &k) == nil && strings.EqualFold(strings.TrimSpace(k), "document_ir") {
				kindMatch = true
			}
		}
		_, hasNodes := env["nodes"]
		_, hasViews := env["views"]
		_, hasRoot := env["root"]
		if !kindMatch && !(hasNodes && hasRoot) && !(hasNodes && hasViews) {
			return nil
		}
	}
	return decodeDirectDocumentIR(raw)
}

func decodeDirectDocumentIR(raw json.RawMessage) *ir.DocumentIR {
	var doc ir.DocumentIR
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	if strings.TrimSpace(doc.Root) == "" || len(doc.Nodes) == 0 {
		return nil
	}
	if doc.Nodes[doc.Root] == nil {
		return nil
	}
	return &doc
}

type chatAtomReader struct {
	st *DocumentIRCardState
}

func (r chatAtomReader) GetState(id string) (any, bool) {
	if r.st == nil {
		return nil, false
	}
	return r.st.GetStateValue(id)
}

func (r chatAtomReader) GetDerived(id string) (any, bool) {
	if r.st == nil || r.st.Doc == nil {
		return nil, false
	}
	for _, d := range r.st.Doc.DerivedDecls {
		if d.ID == id {
			return d.Expr, true
		}
	}
	return nil, false
}

func (r chatAtomReader) ReadDoc(_ string) (any, bool) {
	return nil, false
}

func (r chatAtomReader) Diagnostics() []string {
	return nil
}

type chatAtomHost struct {
	st     *DocumentIRCardState
	mobile bool
}

func (h chatAtomHost) DispatchAction(actionID string, payload map[string]any) {
	if h.st == nil {
		return
	}
	h.st.ensureSignals()
	h.st.mu.Lock()
	h.st.LastAction = actionID
	cb := h.st.OnAction
	h.st.mu.Unlock()

	switch strings.ToLower(strings.TrimSpace(actionID)) {
	case "toggle_expand", "view.toggle_expand":
		h.st.Expanded.Set(!h.st.Expanded.Peek())
	case "expand", "view.expand":
		h.st.Expanded.Set(true)
	case "collapse", "view.collapse":
		h.st.Expanded.Set(false)
	}
	if cb != nil {
		cb(actionID, payload)
	}
	h.st.Rev.Set(h.st.Rev.Peek() + 1)
}

func (h chatAtomHost) SetState(stateID string, value any) {
	if h.st == nil {
		return
	}
	h.st.SetStateValue(stateID, value)
}

func (h chatAtomHost) DragHooks(bindingRef string) interact.DragHooks[float64] {
	key := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(bindingRef), "$state."), "state.")
	return interact.DragHooks[float64]{
		OnPreview: func(current float64) {
			if h.st != nil && key != "" {
				h.st.SetStateValue(key, current)
			}
		},
		OnCommit: func(_, final float64) {
			if h.st != nil && key != "" {
				h.st.SetStateValue(key, final)
			}
		},
	}
}

func (h chatAtomHost) Controller() *interact.SessionController {
	if h.st == nil {
		return nil
	}
	h.st.ensureSignals()
	h.st.mu.RLock()
	defer h.st.mu.RUnlock()
	return h.st.ctrl
}

func (h chatAtomHost) RenderL3Block(blockID, blockKind string, ctx asterviz_atoms.RenderCtx) ui.Element {
	if h.st == nil {
		return ui.Element{}
	}
	norm := strings.ToLower(strings.TrimSpace(blockKind))
	h.st.mu.RLock()
	custom := h.st.l3Renderers[norm]
	h.st.mu.RUnlock()
	if custom != nil {
		return custom(blockID, blockKind, ctx)
	}

	compact := ctx.Density == asterviz_atoms.DensityCompact || ctx.Density == asterviz_atoms.DensityChip
	title := blockID
	if ctx.Doc != nil && ctx.Doc.Nodes[blockID] != nil && strings.TrimSpace(ctx.Doc.Nodes[blockID].Title) != "" {
		title = ctx.Doc.Nodes[blockID].Title
	}
	switch norm {
	case "serial_dilution", "sc-13":
		h.st.mu.Lock()
		if h.st.serialStates == nil {
			h.st.serialStates = map[string]*vizui.SerialDilutionBlockState{}
		}
		sd := h.st.serialStates[blockID]
		if sd == nil {
			sd = vizui.NewSerialDilutionBlockState(title, 100, 2, 6, 200)
			h.st.serialStates[blockID] = sd
		}
		h.st.mu.Unlock()
		sd.Compact = compact
		sd.Expanded = h.st.Expanded
		return vizui.RenderSerialDilutionBlock(ctx.Tok, sd, h.mobile)
	case "cell_seeding", "seeding", "sc-14":
		h.st.mu.Lock()
		if h.st.seedStates == nil {
			h.st.seedStates = map[string]*vizui.CellSeedingBlockState{}
		}
		cs := h.st.seedStates[blockID]
		h.st.mu.Unlock()
		if cs != nil {
			cs.Compact = compact
			cs.Expanded = h.st.Expanded
			return vizui.RenderCellSeedingBlock(ctx.Tok, cs, h.mobile)
		}
	case "ratio_prep", "ratio_dilution", "sc-11":
		h.st.mu.Lock()
		if h.st.ratioStates == nil {
			h.st.ratioStates = map[string]*vizui.RatioPrepBlockState{}
		}
		rp := h.st.ratioStates[blockID]
		h.st.mu.Unlock()
		if rp != nil {
			rp.Compact = compact
			rp.Expanded = h.st.Expanded
			return vizui.RenderRatioPrepBlock(ctx.Tok, rp, h.mobile)
		}
	case "standard_curve", "sc-25":
		h.st.mu.Lock()
		if h.st.curveStates == nil {
			h.st.curveStates = map[string]*vizui.StandardCurveBlockState{}
		}
		sc := h.st.curveStates[blockID]
		h.st.mu.Unlock()
		if sc != nil {
			sc.Compact = compact
			sc.Expanded = h.st.Expanded
			return vizui.RenderStandardCurveBlock(ctx.Tok, sc, h.mobile)
		}
	case "dose_response", "sc-26":
		h.st.mu.Lock()
		if h.st.doseStates == nil {
			h.st.doseStates = map[string]*vizui.DoseResponseBlockState{}
		}
		dr := h.st.doseStates[blockID]
		h.st.mu.Unlock()
		if dr != nil {
			dr.Compact = compact
			dr.Expanded = h.st.Expanded
			return vizui.RenderDoseResponseBlock(ctx.Tok, dr, h.mobile)
		}
	case "plate", "plate_heatmap", "sc-24":
		h.st.mu.Lock()
		if h.st.heatStates == nil {
			h.st.heatStates = map[string]*vizui.PlateHeatmapState{}
		}
		hm := h.st.heatStates[blockID]
		if hm == nil {
			hm = vizui.NewPlateHeatmapState(blockID, title, 96, "", "")
			hm.ReadOnly = true
			h.st.heatStates[blockID] = hm
		}
		h.st.mu.Unlock()
		return vizui.RenderPlateHeatmap(ctx.Tok, hm, h.mobile)
	}
	return ui.Element{}
}

// RenderDocumentIRBody renders st.Doc via asterviz_atoms.RenderDocumentIR without outer card chrome,
// suitable for embedding inside DraftWidgetCard.
func RenderDocumentIRBody(tok tokens.Tokens, st *DocumentIRCardState, mobile bool, headerExtra func()) ui.Element {
	if st == nil || st.Doc == nil {
		return ui.Column()
	}
	st.ensureSignals()
	density := st.Density()
	reader := chatAtomReader{st: st}
	host := chatAtomHost{st: st, mobile: mobile}
	return ui.Column().Key("doc-ir-body:"+st.DraftID).Style(
		s.Width(s.Fill),
		s.Gap(float32(tok.Spacing8)),
	).Children(func() {
		if headerExtra != nil {
			ui.Row().Style(
				s.Width(s.Fill),
				s.Wrap(true),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(float32(tok.Spacing8)),
			).Children(func() {
				title := strings.TrimSpace(st.Title)
				if title == "" {
					title = strings.TrimSpace(st.Doc.Title)
				}
				if title != "" {
					ui.Text(title).Style(
						s.FontSize(float32(tok.TextData)),
						s.FontWeight(s.Semibold),
						s.TextColor(tok.Text),
						s.SingleLine(true),
						s.Ellipsis("…"),
					)
				}
				ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8)), s.NoShrink(true)).Children(headerExtra)
			})
		}
		el := asterviz_atoms.RenderDocumentIR(
			st.Doc,
			tok,
			reader,
			host,
			asterviz_atoms.WithDensity(density),
			asterviz_atoms.WithSurfaceDepth(1),
		)
		el.Style(
			s.BorderWidth(0),
			s.Background(s.Transparent),
			s.Padding(0),
			s.Radius(0),
		)
	})
}

// RenderDocumentIRCard renders a standalone Chat card for a compiled ir.DocumentIR
// defaulting to DensityCompact with a calm "展开视图 ▾" / "收起视图 ▴" toggle.
func RenderDocumentIRCard(tok tokens.Tokens, st *DocumentIRCardState, mobile bool) ui.Element {
	if st == nil || st.Doc == nil {
		return ui.Column()
	}
	st.ensureSignals()
	return ui.Column().Key("doc-ir-card:"+st.DraftID).Style(
		craft.ElevationStyle(tok, craft.LevelCard),
		s.Width(s.Fill),
		s.Padding(float32(tok.Spacing12)),
		s.Gap(float32(tok.Spacing8)),
	).Children(func() {
		ui.Dynamic(func() {
			_ = st.Rev.Get()
			RenderDocumentIRBody(tok, st, mobile, nil)
			ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(tok.HairlineDivider))
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Justify(s.SpaceBetween), s.Gap(float32(tok.Spacing8))).Children(func() {
				renderCalmExpandToggle(tok, st.Expanded, "展开视图 ▾", "收起视图 ▴", "切换视图密度", mobile)
			})
		})
	})
}

func renderCalmExpandToggle(tok tokens.Tokens, expanded *ui.Signal[bool], expandLabel, collapseLabel, ariaLabel string, mobile bool) ui.Element {
	touchH := float32(tok.ButtonHeight)
	if mobile && float32(tok.Spacing48) > touchH {
		touchH = float32(tok.Spacing48) - float32(tok.Spacing4)
	}
	return ui.ButtonBase().
		Label(ariaLabel).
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
				if expanded.Get() {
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
				if expanded.Get() {
					return collapseLabel
				}
				return expandLabel
			}).Style(
				s.FontSize(float32(tok.TextMeta)),
				s.FontWeight(s.Medium),
				s.Dynamic(func() s.Attr {
					if expanded.Get() {
						return s.TextColor(tok.Text)
					}
					return s.TextColor(tok.TextMuted)
				}),
				s.SingleLine(true),
			)
		}).
		OnClick(func() {
			expanded.Set(!expanded.Peek())
		})
}
