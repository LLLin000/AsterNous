package ui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/aci"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func sha256FileHex(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func setupB4DraftFixture(t *testing.T) (vault string, docPath string, svc *aci.Service, store *ChatStore, drainBus func(minCards int)) {
	t.Helper()
	vault = t.TempDir()
	docPath = filepath.Join(vault, "b4-chat-drafts.asterml")
	initial := "---\nasterml: \"2.1\"\nkind: experiment\nid: exp-b4\ntitle: B4 Shared VizUI Drafts\n---\n\n#@ 1. Setup {#s1}\n\nInitial step body.\n"
	if err := os.WriteFile(docPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}
	doc, err := tx.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatal(err)
	}
	gate := tx.NewHarnessGate(vault, func(string) bool { return true })
	drafts, err := aci.OpenDraftStore(vault, "b4-test")
	if err != nil {
		t.Fatal(err)
	}
	bus := control.NewEventBus()
	store = NewChatStore()
	turn := store.BeginUserTurn("Run trial calculations without altering the protocol until I confirm.", "turn-b4-1")
	turn.Text.Set("Generated interactive trial cards. Adjust parameters locally or click **确认写入文档** to apply.")
	turn.Done.Set(true)

	hooks := &aci.TelemetryHooks{
		Bus: bus,
		ActiveTurn: func() (string, string) {
			return "b4-test", turn.ID
		},
	}
	svc = aci.NewService(aci.Config{
		Host:   asternous.NewAsterCoreHost(doc, gate),
		Doc:    doc,
		Gate:   gate,
		Drafts: drafts,
		OnDraftUpdated: func(w *aci.DraftWidget) {
			hooks.PublishDraftWidget(w)
		},
	})
	store.OnPatchDraftWidget = func(draftID string, patch map[string]any) (*asternous.DraftWidget, error) {
		return svc.RecomputeDraftWidget(draftID, patch)
	}
	store.OnCommitDraftWidget = func(draftID string) (asternous.ACIResponse, error) {
		return svc.CommitDraftWidget(context.Background(), draftID, ""), nil
	}
	var postMu sync.Mutex
	var pending []func()
	postFn := func(fn func()) {
		postMu.Lock()
		pending = append(pending, fn)
		postMu.Unlock()
	}
	unsub := store.BindBus(bus, postFn)
	t.Cleanup(func() {
		unsub()
		bus.Close()
	})
	drainBus = func(minCards int) {
		dl := time.Now().Add(2 * time.Second)
		for time.Now().Before(dl) {
			postMu.Lock()
			batch := pending
			pending = nil
			postMu.Unlock()
			for _, fn := range batch {
				fn()
			}
			store.mu.Lock()
			n := len(store.draftCards)
			store.mu.Unlock()
			if n >= minCards && len(batch) == 0 {
				time.Sleep(15 * time.Millisecond)
				postMu.Lock()
				rem := len(pending)
				postMu.Unlock()
				if rem == 0 {
					return
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return vault, docPath, svc, store, drainBus
}

func TestDraftWidgetCardRenderPatchAndCommit(t *testing.T) {
	ctx := context.Background()
	_, docPath, svc, store, drainBus := setupB4DraftFixture(t)
	hashBefore := sha256FileHex(t, docPath)

	// 1. Create drafts for SC-14, SC-11, SC-13, SC-25, SC-26, SC-24.
	rSeed := svc.CalculateSeeding(ctx, aci.CalculateSeedingReq{
		Title:              "HeLa 96-well Seeding",
		TargetCellsPerWell: 5000,
		VolumePerWellUL:    100,
		TargetWellCount:    24,
		OveragePct:         10,
		SquareCounts:       []int{45, 50, 48, 49},
		DilutionFactor:     2,
	})
	if !rSeed.OK || rSeed.DraftWidget == nil {
		t.Fatalf("CalculateSeeding failed: %+v", rSeed)
	}

	rRatio := svc.PrepareSolution(ctx, aci.PrepareSolutionReq{
		Title:             "Anti-Ki67 Primary Ab",
		Mode:              "ratio_dilution",
		StockName:         "Primary Ab Stock",
		DiluentName:       "1% BSA/PBS",
		RatioDenom:        200,
		VolumePerTargetUL: 100,
		TargetCount:       24,
		OveragePct:        10,
	})
	if !rRatio.OK || rRatio.DraftWidget == nil {
		t.Fatalf("PrepareSolution failed: %+v", rRatio)
	}

	rSerial := svc.SerialDilution(ctx, aci.SerialDilutionReq{
		Title:                      "BSA 2-fold Standard Series",
		TopConcentration:           2000,
		ConcentrationUnit:          "ug/mL",
		DilutionFactor:             2,
		Steps:                      6,
		VolumePerWellUL:            150,
		ReplicatesPerConcentration: 1,
		DeadVolumePerStepUL:        20,
	})
	if !rSerial.OK || rSerial.DraftWidget == nil {
		t.Fatalf("SerialDilution failed: %+v", rSerial)
	}

	rCurve := svc.FitStandardCurve(ctx, aci.FitStandardCurveReq{
		Title:       "BCA Protein Calibration",
		Model:       "ols",
		ConcUnit:    "ug/mL",
		SignalLabel: "OD562",
		Standards: []aci.StandardPointInput{
			{Conc: 0, Signal: 0.05},
			{Conc: 125, Signal: 0.19},
			{Conc: 250, Signal: 0.34},
			{Conc: 500, Signal: 0.62},
			{Conc: 1000, Signal: 1.18},
		},
		Unknowns: []aci.UnknownSampleReq{
			{SampleID: "Sample-A", Signal: 0.48},
		},
	})
	if !rCurve.OK || rCurve.DraftWidget == nil {
		t.Fatalf("FitStandardCurve failed: %+v", rCurve)
	}

	rDose := svc.AnalyzeReadout(ctx, aci.AnalyzeReadoutReq{
		Title:    "Drug-X Viability Curve",
		Kind:     "dose_response",
		DoseUnit: "uM",
		Group:    "Drug-X",
		DosePoints: []aci.DosePointInput{
			{Dose: 0.01, Response: 98},
			{Dose: 0.1, Response: 84},
			{Dose: 1.0, Response: 51},
			{Dose: 10.0, Response: 19},
			{Dose: 100.0, Response: 6},
		},
	})
	if !rDose.OK || rDose.DraftWidget == nil {
		t.Fatalf("AnalyzeReadout dose_response failed: %+v", rDose)
	}

	v1, v2, v3 := 1.02, 0.48, 0.06
	rHm := svc.AnalyzeReadout(ctx, aci.AnalyzeReadoutReq{
		Title:       "Plate-1 OD450 Heatmap",
		Kind:        "plate_heatmap",
		ValueColumn: "OD450",
		Cells: []aci.ReadoutCellInput{
			{Well: "A1", Group: "Ctrl", Value: &v1, Status: "raw"},
			{Well: "A2", Group: "Treat", Value: &v2, Status: "raw"},
			{Well: "A3", Group: "Blank", Value: &v3, Status: "raw"},
			{Well: "A4", Group: "Treat", Status: "excluded"},
		},
	})
	if !rHm.OK || rHm.DraftWidget == nil {
		t.Fatalf("AnalyzeReadout plate_heatmap failed: %+v", rHm)
	}

	// Render Chat synchronously after draining queued bus updates onto test goroutine.
	drainBus(6)
	store.mu.Lock()
	cardCount := len(store.draftCards)
	store.mu.Unlock()
	if cardCount != 6 {
		t.Fatalf("expected 6 hydrated draft cards in ChatStore, got %d", cardCount)
	}

	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 1200, 1800, ui.TesterOptions{})
	tt.Frame()

	if !tt.HasText("试算草案 · 未写入文档") {
		t.Fatalf("expected draft scope badge in Chat render, texts=%v", tt.Texts())
	}
	if !tt.HasText("确认写入文档") {
		t.Fatalf("expected commit CTA in Chat render, texts=%v", tt.Texts())
	}

	// Patch SC-11 and SC-25 with 0 LLM calls and verify formal .asterml stays untouched!
	patchedRatio, err := store.OnPatchDraftWidget(rRatio.DraftWidget.DraftID, map[string]any{
		"ratio_denom": float64(100),
	})
	if err != nil || patchedRatio == nil {
		t.Fatalf("OnPatchDraftWidget SC-11 failed: %v", err)
	}
	patchedCurve, err := store.OnPatchDraftWidget(rCurve.DraftWidget.DraftID, map[string]any{
		"model": "wls_1_x",
	})
	if err != nil || patchedCurve == nil {
		t.Fatalf("OnPatchDraftWidget SC-25 failed: %v", err)
	}
	var curveRes struct {
		Fit struct {
			Model string `json:"Model"`
		} `json:"fit"`
	}
	if err := json.Unmarshal(patchedCurve.ResultJSON, &curveRes); err != nil || curveRes.Fit.Model != "wls_1_x" {
		t.Fatalf("expected patched SC-25 model=wls_1_x, got %s (err=%v)", string(patchedCurve.ResultJSON), err)
	}

	// Verify formal .asterml is still byte-for-byte identical before commit!
	if hashAfterPatch := sha256FileHex(t, docPath); hashAfterPatch != hashBefore {
		t.Fatalf("formal .asterml changed before explicit user commit! before=%s after=%s", hashBefore, hashAfterPatch)
	}

	// Click "确认写入文档" on a focused single-card store so the button sits cleanly inside the viewport.
	_, docPathSingle, svcSingle, storeSingle, drainSingle := setupB4DraftFixture(t)
	singleHashBefore := sha256FileHex(t, docPathSingle)
	rSingle := svcSingle.PrepareSolution(ctx, aci.PrepareSolutionReq{
		Title:             "Single Card Explicit Commit",
		Mode:              "ratio_dilution",
		StockName:         "Ab",
		DiluentName:       "PBS",
		RatioDenom:        100,
		VolumePerTargetUL: 100,
		TargetCount:       12,
		OveragePct:        10,
	})
	if !rSingle.OK || rSingle.DraftWidget == nil {
		t.Fatalf("single PrepareSolution failed: %+v", rSingle)
	}
	drainSingle(1)
	ttSingle := ui.NewTesterWith(func() {
		RenderChat(storeSingle, ChatCallbacks{StaticOrb: true})
	}, 1000, 900, ui.TesterOptions{})
	ttSingle.Frame()
	if err := ttSingle.Click("确认写入文档"); err != nil {
		t.Fatalf("click commit CTA failed: %v", err)
	}
	drainSingle(1)
	ttSingle.Frame()

	if hashAfterCommit := sha256FileHex(t, docPathSingle); hashAfterCommit == singleHashBefore {
		t.Fatal("expected formal .asterml SHA-256 to change after explicit user confirmation")
	}
	docBytes, _ := os.ReadFile(docPathSingle)
	if !strings.Contains(string(docBytes), "kind: calculator") {
		t.Fatalf("expected committed calculator block in formal .asterml:\n%s", string(docBytes))
	}
	if !ttSingle.HasText("已写入正式文档") {
		t.Fatalf("expected committed scope badge after confirmation, texts=%v", ttSingle.Texts())
	}
	if ttSingle.HasText("SC-11") || ttSingle.HasText("blk-calculator") {
		t.Fatalf("expected internal component/module IDs hidden in default user mode, texts=%v", ttSingle.Texts())
	}
	storeSingle.DebugMode.Set(true)
	ttSingle.Frame()
	if !ttSingle.HasText("SC-11") {
		t.Fatalf("expected debug mode to surface component metadata, texts=%v", ttSingle.Texts())
	}
}

func TestExportB4DraftWidgetScreenshots(t *testing.T) {
	outDir := os.Getenv("ASTERNOUS_EXPORT_B4_SHOTS")
	if outDir == "" {
		t.Skip("ASTERNOUS_EXPORT_B4_SHOTS not set")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", outDir, err)
	}

	renderShot := func(filename string, w, h float32, dark, mobile bool) {
		t.Helper()
		ctx := context.Background()
		_, _, svc, store, drainBus := setupB4DraftFixture(t)
		store.MobilePreview.Set(mobile)

		// Include both an uncommitted trial draft (SC-11) and a committed card (SC-14),
		// plus SC-13 & SC-25 in desktop shots so every shared vizui widget is inspected.
		rRatio := svc.PrepareSolution(ctx, aci.PrepareSolutionReq{
			Title:             "Anti-Ki67 Primary Ab (1:200)",
			Mode:              "ratio_dilution",
			StockName:         "Primary Ab Stock",
			DiluentName:       "1% BSA/PBS",
			RatioDenom:        200,
			VolumePerTargetUL: 100,
			TargetCount:       24,
			OveragePct:        10,
		})
		rSeed := svc.CalculateSeeding(ctx, aci.CalculateSeedingReq{
			Title:              "HeLa 96-well Seeding",
			TargetCellsPerWell: 5000,
			VolumePerWellUL:    100,
			TargetWellCount:    24,
			OveragePct:         10,
			SquareCounts:       []int{45, 50, 48, 49},
			DilutionFactor:     2,
		})
		if rSeed.DraftWidget == nil {
			t.Fatal("missing rSeed draft widget")
		}
		cResp, cerr := store.OnCommitDraftWidget(rSeed.DraftWidget.DraftID)
		if cerr != nil || !cResp.OK {
			t.Fatalf("OnCommitDraftWidget(SC-14) failed: resp=%+v errDetail=%+v err=%v", cResp, cResp.Error, cerr)
		}
		_ = svc.SerialDilution(ctx, aci.SerialDilutionReq{
			Title:                      "BSA 2-fold Standard Series",
			TopConcentration:           2000,
			ConcentrationUnit:          "ug/mL",
			DilutionFactor:             2,
			Steps:                      6,
			VolumePerWellUL:            150,
			ReplicatesPerConcentration: 1,
			DeadVolumePerStepUL:        20,
		})
		if rRatio.DraftWidget == nil {
			t.Fatal("missing rRatio draft widget")
		}

		drainBus(3)

		tt := ui.NewTesterWith(func() {
			RenderChat(store, ChatCallbacks{StaticOrb: true})
		}, w, h, ui.TesterOptions{Dark: dark})
		tt.Advance(250 * time.Millisecond)

		img := tt.Image()
		if img == nil {
			t.Fatalf("nil image for %s", filename)
		}
		dest := filepath.Join(outDir, filename)
		f, err := os.Create(dest)
		if err != nil {
			t.Fatalf("create %s: %v", dest, err)
		}
		if err := png.Encode(f, img); err != nil {
			_ = f.Close()
			t.Fatalf("encode %s: %v", dest, err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close %s: %v", dest, err)
		}
		b := img.Bounds()
		t.Logf("exported %s (%dx%d)", dest, b.Dx(), b.Dy())
	}

	renderShot("b4_chat_drafts_desktop_1200x820.png", 1200, 820, false, false)
	renderShot("b4_chat_drafts_desktop_dark_1200x820.png", 1200, 820, true, false)
	renderShot("b4_chat_drafts_mobile_402x874.png", 402, 874, false, true)
}
