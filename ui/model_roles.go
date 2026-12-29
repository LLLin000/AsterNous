package ui

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/LLLin000/AsterNous/pkg/auth"
	"github.com/LLLin000/AsterNous/pkg/model"
)

// SemanticRoleSpec describes one user-facing semantic model role in the Tern-style
// Model Hub role configuration panel.
type SemanticRoleSpec struct {
	ID            string
	Tag           string
	Title         string
	Description   string
	RequireVision bool
}

// SemanticRoleSpecs lists all 6 scientific & workbench semantic roles in canonical order.
func SemanticRoleSpecs() []SemanticRoleSpec {
	return []SemanticRoleSpec{
		{ID: "default", Tag: "@default", Title: "默认对话", Description: "日常实验问答、方案起草与常规工具协作"},
		{ID: "fast", Tag: "@fast", Title: "轻快响应", Description: "标题摘要、短文本整理与低延迟辅助"},
		{ID: "deep", Tag: "@deep", Title: "深度推理", Description: "复杂统计设计、异常结果归因与多步规划"},
		{ID: "research", Tag: "@research", Title: "科研分析", Description: "文献综述、跨实验复盘与投稿证据溯源"},
		{ID: "translate", Tag: "@translate", Title: "学术翻译", Description: "PDF 阅读器划词瞬译与双语对照"},
		{ID: "ocr", Tag: "@ocr", Title: "视觉与解析", Description: "图表读取、实验照片识别与文档 OCR", RequireVision: true},
	}
}

// ExplicitRoleModel returns the user's explicit model override for role, or "".
func (s *ChatStore) ExplicitRoleModel(role string) string {
	if s == nil {
		return ""
	}
	return s.Settings.Peek().RoleModels.Get(role)
}

// SetRoleModel explicitly binds semantic role to modelID (pass "" to restore auto-recommend)
// and triggers persistence + reactive UI refresh.
func (s *ChatStore) SetRoleModel(role, modelID string) {
	if s == nil {
		return
	}
	st := s.Settings.Peek()
	st.RoleModels = st.RoleModels.With(role, modelID)
	if strings.EqualFold(strings.TrimSpace(role), "default") && strings.TrimSpace(modelID) != "" {
		st.ModelID = strings.TrimSpace(modelID)
	}
	s.Settings.Set(st)
	if strings.EqualFold(strings.TrimSpace(role), "default") && strings.TrimSpace(modelID) != "" {
		s.SelectModel(strings.TrimSpace(modelID))
	}
	if s.OnSettingsMutated != nil {
		s.OnSettingsMutated(st)
	}
	s.BumpAuthVersion()
}

// ClearRoleModel removes any explicit override for role, returning it to automatic recommendation.
func (s *ChatStore) ClearRoleModel(role string) {
	s.SetRoleModel(role, "")
}

// RoleBindingStatus summarizes the effective binding of one semantic role for UI display.
type RoleBindingStatus struct {
	ModelID     string
	ModelLabel  string
	Provider    string
	Explicit    bool
	Configured  bool
	RequireVis  bool
	Incompatible bool
}

// RoleStatus computes the honest live status of a semantic role.
func (s *ChatStore) RoleStatus(role string) RoleBindingStatus {
	if s == nil {
		return RoleBindingStatus{}
	}
	normRole := strings.ToLower(strings.TrimSpace(role))
	reqVis := normRole == "ocr" || normRole == "vision"
	entries := UnifiedModelEntries(s.ProbedModels.Peek()...)
	findEntry := func(id string) (model.CatalogEntry, bool) {
		for _, e := range entries {
			if strings.EqualFold(e.ID, id) {
				return e, true
			}
		}
		return model.CatalogEntry{}, false
	}

	explicitID := s.ExplicitRoleModel(normRole)
	_, resolvedID, ok := s.resolveModelRoleConfig(context.Background(), normRole)
	if ok && resolvedID != "" {
		lbl := resolvedID
		prov := ""
		if e, found := findEntry(resolvedID); found {
			if e.Label != "" {
				lbl = e.Label
			}
			prov = e.Provider
		}
		return RoleBindingStatus{
			ModelID:    resolvedID,
			ModelLabel: lbl,
			Provider:   prov,
			Explicit:   explicitID != "" && strings.EqualFold(explicitID, resolvedID),
			Configured: true,
			RequireVis: reqVis,
		}
	}
	// Honest unconfigured / incompatible state
	st := RoleBindingStatus{
		ModelID:    explicitID,
		ModelLabel: explicitID,
		Explicit:   explicitID != "",
		Configured: false,
		RequireVis: reqVis,
	}
	if explicitID != "" {
		if e, found := findEntry(explicitID); found {
			st.ModelLabel = e.Label
			st.Provider = e.Provider
			if reqVis && !e.SupportsVision && !model.SupportsVision(e.ID) {
				st.Incompatible = true
			}
		}
	}
	return st
}

// ResolveModelRole returns the authenticated model identifier currently mapped
// to semantic role ("ocr" / "vision" / "translate" / "fast" / "default" / "deep" / "research").
// Returns "" honestly when no authenticated model satisfies the role (zero fake-green).
func (s *ChatStore) ResolveModelRole(role string) string {
	_, label, ok := s.resolveModelRoleConfig(context.Background(), role)
	if !ok {
		return ""
	}
	return label
}

// TranslateText translates an academic excerpt using the user's configured AsterNous
// provider for the "translate" semantic role.
func (s *ChatStore) TranslateText(ctx context.Context, text string) (string, error) {
	if s == nil {
		return "", errors.New("AsterNous 尚未初始化")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cfg, _, ok := s.resolveModelRoleConfig(ctx, "translate")
	if !ok {
		return "", errors.New("未配置可用的翻译模型，请先在设置 → AsterNous AI 中配置模型凭据")
	}
	return model.TranslateAcademic(ctx, cfg, text)
}

func (s *ChatStore) resolveModelRoleConfig(ctx context.Context, role string) (model.Config, string, bool) {
	if s == nil {
		return model.Config{}, "", false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	st := s.Settings.Peek()
	reg := model.NewDefaultRegistry()
	normRole := strings.ToLower(strings.TrimSpace(role))

	tryBuild := func(dialect model.Dialect, baseURL, modelID, providerID string) (model.Config, string, bool) {
		if strings.TrimSpace(modelID) == "" || strings.TrimSpace(baseURL) == "" {
			return model.Config{}, "", false
		}
		if dialect == "" {
			dialect = model.DialectOpenAI
		}
		key, hdrs, authed := s.resolveStoreCredential(ctx, SettingsState{
			Dialect: dialect,
			BaseURL: baseURL,
			ModelID: modelID,
		}, providerID)
		if !authed && !isLocalModelEndpoint(baseURL) {
			return model.Config{}, "", false
		}
		return model.Config{
			Dialect: dialect,
			BaseURL: baseURL,
			APIKey:  key,
			Model:   modelID,
			Headers: hdrs,
		}, modelID, true
	}

	curModel := strings.TrimSpace(st.ModelID)
	curProv := providerIDForSettings(st)

	// 0. Honor explicit user role binding first (while still enforcing vision requirement for ocr/vision).
	if explicitID := st.RoleModels.Get(normRole); explicitID != "" {
		needVision := normRole == "ocr" || normRole == "vision"
		for _, entry := range UnifiedModelEntries(s.ProbedModels.Peek()...) {
			if !strings.EqualFold(entry.ID, explicitID) {
				continue
			}
			if needVision && !entry.SupportsVision && !model.SupportsVision(entry.ID) {
				break
			}
			if cfg, lbl, ok := tryBuild(entry.Dialect, entry.BaseURL, entry.ID, entry.ProviderID); ok {
				return cfg, lbl, true
			}
			break
		}
		// Also support custom/user-typed model IDs bound directly on the active provider endpoint.
		if !needVision || model.SupportsVision(explicitID) {
			if cfg, lbl, ok := tryBuild(st.Dialect, st.BaseURL, explicitID, curProv); ok {
				return cfg, lbl, true
			}
		}
	}

	// Vision/OCR role strictly requires a vision-capable model (never falsely claim text-only models).
	if normRole == "ocr" || normRole == "vision" {
		if curModel != "" && model.SupportsVision(curModel) {
			if cfg, lbl, ok := tryBuild(st.Dialect, st.BaseURL, curModel, curProv); ok {
				return cfg, lbl, true
			}
		}
		// Prefer vision model on the currently selected provider first, then any authenticated provider.
		for _, sameProv := range []bool{true, false} {
			for _, entry := range reg.ListModels() {
				if !entry.SupportsVision {
					continue
				}
				if sameProv && !strings.EqualFold(entry.ProviderID, curProv) {
					continue
				}
				if !sameProv && strings.EqualFold(entry.ProviderID, curProv) {
					continue
				}
				if cfg, lbl, ok := tryBuild(entry.Dialect, entry.BaseURL, entry.ID, entry.ProviderID); ok {
					return cfg, lbl, true
				}
			}
		}
		return model.Config{}, "", false
	}

	// Non-vision roles ("translate", "fast", "default", "deep", "research"):
	// Prefer active configured model or role-matched fast model on the same authenticated provider.
	targetRole := model.RoleDefault
	switch normRole {
	case "translate", "fast":
		targetRole = model.RoleFast
	case "deep":
		targetRole = model.RoleDeep
	case "research":
		targetRole = model.RoleResearch
	}

	if curModel != "" {
		// If translate/fast and same provider has a dedicated fast model with valid creds, try it first;
		// otherwise use the currently selected authenticated model directly.
		if targetRole != model.RoleDefault {
			cand := reg.ResolveRole(targetRole, curModel)
			if strings.EqualFold(cand.ProviderID, curProv) && cand.ID != "" {
				if cfg, lbl, ok := tryBuild(cand.Dialect, cand.BaseURL, cand.ID, cand.ProviderID); ok {
					return cfg, lbl, true
				}
			}
		}
		if cfg, lbl, ok := tryBuild(st.Dialect, st.BaseURL, curModel, curProv); ok {
			return cfg, lbl, true
		}
	}

	// Fallback: any authenticated non-local provider in AuthStore.
	if as := s.AuthStore(); as != nil {
		for _, spec := range auth.Catalog() {
			if spec.AuthKind == auth.AuthLocal {
				continue
			}
			if cred, ok := as.Resolve(ctx, spec.ID); ok && (cred.Token() != "" || (cred.Kind == "custom" && cred.BaseURL != "")) {
				baseURL := spec.DefaultBaseURL
				if strings.TrimSpace(cred.BaseURL) != "" {
					baseURL = cred.BaseURL
				}
				mID := spec.DefaultModel
				if mID == "" && len(spec.Models) > 0 {
					mID = spec.Models[0].ID
				}
				if cfg, lbl, ok := tryBuild(spec.Dialect, baseURL, mID, spec.ID); ok {
					return cfg, lbl, true
				}
			}
		}
	}
	return model.Config{}, "", false
}

func (s *ChatStore) resolveStoreCredential(ctx context.Context, st SettingsState, providerID string) (string, map[string]string, bool) {
	pid := strings.TrimSpace(providerID)
	if pid == "" {
		pid = providerIDForSettings(st)
	}
	as := s.AuthStore()
	if as != nil {
		if cred, ok := as.Resolve(ctx, pid); ok {
			if tok := cred.Token(); tok != "" {
				return tok, cloneHeaders(cred.ExtraHeaders), true
			}
			if cred.Origin == auth.OriginLocal {
				return "", cloneHeaders(cred.ExtraHeaders), true
			}
		}
		if base := strings.TrimRight(strings.ToLower(strings.TrimSpace(st.BaseURL)), "/"); base != "" {
			for _, spec := range auth.Catalog() {
				if spec.DefaultBaseURL != "" && strings.EqualFold(strings.TrimRight(spec.DefaultBaseURL, "/"), base) {
					if cred, ok := as.Resolve(ctx, spec.ID); ok && cred.Token() != "" {
						return cred.Token(), cloneHeaders(cred.ExtraHeaders), true
					}
				}
			}
		}
		if cred, ok := as.Resolve(ctx, "custom"); ok && cred.Token() != "" &&
			strings.EqualFold(strings.TrimRight(cred.BaseURL, "/"), strings.TrimRight(st.BaseURL, "/")) {
			return cred.Token(), cloneHeaders(cred.ExtraHeaders), true
		}
	}
	if !allowLegacyKeyFallback(pid, st, as != nil) {
		return "", nil, false
	}
	cur := s.Settings.Peek()
	curBase := strings.TrimRight(strings.ToLower(strings.TrimSpace(cur.BaseURL)), "/")
	reqBase := strings.TrimRight(strings.ToLower(strings.TrimSpace(st.BaseURL)), "/")
	if curBase != "" && reqBase != "" && curBase != reqBase {
		return "", nil, false
	}
	if k := s.APIKey(); k != "" {
		return k, nil, true
	}
	if k := strings.TrimSpace(os.Getenv("ASTERNOUS_API_KEY")); k != "" {
		return k, nil, true
	}
	return "", nil, false
}
