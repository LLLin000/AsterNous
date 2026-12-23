package ui

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestRootOverlayMountedSuppressesInlineAndClosesHostSettings(t *testing.T) {
	store := NewChatStore()
	store.RootOverlayMounted = true
	hostSettingsClosed := 0
	var order []string
	store.OnRequestCloseHostSettings = func() {
		hostSettingsClosed++
		order = append(order, "close-settings")
	}

	// RenderSettings alone must NOT mount /login inline when RootOverlayMounted=true.
	ttSettings := ui.NewTesterWith(func() {
		RenderSettings(store, false, nil)
	}, 1080, 760, ui.TesterOptions{})
	ttSettings.Frame()

	if err := ttSettings.Click("管理登录 /login"); err != nil {
		t.Fatalf("click 管理登录 /login failed: %v", err)
	}
	ttSettings.Frame()

	if hostSettingsClosed != 1 {
		t.Fatalf("expected OnRequestCloseHostSettings called once, got %d", hostSettingsClosed)
	}
	if store.Overlay.Peek() != OverlayLogin {
		t.Fatalf("expected OverlayLogin after clicking 管理登录 /login, got %q", store.Overlay.Peek())
	}
	if store.OverlayHost.Peek() != "" {
		t.Fatalf("expected root overlay host \"\", got %q", store.OverlayHost.Peek())
	}
	if ttSettings.HasText("登录模型服务") {
		t.Fatalf("RenderSettings must NOT render duplicate /login overlay inline when RootOverlayMounted=true")
	}

	// RenderChat alone must NOT mount /login inline when RootOverlayMounted=true.
	ttChat := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 360, 720, ui.TesterOptions{})
	ttChat.Frame()
	if ttChat.HasText("登录模型服务") {
		t.Fatalf("RenderChat must NOT render duplicate /login overlay inline when RootOverlayMounted=true")
	}

	// OpenOverlayFrom("settings", ...) must normalize host to "" when RootOverlayMounted=true.
	store.OpenOverlayFrom("settings", OverlayModel)
	if store.OverlayHost.Peek() != "" {
		t.Fatalf("expected OpenOverlayFrom to normalize host to \"\" when RootOverlayMounted=true, got %q", store.OverlayHost.Peek())
	}

	// RenderRootOverlays mounts /login across the full viewport (>500px desktop card).
	store.OpenOverlay(OverlayLogin)
	ttRoot := ui.NewTesterWith(func() {
		ui.Box().Style().Children(func() {
			RenderRootOverlays(store, ChatCallbacks{StaticOrb: true})
		})
	}, 1280, 820, ui.TesterOptions{})
	ttRoot.Frame()
	if !ttRoot.HasText("登录模型服务") {
		t.Fatalf("expected RenderRootOverlays to render 登录模型服务, texts=%v", ttRoot.Texts())
	}

	// Clicking close dismisses the root overlay cleanly.
	if err := ttRoot.Click("关闭"); err != nil {
		t.Fatalf("click 关闭 failed: %v", err)
	}
	ttRoot.Frame()
	if store.Overlay.Peek() != OverlayNone {
		t.Fatalf("expected OverlayNone after closing root overlay, got %q", store.Overlay.Peek())
	}

	// Mobile layout renders cleanly without untracked reads.
	store.MobilePreview.Set(true)
	store.OpenOverlay(OverlayLogin)
	ttRoot.Resize(402, 874)
	ttRoot.Frame()
	if !ttRoot.HasText("登录模型服务") {
		t.Fatalf("expected mobile RenderRootOverlays to render 登录模型服务, texts=%v", ttRoot.Texts())
	}
	assertNoUntracked(t, "root overlay", ttRoot)
}
