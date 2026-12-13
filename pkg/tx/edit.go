package tx

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

func HashlineTag(lineNo int, text string) string {
	sum := sha256.Sum256([]byte(text))
	return fmt.Sprintf("%d:%s", lineNo, hex.EncodeToString(sum[:2]))
}

// NormalizeHash strips an optional "sha256:" prefix so bare SHA-256 hex and
// astercmd.DocumentHash values compare identically.
func NormalizeHash(h string) string {
	h = strings.TrimSpace(h)
	return strings.TrimPrefix(h, "sha256:")
}

type EditOp struct {
	Anchor        string         `json:"anchor,omitempty"`
	Replacement   string         `json:"replacement,omitempty"`
	TargetBlockID string         `json:"target_block_id,omitempty"`
	Field         string         `json:"field,omitempty"`
	Value         string         `json:"value,omitempty"`
	CommandID     string         `json:"command_id,omitempty"`
	Args          map[string]any `json:"args,omitempty"`
	ClientRef     string         `json:"client_ref,omitempty"`
}

func ApplyHybridEdit(src string, ops []EditOp) (string, error) {
	lines := strings.Split(src, "\n")
	for _, op := range ops {
		switch {
		case op.CommandID != "":
			return "", fmt.Errorf("semantic command_id %q requires an astercore-backed host", op.CommandID)
		case op.Anchor != "":
			parts := strings.SplitN(op.Anchor, ":", 2)
			if len(parts) != 2 {
				return "", fmt.Errorf("invalid hashline anchor %q", op.Anchor)
			}
			ln, err := strconv.Atoi(parts[0])
			if err != nil || ln < 1 || ln > len(lines) {
				return "", fmt.Errorf("hashline %q out of range", op.Anchor)
			}
			actual := HashlineTag(ln, lines[ln-1])
			if actual != op.Anchor {
				return "", fmt.Errorf("hashline mismatch at line %d: got %s, want %s", ln, actual, op.Anchor)
			}
			lines[ln-1] = op.Replacement
		case op.TargetBlockID != "":
			if op.Field == "" {
				return "", fmt.Errorf("field must not be empty")
			}
			var err error
			lines, err = patchBlockByID(lines, op.TargetBlockID, op.Field, op.Value)
			if err != nil {
				return "", err
			}
		default:
			return "", fmt.Errorf("edit op must specify Anchor, TargetBlockID, or CommandID")
		}
	}
	out := strings.Join(lines, "\n")
	if err := validateFences(out); err != nil {
		return "", err
	}
	return out, nil
}

func patchBlockByID(lines []string, blockID, field, value string) ([]string, error) {
	inFence, matched := false, false
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "```") {
			if !inFence {
				inFence, matched = true, false
			} else if matched {
				return nil, fmt.Errorf("field %q not found in block %q", field, blockID)
			} else {
				inFence = false
			}
			continue
		}
		if !inFence {
			continue
		}
		if trim == "id: "+blockID {
			matched = true
			continue
		}
		if matched && strings.HasPrefix(trim, field+":") {
			indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
			lines[i] = indent + field + ": " + value
			return lines, nil
		}
	}
	if inFence {
		return nil, fmt.Errorf("unbalanced fenced code blocks")
	}
	return nil, fmt.Errorf("block id %q not found", blockID)
}

func validateFences(src string) error {
	var fence string
	for _, line := range strings.Split(src, "\n") {
		trim := strings.TrimSpace(line)
		if !strings.HasPrefix(trim, "```") {
			continue
		}
		count := len(trim) - len(strings.TrimLeft(trim, "`"))
		if count < 3 {
			continue
		}
		if fence == "" {
			fence = strings.Repeat("`", count)
			continue
		}
		if strings.Trim(trim, "`") == "" && count >= len(fence) {
			fence = ""
		}
	}
	if fence != "" {
		return fmt.Errorf("unbalanced fenced code blocks")
	}
	return nil
}

// UnifiedDiff returns a compact unified-format diff with the changed span and context.
func UnifiedDiff(oldSrc, newSrc, path string) string {
	oldLines, newLines := strings.Split(oldSrc, "\n"), strings.Split(newSrc, "\n")
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix && oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}
	if prefix == len(oldLines) && prefix == len(newLines) {
		return ""
	}
	start := prefix + 1
	oldCount, newCount := len(oldLines)-prefix-suffix, len(newLines)-prefix-suffix
	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n@@ -%d,%d +%d,%d @@\n", path, path, start, oldCount, start, newCount)
	for _, line := range oldLines[prefix : len(oldLines)-suffix] {
		b.WriteString("-" + line + "\n")
	}
	for _, line := range newLines[prefix : len(newLines)-suffix] {
		b.WriteString("+" + line + "\n")
	}
	return b.String()
}
