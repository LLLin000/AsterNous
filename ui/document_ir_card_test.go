package ui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/LLLin000/AsterCore/asterviz/ir"
	"github.com/LLLin000/AsterCore/vizui/asterviz_atoms"
	"github.com/LLLin000/AsterUI/tokens"
	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/aci"
)

func buildChatSampleDocumentIR() *ir.DocumentIR {
	minVal := 1.0
	maxVal := 100.0
	stepVal := 1.0
	return &ir.DocumentIR{
		SchemaVersion: ir.SchemaVersionV1,
		ID:            "chat-sample-ir",
		Title:         "Gradient Prep Summary",
		Root:          "root_card",
		StateDecls: []ir.StateDecl{
			{ID: "top_conc", Type: ir.StateNumber, Value: 50.0, Min: &minVal, Max: &maxVal, Step: &stepVal, Unit: "uM"},
		},
		Nodes: map[string]*ir.ComponentInstance{
			"root_card": {
				ID:    "root_card",
				DefID: "card",
				Title: "Dose Plan Overview",
				SlotChildren: map[string][]string{
					"children": {"metrics_row", "conc_callout", "l3_serial"},
				},
			},
			"metrics_row": {
				ID:    "metrics_row",
				DefID: "row",
				SlotChildren: map[string][]string{
					"children": {"m_conc", "m_steps"},
				},
			},
			"m_conc": {
				ID:       "m_conc",
				DefID:    "metric",
				Props:    map[string]any{"label": "Top Conc", "unit": "uM"},
				Bindings: map[string]string{"value": "$state.top_conc"},
			},
			"m_steps": {
				ID:    "m_steps",
				DefID: "metric",
				Props: map[string]any{"label": "Steps", "value": 6},
			},
			"conc_callout": {
				ID:    "conc_callout",
				DefID: "callout",
				Props: map[string]any{"title": "Pipetting Note", "text": "Mix gently before each serial transfer."},
			},
			"l3_serial": {
				ID:    "l3_serial",
				DefID: "block_ref",
				Title: "Drug Serial Dilution",
				Props: map[string]any{"block_id": "blk-sd-1", "block_kind": "serial_dilution"},
			},
		},
	}
}

func TestDocumentIRCardRendersLightDarkAndTogglesDensity(t *testing.T) {
	irDoc := buildChatSampleDocumentIR()
	rawIR, err := json.Marshal(irDoc)
	if err != nil {
		t.Fatal(err)
	}
	dw := &asternous.DraftWidget{
		DraftID:    "draft-ir-1",
		Component:  "asterviz",
		Title:      "Dynamic AsterViz Plan",
		Status:     aci.StatusDraft,
		ResultJSON: rawIR,
	}

	got := ExtractDocumentIR(dw)
	if got == nil || got.Root != "root_card" {
		t.Fatalf("ExtractDocumentIR failed: %+v", got)
	}

	// Also verify auto-detection via JSON envelope even when Component is omitted.
	envRaw, _ := json.Marshal(map[string]any{"kind": "document_ir", "document_ir": irDoc})
	dwEnv := &asternous.DraftWidget{DraftID: "draft-ir-env", ResultJSON: envRaw}
	if ExtractDocumentIR(dwEnv) == nil {
		t.Fatal("expected ExtractDocumentIR to detect kind=document_ir envelope")
	}

	for _, tc := range []struct {
		name string
		tok  tokens.Tokens
		dark bool
	}{
		{"Light", tokens.LightTokens(), false},
		{"Dark", tokens.DarkTokens(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			card := NewDraftWidgetCardState(dw)
			if card.docIR == nil {
				t.Fatal("expected DraftWidgetCardState to hydrate docIR before legacy switch")
			}
			if card.docIR.Density() != asterviz_atoms.DensityCompact {
				t.Fatalf("expected default density Compact, got %v", card.docIR.Density())
			}

			var lastAct string
			var lastState any
			card.docIR.OnAction = func(id string, _ map[string]any) { lastAct = id }
			card.docIR.OnStateChange = func(_ string, val any) { lastState = val }

			host := chatAtomHost{st: card.docIR}
			host.SetState("top_conc", 75.0)
			if lastState != 75.0 {
				t.Fatalf("expected SetState callback 75.0, got %v", lastState)
			}
			host.DispatchAction("custom.ping", nil)
			if lastAct != "custom.ping" {
				t.Fatalf("expected DispatchAction callback custom.ping, got %q", lastAct)
			}

			tt := ui.NewTesterWith(func() {
				RenderDraftWidgetCard(tc.tok, card, false)
			}, 760, 720, ui.TesterOptions{Dark: tc.dark})
			tt.Frame()

			textsCompact := strings.Join(tt.Texts(), "\n")
			if !strings.Contains(textsCompact, "展开视图 ▾") {
				t.Fatalf("missing compact toggle '展开视图 ▾' in:\n%s", textsCompact)
			}
			if !strings.Contains(textsCompact, "Dose Plan Overview") {
				t.Fatalf("missing DocumentIR root title in:\n%s", textsCompact)
			}
			if !strings.Contains(textsCompact, "75") {
				t.Fatalf("expected live bound state value 75 in:\n%s", textsCompact)
			}

			// Toggle to DensityBody via calm button.
			if err := tt.Click("展开视图 ▾"); err != nil {
				t.Fatalf("failed to click 展开视图 ▾: %v", err)
			}
			tt.Frame()
			if card.docIR.Density() != asterviz_atoms.DensityBody {
				t.Fatalf("expected density Body after expand, got %v", card.docIR.Density())
			}
			textsBody := strings.Join(tt.Texts(), "\n")
			if !strings.Contains(textsBody, "收起视图 ▴") {
				t.Fatalf("missing expanded toggle '收起视图 ▴' in:\n%s", textsBody)
			}
			if !strings.Contains(textsBody, "Mix gently before each serial transfer.") {
				t.Fatalf("expected Body-density callout body after expand in:\n%s", textsBody)
			}
		})
	}
}

func TestSC24PlateHeatmapDefaultsCompactAndToggles(t *testing.T) {
	v1 := 0.25
	v2 := 1.75
	inJSON, _ := json.Marshal(aci.AnalyzeReadoutReq{
		PlateID:     "plate-hm-1",
		Kind:        "plate_heatmap",
		ValueColumn: "OD450",
		Cells: []aci.ReadoutCellInput{
			{Well: "A1", Group: "Ctrl", SampleID: "S1", Value: &v1, Status: "ok"},
			{Well: "A2", Group: "Drug", SampleID: "S2", Value: &v2, Status: "ok"},
		},
	})
	resJSON, _ := json.Marshal(map[string]any{"kind": "plate_heatmap"})
	dw := &asternous.DraftWidget{
		DraftID:    "draft-sc24-1",
		Component:  "SC-24",
		Title:      "ELISA OD450 Heatmap (SC-24)",
		Status:     aci.StatusDraft,
		InputJSON:  inJSON,
		ResultJSON: resJSON,
	}
	card := NewDraftWidgetCardState(dw)
	tok := tokens.LightTokens()
	tt := ui.NewTesterWith(func() {
		RenderDraftWidgetCard(tok, card, false)
	}, 900, 800, ui.TesterOptions{})
	tt.Frame()

	if card.Expanded.Get() {
		t.Fatal("SC-24 must default to Compact (Expanded=false) in Chat")
	}
	textsCompact := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(textsCompact, "展开热图 ▾") {
		t.Fatalf("SC-24 compact state missing '展开热图 ▾':\n%s", textsCompact)
	}
	if !strings.Contains(textsCompact, "ok 2") {
		t.Fatalf("SC-24 compact summary missing count 'ok 2':\n%s", textsCompact)
	}
	// Full heatmap layer toggle pill must NOT blast into Chat when collapsed.
	if strings.Contains(textsCompact, "读数热图") || strings.Contains(textsCompact, "分组排布") {
		t.Fatalf("SC-24 compact view must not render full expanded heatmap controls:\n%s", textsCompact)
	}

	if err := tt.Click("展开热图 ▾"); err != nil {
		t.Fatalf("failed to click 展开热图 ▾: %v", err)
	}
	tt.Frame()
	if !card.Expanded.Get() {
		t.Fatal("expected SC-24 Expanded=true after clicking 展开热图 ▾")
	}
	textsExpanded := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(textsExpanded, "收起热图 ▴") || !strings.Contains(textsExpanded, "读数热图") {
		t.Fatalf("SC-24 expanded view missing toggle or full heatmap controls:\n%s", textsExpanded)
	}
}
