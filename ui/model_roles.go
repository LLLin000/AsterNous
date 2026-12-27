package ui

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/LLLin000/AsterNous/pkg/auth"
	"github.com/LLLin000/AsterNous/pkg/model"
)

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
