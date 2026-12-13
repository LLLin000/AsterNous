package ui

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/tokens"
	s "github.com/egoist/mygo/style"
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
		{"asternous_v4_desktop_chat_light.png", 1180, 760, false, false, false, false},
		{"asternous_v4_desktop_chat_dark.png", 1180, 760, true, false, false, false},
		{"asternous_v4_welcome_light.png", 1180, 760, false, false, true, false},
		{"asternous_v4_desktop_settings_light.png", 1180, 760, false, true, false, false},
		{"asternous_v4_mobile_chat_402x874.png", 402, 874, false, false, false, true},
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

	t.Run("asternous_v4_emblem_showcase.png", func(t *testing.T) {
		tt := ui.NewTesterWith(func() {
			lightTok := tokens.LightTokens()
			darkTok := tokens.DarkTokens()
			renderRow := func(tok tokens.Tokens, bg s.Color, label string) {
				ui.Row().Style(
					s.Width(s.Fill),
					s.Padding(18, 24),
					s.Background(bg),
					s.Align(s.Center),
					s.Gap(20),
				).Children(func() {
					ui.Text(label).Style(
						s.Width(52),
						s.FontSize(12),
						s.FontWeight(s.Semibold),
						s.TextColor(tok.TextMuted),
					)
					for _, item := range []struct {
						name string
						opts agent.OrbOptions
					}{
						{"Idle 0%", agent.OrbOptions{Size: 64, State: agent.OrbIdle, Static: true}},
						{"Morph 35%", agent.OrbOptions{Size: 64, UseMorph: true, Morph: 0.35, Static: true}},
						{"Hover 65%", agent.OrbOptions{Size: 64, State: agent.OrbOpen, Static: true}},
						{"Sphere 100%", agent.OrbOptions{Size: 64, State: agent.OrbThinking, Static: true}},
						{"Approval", agent.OrbOptions{Size: 64, State: agent.OrbApproval, Static: true}},
						{"Avatar 24", agent.OrbOptions{Size: 24, State: agent.OrbIdle, Static: true}},
					} {
						item := item
						ui.Column().Style(s.Align(s.Center), s.Gap(8), s.Width(92)).Children(func() {
							agent.AsterOrb(tok, item.opts)
							ui.Text(item.name).Style(s.FontSize(11), s.TextColor(tok.TextMuted))
						})
					}
				})
			}
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				renderRow(lightTok, lightTok.Canvas, "LIGHT")
				renderRow(darkTok, darkTok.Canvas, "DARK")
			})
		}, 860, 280, ui.TesterOptions{})
		tt.Advance(200 * time.Millisecond)

		img := tt.Image()
		if img == nil {
			t.Fatal("nil rendered image for showcase")
		}
		dest := filepath.Join(outDir, "asternous_v4_emblem_showcase.png")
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
	})
}
