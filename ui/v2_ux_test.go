package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/LLLin000/AsterUI/agent"
	"github.com/egoist/mygo/ui"
)

func TestV2_EffortSignalWiredToProviderPayload(t *testing.T) {
	var mu sync.Mutex
	var efforts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ReasoningEffort string `json:"reasoning_effort"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		efforts = append(efforts, body.ReasoningEffort)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"ok\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	store := NewChatStore()
	store.SetAPIKey("sk-test")
	st := DefaultSettings()
	st.BaseURL = srv.URL + "/v1"
	st.ModelID = "o3-mini"
	store.Settings.Set(st)

	var uiMu sync.Mutex
	ctrl := NewLiveController(store, ControllerConfig{
		VaultRoot: t.TempDir(), SessionID: "s-effort-wire",
		PostFn: makeTestPostFn(&uiMu),
	})
	defer func() { _ = ctrl.Close() }()

	// First turn: default medium effort.
	uiMu.Lock()
	store.Effort.Set(agent.EffortMedium)
	uiMu.Unlock()
	ctrl.Send("normal turn", nil)
	ctrl.Wait()

	// Second turn: switch composer pill to 深度思考 (high) -> must update live payload!
	uiMu.Lock()
	store.Effort.Set(agent.EffortHigh)
	uiMu.Unlock()
	ctrl.Send("deep turn", nil)
	ctrl.Wait()

	mu.Lock()
	got := append([]string(nil), efforts...)
	mu.Unlock()
	if len(got) < 2 || got[0] != "medium" || got[1] != "high" {
		t.Fatalf("expected reasoning_effort sequence [medium high], got %v", got)
	}
}

func TestV2_UltraMinimalSettingsAndMaskSecretsInvariant(t *testing.T) {
	store := NewChatStore()
	// Attempt to disable MaskSecrets via draft -> CommitSettingsDraft must keep it true.
	d := store.EnsureSettingsDraft()
	d.MaskSecrets.Set(false)
	saved := store.CommitSettingsDraft()
	if !saved.MaskSecrets {
		t.Fatal("MaskSecrets must always remain enabled in core")
	}

	// Render desktop settings: fragile internal knobs must be hidden by default,
	// and protocol/URL/failover appear only when 高级设置 is expanded.
	tt := ui.NewTesterWith(func() {
		RenderSettings(store, false, nil)
	}, 1080, 760, ui.TesterOptions{})
	tt.Frame()

	for _, hidden := range []string{"单轮最大工具步数", "历史压缩阈值（消息数）", "过程详细度", "折叠时机", "用量显示", "搜索引擎"} {
		if tt.HasText(hidden) {
			t.Fatalf("internal harness knob %q should be removed from default settings UI", hidden)
		}
	}
	for _, want := range []string{"模型账号", "管理登录 /login", "选择模型 /model", "高级"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q visible in ultra-thin settings UI, texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText("接口地址") || tt.HasText("测试连接") {
		t.Fatal("duplicated endpoint/test forms should not appear in ultra-thin SettingsView")
	}

	// Expand 高级 disclosure -> optional Exa key appears.
	store.AdvancedSettingsOpen.Set(true)
	tt.Frame()
	if !tt.HasText("Exa 搜索密钥（可选）") {
		t.Fatalf("expected Exa key visible after expanding 高级, texts=%v", tt.Texts())
	}
}
