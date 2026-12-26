package ui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/egoist/mygo/ui"
)

func TestMobile402StreamingBottomBar_ModelChipNotSqueezed(t *testing.T) {
	store := NewChatStore()
	store.SetAPIKey("sk-test-mobile-stream")
	store.SelectModel("muse-ember-1.1")
	store.MobilePreview.Set(true)
	store.Streaming.Set(true)
	store.Input.Set("请改成3次生物重复")
	store.Effort.Set(agent.EffortMedium)
	store.Usage.Set(agent.UsageSnapshot{InputTokens: 42000, OutputTokens: 1200})

	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{
			StaticOrb: true,
			OnAttach:  func() {},
			OnStop:    func() {},
			OnSteer:   func(string) {},
		})
	}, 402, 874, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	// All streaming controls + compact model alias must be visibly rendered.
	for _, want := range []string{"插话", "排队", "Muse"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q visible on 402px mobile streaming composer, texts=%v", want, tt.Texts())
		}
	}
	// Redundant "%" text next to Context Ring is hidden on mobile while streaming.
	if tt.HasText("4%") {
		t.Fatalf("expected redundant context %% text hidden on 402px mobile streaming, texts=%v", tt.Texts())
	}

	// Verify pixel geometry: model selector chip must have real readable width
	// (not squeezed down to empty chevron) and must not overlap Context Ring.
	modelRect, ok := tt.Find("切换模型")
	if !ok {
		t.Fatalf("expected 切换模型 button present on 402px mobile streaming")
	}
	ringRect, ok := tt.Find("用量与上下文")
	if !ok {
		t.Fatalf("expected 用量与上下文 button present on 402px mobile streaming")
	}
	if modelRect.W < 48 {
		t.Fatalf("model selector chip squeezed too narrow on 402px mobile streaming: rect=%+v", modelRect)
	}
	if modelRect.X+modelRect.W > ringRect.X+1 {
		t.Fatalf("model selector chip overlaps Context Ring on 402px mobile streaming: model=%+v ring=%+v", modelRect, ringRect)
	}

	// Stopping stream restores full mobile label & "%" text cleanly.
	store.Streaming.Set(false)
	tt.Frame()
	if !tt.HasText("4%") {
		t.Fatalf("expected context %% text restored after streaming ends, texts=%v", tt.Texts())
	}
	assertNoUntracked(t, "mobile 402 streaming bottom bar", tt)
}

func TestDefaultSettings_AutoCompactionThresholdForLargeContext(t *testing.T) {
	def := DefaultSettings()
	if def.CompactAfterMsgs != 0 {
		t.Fatalf("expected DefaultSettings().CompactAfterMsgs=0 (auto by model profile), got %d", def.CompactAfterMsgs)
	}

	// Legacy persisted settings.json with old hardcoded 12 migrates to 0.
	dir := t.TempDir()
	cfgPath := SettingsConfigPath(dir)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(`{"ModelID":"muse-ember-1.1","CompactAfterMsgs":12}`), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadSettingsFile(dir)
	if err != nil {
		t.Fatalf("LoadSettingsFile: %v", err)
	}
	if loaded.CompactAfterMsgs != 0 {
		t.Fatalf("expected legacy CompactAfterMsgs=12 migrated to 0, got %d", loaded.CompactAfterMsgs)
	}
}
