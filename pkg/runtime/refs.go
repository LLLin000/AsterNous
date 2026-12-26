package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/LLLin000/AsterNous/pkg/asterml"
	"github.com/LLLin000/AsterNous/pkg/host"
	"github.com/LLLin000/AsterNous/pkg/source"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

const (
	// DefaultMaxInlineRefs caps the number of unique @[label](uri) objects resolved per turn.
	DefaultMaxInlineRefs = 12
	// DefaultMaxInlineRefChars caps each resolved reference snippet (in runes) to protect context budget.
	DefaultMaxInlineRefChars = 1200

	refNotFoundFallback = "(未找到或已删除)"
)

var reInlineURIRef = regexp.MustCompile(`@\[([^\[\]\r\n]+)\]\(([a-zA-Z][a-zA-Z0-9+.-]*://[^\s)\r\n]+)\)`)

var supportedInlineRefSchemes = map[string]bool{
	"vault":    true,
	"pantry":   true,
	"vivarium": true,
	"calendar": true,
	"gallery":  true,
	"krt":      true,
	"run":      true,
	"timer":    true,
	"asterml":  true,
	"ledger":   true,
	"obj":      true,
	"reagent":  true,
	"doi":      true,
	"pmid":     true,
	"pmc":      true,
	"rrid":     true,
	"pubchem":  true,
	"source":   true,
}

var workspaceBackedRefSchemes = map[string]bool{
	"pantry":   true,
	"vivarium": true,
	"calendar": true,
	"gallery":  true,
	"krt":      true,
	"run":      true,
	"timer":    true,
}

// InlineReference represents a parsed @[label](uri) reference inside a user prompt.
type InlineReference struct {
	Raw    string `json:"raw"`
	Label  string `json:"label"`
	URI    string `json:"uri"`
	Scheme string `json:"scheme"`
}

// ResolvedReference holds the resolved payload (or graceful fallback) for an InlineReference.
type ResolvedReference struct {
	InlineReference
	Content   string `json:"content"`
	Found     bool   `json:"found"`
	Truncated bool   `json:"truncated,omitempty"`
}

// RefResolverDeps supplies optional host/router backends used to resolve inline URI references.
type RefResolverDeps struct {
	VaultRoot       string
	Workspace       host.WorkspaceHost
	Router          *source.Router
	Docs            host.DocumentHost
	Doc             *tx.LiveDocument
	WorkspaceLedger *WorkspaceLedger
	MaxRefs         int
	MaxCharsPerRef  int
}

// ParseInlineURIReferences extracts all supported @[label](uri) references in order of appearance.
func ParseInlineURIReferences(text string) []InlineReference {
	if !strings.Contains(text, "@[") {
		return nil
	}
	matches := reInlineURIRef.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	out := make([]InlineReference, 0, len(matches))
	for _, m := range matches {
		if len(m) < 3 {
			continue
		}
		label := strings.TrimSpace(m[1])
		uri := strings.TrimSpace(m[2])
		scheme := uriScheme(uri)
		if !supportedInlineRefSchemes[scheme] {
			continue
		}
		out = append(out, InlineReference{
			Raw:    m[0],
			Label:  label,
			URI:    uri,
			Scheme: scheme,
		})
	}
	return out
}

// FormatDisplayTextWithRefs converts @[label](uri) tokens into clean @label
// mentions and strips any injected harness envelope blocks for user bubble display.
func FormatDisplayTextWithRefs(text string) string {
	clean := StripSystemReminders(text)
	if !strings.Contains(clean, "@[") {
		return clean
	}
	return reInlineURIRef.ReplaceAllStringFunc(clean, func(raw string) string {
		m := reInlineURIRef.FindStringSubmatch(raw)
		if len(m) < 3 {
			return raw
		}
		if !supportedInlineRefSchemes[uriScheme(strings.TrimSpace(m[2]))] {
			return raw
		}
		lbl := strings.TrimSpace(m[1])
		if lbl == "" {
			return raw
		}
		return "@" + lbl
	})
}

// ResolveInlineURIReferences parses unique supported @[label](uri) tokens from
// userText, resolves each via WorkspaceHost / SourceRouter / DocumentHost under
// strict count and character budgets, and formats a compact KV-cache-safe
// <referenced_objects> block to append only to the current user turn.
func ResolveInlineURIReferences(ctx context.Context, userText string, deps RefResolverDeps) (string, []ResolvedReference) {
	parsed := ParseInlineURIReferences(userText)
	if len(parsed) == 0 {
		return "", nil
	}
	maxRefs := deps.MaxRefs
	if maxRefs <= 0 {
		maxRefs = DefaultMaxInlineRefs
	}
	maxChars := deps.MaxCharsPerRef
	if maxChars <= 0 {
		maxChars = DefaultMaxInlineRefChars
	}

	seen := make(map[string]bool, len(parsed))
	unique := make([]InlineReference, 0, min(len(parsed), maxRefs))
	omitted := 0
	for _, ref := range parsed {
		if seen[ref.URI] {
			continue
		}
		seen[ref.URI] = true
		if len(unique) >= maxRefs {
			omitted++
			continue
		}
		unique = append(unique, ref)
	}

	resolved := make([]ResolvedReference, 0, len(unique))
	for _, ref := range unique {
		body, found := resolveSingleInlineURI(ctx, ref, deps, maxChars)
		truncated := false
		if !found || strings.TrimSpace(body) == "" {
			found = false
			body = refNotFoundFallback
		} else {
			body = strings.TrimSpace(body)
			runes := []rune(body)
			if len(runes) > maxChars {
				body = string(runes[:maxChars]) + "\n... [truncated]"
				truncated = true
			}
		}
		resolved = append(resolved, ResolvedReference{
			InlineReference: ref,
			Content:         body,
			Found:           found,
			Truncated:       truncated,
		})
	}

	var b strings.Builder
	b.WriteString("<referenced_objects>\n")
	for i, rr := range resolved {
		fmt.Fprintf(&b, "[%d] @%s (%s)\n%s\n", i+1, rr.Label, rr.URI, rr.Content)
	}
	if omitted > 0 {
		fmt.Fprintf(&b, "(+%d additional references omitted due to %d-ref budget)\n", omitted, maxRefs)
	}
	b.WriteString("</referenced_objects>")
	return b.String(), resolved
}

func resolveSingleInlineURI(ctx context.Context, ref InlineReference, deps RefResolverDeps, maxChars int) (string, bool) {
	uri := ref.URI
	scheme := ref.Scheme

	if workspaceBackedRefSchemes[scheme] {
		if deps.Workspace != nil {
			if out, err := deps.Workspace.ReadWorkspace(uri, "", 0, 0); err == nil && strings.TrimSpace(out) != "" {
				return out, true
			}
		}
		if deps.Router != nil {
			if rec, err := deps.Router.Read(ctx, uri, source.ReadOptions{Limit: maxChars * 4}); err == nil && strings.TrimSpace(rec.Content) != "" {
				return rec.Content, true
			}
		}
		return "", false
	}

	switch scheme {
	case "vault":
		if deps.Workspace != nil {
			if out, err := deps.Workspace.ReadWorkspace(uri, "", 0, 0); err == nil && strings.TrimSpace(out) != "" {
				return out, true
			}
		}
		normURI := uri
		if strings.HasPrefix(uri, "vault://file/") {
			normURI = "vault://" + strings.TrimPrefix(uri, "vault://file/")
		}
		if deps.Router != nil {
			if rec, err := deps.Router.Read(ctx, normURI, source.ReadOptions{Limit: maxChars * 4}); err == nil && strings.TrimSpace(rec.Content) != "" {
				return rec.Content, true
			}
		}
		if deps.VaultRoot != "" {
			if content, ok := readSafeVaultRefFile(deps.VaultRoot, normURI); ok {
				return content, true
			}
		}
		return "", false

	case "asterml":
		normURI := strings.TrimSuffix(uri, "/")
		if normURI == "asterml://current" {
			normURI = "asterml://current/raw"
		}
		if deps.Docs != nil {
			if out, err := deps.Docs.Inspect(normURI); err == nil && strings.TrimSpace(out) != "" {
				return out, true
			}
		}
		if deps.Doc != nil {
			if normURI == "asterml://current/raw" {
				return deps.Doc.Buffer, strings.TrimSpace(deps.Doc.Buffer) != ""
			}
			if out, err := asterml.ReadURI(deps.Doc.Buffer, normURI); err == nil && strings.TrimSpace(out) != "" {
				return out, true
			}
		}
		return "", false

	case "ledger":
		if deps.WorkspaceLedger != nil {
			if b, err := deps.WorkspaceLedger.SnapshotJSON(); err == nil && len(b) > 0 {
				return string(b), true
			}
		}
		return "", false

	default:
		if deps.Workspace != nil {
			if out, err := deps.Workspace.ReadWorkspace(uri, "", 0, 0); err == nil && strings.TrimSpace(out) != "" {
				return out, true
			}
		}
		if deps.Router != nil {
			if rec, err := deps.Router.Read(ctx, uri, source.ReadOptions{Limit: maxChars * 4}); err == nil {
				if strings.TrimSpace(rec.Content) != "" {
					return rec.Content, true
				}
				if b, merr := json.Marshal(rec); merr == nil && len(b) > 2 {
					return string(b), true
				}
			}
		}
		return "", false
	}
}

func readSafeVaultRefFile(vaultRoot, vaultURI string) (string, bool) {
	rel := strings.TrimPrefix(vaultURI, "vault://")
	rel = strings.TrimPrefix(rel, "file/")
	rel = strings.TrimLeft(rel, "/")
	if rel == "" || strings.Contains(rel, "..") {
		return "", false
	}
	absRoot, err := filepath.Abs(vaultRoot)
	if err != nil {
		return "", false
	}
	target := filepath.Join(absRoot, filepath.FromSlash(rel))
	cleanTarget, err := filepath.Abs(target)
	if err != nil {
		return "", false
	}
	relCheck, err := filepath.Rel(absRoot, cleanTarget)
	if err != nil || strings.HasPrefix(relCheck, "..") || filepath.IsAbs(relCheck) {
		return "", false
	}
	info, err := os.Stat(cleanTarget)
	if err != nil || info.IsDir() {
		return "", false
	}
	data, err := os.ReadFile(cleanTarget)
	if err != nil {
		return "", false
	}
	return string(data), true
}

func uriScheme(uri string) string {
	idx := strings.Index(uri, "://")
	if idx <= 0 {
		return ""
	}
	return strings.ToLower(uri[:idx])
}
