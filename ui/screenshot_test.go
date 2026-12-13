package ui

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestExportAsterNousScreenshots(t *testing.T) {
	outDir := os.Getenv("ASTERNOUS_EXPORT_SHOTS")
	if outDir == "" {
		t.Skip("ASTERNOUS_EXPORT_SHOTS not set")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", outDir, err)
	}

	shots := []struct {
		filename string
		w, h     float32
		dark     bool
		settings bool
		empty    bool
		compact  bool
	}{
		{"asternous_v2_desktop_chat_light.png", 1180, 760, false, false, false, false},
		{"asternous_v2_desktop_chat_dark.png", 1180, 760, true, false, false, false},
		{"asternous_v2_welcome_light.png", 1180, 760, false, false, true, false},
		{"asternous_v2_desktop_settings_light.png", 1180, 760, false, true, false, false},
		{"asternous_v2_mobile_chat_402x874.png", 402, 874, false, false, false, true},
	}

	for _, sh := range shots {
		sh := sh
		t.Run(sh.filename, func(t *testing.T) {
			store := NewChatStore()
			if !sh.empty {
				SeedDemoTranscript(store)
			}
			tt := ui.NewTesterWith(func() {
				if sh.settings {
					RenderSettings(store, sh.compact, nil)
				} else {
					RenderChat(store, ChatCallbacks{StaticOrb: true})
				}
			}, sh.w, sh.h, ui.TesterOptions{Dark: sh.dark})
			tt.Advance(300 * time.Millisecond)

			img := tt.Image()
			if img == nil {
				t.Fatalf("nil rendered image for %s", sh.filename)
			}
			dest := filepath.Join(outDir, sh.filename)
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
			info, err := os.Stat(dest)
			if err != nil || info.Size() == 0 {
				t.Fatalf("invalid screenshot %s: err=%v", dest, err)
			}
			b := img.Bounds()
			t.Logf("%s: %dx%d (%d bytes)", sh.filename, b.Dx(), b.Dy(), info.Size())
		})
	}
}
