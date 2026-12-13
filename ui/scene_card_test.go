package ui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestInteractiveSceneCardStepperAndInsert(t *testing.T) {
	store := NewChatStore()
	inserted := ""
	store.OnInsertAsterML = func(aml string) {
		inserted = aml
	}
	SeedDemoTranscript(store)

	tt := ui.NewTesterWith(func() {
		RenderChat(store, ChatCallbacks{StaticOrb: true})
	}, 960, 820, ui.TesterOptions{})
	tt.Frame()

	if !tt.HasText("1.92 mL") || !tt.HasText("9.6 uL") {
		t.Fatalf("expected initial derived values 1.92 mL and 9.6 uL, got %v", tt.Texts())
	}

	if err := tt.Click("Increase Replicates / Group"); err != nil {
		t.Fatalf("click + replicates: %v", err)
	}
	tt.Frame()
	if !tt.HasText("2.4 mL") || !tt.HasText("12 uL") {
		t.Fatalf("expected deterministic recompute 2.4 mL and 12 uL after + click, got %v", tt.Texts())
	}

	if err := tt.Click("Insert into AsterML"); err != nil {
		t.Fatalf("click Insert into AsterML: %v", err)
	}
	tt.Frame()
	if !strings.Contains(inserted, `expr: "4 * replicates * well_vol * (1 + overage)"`) {
		t.Fatalf("expected lossless expr in compiled AsterML, got %q", inserted)
	}
}

func TestSaveAndLoadSettingsFileNeverPersistsRawSecrets(t *testing.T) {
	dir := t.TempDir()
	store := NewChatStore()
	store.SetAPIKey("sk-secret-do-not-write-to-disk")
	store.SetExaKey("exa-secret-do-not-write-to-disk")
	st := store.Settings.Peek()
	st.ModelID = "deepseek-reasoner"
	st.BaseURL = "https://api.deepseek.com/v1"

	if err := SaveSettingsFile(dir, st); err != nil {
		t.Fatalf("SaveSettingsFile: %v", err)
	}
	raw, err := os.ReadFile(SettingsConfigPath(dir))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if strings.Contains(string(raw), "sk-secret") || strings.Contains(string(raw), "exa-secret") || strings.Contains(string(raw), "••••") {
		t.Fatalf("settings JSON leaked credential or mask: %s", string(raw))
	}

	loaded, err := LoadSettingsFile(dir)
	if err != nil {
		t.Fatalf("LoadSettingsFile: %v", err)
	}
	if loaded.ModelID != "deepseek-reasoner" || loaded.APIKeySet {
		t.Fatalf("unexpected loaded settings: %+v", loaded)
	}
}

func TestLiveControllerTestConnection(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" || r.Header.Get("Authorization") != "Bearer sk-probe-123" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer okSrv.Close()

	store := NewChatStore()
	store.SetAPIKey("sk-probe-123")
	ctrl := NewLiveController(store, ControllerConfig{VaultRoot: t.TempDir()})
	defer ctrl.Close()

	st := store.Settings.Peek()
	st.BaseURL = okSrv.URL
	lat, err := ctrl.TestConnection(context.Background(), st)
	if err != nil || lat < 0 {
		t.Fatalf("TestConnection expected success, got lat=%d err=%v", lat, err)
	}
	if store.ConnStatus.Peek() != "connected" {
		t.Fatalf("expected ConnStatus=connected, got %q", store.ConnStatus.Peek())
	}

	store.SetAPIKey("sk-wrong")
	if _, err := ctrl.TestConnection(context.Background(), st); err == nil {
		t.Fatal("expected 401 connection error")
	}
	if store.ConnStatus.Peek() != "error" {
		t.Fatalf("expected ConnStatus=error, got %q", store.ConnStatus.Peek())
	}
}
