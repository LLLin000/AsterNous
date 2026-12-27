package ui

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/AsterNous/pkg/control"
)

func TestResolveChatTableColWidthsAndNarrowDrawerScroll(t *testing.T) {
	// 1. Pure unit check for wrap-first, scroll-second math including 1px vertical rules.
	widths := []float32{96, 128, 128, 88, 88, 160} // sum=688, rules=5 => 693
	mins := []float32{72, 92, 92, 64, 64, 108}     // sum=492, rules=5 => 497

	cFit, totFit, overFit := resolveChatTableColWidths(widths, mins, 760)
	if overFit || totFit != 760 || len(cFit) != 6 {
		t.Fatalf("fit regime mismatch: tot=%v over=%v cols=%v", totFit, overFit, cFit)
	}
	cWrap, totWrap, overWrap := resolveChatTableColWidths(widths, mins, 560)
	if overWrap || totWrap != 560 {
		t.Fatalf("wrap regime mismatch: tot=%v over=%v cols=%v", totWrap, overWrap, cWrap)
	}
	cScroll, totScroll, overScroll := resolveChatTableColWidths(widths, mins, 300)
	if !overScroll || totScroll != 497 {
		t.Fatalf("scroll regime mismatch: tot=%v over=%v cols=%v", totScroll, overScroll, cScroll)
	}

	// 2. Real headless render inside a 340px narrow AsterNous side drawer.
	tableMD := strings.Join([]string{
		"以下是窄抽屉表格测试：",
		"",
		"| 笼号 | 品系 | 分组 | 性别 | 周龄 | 观察备注 |",
		"| --- | --- | --- | --- | --- | --- |",
		"| C-101 | C57BL/6J | PBS 对照组 | 雄性 | 8 wk | Day 1 创面造模完成 |",
		"| C-102 | C57BL/6J | ExoGel 水凝胶 | 雄性 | 8 wk | 愈合速率明显加快 |",
	}, "\n")

	store := NewChatStore()
	store.BeginUserTurn("汇总实验动物笼位", "turn-narrow-drawer")
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTextDelta,
		TurnID: "turn-narrow-drawer",
		Text:   tableMD,
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTurnCompleted,
		TurnID: "turn-narrow-drawer",
	})

	const drawerW = 340
	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, drawerW, 680, ui.TesterOptions{Dark: false})
	defer tt.Close()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	tt.Frame()

	rCol1, ok1 := tt.Find("笼号")
	if !ok1 {
		t.Fatalf("expected Column 1 header '笼号' rendered in narrow 340px drawer, texts=%v", tt.Texts())
	}
	if rCol1.X < 0 || rCol1.X+rCol1.W > float32(drawerW) {
		t.Fatalf("expected Column 1 header within 340px drawer bounds, got rect=%+v", rCol1)
	}
	if !tt.HasText("C-101") || !tt.HasText("观察备注") {
		t.Fatalf("expected all 6 columns present in scrollable table DOM, texts=%v", tt.Texts())
	}

	// Verify the first column pixel contrast is clean (no left-edge fade washout at rest).
	if img := tt.Image(); img != nil {
		if spread := regionLumaSpread(img, rCol1); spread < 25 {
			t.Fatalf("Column 1 contrast washed out in 340px drawer: spread=%d", spread)
		}
		if dir := strings.TrimSpace(os.Getenv("ASTERLAB_VERIFY_SHOT_DIR")); dir != "" {
			_ = os.MkdirAll(dir, 0o755)
			if f, err := os.Create(filepath.Join(dir, "nous_narrow_drawer_340px_table.png")); err == nil {
				_ = png.Encode(f, img)
				_ = f.Close()
			}
		}
	}
}
