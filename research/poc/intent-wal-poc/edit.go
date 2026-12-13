package intentwal

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

// HashlineTag produces a short 4-hex-char OMP-style anchor for a line.
func HashlineTag(lineNo int, text string) string {
	sum := sha256.Sum256([]byte(text))
	return fmt.Sprintf("%d:%s", lineNo, hex.EncodeToString(sum[:2]))
}

type EditOp struct {
	// Mode 1: OMP-style hashline prose edit (1-based "line:hash" anchor).
	Anchor      string
	Replacement string

	// Mode 2: Stable-ID targeted patch for structured AsterML fenced blocks.
	TargetBlockID string
	Field         string
	Value         string
}

// ApplyHybridEdit applies surgical edits to a hybrid Markdown+AsterML document
// without mixing governance/approval logic into the edit primitive itself.
func ApplyHybridEdit(src string, ops []EditOp) (string, error) {
	lines := strings.Split(src, "\n")
	for _, op := range ops {
		switch {
		case op.Anchor != "":
			parts := strings.SplitN(op.Anchor, ":", 2)
			if len(parts) != 2 {
				return "", fmt.Errorf("invalid hashline anchor %q", op.Anchor)
			}
			ln, err := strconv.Atoi(parts[0])
			if err != nil || ln < 1 || ln > len(lines) {
				return "", fmt.Errorf("hashline %d out of range", ln)
			}
			actual := HashlineTag(ln, lines[ln-1])
			if actual != op.Anchor {
				return "", fmt.Errorf("hashline mismatch at line %d: got %s, want %s", ln, actual, op.Anchor)
			}
			lines[ln-1] = op.Replacement

		case op.TargetBlockID != "":
			var err error
			lines, err = patchBlockByID(lines, op.TargetBlockID, op.Field, op.Value)
			if err != nil {
				return "", err
			}

		default:
			return "", fmt.Errorf("edit op must specify Anchor or TargetBlockID")
		}
	}
	out := strings.Join(lines, "\n")
	if err := validateAsterML(out); err != nil {
		return "", err
	}
	return out, nil
}

func patchBlockByID(lines []string, blockID, field, value string) ([]string, error) {
	inFence := false
	matchedBlock := false
	for i := 0; i < len(lines); i++ {
		trim := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trim, "```") {
			if !inFence {
				inFence = true
				matchedBlock = false
			} else {
				if matchedBlock {
					return nil, fmt.Errorf("field %q not found in block %q", field, blockID)
				}
				inFence = false
			}
			continue
		}
		if !inFence {
			continue
		}
		if trim == "id: "+blockID {
			matchedBlock = true
			continue
		}
		if matchedBlock && strings.HasPrefix(trim, field+":") {
			indent := lines[i][:len(lines[i])-len(strings.TrimLeft(lines[i], " \t"))]
			lines[i] = indent + field + ": " + value
			return lines, nil
		}
	}
	return nil, fmt.Errorf("block id %q not found", blockID)
}

func validateAsterML(src string) error {
	fences := 0
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fences++
		}
	}
	if fences%2 != 0 {
		return fmt.Errorf("unbalanced fenced code blocks (%d)", fences)
	}
	return nil
}
