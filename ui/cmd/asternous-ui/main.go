package main

import (
	"context"
	"log"
	"os"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/LLLin000/AsterUI/components"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/AsterNous/pkg/control"
	nousui "github.com/LLLin000/AsterNous/ui"
)

func envAPIKey() string {
	if k := os.Getenv("OPENAI_API_KEY"); k != "" {
		return k
	}
	return os.Getenv("DEEPSEEK_API_KEY")
}

func main() {
	store := nousui.NewChatStore()
	if k := envAPIKey(); k != "" {
		store.SetAPIKey(k)
	}
	nousui.SeedDemoTranscript(store)

	var controller *nousui.LiveController

	mygo.App.WhenReady(func() {
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:  "AsterNous · Scientific Design Harness",
			Width:  1080,
			Height: 740,
			Content: ui.View(func() {
				c := ui.Current()
				if controller == nil && c != nil {
					controller = nousui.NewLiveController(store, nousui.ControllerConfig{
						VaultRoot: ".",
						SessionID: "asternous-ui",
						DocID:     "ui",
						Goal:      "AsterNous desktop UI session",
						DocPath:   os.Getenv("ASTERNOUS_DOC"),
						PostFn:    c.Post,
					})
				}
				tok := components.Tokens()
				ui.Column().Style(
					s.Width(s.Fill),
					s.Height(s.Fill),
					s.Background(tok.Canvas),
				).Children(func() {
					ui.Row().Style(
						s.Width(s.Fill),
						s.Align(s.Center),
						s.Justify(s.SpaceBetween),
						s.Padding(float32(tok.Spacing8), float32(tok.Spacing16)),
						s.Background(tok.Surface),
					).Children(func() {
						ui.Row().Style(s.Align(s.Center), s.Gap(float32(tok.Spacing8))).Children(func() {
							agent.AsterOrb(tok, agent.OrbOptions{Size: 26, State: agent.OrbOpen})
							ui.Text("AsterNous").Style(
								s.FontSize(float32(tok.TextSection)),
								s.FontWeight(s.Semibold),
								s.TextColor(tok.Text),
							)
						})
						components.Segmented(store.ActiveTab, "对话", "设置")
						components.Switch(store.MobilePreview, "402×874 移动端")
					})
					components.HairlineDivider()

					ui.Box().Style(
						s.Width(s.Fill),
						s.Grow(1),
						s.MinHeight(0),
						s.Align(s.Center),
					).Children(func() {
						ui.Box().Style(s.Dynamic(func() s.Attr {
							if store.MobilePreview.Get() {
								return s.Of(
									s.Width(402),
									s.Height(s.Fill),
									s.BorderWidth(1),
									s.BorderColor(tok.BorderStrong),
								)
							}
							return s.Of(s.Width(s.Fill), s.Height(s.Fill))
						})).Children(func() {
							ui.Show(func() bool { return store.ActiveTab.Get() == 0 }, func() {
								nousui.RenderChat(store, nousui.ChatCallbacks{
									OnSend: func(prompt string) {
										if controller != nil && (store.APIKey() != "" || store.Settings.Peek().BaseURL != "" && (store.Settings.Peek().BaseURL == "http://localhost:11434/v1" || store.Settings.Peek().BaseURL == "http://127.0.0.1:11434/v1")) {
											controller.Send(prompt, nil)
											return
										}
										t := store.BeginUserTurn(prompt, "")
										store.ApplyEvent(control.HarnessEvent{
											Kind:   control.EventTextDelta,
											TurnID: t.ID,
											Text:   "预览模式：请在 **设置 → 模型与凭据** 中配置模型密钥或本地服务地址。",
										})
										store.ApplyEvent(control.HarnessEvent{
											Kind:   control.EventTurnCompleted,
											TurnID: t.ID,
										})
									},
									OnSteer: func(prompt string) {
										if controller != nil {
											controller.Steer(prompt)
										}
									},
									OnStop: func() {
										if controller != nil {
											controller.Cancel()
										}
									},
									OnApprove: func(id string, approved bool) {
										if controller != nil {
											controller.RespondApproval(id, approved)
										} else {
											store.ClearApproval(id)
										}
									},
								})
							}, func() {
								ui.DynamicOn(store.MobilePreview.Get, func(mobile bool) {
									nousui.RenderSettings(store, mobile, func(st nousui.SettingsState) {
										if controller != nil {
											_ = controller.ApplySettings(context.Background(), st)
										}
									})
								})
							})
						})
					})
				})
			}),
		})
		_ = win
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
