package ui

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/LLLin000/AsterNous/pkg/auth"
)

func TestTernModelHub_AuthFirstGroupingRoleAssignmentAndAtSearch(t *testing.T) {
	store := NewChatStore()
	as, err := auth.OpenStore(filepath.Join(t.TempDir(), "auth.enc.json"))
	if err != nil {
		t.Fatal(err)
	}
	store.SetAuthStore(as)

	// Authenticate DeepSeek (text) and OpenAI (includes vision gpt-4o) so we can test
	// auth-first grouping, explicit role assignment, @ocr vision filter, and reset.
	t.Setenv("DEEPSEEK_API_KEY", "sk-ds-test")
	t.Setenv("OPENAI_API_KEY", "sk-oa-test")
	store.BumpAuthVersion()

	mutatedCount := 0
	var lastMutated SettingsState
	store.OnSettingsMutated = func(st SettingsState) {
		mutatedCount++
		lastMutated = st
	}

	var selectedModel string
	store.OpenOverlay(OverlayModel)
	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{
			StaticOrb: true,
			OnSelectModel: func(id string) {
				selectedModel = id
			},
		})
	}, 1080, 780, ui.TesterOptions{})
	defer tt.Close()
	tt.Frame()

	// 1. Both tabs present, auth-first grouping shows 可用模型 before 未登录服务商.
	if !tt.HasText("模型列表") || !tt.HasText("角色配置") {
		t.Fatalf("expected Tern Model Hub segmented tabs, texts=%v", tt.Texts())
	}
	if !tt.HasText("可用模型") {
		t.Fatalf("expected auth-first 可用模型 group when providers are authenticated, texts=%v", tt.Texts())
	}
	texts := tt.Texts()
	availIdx, lockedIdx := -1, -1
	for i, txt := range texts {
		if availIdx < 0 && strings.HasPrefix(txt, "可用模型") {
			availIdx = i
		}
		if lockedIdx < 0 && strings.HasPrefix(txt, "未登录服务商") {
			lockedIdx = i
		}
	}
	if availIdx < 0 || (lockedIdx >= 0 && availIdx > lockedIdx) {
		t.Fatalf("expected 可用模型 (%d) before 未登录服务商 (%d)", availIdx, lockedIdx)
	}

	// 2. Switch to 角色配置 tab -> verify all 6 semantic roles with Chinese descriptions.
	if err := tt.Click("角色配置"); err != nil {
		t.Fatalf("click 角色配置: %v", err)
	}
	tt.Frame()
	for _, want := range []string{"@default", "@fast", "@deep", "@research", "@translate", "@ocr", "默认对话", "学术翻译", "视觉与解析"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q in 角色配置 tab, texts=%v", want, tt.Texts())
		}
	}

	// 3. Assign explicit model to @translate via Role Assignment Mode.
	if err := tt.Click("更改 @translate 模型"); err != nil {
		t.Fatalf("click 更改 @translate 模型: %v", err)
	}
	tt.Frame()
	if !tt.HasText("正在为 @translate（学术翻译）指定模型") {
		t.Fatalf("expected Role Assignment Mode banner for @translate, texts=%v", tt.Texts())
	}

	// Pick GPT-4o mini in assignment mode -> binds @translate explicitly and returns to 角色配置.
	if err := tt.Click("GPT-4o mini"); err != nil {
		t.Fatalf("click GPT-4o mini in assignment mode: %v", err)
	}
	tt.Frame()
	if got := store.ExplicitRoleModel("translate"); got != "gpt-4o-mini" {
		t.Fatalf("expected ExplicitRoleModel(translate)=gpt-4o-mini, got %q", got)
	}
	if got := store.ResolveModelRole("translate"); got != "gpt-4o-mini" {
		t.Fatalf("expected ResolveModelRole(translate)=gpt-4o-mini, got %q", got)
	}
	if mutatedCount == 0 || lastMutated.RoleModels.Translate != "gpt-4o-mini" {
		t.Fatalf("expected OnSettingsMutated callback with RoleModels.Translate=gpt-4o-mini, got count=%d val=%q", mutatedCount, lastMutated.RoleModels.Translate)
	}
	if !tt.HasText("已指定") || !tt.HasText("重置") {
		t.Fatalf("expected 已指定 badge and 重置 button after binding @translate, texts=%v", tt.Texts())
	}

	// 4. Persist & reload round-trip via SaveSettingsFile / LoadSettingsFile.
	tmpVault := t.TempDir()
	if err := SaveSettingsFile(tmpVault, lastMutated); err != nil {
		t.Fatalf("SaveSettingsFile: %v", err)
	}
	loaded, err := LoadSettingsFile(tmpVault)
	if err != nil {
		t.Fatalf("LoadSettingsFile: %v", err)
	}
	if loaded.RoleModels.Translate != "gpt-4o-mini" {
		t.Fatalf("expected persisted RoleModels.Translate=gpt-4o-mini, got %+v", loaded.RoleModels)
	}

	// 5. Reset @translate override cleanly.
	if err := tt.Click("重置 @translate"); err != nil {
		t.Fatalf("click 重置 @translate: %v", err)
	}
	tt.Frame()
	if got := store.ExplicitRoleModel("translate"); got != "" {
		t.Fatalf("expected empty ExplicitRoleModel after reset, got %q", got)
	}

	// 6. Verify @ocr role assignment filters strictly to vision models.
	store.SetRoleModel("ocr", "gpt-4o")
	if got := store.ResolveModelRole("ocr"); got != "gpt-4o" {
		t.Fatalf("expected explicit vision model gpt-4o for @ocr, got %q", got)
	}
	// Attempting to bind a non-vision model to @ocr must NEVER falsely resolve to deepseek-chat.
	store.SetRoleModel("ocr", "deepseek-chat")
	if got := store.ResolveModelRole("ocr"); got == "deepseek-chat" {
		t.Fatalf("non-vision model deepseek-chat must NEVER satisfy @ocr role")
	}
	store.ClearRoleModel("ocr")

	// 7. Type `@fast` in search box -> quick role switch picks the resolved model.
	store.OverlayQuery.Set("@fast")
	tt.Frame()
	if !tt.HasText("按角色快速切换") || !tt.HasText("@fast  轻快响应") {
		t.Fatalf("expected @fast quick role switch results, texts=%v", tt.Texts())
	}
	if err := tt.Click("@fast  轻快响应"); err != nil {
		t.Fatalf("click @fast quick switch: %v", err)
	}
	tt.Frame()
	if selectedModel == "" {
		t.Fatalf("expected clicking @fast quick switch to select a model")
	}
	assertNoUntracked(t, "tern model hub", tt)
}
