package runtime

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterCore/docengine"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

// TextEdit is one OMP-style replace operation.
// When OldText is empty, NewText is appended cleanly to the end of the document.
type TextEdit struct {
	OldText string `json:"old_text"`
	NewText string `json:"new_text"`
	All     bool   `json:"all,omitempty"`
}

func decodeStrictStringField(m map[string]json.RawMessage, loc string, keys ...string) (string, bool, error) {
	for _, k := range keys {
		raw, ok := m[k]
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "null" {
			return "", false, codedErr(
				"INVALID_ARGS",
				fmt.Sprintf("field %q in %s must be a string, not null", k, loc),
				"check exact parameter names and retry",
			)
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", false, codedErr(
				"INVALID_ARGS",
				fmt.Sprintf("field %q in %s must be a string: %v", k, loc, err),
				"check exact parameter names and retry",
			)
		}
		return s, true, nil
	}
	return "", false, nil
}

func decodeStrictBoolField(m map[string]json.RawMessage, loc string, keys ...string) (bool, bool, error) {
	for _, k := range keys {
		raw, ok := m[k]
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "null" {
			continue
		}
		var b bool
		if err := json.Unmarshal(raw, &b); err != nil {
			return false, false, codedErr(
				"INVALID_ARGS",
				fmt.Sprintf("field %q in %s must be a boolean: %v", k, loc, err),
				"check exact parameter names and retry",
			)
		}
		return b, true, nil
	}
	return false, false, nil
}

var allowedTextEditKeys = map[string]bool{
	"old_text":    true,
	"oldText":     true,
	"search":      true,
	"find":        true,
	"before":      true,
	"new_text":    true,
	"newText":     true,
	"replace":     true,
	"replacement": true,
	"after":       true,
	"append":      true,
	"all":         true,
	"replace_all": true,
	"replaceAll":  true,
	"delete":      true,
}

const editVerbatimExampleJSON = `{"uri":"asterml://current","edits":[{"old_text":"exact line","new_text":"replacement line"}]}`

func unmarshalTextEdit(data []byte, loc string) (TextEdit, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return TextEdit{}, codedErr("INVALID_ARGS", fmt.Sprintf("malformed JSON object in %s: %v", loc, err), "check exact parameter names and retry; example: "+editVerbatimExampleJSON)
	}
	if m == nil {
		return TextEdit{}, codedErr("INVALID_ARGS", fmt.Sprintf("%s must be a JSON object", loc), "check exact parameter names and retry; example: "+editVerbatimExampleJSON)
	}
	// Reject ANY unknown key deterministically (sorted order) — never silently swallow typos like new_string or content!
	unknown := make([]string, 0)
	for k := range m {
		if !allowedTextEditKeys[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return TextEdit{}, codedErr(
			"INVALID_ARGS",
			fmt.Sprintf("unknown field %q in %s; expected: old_text (required), new_text (required; pass \"\" explicitly to delete), all (optional)", unknown[0], loc),
			"check exact parameter names and retry; example: "+editVerbatimExampleJSON,
		)
	}

	oldVal, hasOld, err := decodeStrictStringField(m, loc, "old_text", "oldText", "search", "find", "before")
	if err != nil {
		return TextEdit{}, err
	}
	newVal, hasNew, err := decodeStrictStringField(m, loc, "new_text", "newText", "replace", "replacement", "after")
	if err != nil {
		return TextEdit{}, err
	}
	appendVal, hasAppend, err := decodeStrictStringField(m, loc, "append")
	if err != nil {
		return TextEdit{}, err
	}
	allVal, _, err := decodeStrictBoolField(m, loc, "all", "replace_all", "replaceAll")
	if err != nil {
		return TextEdit{}, err
	}
	delVal, _, err := decodeStrictBoolField(m, loc, "delete")
	if err != nil {
		return TextEdit{}, err
	}

	if !hasOld && !hasNew && !hasAppend {
		return TextEdit{}, codedErr(
			"INVALID_ARGS",
			fmt.Sprintf("%s must include old_text and new_text (or append)", loc),
			`expected: old_text (required), new_text (required; pass "" explicitly to delete), all (optional); example: `+editVerbatimExampleJSON,
		)
	}
	if hasAppend {
		if hasOld && oldVal != "" {
			return TextEdit{}, codedErr("INVALID_ARGS", fmt.Sprintf("%s cannot combine non-empty old_text with append", loc), `use either {old_text, new_text} or {append}`)
		}
		if hasNew && newVal != "" {
			return TextEdit{}, codedErr("INVALID_ARGS", fmt.Sprintf("%s cannot combine non-empty new_text with append", loc), `use either {old_text, new_text} or {append}`)
		}
		return TextEdit{
			OldText: "",
			NewText: appendVal,
			All:     false,
		}, nil
	}
	// Never silently default omitted new_text to "" (prevents silent deletion!).
	if !hasNew && !delVal {
		return TextEdit{}, codedErr(
			"INVALID_ARGS",
			fmt.Sprintf(`missing required field "new_text" in %s (never omit new_text; pass "new_text": "" explicitly to delete)`, loc),
			"check exact parameter names and retry; example: "+editVerbatimExampleJSON,
		)
	}
	if delVal {
		if !hasOld || oldVal == "" {
			return TextEdit{}, codedErr("INVALID_ARGS", fmt.Sprintf("delete:true in %s requires non-empty old_text", loc), "specify old_text to delete")
		}
		if hasNew && newVal != "" {
			return TextEdit{}, codedErr("INVALID_ARGS", fmt.Sprintf("%s cannot combine delete:true with non-empty new_text", loc), `pass "new_text": "" or omit new_text when delete:true`)
		}
		newVal = ""
	}
	if oldVal == newVal {
		return TextEdit{}, codedErr(
			"NO_OP_EDIT",
			fmt.Sprintf("no-op edit in %s: old_text and new_text are identical", loc),
			"provide a different new_text or remove the redundant edit",
		)
	}
	return TextEdit{
		OldText: oldVal,
		NewText: newVal,
		All:     allVal,
	}, nil
}

// UnmarshalJSON decodes a single TextEdit strictly via map[string]json.RawMessage:
// accepts canonical fields (old_text, new_text, all) and unambiguous aliases
// (oldText/search/find/before, newText/replace/replacement/after, replace_all/replaceAll,
// append, delete), rejects unknown keys immediately, and rejects omitted new_text
// so missing replacement text never silently deletes content.
func (e *TextEdit) UnmarshalJSON(data []byte) error {
	ed, err := unmarshalTextEdit(data, "edit")
	if err != nil {
		return err
	}
	*e = ed
	return nil
}

// SnapshotTag computes the compact 4-uppercase-hex snapshot tag (e.g. "#A1B2")
// from the SHA-256 digest of content.
func SnapshotTag(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "#" + strings.ToUpper(hex.EncodeToString(sum[:2]))
}

// LineHash computes the compact 2-lowercase-hex content hash for a single line
// (ignoring trailing \r so CRLF/LF line hashes remain stable).
func LineHash(line string) string {
	clean := strings.TrimRight(line, "\r")
	sum := sha256.Sum256([]byte(clean))
	return hex.EncodeToString(sum[:1])
}

// splitLogicalLines splits content into 1-indexed logical lines while recording
// whether content ended with a trailing newline (and whether CRLF was used).
func splitLogicalLines(content string) (lines []string, trailingNL bool, crlf bool) {
	if content == "" {
		return nil, false, false
	}
	crlf = strings.Contains(content, "\r\n")
	norm := strings.ReplaceAll(content, "\r\n", "\n")
	if strings.HasSuffix(norm, "\n") {
		trailingNL = true
		norm = strings.TrimSuffix(norm, "\n")
	}
	if norm == "" {
		return []string{""}, trailingNL, crlf
	}
	return strings.Split(norm, "\n"), trailingNL, crlf
}

func joinLogicalLines(lines []string, trailingNL, crlf bool) string {
	if len(lines) == 0 {
		return ""
	}
	out := strings.Join(lines, "\n")
	if trailingNL {
		out += "\n"
	}
	if crlf {
		out = strings.ReplaceAll(out, "\n", "\r\n")
	}
	return out
}

// FormatHashlines formats content into OMP hashline representation:
//   - tag: 4-hex snapshot tag (e.g. "#A1B2")
//   - numbered: lines formatted as "12#a3| <exact line text>"
func FormatHashlines(content string) (tag string, numbered string) {
	tag = SnapshotTag(content)
	lines, _, _ := splitLogicalLines(content)
	if len(lines) == 0 {
		return tag, ""
	}
	var b strings.Builder
	b.Grow(len(content) + len(lines)*10)
	for i, line := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%d#%s| %s", i+1, LineHash(line), line)
	}
	return tag, b.String()
}

// FormatHashlinesWithHeader prepends the OMP snapshot header "[<name>#TAG]"
// (or "[#TAG]" when name is empty) above FormatHashlines output.
func FormatHashlinesWithHeader(name, content string) (tag string, out string) {
	tag, numbered := FormatHashlines(content)
	hdr := "[" + strings.TrimSpace(name) + tag + "]"
	if numbered == "" {
		return tag, hdr
	}
	return tag, hdr + "\n" + numbered
}

var (
	reOMPHashlinePrefix    = regexp.MustCompile(`^\s*\d+#[0-9a-fA-F]{2}\| ?`)
	reLegacyHashlinePrefix = regexp.MustCompile(`^\s*\d+:[0-9a-fA-F]{4} \| ?`)
	reSnapshotHeaderLine   = regexp.MustCompile(`^\s*\[[^\]]*#[0-9a-fA-F]{4}\]\s*$`)
)

// StripHashlinePrefixes removes accidentally copied OMP ("12#a3| ") or legacy
// ("12:a3f1 | ") line prefixes and leading snapshot header lines ("[file#A1B2]")
// while preserving all indentation after the single separator space.
func StripHashlinePrefixes(text string) string {
	if text == "" {
		return ""
	}
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	rawLines := strings.Split(norm, "\n")

	// Drop a leading snapshot header line only when followed by hashline-prefixed content.
	if len(rawLines) > 1 && reSnapshotHeaderLine.MatchString(rawLines[0]) &&
		(reOMPHashlinePrefix.MatchString(rawLines[1]) || reLegacyHashlinePrefix.MatchString(rawLines[1])) {
		rawLines = rawLines[1:]
	}

	out := make([]string, len(rawLines))
	for i, ln := range rawLines {
		if loc := reOMPHashlinePrefix.FindStringIndex(ln); loc != nil {
			out[i] = ln[loc[1]:]
		} else if loc := reLegacyHashlinePrefix.FindStringIndex(ln); loc != nil {
			out[i] = ln[loc[1]:]
		} else {
			out[i] = ln
		}
	}
	res := strings.Join(out, "\n")
	if strings.Contains(text, "\r\n") {
		res = strings.ReplaceAll(res, "\n", "\r\n")
	}
	return res
}

// ApplyOMPEdits applies one or more OMP-style replace/append edits sequentially.
// Matching strategy per edit:
//  1. OldText == "" -> clean append to end of document.
//  2. Exact substring match (with strict uniqueness guard unless All=true).
//  3. Fuzzy line-ending / trailing-whitespace / Unicode-punctuation normalized match.
//  4. Indentation-normalized line-block match (re-indenting NewText to target indent).
//  5. Single-line trimmed fallback.
//
// On ambiguity, returns [AMBIGUOUS_EDIT] with exact matching line numbers.
// On miss, returns [EDIT_NOT_FOUND] with the closest candidate line hint.
func ApplyOMPEdits(src string, edits []TextEdit) (string, error) {
	if len(edits) == 0 {
		return "", codedErr("INVALID_ARGS", "at least one edit is required", `provide edits:[{old_text,new_text}], top-level old_text/new_text, or patch`)
	}
	hadCRLF := strings.Contains(src, "\r\n")
	working := strings.ReplaceAll(src, "\r\n", "\n")

	for idx, ed := range edits {
		oldText := strings.ReplaceAll(StripHashlinePrefixes(ed.OldText), "\r\n", "\n")
		newText := strings.ReplaceAll(StripHashlinePrefixes(ed.NewText), "\r\n", "\n")

		if oldText == newText {
			return "", codedErr(
				"NO_OP_EDIT",
				fmt.Sprintf("edit[%d] is a no-op: old_text and new_text are identical", idx),
				"provide a different new_text or remove the redundant edit",
			)
		}

		// Append mode when OldText is empty.
		if oldText == "" {
			switch {
			case working == "":
				working = newText
			case strings.HasSuffix(working, "\n") || strings.HasPrefix(newText, "\n"):
				working += newText
			default:
				working += "\n" + newText
			}
			continue
		}

		// 1. Exact substring match.
		offsets := findAllExactOffsets(working, oldText)
		if len(offsets) == 1 {
			pos := offsets[0]
			working = working[:pos] + newText + working[pos+len(oldText):]
			continue
		}
		if len(offsets) > 1 {
			if ed.All {
				working = strings.ReplaceAll(working, oldText, newText)
				continue
			}
			return "", ambiguousEditErr(idx, working, offsets)
		}

		// 2. Fuzzy line-window matching (trailing-space / smart-punctuation / indentation).
		next, matched, err := applyFuzzyReplace(working, oldText, newText, ed.All, idx)
		if err != nil {
			return "", err
		}
		if matched {
			working = next
			continue
		}

		// 3. Self-healing EDIT_NOT_FOUND with closest line candidate.
		return "", notFoundEditErr(idx, working, oldText)
	}

	if hadCRLF {
		working = strings.ReplaceAll(working, "\n", "\r\n")
	}
	return working, nil
}

func findAllExactOffsets(haystack, needle string) []int {
	if needle == "" {
		return nil
	}
	var out []int
	start := 0
	for {
		idx := strings.Index(haystack[start:], needle)
		if idx < 0 {
			break
		}
		abs := start + idx
		out = append(out, abs)
		start = abs + len(needle)
	}
	return out
}

func lineNumberAtByte(text string, byteOffset int) int {
	if byteOffset <= 0 {
		return 1
	}
	if byteOffset > len(text) {
		byteOffset = len(text)
	}
	return 1 + strings.Count(text[:byteOffset], "\n")
}

func ambiguousEditErr(editIdx int, doc string, byteOffsets []int) error {
	lineNums := make([]string, 0, len(byteOffsets))
	for _, off := range byteOffsets {
		lineNums = append(lineNums, strconv.Itoa(lineNumberAtByte(doc, off)))
	}
	return codedErr(
		"AMBIGUOUS_EDIT",
		fmt.Sprintf("edit[%d] old_text matched %d locations (lines %s)", editIdx, len(byteOffsets), strings.Join(lineNums, ", ")),
		"include 1-2 surrounding lines, set all:true, or use patch with LINE#HASH",
	)
}

func ambiguousLineMatchesErr(editIdx int, lineNums []int) error {
	strs := make([]string, len(lineNums))
	for i, ln := range lineNums {
		strs[i] = strconv.Itoa(ln)
	}
	return codedErr(
		"AMBIGUOUS_EDIT",
		fmt.Sprintf("edit[%d] old_text matched %d locations (lines %s)", editIdx, len(lineNums), strings.Join(strs, ", ")),
		"include 1-2 surrounding lines, set all:true, or use patch with LINE#HASH",
	)
}

func normalizeFuzzyLine(s string) string {
	s = strings.TrimRight(s, " \t\r")
	replacer := strings.NewReplacer(
		"\u00A0", " ", // NBSP
		"\u2018", "'", // left single quote
		"\u2019", "'", // right single quote
		"\u201C", `"`, // left double quote
		"\u201D", `"`, // right double quote
		"\u2013", "-", // en dash
		"\u2014", "-", // em dash
	)
	return replacer.Replace(s)
}

func leadingIndent(line string) string {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	return line[:i]
}

func commonMinIndent(lines []string) string {
	best := ""
	set := false
	for _, ln := range lines {
		if strings.TrimSpace(ln) == "" {
			continue
		}
		ind := leadingIndent(ln)
		if !set || len(ind) < len(best) {
			best = ind
			set = true
		}
	}
	return best
}

func stripIndentPrefix(lines []string, prefix string) []string {
	out := make([]string, len(lines))
	for i, ln := range lines {
		if strings.TrimSpace(ln) == "" {
			out[i] = ""
			continue
		}
		out[i] = strings.TrimPrefix(ln, prefix)
	}
	return out
}

func reindentBlock(newLines []string, oldBaseIndent, targetBaseIndent string) []string {
	if oldBaseIndent == targetBaseIndent {
		return newLines
	}
	out := make([]string, len(newLines))
	for i, ln := range newLines {
		if strings.TrimSpace(ln) == "" {
			out[i] = ln
			continue
		}
		trimmed := strings.TrimPrefix(ln, oldBaseIndent)
		out[i] = targetBaseIndent + trimmed
	}
	return out
}

func applyFuzzyReplace(working, oldText, newText string, replaceAll bool, editIdx int) (string, bool, error) {
	docTrailingNL := strings.HasSuffix(working, "\n")
	docBody := strings.TrimSuffix(working, "\n")
	docLines := strings.Split(docBody, "\n")
	if working == "" {
		docLines = nil
	}

	oldTrim := strings.TrimSuffix(oldText, "\n")
	newTrim := strings.TrimSuffix(newText, "\n")
	oldLines := strings.Split(oldTrim, "\n")
	newLines := strings.Split(newTrim, "\n")
	if len(oldLines) == 0 || len(oldLines) > len(docLines) {
		return "", false, nil
	}

	// Pass A: trailing-whitespace & Unicode punctuation normalization.
	normOld := make([]string, len(oldLines))
	for i, l := range oldLines {
		normOld[i] = normalizeFuzzyLine(l)
	}
	var matchesA []int
	for start := 0; start <= len(docLines)-len(oldLines); start++ {
		ok := true
		for j := 0; j < len(oldLines); j++ {
			if normalizeFuzzyLine(docLines[start+j]) != normOld[j] {
				ok = false
				break
			}
		}
		if ok {
			matchesA = append(matchesA, start)
			start += len(oldLines) - 1
		}
	}
	if len(matchesA) > 0 {
		if len(matchesA) > 1 && !replaceAll {
			lns := make([]int, len(matchesA))
			for i, m := range matchesA {
				lns[i] = m + 1
			}
			return "", false, ambiguousLineMatchesErr(editIdx, lns)
		}
		updated := replaceLineSpans(docLines, matchesA, len(oldLines), func(_ int) []string {
			return newLines
		})
		return joinLogicalLines(updated, docTrailingNL, false), true, nil
	}

	// Pass B: indentation-normalized block match (preserving target base indent).
	oldBase := commonMinIndent(oldLines)
	dedentOld := stripIndentPrefix(oldLines, oldBase)
	for i, l := range dedentOld {
		dedentOld[i] = normalizeFuzzyLine(l)
	}
	var matchesB []int
	for start := 0; start <= len(docLines)-len(oldLines); start++ {
		win := docLines[start : start+len(oldLines)]
		winBase := commonMinIndent(win)
		dedentWin := stripIndentPrefix(win, winBase)
		ok := true
		for j := 0; j < len(oldLines); j++ {
			if normalizeFuzzyLine(dedentWin[j]) != dedentOld[j] {
				ok = false
				break
			}
		}
		if ok {
			matchesB = append(matchesB, start)
			start += len(oldLines) - 1
		}
	}
	if len(matchesB) > 0 {
		if len(matchesB) > 1 && !replaceAll {
			lns := make([]int, len(matchesB))
			for i, m := range matchesB {
				lns[i] = m + 1
			}
			return "", false, ambiguousLineMatchesErr(editIdx, lns)
		}
		updated := replaceLineSpans(docLines, matchesB, len(oldLines), func(start int) []string {
			targetBase := commonMinIndent(docLines[start : start+len(oldLines)])
			return reindentBlock(newLines, oldBase, targetBase)
		})
		return joinLogicalLines(updated, docTrailingNL, false), true, nil
	}

	// Pass C: single-line trimmed fallback.
	if len(oldLines) == 1 && strings.TrimSpace(oldLines[0]) != "" {
		want := strings.TrimSpace(normalizeFuzzyLine(oldLines[0]))
		var matchesC []int
		for i, ln := range docLines {
			if strings.TrimSpace(normalizeFuzzyLine(ln)) == want {
				matchesC = append(matchesC, i)
			}
		}
		if len(matchesC) > 0 {
			if len(matchesC) > 1 && !replaceAll {
				lns := make([]int, len(matchesC))
				for i, m := range matchesC {
					lns[i] = m + 1
				}
				return "", false, ambiguousLineMatchesErr(editIdx, lns)
			}
			updated := replaceLineSpans(docLines, matchesC, 1, func(start int) []string {
				targetBase := leadingIndent(docLines[start])
				return reindentBlock(newLines, leadingIndent(oldLines[0]), targetBase)
			})
			return joinLogicalLines(updated, docTrailingNL, false), true, nil
		}
	}

	return "", false, nil
}

func replaceLineSpans(docLines []string, starts []int, spanLen int, replacement func(start int) []string) []string {
	out := make([]string, 0, len(docLines))
	cursor := 0
	for _, st := range starts {
		if st < cursor {
			continue
		}
		out = append(out, docLines[cursor:st]...)
		out = append(out, replacement(st)...)
		cursor = st + spanLen
	}
	out = append(out, docLines[cursor:]...)
	return out
}

func notFoundEditErr(editIdx int, doc, oldText string) error {
	lines, _, _ := splitLogicalLines(doc)
	probe := ""
	for _, ln := range strings.Split(oldText, "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			probe = t
			break
		}
	}
	bestLine := 0
	bestText := ""
	bestScore := 0.0
	if probe != "" {
		for i, ln := range lines {
			cand := strings.TrimSpace(ln)
			if cand == "" {
				continue
			}
			score := lineSimilarity(probe, cand)
			if score > bestScore {
				bestScore = score
				bestLine = i + 1
				bestText = ln
			}
		}
	}
	if bestLine > 0 && bestScore >= 0.25 {
		snippet := truncateRunes(bestText, 80)
		return codedErr(
			"EDIT_NOT_FOUND",
			fmt.Sprintf("edit[%d] old_text not found (closest match near line %d#%s: %q)", editIdx, bestLine, LineHash(bestText), snippet),
			`re-read asterml://current/raw and copy exact text or use patch with LINE#HASH`,
		)
	}
	return codedErr(
		"EDIT_NOT_FOUND",
		fmt.Sprintf("edit[%d] old_text not found in document", editIdx),
		`re-read asterml://current/raw and copy exact text or use patch with LINE#HASH`,
	)
}

func lineSimilarity(a, b string) float64 {
	la, lb := strings.ToLower(a), strings.ToLower(b)
	if la == lb {
		return 1.0
	}
	if strings.Contains(lb, la) || strings.Contains(la, lb) {
		shorter := float64(min(len(la), len(lb)))
		longer := float64(max(len(la), len(lb)))
		if longer > 0 {
			return 0.5 + 0.5*(shorter/longer)
		}
	}
	ta := tokenizeForSimilarity(la)
	tb := tokenizeForSimilarity(lb)
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	setB := make(map[string]bool, len(tb))
	for _, t := range tb {
		setB[t] = true
	}
	inter := 0
	seen := make(map[string]bool, len(ta))
	for _, t := range ta {
		if setB[t] && !seen[t] {
			seen[t] = true
			inter++
		}
	}
	union := len(seen) + len(setB) - inter
	if union <= 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func tokenizeForSimilarity(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-'
	})
}

// =============================================================================
// Mode 2 — OMP Hashline Patch Engine
// =============================================================================

type hashlineOpKind int

const (
	opReplaceRange hashlineOpKind = iota // PUT N.=M: or PUT N:
	opInsertBefore                       // PUT <N:
	opInsertAfter                        // PUT >N:
	opAppendTail                         // PUT >$:
	opCutRange                           // CUT N.=M or CUT N
)

type hashlineOp struct {
	kind      hashlineOpKind
	startLine int // 1-indexed original line number (0 for append tail)
	endLine   int // inclusive 1-indexed original line number
	startHash string
	endHash   string
	body      []string
}

var (
	reLineRef = regexp.MustCompile(`^(\d+)(?:#([0-9a-fA-F]{2}))?$`)
	rePatchTag = regexp.MustCompile(`^\[[^\]]*#([0-9a-fA-F]{4})\]$`)
)

// ApplyHashlinePatch applies an OMP hashline patch over 1-indexed original lines
// (never hunk-shifted when multiple operations appear in one patch):
//
//	[protocol.asterml#A1B2]      (optional snapshot tag check)
//	PUT 14.=15:                  (replace lines 14..15; optional N#HH.=M#KK hashes)
//	+    value: 4
//	+    unit: wells
//	PUT 14:                      (shorthand for PUT 14.=14:)
//	+    value: 4
//	PUT <1:                      (insert before line 1 / document head)
//	PUT >20:                     (insert after line 20)
//	PUT >$:                      (append to document tail)
//	CUT 5.=7                     (delete inclusive lines 5..7; CUT 5 deletes line 5)
func ApplyHashlinePatch(src string, patch string) (string, error) {
	if strings.TrimSpace(patch) == "" {
		return "", codedErr("INVALID_PATCH", "patch is empty", `call read("help://edit") for OMP hashline patch syntax`)
	}
	origLines, trailingNL, crlf := splitLogicalLines(src)
	currentTag := SnapshotTag(src) // "#ABCD"

	patchNorm := strings.ReplaceAll(patch, "\r\n", "\n")
	rawLines := strings.Split(patchNorm, "\n")

	var ops []hashlineOp
	var activePut *hashlineOp
	flushPut := func() {
		if activePut != nil {
			ops = append(ops, *activePut)
			activePut = nil
		}
	}

	for i := 0; i < len(rawLines); i++ {
		ln := rawLines[i]
		trimmed := strings.TrimSpace(ln)

		// Collect body lines for an active PUT block.
		if activePut != nil {
			if strings.HasPrefix(ln, "+") {
				activePut.body = append(activePut.body, ln[1:])
				continue
			}
			// End of PUT body; re-evaluate this line as directive/blank/fence.
			flushPut()
		}

		if trimmed == "" {
			continue
		}
		// Tolerate optional markdown code fence around patch.
		if strings.HasPrefix(trimmed, "```") {
			continue
		}
		// Optional snapshot header [name#TAG] or [#TAG].
		if m := rePatchTag.FindStringSubmatch(trimmed); m != nil {
			wantTag := "#" + strings.ToUpper(m[1])
			if wantTag != currentTag {
				return "", codedErr(
					"STALE_HASH",
					fmt.Sprintf("document snapshot tag mismatch: patch expects %s, current document is %s", wantTag, currentTag),
					`re-read asterml://current/raw to refresh line hashes and snapshot tag`,
				)
			}
			continue
		}

		upper := strings.ToUpper(trimmed)
		if strings.HasPrefix(upper, "PUT ") {
			spec := strings.TrimSpace(trimmed[4:])
			spec = strings.TrimSuffix(spec, ":")
			spec = strings.TrimSpace(spec)
			op, err := parsePutSpec(spec)
			if err != nil {
				return "", codedErr("INVALID_PATCH", fmt.Sprintf("line %d: %v", i+1, err), `use PUT N:, PUT N.=M:, PUT <N:, PUT >N:, or PUT >$:`)
			}
			activePut = &op
			continue
		}
		if strings.HasPrefix(upper, "CUT ") {
			spec := strings.TrimSpace(trimmed[4:])
			spec = strings.TrimSuffix(spec, ":")
			spec = strings.TrimSpace(spec)
			op, err := parseCutSpec(spec)
			if err != nil {
				return "", codedErr("INVALID_PATCH", fmt.Sprintf("line %d: %v", i+1, err), `use CUT N or CUT N.=M`)
			}
			ops = append(ops, op)
			continue
		}

		return "", codedErr(
			"INVALID_PATCH",
			fmt.Sprintf("unexpected patch directive at line %d: %q", i+1, trimmed),
			`valid directives: [#TAG], PUT N:, PUT N.=M:, PUT <N:, PUT >N:, PUT >$:, CUT N.=M (body lines start with '+')`,
		)
	}
	flushPut()

	if len(ops) == 0 {
		return "", codedErr("INVALID_PATCH", "patch contains no PUT or CUT operations", `call read("help://edit") for OMP hashline patch syntax`)
	}

	// Validate all line bounds and optional #HH line hashes against ORIGINAL lines.
	nLines := len(origLines)
	checkHash := func(lineNo int, wantHash string) error {
		if wantHash == "" {
			return nil
		}
		actual := LineHash(origLines[lineNo-1])
		if !strings.EqualFold(actual, wantHash) {
			return codedErr(
				"STALE_HASH",
				fmt.Sprintf("line %d hash mismatch: expected #%s, actual #%s (%q)", lineNo, strings.ToLower(wantHash), actual, origLines[lineNo-1]),
				`re-read asterml://current/raw to refresh line hashes`,
			)
		}
		return nil
	}

	type rangeSpan struct{ start, end int }
	var replaceSpans []rangeSpan

	for _, op := range ops {
		switch op.kind {
		case opAppendTail:
			// Always valid even on empty file.
		case opInsertBefore:
			if op.startLine == 1 && nLines == 0 {
				continue
			}
			if op.startLine < 1 || op.startLine > nLines {
				return "", codedErr("STALE_HASH", fmt.Sprintf("line %d out of range (document has %d lines)", op.startLine, nLines), `re-read asterml://current/raw`)
			}
			if err := checkHash(op.startLine, op.startHash); err != nil {
				return "", err
			}
		case opInsertAfter:
			if op.startLine < 1 || op.startLine > nLines {
				return "", codedErr("STALE_HASH", fmt.Sprintf("line %d out of range (document has %d lines)", op.startLine, nLines), `re-read asterml://current/raw`)
			}
			if err := checkHash(op.startLine, op.startHash); err != nil {
				return "", err
			}
		case opReplaceRange, opCutRange:
			if op.startLine < 1 || op.endLine > nLines || op.startLine > op.endLine {
				return "", codedErr("STALE_HASH", fmt.Sprintf("range %d..%d out of range (document has %d lines)", op.startLine, op.endLine, nLines), `re-read asterml://current/raw`)
			}
			if err := checkHash(op.startLine, op.startHash); err != nil {
				return "", err
			}
			if err := checkHash(op.endLine, op.endHash); err != nil {
				return "", err
			}
			replaceSpans = append(replaceSpans, rangeSpan{op.startLine, op.endLine})
		}
	}

	// Reject overlapping PUT/CUT ranges.
	sort.Slice(replaceSpans, func(i, j int) bool {
		if replaceSpans[i].start != replaceSpans[j].start {
			return replaceSpans[i].start < replaceSpans[j].start
		}
		return replaceSpans[i].end < replaceSpans[j].end
	})
	for i := 1; i < len(replaceSpans); i++ {
		if replaceSpans[i].start <= replaceSpans[i-1].end {
			return "", codedErr(
				"INVALID_PATCH",
				fmt.Sprintf("overlapping patch ranges (%d..%d and %d..%d)", replaceSpans[i-1].start, replaceSpans[i-1].end, replaceSpans[i].start, replaceSpans[i].end),
				"merge overlapping hunks into a single PUT or CUT",
			)
		}
	}

	// Sort operations in descending anchor order so applying each op never shifts
	// earlier 1-indexed line numbers!
	// Anchor key: (anchorPos, priority) where:
	//   - opAppendTail:   pos = nLines+1, prio = 3
	//   - opInsertAfter:  pos = startLine, prio = 2
	//   - opReplace/Cut:  pos = startLine, prio = 1
	//   - opInsertBefore: pos = startLine, prio = 0
	type indexedOp struct {
		op    hashlineOp
		order int
	}
	indexed := make([]indexedOp, len(ops))
	for i, op := range ops {
		indexed[i] = indexedOp{op: op, order: i}
	}
	opAnchor := func(op hashlineOp) (pos int, prio int) {
		switch op.kind {
		case opAppendTail:
			return nLines + 1, 3
		case opInsertAfter:
			return op.startLine, 2
		case opReplaceRange, opCutRange:
			return op.startLine, 1
		case opInsertBefore:
			return op.startLine, 0
		default:
			return 0, 0
		}
	}
	sort.SliceStable(indexed, func(i, j int) bool {
		pi, ri := opAnchor(indexed[i].op)
		pj, rj := opAnchor(indexed[j].op)
		if pi != pj {
			return pi > pj
		}
		if ri != rj {
			return ri > rj
		}
		return indexed[i].order > indexed[j].order
	})

	working := append([]string(nil), origLines...)
	for _, item := range indexed {
		op := item.op
		switch op.kind {
		case opAppendTail:
			working = append(working, op.body...)
		case opInsertAfter:
			idx := op.startLine // insert after 1-indexed startLine == at 0-indexed startLine
			next := make([]string, 0, len(working)+len(op.body))
			next = append(next, working[:idx]...)
			next = append(next, op.body...)
			next = append(next, working[idx:]...)
			working = next
		case opInsertBefore:
			idx := op.startLine - 1
			if idx < 0 {
				idx = 0
			}
			if idx > len(working) {
				idx = len(working)
			}
			next := make([]string, 0, len(working)+len(op.body))
			next = append(next, working[:idx]...)
			next = append(next, op.body...)
			next = append(next, working[idx:]...)
			working = next
		case opReplaceRange:
			lo := op.startLine - 1
			hi := op.endLine
			next := make([]string, 0, len(working)-(hi-lo)+len(op.body))
			next = append(next, working[:lo]...)
			next = append(next, op.body...)
			next = append(next, working[hi:]...)
			working = next
		case opCutRange:
			lo := op.startLine - 1
			hi := op.endLine
			next := make([]string, 0, len(working)-(hi-lo))
			next = append(next, working[:lo]...)
			next = append(next, working[hi:]...)
			working = next
		}
	}

	if len(working) > 0 && src == "" {
		trailingNL = true
	}
	return joinLogicalLines(working, trailingNL, crlf), nil
}

func parseLineRef(tok string) (int, string, error) {
	m := reLineRef.FindStringSubmatch(strings.TrimSpace(tok))
	if m == nil {
		return 0, "", fmt.Errorf("invalid line reference %q", tok)
	}
	ln, err := strconv.Atoi(m[1])
	if err != nil || ln <= 0 {
		return 0, "", fmt.Errorf("invalid line number %q", tok)
	}
	return ln, strings.ToLower(m[2]), nil
}

func splitRangeSpec(spec string) (string, string, bool) {
	for _, sep := range []string{".=", ".."} {
		if idx := strings.Index(spec, sep); idx >= 0 {
			return strings.TrimSpace(spec[:idx]), strings.TrimSpace(spec[idx+len(sep):]), true
		}
	}
	return spec, "", false
}

func parsePutSpec(spec string) (hashlineOp, error) {
	if spec == ">$" || spec == "$" {
		return hashlineOp{kind: opAppendTail}, nil
	}
	if strings.HasPrefix(spec, "<") {
		ln, h, err := parseLineRef(spec[1:])
		if err != nil {
			return hashlineOp{}, err
		}
		return hashlineOp{kind: opInsertBefore, startLine: ln, endLine: ln, startHash: h}, nil
	}
	if strings.HasPrefix(spec, ">") {
		ln, h, err := parseLineRef(spec[1:])
		if err != nil {
			return hashlineOp{}, err
		}
		return hashlineOp{kind: opInsertAfter, startLine: ln, endLine: ln, startHash: h}, nil
	}
	left, right, isRange := splitRangeSpec(spec)
	sLn, sHash, err := parseLineRef(left)
	if err != nil {
		return hashlineOp{}, err
	}
	if !isRange {
		return hashlineOp{kind: opReplaceRange, startLine: sLn, endLine: sLn, startHash: sHash, endHash: sHash}, nil
	}
	eLn, eHash, err := parseLineRef(right)
	if err != nil {
		return hashlineOp{}, err
	}
	return hashlineOp{kind: opReplaceRange, startLine: sLn, endLine: eLn, startHash: sHash, endHash: eHash}, nil
}

func parseCutSpec(spec string) (hashlineOp, error) {
	left, right, isRange := splitRangeSpec(spec)
	sLn, sHash, err := parseLineRef(left)
	if err != nil {
		return hashlineOp{}, err
	}
	if !isRange {
		return hashlineOp{kind: opCutRange, startLine: sLn, endLine: sLn, startHash: sHash, endHash: sHash}, nil
	}
	eLn, eHash, err := parseLineRef(right)
	if err != nil {
		return hashlineOp{}, err
	}
	return hashlineOp{kind: opCutRange, startLine: sLn, endLine: eLn, startHash: sHash, endHash: eHash}, nil
}

// =============================================================================
// Multi-Hunk Unified Diff Generator (renders natively in chatfence.RenderDiffBlock)
// =============================================================================

type diffLine struct {
	op   byte // ' ', '-', '+'
	text string
	oldN int // 1-indexed (0 if '+')
	newN int // 1-indexed (0 if '-')
}

// BuildUnifiedDiff generates a standard multi-hunk unified diff with 3 lines of
// context between oldSrc and newSrc for PendingWrite.DiffPreview.
func BuildUnifiedDiff(oldSrc, newSrc, path string) string {
	if oldSrc == newSrc {
		return ""
	}
	name := strings.TrimSpace(path)
	if name == "" {
		name = "document.asterml"
	}
	name = filepath.Base(name)

	oldLines, _, _ := splitLogicalLines(oldSrc)
	newLines, _, _ := splitLogicalLines(newSrc)

	// Guard DP memory for very large files (>1500 lines) by falling back to prefix/suffix diff.
	if len(oldLines)*len(newLines) > 1500*1500 {
		return tx.UnifiedDiff(oldSrc, newSrc, name)
	}

	edits := computeLineDiff(oldLines, newLines)
	if len(edits) == 0 {
		return ""
	}

	const ctxLines = 3
	// Find indices of non-context edits.
	var changeIdx []int
	for i, e := range edits {
		if e.op != ' ' {
			changeIdx = append(changeIdx, i)
		}
	}
	if len(changeIdx) == 0 {
		return ""
	}

	// Group nearby changes into hunks with ctxLines of context.
	type hunkRange struct{ lo, hi int }
	var hunks []hunkRange
	curLo := max(0, changeIdx[0]-ctxLines)
	curHi := min(len(edits), changeIdx[0]+ctxLines+1)
	for _, ci := range changeIdx[1:] {
		nextLo := max(0, ci-ctxLines)
		nextHi := min(len(edits), ci+ctxLines+1)
		if nextLo <= curHi {
			curHi = max(curHi, nextHi)
		} else {
			hunks = append(hunks, hunkRange{curLo, curHi})
			curLo, curHi = nextLo, nextHi
		}
	}
	hunks = append(hunks, hunkRange{curLo, curHi})

	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", name, name)
	for _, hk := range hunks {
		slice := edits[hk.lo:hk.hi]
		oldStart, newStart := 0, 0
		oldCount, newCount := 0, 0
		for _, e := range slice {
			if e.op == ' ' || e.op == '-' {
				if oldStart == 0 {
					oldStart = e.oldN
				}
				oldCount++
			}
			if e.op == ' ' || e.op == '+' {
				if newStart == 0 {
					newStart = e.newN
				}
				newCount++
			}
		}
		if oldStart == 0 {
			oldStart = 1
		}
		if newStart == 0 {
			newStart = 1
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		for _, e := range slice {
			b.WriteByte(e.op)
			b.WriteString(e.text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func computeLineDiff(oldLines, newLines []string) []diffLine {
	n, m := len(oldLines), len(newLines)
	// Strip common prefix/suffix first to keep LCS table tiny.
	prefix := 0
	for prefix < n && prefix < m && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < n-prefix && suffix < m-prefix && oldLines[n-1-suffix] == newLines[m-1-suffix] {
		suffix++
	}

	out := make([]diffLine, 0, n+m)
	for i := 0; i < prefix; i++ {
		out = append(out, diffLine{op: ' ', text: oldLines[i], oldN: i + 1, newN: i + 1})
	}

	midOld := oldLines[prefix : n-suffix]
	midNew := newLines[prefix : m-suffix]
	mo, mn := len(midOld), len(midNew)

	// Standard bottom-up LCS length table over the changed middle span.
	dp := make([][]int, mo+1)
	for i := range dp {
		dp[i] = make([]int, mn+1)
	}
	for i := mo - 1; i >= 0; i-- {
		for j := mn - 1; j >= 0; j-- {
			if midOld[i] == midNew[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	i, j := 0, 0
	for i < mo && j < mn {
		if midOld[i] == midNew[j] {
			out = append(out, diffLine{op: ' ', text: midOld[i], oldN: prefix + i + 1, newN: prefix + j + 1})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			out = append(out, diffLine{op: '-', text: midOld[i], oldN: prefix + i + 1})
			i++
		} else {
			out = append(out, diffLine{op: '+', text: midNew[j], newN: prefix + j + 1})
			j++
		}
	}
	for i < mo {
		out = append(out, diffLine{op: '-', text: midOld[i], oldN: prefix + i + 1})
		i++
	}
	for j < mn {
		out = append(out, diffLine{op: '+', text: midNew[j], newN: prefix + j + 1})
		j++
	}

	for k := 0; k < suffix; k++ {
		oi := n - suffix + k
		ni := m - suffix + k
		out = append(out, diffLine{op: ' ', text: oldLines[oi], oldN: oi + 1, newN: ni + 1})
	}
	return out
}

// =============================================================================
// Validation, SciGraph Diagnostics, and Transactional Commit Bridge
// =============================================================================

func validateOMPFences(src string) error {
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
		return codedErr("INVALID_ASTERML", "unbalanced fenced code blocks in edited document", "ensure every opening ``` fence has a matching closing ``` fence")
	}
	return nil
}

func checkSealedDocument(src string) error {
	if env, err := asterdoc.ParseEnvelope(src); err == nil && env != nil && env.Frontmatter.Seal != nil {
		if strings.TrimSpace(env.Frontmatter.Seal.DesignSHA256) != "" || strings.TrimSpace(env.Frontmatter.Seal.ExecutionSHA256) != "" {
			return &docengine.ErrSealedDesign{Target: "agent_edit"}
		}
	}
	if eng, err := docengine.New(src); err == nil && eng.IsSealed() {
		return &docengine.ErrSealedDesign{Target: "agent_edit"}
	}
	return nil
}

// ValidateOMPAsterML validates nextSrc via balanced-fence check + asterdoc.ParseResilient
// + SciGraph diagnostics. Structural corruption (unbalanced fences or newly broken
// asterlab YAML blocks) returns an error so the document is never corrupted; SciGraph
// diagnostics and cross-module warnings are returned as clean warning strings.
func ValidateOMPAsterML(oldSrc, nextSrc string, isAsterML bool) ([]string, error) {
	if err := validateOMPFences(nextSrc); err != nil {
		return nil, err
	}
	if !isAsterML {
		return nil, nil
	}
	_, beforeErrs := asterdoc.ParseResilient(oldSrc)
	afterDoc, afterErrs := asterdoc.ParseResilient(nextSrc)
	if len(afterErrs) > len(beforeErrs) {
		first := afterErrs[len(afterErrs)-1]
		return nil, codedErr(
			"INVALID_ASTERML",
			fmt.Sprintf("asterlab block parse error at line %d (kind=%q id=%q): %s", first.Line, first.Kind, first.ID, first.Message),
			"fix the YAML syntax or schema inside the ```asterlab fence and retry edit",
		)
	}
	var warnings []string
	if afterDoc != nil {
		graph := asterdoc.BuildSciGraph(afterDoc)
		for _, d := range asterdoc.DiagnoseDocument(afterDoc, graph) {
			msg := strings.TrimSpace(d.Summary)
			if msg != "" {
				warnings = append(warnings, fmt.Sprintf("[%s] %s", d.Severity, msg))
			}
		}
		warnings = append(warnings, asterdoc.CrossModuleWarnings(afterDoc)...)
	}
	return warnings, nil
}

// synthesizeAnchorOps converts (oldSrc -> nextSrc) into minimal tx.EditOp
// anchor replacements whenever len(newLines) >= len(oldLines).
// Because tx.ApplyHybridEdit applies op.Anchor via lines[ln-1] = op.Replacement
// followed by strings.Join(lines, "\n"), any edit that does not shrink the raw
// line count is represented 100% byte-identically and commits cleanly through
// every host.DocumentHost (including AsterLab's nousadapter UI undo stack).
func synthesizeAnchorOps(oldSrc, nextSrc string) ([]tx.EditOp, bool) {
	if oldSrc == nextSrc {
		return nil, false
	}
	oldLines := strings.Split(oldSrc, "\n")
	newLines := strings.Split(nextSrc, "\n")
	if len(newLines) < len(oldLines) || len(oldLines) == 0 {
		return nil, false
	}

	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix && oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}

	oldSpan := len(oldLines) - prefix - suffix
	newSpan := len(newLines) - prefix - suffix
	if oldSpan == 0 && newSpan == 0 {
		return nil, false
	}

	var ops []tx.EditOp
	if oldSpan == 0 {
		// Pure insertion (newSpan > 0): attach inserted lines onto an adjacent line.
		if prefix > 0 {
			ln := prefix // 1-indexed line immediately before insertion
			repl := oldLines[ln-1] + "\n" + strings.Join(newLines[prefix:prefix+newSpan], "\n")
			ops = append(ops, tx.EditOp{
				Anchor:      tx.HashlineTag(ln, oldLines[ln-1]),
				Replacement: repl,
			})
		} else {
			// Insert at very beginning before line 1.
			repl := strings.Join(newLines[0:newSpan], "\n") + "\n" + oldLines[0]
			ops = append(ops, tx.EditOp{
				Anchor:      tx.HashlineTag(1, oldLines[0]),
				Replacement: repl,
			})
		}
	} else {
		// Replace lines [prefix .. prefix+oldSpan-1] with newLines [prefix .. prefix+newSpan-1].
		for k := 0; k < oldSpan-1; k++ {
			ln := prefix + k + 1
			if oldLines[ln-1] == newLines[ln-1] {
				continue
			}
			ops = append(ops, tx.EditOp{
				Anchor:      tx.HashlineTag(ln, oldLines[ln-1]),
				Replacement: newLines[ln-1],
			})
		}
		lastIdx := prefix + oldSpan - 1
		lastRepl := strings.Join(newLines[lastIdx:prefix+newSpan], "\n")
		ops = append(ops, tx.EditOp{
			Anchor:      tx.HashlineTag(lastIdx+1, oldLines[lastIdx]),
			Replacement: lastRepl,
		})
	}
	return ops, len(ops) > 0
}

type ompEditArgs struct {
	URI            string     `json:"uri"`
	Edits          []TextEdit `json:"edits"`
	OldText        *string    `json:"old_text"`
	NewText        *string    `json:"new_text"`
	Append         *string    `json:"append"`
	All            bool       `json:"all,omitempty"`
	Patch          string     `json:"patch"`
	ExpectedHash   string     `json:"expected_hash"`
	IdempotencyKey string     `json:"idempotency_key"`
	hasEditsKey    bool
}

var ompTriggerKeys = map[string]bool{
	"edits":       true,
	"patch":       true,
	"append":      true,
	"old_text":    true,
	"oldText":     true,
	"search":      true,
	"find":        true,
	"before":      true,
	"new_text":    true,
	"newText":     true,
	"replace":     true,
	"replacement": true,
	"after":       true,
	"all":         true,
	"replace_all": true,
	"replaceAll":  true,
	"delete":      true,
}

var allowedOMPTopKeys = map[string]bool{
	"uri":             true,
	"edits":           true,
	"patch":           true,
	"append":          true,
	"old_text":        true,
	"oldText":         true,
	"search":          true,
	"find":            true,
	"before":          true,
	"new_text":        true,
	"newText":         true,
	"replace":         true,
	"replacement":     true,
	"after":           true,
	"all":             true,
	"replace_all":     true,
	"replaceAll":      true,
	"delete":          true,
	"expected_hash":   true,
	"idempotency_key": true,
}

// UnmarshalJSON decodes top-level OMP edit arguments via map[string]json.RawMessage:
// passes non-OMP legacy payloads through untouched (hasOMP=false), while strictly
// rejecting unknown keys, omitted new_text (zero silent deletion), and no-op edits
// on any OMP edit request.
func (a *ompEditArgs) UnmarshalJSON(data []byte) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	if m == nil {
		*a = ompEditArgs{}
		return nil
	}

	hasOMPKey := false
	for k := range m {
		if ompTriggerKeys[k] {
			hasOMPKey = true
			break
		}
	}
	if !hasOMPKey {
		// Non-OMP legacy payload (e.g. action/kind/module_id/ops): let caller fall through cleanly.
		var base ompEditArgs
		if v, ok, _ := decodeStrictStringField(m, "edit", "uri"); ok {
			base.URI = v
		}
		if v, ok, _ := decodeStrictStringField(m, "edit", "expected_hash"); ok {
			base.ExpectedHash = v
		}
		if v, ok, _ := decodeStrictStringField(m, "edit", "idempotency_key"); ok {
			base.IdempotencyKey = v
		}
		*a = base
		return nil
	}

	unknown := make([]string, 0)
	for k := range m {
		if !allowedOMPTopKeys[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return codedErr(
			"INVALID_ARGS",
			fmt.Sprintf("unknown field %q in edit; expected: old_text (required), new_text (required; pass \"\" explicitly to delete), all (optional)", unknown[0]),
			"check exact parameter names and retry; example: "+editVerbatimExampleJSON,
		)
	}

	uriVal, _, err := decodeStrictStringField(m, "edit", "uri")
	if err != nil {
		return err
	}
	expectedHash, _, err := decodeStrictStringField(m, "edit", "expected_hash")
	if err != nil {
		return err
	}
	idemKey, _, err := decodeStrictStringField(m, "edit", "idempotency_key")
	if err != nil {
		return err
	}
	patchVal, _, err := decodeStrictStringField(m, "edit", "patch")
	if err != nil {
		return err
	}
	oldVal, hasOld, err := decodeStrictStringField(m, "edit", "old_text", "oldText", "search", "find", "before")
	if err != nil {
		return err
	}
	newVal, hasNew, err := decodeStrictStringField(m, "edit", "new_text", "newText", "replace", "replacement", "after")
	if err != nil {
		return err
	}
	appendVal, hasAppend, err := decodeStrictStringField(m, "edit", "append")
	if err != nil {
		return err
	}
	allVal, _, err := decodeStrictBoolField(m, "edit", "all", "replace_all", "replaceAll")
	if err != nil {
		return err
	}
	delVal, _, err := decodeStrictBoolField(m, "edit", "delete")
	if err != nil {
		return err
	}

	var edits []TextEdit
	hasEditsKey := false
	if rawEdits, ok := m["edits"]; ok {
		trimmed := strings.TrimSpace(string(rawEdits))
		if trimmed != "null" {
			hasEditsKey = true
			var elems []json.RawMessage
			if err := json.Unmarshal(rawEdits, &elems); err != nil {
				return codedErr("INVALID_ARGS", fmt.Sprintf("field \"edits\" must be an array: %v", err), "provide edits as an array of {old_text, new_text, all?} objects; example: "+editVerbatimExampleJSON)
			}
			edits = make([]TextEdit, 0, len(elems))
			for i, elem := range elems {
				ed, eerr := unmarshalTextEdit(elem, fmt.Sprintf("edits[%d]", i))
				if eerr != nil {
					return eerr
				}
				edits = append(edits, ed)
			}
		}
	}

	if hasAppend && hasOld && oldVal != "" && !hasNew {
		return codedErr("INVALID_ARGS", "cannot combine non-empty old_text with append without new_text", `use either {old_text, new_text} or {append}`)
	}
	if hasOld && !hasNew && !hasAppend && !delVal {
		return codedErr(
			"INVALID_ARGS",
			`missing required field "new_text" in edit (never omit new_text; pass "new_text": "" explicitly to delete)`,
			"check exact parameter names and retry; example: "+editVerbatimExampleJSON,
		)
	}
	if delVal {
		if !hasOld || oldVal == "" {
			return codedErr("INVALID_ARGS", "delete:true in edit requires non-empty old_text", "specify old_text to delete")
		}
		if hasNew && newVal != "" {
			return codedErr("INVALID_ARGS", "edit cannot combine delete:true with non-empty new_text", `pass "new_text": "" or omit new_text when delete:true`)
		}
		newVal = ""
		hasNew = true
	}
	if hasOld && hasNew && !hasAppend && oldVal == newVal {
		return codedErr("NO_OP_EDIT", "no-op edit: old_text and new_text are identical", "provide a different new_text")
	}

	var oldPtr, newPtr, appendPtr *string
	if hasOld {
		v := oldVal
		oldPtr = &v
	}
	if hasNew {
		v := newVal
		newPtr = &v
	}
	if hasAppend {
		v := appendVal
		appendPtr = &v
	}
	*a = ompEditArgs{
		URI:            uriVal,
		Edits:          edits,
		OldText:        oldPtr,
		NewText:        newPtr,
		Append:         appendPtr,
		All:            allVal,
		Patch:          patchVal,
		ExpectedHash:   expectedHash,
		IdempotencyKey: idemKey,
		hasEditsKey:    hasEditsKey,
	}
	return nil
}

// isOMPEditRequest reports whether argsJSON invokes the OMP replace/patch path.
func isOMPEditRequest(argsJSON string) (ompEditArgs, bool, error) {
	var req ompEditArgs
	if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
		return req, false, err
	}
	hasOMP := req.hasEditsKey || len(req.Edits) > 0 || req.OldText != nil || req.NewText != nil || req.Append != nil || strings.TrimSpace(req.Patch) != ""
	return req, hasOMP, nil
}

type ompTarget struct {
	uri          string
	isActiveDoc  bool
	isAsterML    bool
	path         string
	displayName  string
	currentSrc   string
	currentHash  string
}

func isScientificNotebookFile(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	return strings.HasSuffix(low, ".asterml") || strings.HasSuffix(low, ".md")
}

func resolveOMPTarget(et *EditTool, vaultRoot, rawURI string) (ompTarget, error) {
	uri := strings.TrimSpace(rawURI)
	if uri == "" {
		uri = "asterml://current"
	}

	activePath := ""
	if et.Docs != nil {
		activePath = et.Docs.Path()
	} else if et.Doc != nil {
		activePath = et.Doc.Path
	}

	useActive := strings.HasPrefix(uri, "asterml://")
	var vaultFilePath string
	if strings.HasPrefix(uri, "vault://") {
		rel := strings.TrimPrefix(uri, "vault://")
		if strings.HasPrefix(rel, "file/") {
			rel = strings.TrimPrefix(rel, "file/")
		}
		if idx := strings.IndexAny(rel, "?#"); idx >= 0 {
			rel = rel[:idx]
		}
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" {
			return ompTarget{}, codedErr("INVALID_ARGS", "vault:// URI must include a relative file path", `use vault://<relpath> or asterml://current`)
		}
		if activePath != "" {
			if filepath.Base(activePath) == rel {
				useActive = true
			} else if vaultRoot != "" {
				cand := filepath.Clean(filepath.Join(vaultRoot, filepath.FromSlash(rel)))
				if cand == filepath.Clean(activePath) {
					useActive = true
				}
			}
		}
		if !useActive {
			if vaultRoot == "" {
				return ompTarget{}, codedErr("EDIT_UNAVAILABLE", "vault root is not configured for editing non-active vault files", "use asterml://current or attach VaultRoot")
			}
			absRoot, err := filepath.Abs(vaultRoot)
			if err != nil {
				return ompTarget{}, err
			}
			cand := filepath.Clean(filepath.Join(absRoot, filepath.FromSlash(rel)))
			relCheck, err := filepath.Rel(absRoot, cand)
			if err != nil || strings.HasPrefix(relCheck, "..") || filepath.IsAbs(relCheck) {
				return ompTarget{}, codedErr("SECURITY_BLOCKED", fmt.Sprintf("path %q escapes vault root", uri), "only files inside the active vault can be edited")
			}
			vaultFilePath = cand
		}
	}

	if useActive {
		if et.Docs != nil {
			if et.Docs.ModeLab() {
				return ompTarget{}, fmt.Errorf("[MODE_LAB_WRITE_SHIELD] %w | hint: active document is locked read-only in Run mode; use act(\"run.check\"|\"run.actual\"|\"run.exclude_wells\", ...) for bench execution updates or ask the user to switch back to Design mode", tx.ErrModeLabShield)
			}
			if et.Docs.Dirty() {
				return ompTarget{}, fmt.Errorf("[UNSAVED_DRAFT] %w | hint: the user has unsaved edits in the open editor; ask the user to save first (Ctrl+S) or emit a fenced ```asterlab snippet they can insert manually", tx.ErrUnsavedDraft)
			}
			if _, err := et.Docs.RefreshContext(); err != nil {
				return ompTarget{}, err
			}
		} else if et.Doc != nil {
			if et.Gate != nil && et.Gate.ModeLab {
				return ompTarget{}, fmt.Errorf("[MODE_LAB_WRITE_SHIELD] %w | hint: active document is locked read-only in Run mode; use act(\"run.check\"|\"run.actual\"|\"run.exclude_wells\", ...) for bench execution updates or ask the user to switch back to Design mode", tx.ErrModeLabShield)
			}
			if et.Doc.Dirty {
				return ompTarget{}, fmt.Errorf("[UNSAVED_DRAFT] %w | hint: the user has unsaved edits in the open editor; ask the user to save first (Ctrl+S) or emit a fenced ```asterlab snippet they can insert manually", tx.ErrUnsavedDraft)
			}
			if _, err := et.Doc.RefreshContext(); err != nil {
				return ompTarget{}, err
			}
		} else {
			return ompTarget{}, codedErr("EDIT_UNAVAILABLE", "no active document attached", "open a session with an active .md or .asterml document")
		}

		src, curHash, docPath, err := readActiveDocSource(et)
		if err != nil {
			return ompTarget{}, err
		}
		name := filepath.Base(docPath)
		if name == "" || name == "." {
			name = "protocol.md"
		}
		return ompTarget{
			uri:         uri,
			isActiveDoc: true,
			isAsterML:   isScientificNotebookFile(name) || strings.HasPrefix(uri, "asterml://"),
			path:        docPath,
			displayName: name,
			currentSrc:  src,
			currentHash: curHash,
		}, nil
	}

	if vaultFilePath == "" {
		return ompTarget{}, codedErr("INVALID_ARGS", fmt.Sprintf("unsupported OMP edit target URI %q", uri), `use asterml://current or vault://<relpath>`)
	}
	raw, err := os.ReadFile(vaultFilePath)
	if err != nil {
		return ompTarget{}, codedErr("NOT_FOUND", fmt.Sprintf("cannot read %s: %v", uri, err), `check vault://index for existing files`)
	}
	src := string(raw)
	return ompTarget{
		uri:         uri,
		isActiveDoc: false,
		isAsterML:   isScientificNotebookFile(vaultFilePath),
		path:        vaultFilePath,
		displayName: filepath.Base(vaultFilePath),
		currentSrc:  src,
		currentHash: tx.SHA256Hex(raw),
	}, nil
}

func readActiveDocSource(et *EditTool) (src, hash, path string, err error) {
	if et.Doc != nil {
		path = et.Doc.Path
		if path != "" {
			if raw, rErr := os.ReadFile(path); rErr == nil {
				return string(raw), tx.SHA256Hex(raw), path, nil
			}
		}
		return et.Doc.Buffer, et.Doc.DiskHash, path, nil
	}
	if et.Docs != nil {
		path = et.Docs.Path()
		if path != "" {
			if raw, rErr := os.ReadFile(path); rErr == nil {
				return string(raw), tx.SHA256Hex(raw), path, nil
			}
		}
		rawInspect, iErr := et.Docs.Inspect("asterml://current/raw")
		if iErr != nil {
			return "", "", path, iErr
		}
		clean := StripHashlinePrefixes(rawInspect)
		h := et.Docs.DiskHash()
		if h == "" {
			h = tx.SHA256Hex([]byte(clean))
		}
		return clean, h, path, nil
	}
	return "", "", "", codedErr("EDIT_UNAVAILABLE", "no active document attached", "open a session with a document")
}

func applyOMPRequestToSource(src string, req ompEditArgs) (string, error) {
	if strings.TrimSpace(req.Patch) != "" {
		return ApplyHashlinePatch(src, req.Patch)
	}
	edits := append([]TextEdit(nil), req.Edits...)
	if req.OldText != nil || req.NewText != nil {
		oldStr, newStr := "", ""
		if req.OldText != nil {
			oldStr = *req.OldText
		}
		if req.NewText != nil {
			newStr = *req.NewText
		}
		if !(req.Append != nil && oldStr == "" && newStr == "") {
			edits = append(edits, TextEdit{OldText: oldStr, NewText: newStr, All: req.All})
		}
	}
	if req.Append != nil {
		edits = append(edits, TextEdit{OldText: "", NewText: *req.Append})
	}
	if len(edits) == 0 {
		return "", codedErr("INVALID_ARGS", "edits, old_text/new_text, or patch is required", `call read("help://edit") for examples`)
	}
	return ApplyOMPEdits(src, edits)
}

type ompPendingPayload struct {
	OMP        bool        `json:"omp"`
	AnchorOps  []tx.EditOp `json:"anchor_ops,omitempty"`
	CanUseOps  bool        `json:"can_use_ops,omitempty"`
}

func isOMPPending(pw *PendingWrite) bool {
	if pw == nil || len(pw.OpsJSON) == 0 {
		return false
	}
	trimmed := strings.TrimSpace(string(pw.OpsJSON))
	if !strings.HasPrefix(trimmed, "{") {
		return false
	}
	var env ompPendingPayload
	return json.Unmarshal(pw.OpsJSON, &env) == nil && env.OMP
}

func prepareOMPEdit(et *EditTool, callID, argsJSON string, req ompEditArgs, cfg HarnessConfig) (*PendingWrite, error) {
	target, err := resolveOMPTarget(et, cfg.VaultRoot, req.URI)
	if err != nil {
		return nil, err
	}
	if target.isAsterML {
		if err := checkSealedDocument(target.currentSrc); err != nil {
			return nil, err
		}
	}
	if req.ExpectedHash != "" && tx.NormalizeHash(target.currentHash) != tx.NormalizeHash(req.ExpectedHash) {
		return nil, fmt.Errorf("%w: disk=%s expected=%s | hint: re-read asterml://current/raw and retry", tx.ErrConflict, safeShort(target.currentHash), safeShort(req.ExpectedHash))
	}

	nextSrc, err := applyOMPRequestToSource(target.currentSrc, req)
	if err != nil {
		return nil, err
	}
	if nextSrc == target.currentSrc {
		return nil, codedErr("NO_OP_EDIT", "edit produced no changes to document", "check old_text/new_text or patch lines")
	}

	if _, err := ValidateOMPAsterML(target.currentSrc, nextSrc, target.isAsterML); err != nil {
		return nil, err
	}

	diff := BuildUnifiedDiff(target.currentSrc, nextSrc, target.displayName)
	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey == "" {
		sum := sha256.Sum256([]byte(target.uri + "\x00" + target.currentHash + "\x00" + argsJSON))
		idemKey = fmt.Sprintf("omp-%s-%s", callID, hex.EncodeToString(sum[:6]))
	}

	anchorOps, canUseOps := synthesizeAnchorOps(target.currentSrc, nextSrc)
	payloadJSON, _ := json.Marshal(ompPendingPayload{
		OMP:       true,
		AnchorOps: anchorOps,
		CanUseOps: canUseOps,
	})

	return &PendingWrite{
		ToolName:       "edit",
		CallID:         callID,
		ArgsJSON:       argsJSON,
		URI:            target.uri,
		ExpectedHash:   target.currentHash,
		IdempotencyKey: idemKey,
		DiffPreview:    diff,
		OpsJSON:        payloadJSON,
		SkipApproval:   cfg.AutoApproveEdit && !cfg.AlwaysAskEdit,
	}, nil
}

func commitOMPEdit(et *EditTool, pw *PendingWrite, cfg HarnessConfig) (string, error) {
	req, ok, err := isOMPEditRequest(pw.ArgsJSON)
	if err != nil || !ok {
		return "", codedErr("INVALID_ARGS", "failed to decode OMP edit args on commit", "retry edit")
	}
	if req.URI == "" {
		req.URI = pw.URI
	}
	target, err := resolveOMPTarget(et, cfg.VaultRoot, req.URI)
	if err != nil {
		return "", err
	}
	if target.isAsterML {
		if err := checkSealedDocument(target.currentSrc); err != nil {
			return "", err
		}
	}
	if pw.ExpectedHash != "" && tx.NormalizeHash(target.currentHash) != tx.NormalizeHash(pw.ExpectedHash) {
		return "", fmt.Errorf("%w: disk=%s expected=%s | hint: document changed while awaiting approval; re-read and retry", tx.ErrConflict, safeShort(target.currentHash), safeShort(pw.ExpectedHash))
	}

	nextSrc, err := applyOMPRequestToSource(target.currentSrc, req)
	if err != nil {
		return "", err
	}
	warnings, err := ValidateOMPAsterML(target.currentSrc, nextSrc, target.isAsterML)
	if err != nil {
		return "", err
	}

	var commitRes tx.CommitResult
	if target.isActiveDoc {
		anchorOps, canUseOps := synthesizeAnchorOps(target.currentSrc, nextSrc)
		switch {
		case canUseOps && et.Docs != nil:
			commitRes, err = et.Docs.CommitEdit(pw.ExpectedHash, pw.IdempotencyKey, anchorOps)
		case canUseOps && et.Doc != nil && et.Gate != nil:
			prevApprove := et.Gate.ApproveFn
			et.Gate.ApproveFn = func(string) bool { return true }
			commitRes, err = et.Gate.ExecuteEdit(et.Doc, pw.ExpectedHash, pw.IdempotencyKey, anchorOps)
			et.Gate.ApproveFn = prevApprove
		case et.Doc != nil && et.Gate != nil:
			commitRes, err = executeRawOMPCommitThroughGate(et.Gate, et.Doc, pw.ExpectedHash, pw.IdempotencyKey, nextSrc)
		case et.Docs != nil && target.path != "":
			if err = writeFileAtomicOMP(target.path, []byte(nextSrc)); err == nil {
				_, _ = et.Docs.RefreshContext()
				commitRes = tx.CommitResult{
					NewHash:     tx.SHA256Hex([]byte(nextSrc)),
					WritesCount: 1,
				}
			}
		default:
			err = codedErr("EDIT_UNAVAILABLE", "no writable document host/gate configured", "open a session with an active document")
		}
		if err != nil {
			return "", err
		}
	} else {
		// Non-active vault://<relpath> file commit via atomic temp file + rename.
		if err := writeFileAtomicOMP(target.path, []byte(nextSrc)); err != nil {
			return "", err
		}
		commitRes = tx.CommitResult{
			NewHash:     tx.SHA256Hex([]byte(nextSrc)),
			WritesCount: 1,
		}
	}

	newHash := commitRes.NewHash
	if newHash == "" {
		newHash = tx.SHA256Hex([]byte(nextSrc))
	}
	resp := map[string]any{
		"ok":           true,
		"uri":          target.uri,
		"new_hash":     newHash,
		"snapshot_tag": SnapshotTag(nextSrc),
		"writes_count": commitRes.WritesCount,
		"deduplicated": commitRes.Deduplicated,
	}
	if len(warnings) > 0 {
		resp["warnings"] = warnings
	}
	b, _ := json.Marshal(resp)
	return string(b), nil
}

// executeRawOMPCommitThroughGate commits an arbitrary nextSrc (including line
// deletions where len(newLines) < len(oldLines)) through tx.HarnessGate so
// WAL PENDING/COMMITTED records, idempotency deduplication, atomic temp-file
// writes, DiskWrites counters, and LiveDocument.DiskHash/Buffer/LastCommittedHash
// remain 100% intact.
func executeRawOMPCommitThroughGate(gate *tx.HarnessGate, doc *tx.LiveDocument, expectedHash, idempotencyKey, nextSrc string) (tx.CommitResult, error) {
	prevApprove := gate.ApproveFn
	prevApplyMeta := gate.ApplyMetaFn
	prevApply := gate.ApplyFn
	gate.ApproveFn = func(string) bool { return true }
	gate.ApplyMetaFn = func(_ string, _ []tx.EditOp, modeLab bool) (tx.ApplyResult, error) {
		if modeLab {
			return tx.ApplyResult{}, tx.ErrModeLabShield
		}
		return tx.ApplyResult{NextSource: nextSrc}, nil
	}
	gate.ApplyFn = func(_ string, _ []tx.EditOp, modeLab bool) (string, error) {
		if modeLab {
			return "", tx.ErrModeLabShield
		}
		return nextSrc, nil
	}
	defer func() {
		gate.ApproveFn = prevApprove
		gate.ApplyMetaFn = prevApplyMeta
		gate.ApplyFn = prevApply
	}()
	return gate.ExecuteEdit(doc, expectedHash, idempotencyKey, nil)
}

func writeFileAtomicOMP(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".omp-edit-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}
