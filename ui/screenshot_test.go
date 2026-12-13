package ui

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestExportAsterNousScreenshots renders 5 PNGs when
// ASTERNOUS_EXPORT_SHOTS=<dir> is set. Dark shots rely on
// TesterOptions{Dark: true}: NewTesterWith sets the engine theme before
// mounting, so components.Tokens() (ui.Current().Theme()) is dark.
func TestExportAsterNousScreenshots(t *testing.T) {
	outDir := os.Getenv("ASTERNOUS_EXPORT_SHOTS")
	if outDir == "" {
		t.Skip("ASTERNOUS_EXPORT_SHOTS not set")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	shot := func(name string, w, h float32, dark bool, view func(*ChatStore)) {
		store := NewChatStore()
		SeedDemoTranscript(store)
		tt := ui.NewTesterWith(func() { view(store) }, w, h, ui.TesterOptions{Dark: dark})
		tt.Advance(300 * time.Millisecond)
		img := tt.Image()
		if img == nil || img.Bounds().Dx() == 0 {
			t.Fatalf("%s: empty tester image", name)
		}
		path := filepath.Join(outDir, name)
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(path)
		if err != nil || st.Size() == 0 {
			t.Fatalf("%s: not written (%v)", path, err)
		}
		rf, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := png.DecodeConfig(rf)
		_ = rf.Close()
		if err != nil {
			t.Fatalf("%s: invalid PNG: %v", path, err)
		}
		t.Logf("%s: %dx%d (%d bytes)", name, cfg.Width, cfg.Height, st.Size())
	}
	chat := func(store *ChatStore) { _ = RenderChat(store, ChatCallbacks{}) }
	shot("asternous_desktop_chat_light.png", 1180, 760, false, chat)
	shot("asternous_desktop_chat_dark.png", 1180, 760, true, chat)
	shot("asternous_desktop_settings_light.png", 1180, 760, false, func(s *ChatStore) { _ = RenderSettings(s, false, nil) })
	shot("asternous_mobile_chat_402x874.png", 402, 874, false, chat)
	shot("asternous_mobile_settings_402x874.png", 402, 874, false, func(s *ChatStore) { _ = RenderSettings(s, true, nil) })
}
