package aci

import (
	"context"
	"sort"
	"strings"
)

// ToolRankItem is an advisory candidate tool recommendation.
// Recommendations are strictly non-binding: they never hide or veto legal tools.
type ToolRankItem struct {
	ToolName  string   `json:"tool_name"`
	Component string   `json:"component,omitempty"`
	Score     float64  `json:"score"`
	Reason    string   `json:"reason,omitempty"`
	Examples  []string `json:"examples,omitempty"`
}

// ObjectLocateHint is an advisory candidate object match in the active document.
type ObjectLocateHint struct {
	ObjectID string  `json:"object_id"`
	Kind     string  `json:"kind"`
	Title    string  `json:"title,omitempty"`
	Score    float64 `json:"score"`
	Reason   string  `json:"reason,omitempty"`
}

// SemanticAdvisor provides optional, strictly non-binding Top-K tool ranking,
// object location hints, and short real call example recommendations (B3).
type SemanticAdvisor interface {
	Name() string
	Available() bool
	RankTools(ctx context.Context, query string, candidates []ToolRankItem, topK int) []ToolRankItem
	LocateObjects(ctx context.Context, query string, activeSelection string, objects []ObjectLocateHint, topK int) []ObjectLocateHint
	RecommendExamples(ctx context.Context, toolName string, query string, maxExamples int) []string
}

// KeywordAdvisor is the deterministic lexical/keyword SemanticAdvisor used by
// Arm C (ACIKeyword) and as the automatic fallback when no ONNX bundle is present.
type KeywordAdvisor struct{}

func (KeywordAdvisor) Name() string    { return "keyword" }
func (KeywordAdvisor) Available() bool { return true }

func (KeywordAdvisor) RankTools(_ context.Context, query string, candidates []ToolRankItem, topK int) []ToolRankItem {
	q := strings.ToLower(strings.TrimSpace(query))
	tokens := splitSearchTokens(q)
	out := make([]ToolRankItem, len(candidates))
	copy(out, candidates)

	// Build map of tool search terms from canonical catalog.
	termMap := toolSearchTermMap()
	for i := range out {
		score := 0.0
		hay := strings.ToLower(out[i].ToolName + " " + out[i].Component + " " + termMap[out[i].ToolName])
		if q != "" && strings.Contains(hay, q) {
			score += 2.0
		}
		for _, tok := range tokens {
			if strings.Contains(hay, tok) {
				score += 1.0
			}
		}
		out[i].Score = score
		if score > 0 {
			out[i].Reason = "keyword match"
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].ToolName < out[j].ToolName
	})
	if topK > 0 && topK < len(out) {
		out = out[:topK]
	}
	return out
}

func (KeywordAdvisor) LocateObjects(_ context.Context, query string, activeSelection string, objects []ObjectLocateHint, topK int) []ObjectLocateHint {
	q := strings.ToLower(strings.TrimSpace(query))
	tokens := splitSearchTokens(q)
	sel := strings.TrimSpace(activeSelection)
	out := make([]ObjectLocateHint, len(objects))
	copy(out, objects)

	for i := range out {
		score := 0.0
		reasons := []string{}
		if sel != "" && strings.EqualFold(out[i].ObjectID, sel) {
			score += 3.0
			reasons = append(reasons, "active_selection")
		}
		hay := strings.ToLower(out[i].ObjectID + " " + out[i].Kind + " " + out[i].Title)
		if q != "" && strings.Contains(hay, q) {
			score += 2.0
			reasons = append(reasons, "exact_substring")
		}
		for _, tok := range tokens {
			if strings.Contains(hay, tok) {
				score += 0.8
			}
		}
		out[i].Score = score
		if len(reasons) > 0 {
			out[i].Reason = strings.Join(reasons, "+")
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].ObjectID < out[j].ObjectID
	})
	if topK > 0 && topK < len(out) {
		out = out[:topK]
	}
	return out
}

func (KeywordAdvisor) RecommendExamples(_ context.Context, toolName string, _ string, maxExamples int) []string {
	exs := toolExamplesByName(toolName)
	if maxExamples > 0 && maxExamples < len(exs) {
		return append([]string(nil), exs[:maxExamples]...)
	}
	return append([]string(nil), exs...)
}

func splitSearchTokens(q string) []string {
	if q == "" {
		return nil
	}
	f := func(r rune) bool {
		return r == ' ' || r == ',' || r == ';' || r == '_' || r == '-' || r == '/' || r == ':' || r == '\t' || r == '\n'
	}
	raw := strings.FieldsFunc(q, f)
	seen := map[string]bool{}
	var out []string
	for _, t := range raw {
		t = strings.TrimSpace(t)
		if t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}
