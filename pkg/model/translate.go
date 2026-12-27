package model

import (
	"context"
	"errors"
	"strings"
	"unicode"

	"github.com/cloudwego/eino/schema"
)

// TranslateAcademic performs a concise, faithful single-shot academic translation
// using the supplied model.Config (OpenAI / Anthropic / Gemini / OpenCode Go).
// Non-CJK scientific text is translated into Simplified Chinese; predominantly
// CJK text is translated into clear academic English.
func TranslateAcademic(ctx context.Context, cfg Config, text string) (string, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", nil
	}
	if strings.TrimSpace(cfg.BaseURL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return "", errors.New("未配置可用的翻译模型，请在设置 → AsterNous AI 中配置模型与凭据")
	}
	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = 1024
	}
	if cfg.Temperature == 0 {
		cfg.Temperature = 0.2
	}
	adapter, err := NewAdapter(cfg)
	if err != nil {
		return "", err
	}
	targetLang := "简体中文"
	if isPredominantlyCJK(trimmed) {
		targetLang = "academic English"
	}
	sysPrompt := "You are a precise scientific translator. Translate the user's excerpt into " + targetLang +
		". Preserve all numerical values, statistical symbols, units, chemical/material formulas, gene/protein names, and citations accurately. Output ONLY the translation without commentary or markdown fences."
	resp, err := adapter.Generate(ctx, []*schema.Message{
		schema.SystemMessage(sysPrompt),
		schema.UserMessage(trimmed),
	})
	if err != nil {
		return "", err
	}
	if resp == nil {
		return "", errors.New("翻译模型返回空响应")
	}
	return strings.TrimSpace(resp.Content), nil
}

func isPredominantlyCJK(s string) bool {
	cjk, latin := 0, 0
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			cjk++
		} else if unicode.IsLetter(r) {
			latin++
		}
	}
	return cjk > 0 && cjk >= latin
}
