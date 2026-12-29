package ui

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LLLin000/AsterCore/mermaid"
	"github.com/LLLin000/AsterUI/tokens"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/AsterNous/pkg/control"
)

func newMermaidTurnStore(turnID, md string) *ChatStore {
	store := NewChatStore()
	store.BeginUserTurn("画出实验流程图", turnID)
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTextDelta,
		TurnID: turnID,
		Text:   md,
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTurnCompleted,
		TurnID: turnID,
	})
	return store
}

func saveOptionalMermaidShot(img image.Image, name string) {
	if img == nil {
		return
	}
	dir := strings.TrimSpace(os.Getenv("ASTERLAB_VERIFY_SHOT_DIR"))
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	if f, err := os.Create(filepath.Join(dir, name)); err == nil {
		_ = png.Encode(f, img)
		_ = f.Close()
	}
}

func TestMermaidChat_NarrowDrawerAutoFlipAndWideTabChat(t *testing.T) {
	md := strings.Join([]string{
		"以下是实验主流程示意：",
		"",
		"```mermaid",
		"flowchart LR",
		`  A["样本采集"] --> B["质控筛选"]`,
		`  B --> C["上机检测"]`,
		"```",
	}, "\n")

	// 1. Narrow 360px right drawer triggers Pele-style AutoDirection (LR -> TD).
	narrowStore := newMermaidTurnStore("turn-mmd-narrow", md)
	ttNarrow := ui.NewTesterWith(func() {
		RenderChat(narrowStore, ChatCallbacks{
			StaticOrb:             true,
			MermaidContainerWidth: 360,
		})
	}, 360, 720, ui.TesterOptions{Dark: false})
	defer ttNarrow.Close()
	ttNarrow.Advance(500 * time.Millisecond)
	ttNarrow.Frame()
	ttNarrow.Frame()

	if !ttNarrow.HasText("流程图") {
		t.Fatalf("expected Mermaid card header '流程图' in 360px drawer, texts=%v", ttNarrow.Texts())
	}
	if !ttNarrow.HasText("锁定横向") {
		t.Fatalf("expected AutoDirection flip indicator/toggle '锁定横向' in 360px drawer, texts=%v", ttNarrow.Texts())
	}
	saveOptionalMermaidShot(ttNarrow.Image(), "nous_mermaid_drawer_360_light.png")

	// 2. Wide 1100px TabChat keeps horizontal LR without forcing vertical flip.
	wideStore := newMermaidTurnStore("turn-mmd-wide", md)
	ttWide := ui.NewTesterWith(func() {
		RenderChat(wideStore, ChatCallbacks{
			StaticOrb: true,
		})
	}, 1100, 720, ui.TesterOptions{Dark: false})
	defer ttWide.Close()
	ttWide.Advance(500 * time.Millisecond)
	ttWide.Frame()
	ttWide.Frame()

	if !ttWide.HasText("流程图") {
		t.Fatalf("expected Mermaid card header '流程图' in 1100px TabChat, texts=%v", ttWide.Texts())
	}
	if ttWide.HasText("锁定横向") {
		t.Fatalf("wide 1100px TabChat should stay LR without auto-flip toggle, texts=%v", ttWide.Texts())
	}
	saveOptionalMermaidShot(ttWide.Image(), "nous_mermaid_tabchat_1100_light.png")
}

func TestMermaidChat_ThemesAndInsertExpandAndErrorFallback(t *testing.T) {
	prevPreset, prevGlass := tokens.ActiveLook()
	defer tokens.SetActiveLook(prevPreset, prevGlass)

	themes := []struct {
		name   string
		preset tokens.Preset
		dark   bool
	}{
		{"light", tokens.PresetPaper, false},
		{"warm", tokens.PresetWarm, false},
		{"dark", tokens.PresetPaper, true},
		{"oled", tokens.PresetDarkroom, true},
	}

	consortMD := strings.Join([]string{
		"```mermaid",
		"sankey-beta",
		"筛选,入组,120",
		"筛选,排除,30",
		"入组,完成,112",
		"```",
	}, "\n")

	for _, th := range themes {
		t.Run("theme_"+th.name, func(t *testing.T) {
			tokens.SetActiveLook(th.preset, true)
			store := newMermaidTurnStore("turn-mmd-"+th.name, consortMD)
			tt := ui.NewTesterWith(func() {
				RenderChat(store, ChatCallbacks{
					StaticOrb:             true,
					MermaidContainerWidth: 360,
				})
			}, 360, 640, ui.TesterOptions{Dark: th.dark})
			defer tt.Close()
			tt.Advance(500 * time.Millisecond)
			tt.Frame()
			tt.Frame()
			if !tt.HasText("桑基图") {
				t.Fatalf("expected '桑基图' card header under theme %s, texts=%v", th.name, tt.Texts())
			}
			saveOptionalMermaidShot(tt.Image(), "nous_mermaid_sankey_"+th.name+".png")
		})
	}
	tokens.SetActiveLook(prevPreset, prevGlass)

	// Verify Insert into Note + ZoomSVG fallback + Expand callback.
	flowMD := "```mermaid\nflowchart LR\n  A[\"起始\"] --> B[\"结束\"]\n```"
	var insertedPayload string
	var zoomedSVG string
	var expandedKind mermaid.DiagramKind

	store := newMermaidTurnStore("turn-mmd-actions", flowMD)
	ttAct := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{
			StaticOrb: true,
			OnInsertAsterMLChecked: func(md string) bool {
				insertedPayload = md
				return true
			},
			OnZoomSVG: func(svg string) {
				zoomedSVG = svg
			},
			OnExpandMermaid: func(sg *mermaid.SceneGraph, _ mermaid.Palette, _ string) {
				if sg != nil {
					expandedKind = sg.Kind
				}
			},
		})
	}, 900, 600, ui.TesterOptions{Dark: false})
	defer ttAct.Close()
	ttAct.Advance(500 * time.Millisecond)
	ttAct.Frame()
	ttAct.Frame()

	if err := ttAct.Click("插入笔记"); err != nil {
		t.Fatalf("expected '插入笔记' button on Mermaid chat card: %v (texts=%v)", err, ttAct.Texts())
	}
	ttAct.Frame()
	if !strings.HasPrefix(insertedPayload, "```mermaid\n") || !strings.Contains(insertedPayload, "flowchart LR") {
		t.Fatalf("unexpected inserted Mermaid payload: %q", insertedPayload)
	}
	if !ttAct.HasText("已插入") {
		t.Fatalf("expected insert button to flip to '已插入' after success, texts=%v", ttAct.Texts())
	}

	if err := ttAct.Click("放大"); err != nil {
		t.Fatalf("expected '放大' button on Mermaid chat card: %v (texts=%v)", err, ttAct.Texts())
	}
	ttAct.Frame()
	if expandedKind != mermaid.DiagramFlowchart {
		t.Fatalf("expected OnExpandMermaid with Flowchart kind, got %v", expandedKind)
	}
	_ = zoomedSVG

	// Verify OnZoomSVG fallback when OnExpandMermaid is nil.
	ttZoom := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{
			StaticOrb: true,
			OnZoomSVG: func(svg string) {
				zoomedSVG = svg
			},
		})
	}, 900, 600, ui.TesterOptions{Dark: false})
	defer ttZoom.Close()
	ttZoom.Advance(500 * time.Millisecond)
	ttZoom.Frame()
	ttZoom.Frame()
	if err := ttZoom.Click("放大"); err == nil {
		ttZoom.Frame()
		if !strings.HasPrefix(zoomedSVG, "<svg ") {
			t.Fatalf("expected OnZoomSVG fallback to receive valid SVG, got %q", zoomedSVG)
		}
	} else {
		t.Fatalf("expected '放大' button when OnZoomSVG is wired: %v (texts=%v)", err, ttZoom.Texts())
	}

	// Verify read-only / ModeLab insert failure does NOT flip button to "已插入".
	blockedStore := newMermaidTurnStore("turn-mmd-blocked", flowMD)
	blockedInserted := false
	ttBlocked := ui.NewTesterWith(func() {
		RenderChat(blockedStore, ChatCallbacks{
			StaticOrb: true,
			OnInsertAsterMLChecked: func(string) bool {
				blockedInserted = true
				return false
			},
		})
	}, 900, 600, ui.TesterOptions{Dark: false})
	defer ttBlocked.Close()
	ttBlocked.Advance(500 * time.Millisecond)
	ttBlocked.Frame()
	ttBlocked.Frame()
	if err := ttBlocked.Click("插入笔记"); err != nil {
		t.Fatalf("expected '插入笔记' button: %v (texts=%v)", err, ttBlocked.Texts())
	}
	ttBlocked.Frame()
	if !blockedInserted || ttBlocked.HasText("已插入") {
		t.Fatalf("failed insert must NOT flip button to '已插入', called=%v texts=%v", blockedInserted, ttBlocked.Texts())
	}

	// Verify syntax error degrades gracefully with line-numbered message (zero panic).
	badStore := newMermaidTurnStore("turn-mmd-bad", "```mermaid\nunknownDiagram\n  A --> B\n```")
	ttBad := ui.NewTesterWith(func() {
		RenderChat(badStore, ChatCallbacks{StaticOrb: true})
	}, 600, 480, ui.TesterOptions{Dark: false})
	defer ttBad.Close()
	ttBad.Advance(500 * time.Millisecond)
	ttBad.Frame()
	ttBad.Frame()
	if !ttBad.HasText("第 1 行") && !ttBad.HasText("暂不支持") {
		t.Fatalf("expected line-numbered diagnostic for invalid Mermaid diagram, texts=%v", ttBad.Texts())
	}
}

func TestMermaidChat_InlineLaTeXPreservesMermaidFence(t *testing.T) {
	in := "前文 $x^2$ 说明：\n\n```mermaid\nflowchart LR\n  A[\"成本 $100 vs $200\"] --> B[\"完成\"]\n```\n"
	out := formatChatInlineLaTeX(in)
	if !strings.Contains(out, `A["成本 $100 vs $200"] --> B["完成"]`) {
		t.Fatalf("formatChatInlineLaTeX mutated mermaid fenced block: %q", out)
	}
}
