package runtime

import (
	"path/filepath"
	"strings"
)

// ApprovalMode governs the 3-tier write confirmation policy inside a Session.
// Default is ApprovalAutoEdit (workspace full permission inside VaultRoot) while
// ALWAYS enforcing ModeLab read-only shield, LOCKED_RECORDED_DATA, and
// PINNED_WELLS_LOCKED regardless of ApprovalMode.
type ApprovalMode string

const (
	// ApprovalAutoEdit auto-applies valid edits inside VaultRoot without modal
	// fatigue (still blocked by ModeLab, LOCKED_RECORDED_DATA, PINNED_WELLS_LOCKED).
	ApprovalAutoEdit ApprovalMode = "auto-edit"
	// ApprovalSessionSmart asks once per (tool, target URI) category per session;
	// subsequent calls matching a session grant auto-apply.
	ApprovalSessionSmart ApprovalMode = "session-smart"
	// ApprovalAskEveryTime requires explicit confirmation on every mutating write.
	ApprovalAskEveryTime ApprovalMode = "ask-every-time"
)

// ResolveApprovalMode resolves the effective ApprovalMode from explicit config
// and legacy boolean flags.
//
// Precedence:
//  1. alwaysAsk == true        -> ApprovalAskEveryTime (strict backwards compatibility)
//  2. explicit != ""           -> explicit
//  3. autoApprove == true      -> ApprovalAutoEdit
//  4. default (neither is set) -> ApprovalAutoEdit (workspace full permission)
func ResolveApprovalMode(explicit ApprovalMode, alwaysAsk, autoApprove bool) ApprovalMode {
	if alwaysAsk {
		return ApprovalAskEveryTime
	}
	switch ApprovalMode(strings.ToLower(strings.TrimSpace(string(explicit)))) {
	case ApprovalAutoEdit:
		return ApprovalAutoEdit
	case ApprovalSessionSmart:
		return ApprovalSessionSmart
	case ApprovalAskEveryTime:
		return ApprovalAskEveryTime
	}
	if autoApprove {
		return ApprovalAutoEdit
	}
	return ApprovalAutoEdit
}

func approvalGrantKey(toolName, uri string) string {
	tn := strings.ToLower(strings.TrimSpace(toolName))
	u := strings.ToLower(strings.TrimSpace(uri))
	if u == "" {
		return tn
	}
	return tn + "::" + u
}

// isURIWithinVault ensures ApprovalAutoEdit only auto-applies writes targeting
// logical workspace/document URIs or paths strictly within vaultRoot.
// ask_user:// and external network schemes (http://, https://, file://, etc.)
// are never auto-approved here.
func isURIWithinVault(vaultRoot, uri string) bool {
	u := strings.TrimSpace(uri)
	if u == "" {
		return true
	}
	low := strings.ToLower(u)
	for _, prefix := range []string{
		"asterml://", "ledger://", "obj://", "scene://", "viz://", "draft://", "plate://",
		"pantry://", "vivarium://", "calendar://", "gallery://", "krt://",
		"timer://", "run://", "ui://", "app://", "cfg://", "eval://", "act://",
	} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	if strings.HasPrefix(low, "vault://") {
		rel := u[len("vault://"):]
		rel = strings.ReplaceAll(rel, "\\", "/")
		rel = strings.TrimPrefix(rel, "/")
		if strings.Contains(rel, "..") {
			clean := filepath.Clean(rel)
			if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || strings.HasPrefix(clean, "../") || filepath.IsAbs(clean) {
				return false
			}
		}
		return true
	}
	if strings.Contains(u, "://") {
		return false
	}
	// Bare filesystem path check.
	if vaultRoot == "" {
		return !strings.Contains(u, "..")
	}
	absVault, err := filepath.Abs(vaultRoot)
	if err != nil {
		return false
	}
	candidate := u
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(absVault, candidate)
	}
	absCand, err := filepath.Abs(candidate)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absVault, absCand)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel))
}
