package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/LLLin000/AsterUI/agent"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/model"
)

// SessionMeta summarizes a conversation session for the session picker overlay.
type SessionMeta struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	TitleSource  string    `json:"title_source,omitempty"`
	DocID        string    `json:"doc_id,omitempty"`
	MatchSnippet string    `json:"match_snippet,omitempty"`
	TurnCount    int       `json:"turn_count"`
	MessageCount int       `json:"message_count,omitempty"`
	BranchCount  int       `json:"branch_count,omitempty"`
	ParentID     string    `json:"parent_id,omitempty"`
	Label        string    `json:"label,omitempty"`
	Pinned       bool      `json:"pinned,omitempty"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// PendingAttachment holds a staged file, image, or collapsed long-paste chip before Send.
type PendingAttachment struct {
	ID             string
	Name           string
	Path           string
	Kind           string // "image" | "pdf" | "file" | "paste"
	MIMEType       string
	Data           []byte
	Width          int
	Height         int
	CollapsedPaste bool
	LineCount      int
}

// ProviderPreset describes a quick-fill provider entry backed by pkg/model.Registry.
type ProviderPreset struct {
	ID           string
	Name         string
	Dialect      asternous.ModelDialect
	BaseURL      string
	ModelID      string
	EnvKeys      []string
	SupportsLocal bool
	Subtitle     string
}

// UnifiedModelEntries returns the single-source-of-truth model catalog from
// pkg/model.NewDefaultRegistry(), optionally appended with probed local models.
func UnifiedModelEntries(extraLocal ...model.CatalogEntry) []model.CatalogEntry {
	reg := model.NewDefaultRegistry()
	base := reg.ListModels()
	if len(extraLocal) == 0 {
		return base
	}
	seen := make(map[string]bool, len(base))
	for _, m := range base {
		seen[strings.ToLower(m.ID)] = true
	}
	out := make([]model.CatalogEntry, 0, len(base)+len(extraLocal))
	out = append(out, base...)
	for _, m := range extraLocal {
		if m.ID == "" || seen[strings.ToLower(m.ID)] {
			continue
		}
		seen[strings.ToLower(m.ID)] = true
		out = append(out, m)
	}
	return out
}

// DefaultModelCatalog returns model options derived directly from pkg/model.DefaultRegistry()
// (single source of truth — zero duplicate hardcoded model lists).
func DefaultModelCatalog() []agent.ModelOption {
	entries := model.NewDefaultRegistry().ListModels()
	out := make([]agent.ModelOption, 0, len(entries))
	for _, e := range entries {
		out = append(out, agent.ModelOption{
			ID:               e.ID,
			Label:            e.Label,
			Provider:         e.Provider,
			SupportsVision:   e.SupportsVision,
			SupportsThinking: e.SupportsThinking,
		})
	}
	return out
}

// ProviderPresets returns presets derived directly from pkg/model.DefaultProviderPresets()
// (single source of truth aligned with pkg/auth.Catalog).
func ProviderPresets() []ProviderPreset {
	raw := model.DefaultProviderPresets()
	out := make([]ProviderPreset, 0, len(raw))
	for _, p := range raw {
		out = append(out, ProviderPreset{
			ID:            p.ID,
			Name:          p.Name,
			Dialect:       p.Dialect,
			BaseURL:       p.BaseURL,
			ModelID:       p.DefaultModel,
			EnvKeys:       append([]string(nil), p.EnvKeys...),
			SupportsLocal: p.SupportsLocal,
			Subtitle:      p.Subtitle,
		})
	}
	return out
}

// ApplyModelPreset updates st's Dialect/BaseURL/ModelID by consulting
// pkg/model.NewDefaultRegistry() first, preserving local custom endpoints.
func ApplyModelPreset(st SettingsState, modelID string) SettingsState {
	st.ModelID = modelID
	reg := model.NewDefaultRegistry()
	if entry, ok := reg.GetModel(modelID); ok {
		st.Dialect = entry.Dialect
		if entry.BaseURL != "" {
			st.BaseURL = entry.BaseURL
		}
		return st
	}
	switch {
	case strings.Contains(modelID, ":"):
		st.Dialect = asternous.DialectOpenAI
		if st.BaseURL == "" || !isLocalModelEndpoint(st.BaseURL) {
			st.BaseURL = "http://127.0.0.1:11434/v1"
		}
	case strings.HasPrefix(modelID, "claude-"):
		st.Dialect = asternous.DialectAnthropic
		if st.BaseURL == "" {
			st.BaseURL = "https://api.anthropic.com"
		}
	case strings.HasPrefix(modelID, "gemini-"):
		st.Dialect = asternous.DialectGemini
		if st.BaseURL == "" {
			st.BaseURL = "https://generativelanguage.googleapis.com/v1beta"
		}
	}
	return st
}

// SettingsConfigPath returns <vaultRoot>/.asterlab/asternous-config.json.
func SettingsConfigPath(vaultRoot string) string {
	if strings.TrimSpace(vaultRoot) == "" {
		vaultRoot = "."
	}
	return filepath.Join(vaultRoot, ".asterlab", "asternous-config.json")
}

// SaveSettingsFile persists non-secret harness configuration to disk.
// Raw API keys are NEVER written; masked flags are cleared from the JSON payload.
func SaveSettingsFile(vaultRoot string, st SettingsState) error {
	sanitized := st
	sanitized.APIKeySet = false
	sanitized.APIKeyMasked = ""
	sanitized.ExaKeySet = false
	sanitized.ExaKeyMasked = ""

	p := SettingsConfigPath(vaultRoot)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(sanitized, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o600)
}

// LoadSettingsFile reads persisted non-secret settings from disk, falling back to DefaultSettings.
func LoadSettingsFile(vaultRoot string) (SettingsState, error) {
	p := SettingsConfigPath(vaultRoot)
	b, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return DefaultSettings(), nil
		}
		return DefaultSettings(), err
	}
	st := DefaultSettings()
	if err := json.Unmarshal(b, &st); err != nil {
		return DefaultSettings(), err
	}
	if st.ApprovalMode == "" {
		if st.AlwaysAskEdit {
			st.ApprovalMode = asternous.ApprovalAskEveryTime
		} else {
			st.ApprovalMode = asternous.ApprovalAutoEdit
		}
	}
	if st.CompactAfterMsgs == 12 {
		st.CompactAfterMsgs = 0
	}
	st.APIKeySet = false
	st.APIKeyMasked = ""
	st.ExaKeySet = false
	st.ExaKeyMasked = ""
	st.MaskSecrets = true // security invariant: always enabled
	return st, nil
}
