package ui

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// formatChatInlineLaTeX converts lightweight scientific LaTeX math expressions
// ($...$, $$...$$, \(...\), \[...\]) in Markdown chat prose into crisp Unicode
// typography while leaving fenced code blocks, inline code spans, currency
// amounts ($100, $5-$10), and shell variables ($HOME) completely untouched.
func formatChatInlineLaTeX(src string) string {
	if src == "" || !strings.ContainsAny(src, "$\\") {
		return src
	}

	var out strings.Builder
	out.Grow(len(src))

	lines := strings.SplitAfter(src, "\n")
	inFence := false
	var fenceChar byte
	fenceLen := 0

	for _, line := range lines {
		if fc, fl, ok := matchMarkdownFenceLine(line); ok {
			if !inFence {
				inFence = true
				fenceChar = fc
				fenceLen = fl
			} else if fc == fenceChar && fl >= fenceLen && isClosingFenceLine(line, fenceChar) {
				inFence = false
				fenceChar = 0
				fenceLen = 0
			}
			out.WriteString(line)
			continue
		}
		if inFence {
			out.WriteString(line)
			continue
		}
		out.WriteString(formatMarkdownLineLaTeX(line))
	}
	return out.String()
}

func matchMarkdownFenceLine(line string) (byte, int, bool) {
	trimmed := strings.TrimRight(line, "\r\n")
	spaces := 0
	for spaces < len(trimmed) && spaces < 4 && trimmed[spaces] == ' ' {
		spaces++
	}
	if spaces >= 4 || spaces >= len(trimmed) {
		return 0, 0, false
	}
	ch := trimmed[spaces]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	n := 0
	for spaces+n < len(trimmed) && trimmed[spaces+n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	return ch, n, true
}

func isClosingFenceLine(line string, fenceChar byte) bool {
	trimmed := strings.TrimSpace(line)
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != fenceChar {
			return false
		}
	}
	return len(trimmed) >= 3
}

func formatMarkdownLineLaTeX(line string) string {
	if !strings.ContainsAny(line, "$\\") {
		return line
	}
	var out strings.Builder
	out.Grow(len(line))

	n := len(line)
	for i := 0; i < n; {
		// Preserve inline code spans verbatim.
		if line[i] == '`' {
			ticks := 0
			for i+ticks < n && line[i+ticks] == '`' {
				ticks++
			}
			closePos := findMatchingBackticks(line, i+ticks, ticks)
			if closePos >= 0 {
				out.WriteString(line[i : closePos+ticks])
				i = closePos + ticks
				continue
			}
			out.WriteString(line[i : i+ticks])
			i += ticks
			continue
		}

		// Handle \(...\) and \[...\] delimiters.
		if line[i] == '\\' && i+1 < n && (line[i+1] == '(' || line[i+1] == '[') {
			closeSeq := `\)`
			if line[i+1] == '[' {
				closeSeq = `\]`
			}
			if relEnd := strings.Index(line[i+2:], closeSeq); relEnd >= 0 {
				inner := line[i+2 : i+2+relEnd]
				if strings.TrimSpace(inner) != "" {
					out.WriteString(formatLaTeXExprToUnicode(inner))
					i = i + 2 + relEnd + 2
					continue
				}
			}
		}

		// Handle $$...$$ single-line display math.
		if line[i] == '$' && (i == 0 || line[i-1] != '\\') && i+1 < n && line[i+1] == '$' {
			end := findClosingDoubleDollar(line, i+2)
			if end > i+2 {
				inner := line[i+2 : end]
				if strings.TrimSpace(inner) != "" {
					out.WriteString(formatLaTeXExprToUnicode(inner))
					i = end + 2
					continue
				}
			}
			out.WriteString("$$")
			i += 2
			continue
		}

		// Handle inline $...$ safely without touching prices ($100, $5-$10) or shell vars ($HOME).
		if line[i] == '$' && (i == 0 || line[i-1] != '\\') {
			if end, ok := findClosingInlineDollar(line, i); ok {
				inner := line[i+1 : end]
				if looksLikeInlineLaTeX(inner) {
					out.WriteString(formatLaTeXExprToUnicode(inner))
					i = end + 1
					continue
				}
			}
		}

		out.WriteByte(line[i])
		i++
	}
	return out.String()
}

func findMatchingBackticks(s string, start, count int) int {
	for i := start; i < len(s); {
		if s[i] == '`' {
			run := 0
			for i+run < len(s) && s[i+run] == '`' {
				run++
			}
			if run == count {
				return i
			}
			i += run
			continue
		}
		i++
	}
	return -1
}

func findClosingDoubleDollar(s string, start int) int {
	for i := start; i+1 < len(s); i++ {
		if s[i] == '\\' {
			i++
			continue
		}
		if s[i] == '$' && s[i+1] == '$' {
			return i
		}
	}
	return -1
}

func findClosingInlineDollar(line string, openIdx int) (int, bool) {
	n := len(line)
	if openIdx+1 >= n {
		return -1, false
	}
	first := line[openIdx+1]
	// Opening $ must not be followed by whitespace or another $.
	if first == ' ' || first == '\t' || first == '\n' || first == '\r' || first == '$' {
		return -1, false
	}
	for j := openIdx + 1; j < n; j++ {
		if line[j] == '\\' {
			j++
			continue
		}
		if line[j] == '`' || line[j] == '\n' || line[j] == '\r' {
			return -1, false
		}
		if line[j] == '$' {
			if j == openIdx+1 {
				return -1, false
			}
			prev := line[j-1]
			if prev == ' ' || prev == '\t' {
				return -1, false
			}
			// Do not close right before an ASCII digit (guards "$5-$10", "$100/$200").
			if j+1 < n && line[j+1] >= '0' && line[j+1] <= '9' {
				return -1, false
			}
			return j, true
		}
	}
	return -1, false
}

func looksLikeInlineLaTeX(inner string) bool {
	s := strings.TrimSpace(inner)
	if s == "" {
		return false
	}
	// Explicit LaTeX commands, super/subscripts, or Unicode math operators always count.
	if strings.ContainsAny(s, `\^_≈±×≤≥≠→°µαβγδΔ`) {
		return true
	}
	// Reject bare currency ranges/numbers such as "100", "12.50", "5.00/mL".
	if s[0] >= '0' && s[0] <= '9' {
		if !strings.ContainsAny(s, "=<>+-") {
			return false
		}
	}
	// Reject ALL-CAPS shell variable patterns such as "HOME", "PATH", "HOME/bin".
	if isShellVarLike(s) {
		return false
	}
	// Accept math relations/equations like "p < 0.05", "n = 6", "a + b".
	if strings.ContainsAny(s, "=<>+") {
		return true
	}
	// Accept short single-variable identifiers like "n", "p", "T", "x", "IC50".
	if len(s) <= 4 && !strings.ContainsAny(s, " \t") {
		hasLetter := false
		for _, r := range s {
			if unicode.IsLetter(r) {
				hasLetter = true
			} else if !unicode.IsDigit(r) && r != '\'' && r != '-' {
				return false
			}
		}
		return hasLetter
	}
	return false
}

func isShellVarLike(s string) bool {
	if len(s) < 2 {
		return false
	}
	hasUpper := false
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			hasUpper = true
		case r == '_' || r == '/' || (r >= '0' && r <= '9'):
		default:
			return false
		}
	}
	return hasUpper
}

var latexBinaryOpMap = map[string]string{
	"times":          "×",
	"cdot":           "·",
	"div":            "÷",
	"pm":             "±",
	"mp":             "∓",
	"approx":         "≈",
	"simeq":          "≃",
	"equiv":          "≡",
	"neq":            "≠",
	"ne":             "≠",
	"leq":            "≤",
	"le":             "≤",
	"geq":            "≥",
	"ge":             "≥",
	"ll":             "≪",
	"gg":             "≫",
	"propto":         "∝",
	"to":             "→",
	"rightarrow":     "→",
	"leftarrow":      "←",
	"leftrightarrow": "↔",
	"Rightarrow":     "⇒",
	"implies":        "⇒",
	"in":             "∈",
	"notin":          "∉",
	"subset":         "⊂",
	"subseteq":       "⊆",
	"cup":            "∪",
	"cap":            "∩",
}

var latexSymbolMap = map[string]string{
	"alpha":      "α",
	"beta":       "β",
	"gamma":      "γ",
	"delta":      "δ",
	"epsilon":    "ε",
	"varepsilon": "ε",
	"zeta":       "ζ",
	"eta":        "η",
	"theta":      "θ",
	"vartheta":   "θ",
	"iota":       "ι",
	"kappa":      "κ",
	"lambda":     "λ",
	"mu":         "µ",
	"micro":      "µ",
	"nu":         "ν",
	"xi":         "ξ",
	"pi":         "π",
	"rho":        "ρ",
	"sigma":      "σ",
	"varsigma":   "σ",
	"tau":        "τ",
	"upsilon":    "υ",
	"phi":        "φ",
	"varphi":     "φ",
	"chi":        "χ",
	"psi":        "ψ",
	"omega":      "ω",
	"Gamma":      "Γ",
	"Delta":      "Δ",
	"Theta":      "Θ",
	"Lambda":     "Λ",
	"Xi":         "Ξ",
	"Pi":         "Π",
	"Sigma":      "Σ",
	"Phi":        "Φ",
	"Psi":        "Ψ",
	"Omega":      "Ω",
	"circ":       "°",
	"degree":     "°",
	"infty":      "∞",
	"partial":    "∂",
	"nabla":      "∇",
	"sim":        "~",
	"angstrom":   "Å",
	"AA":         "Å",
	"dots":       "…",
	"ldots":      "…",
	"cdots":      "…",
	"sum":        "∑",
	"prod":       "∏",
	"int":        "∫",
	"forall":     "∀",
	"exists":     "∃",
	"prime":      "′",
}

var latexFuncNames = map[string]bool{
	"log": true, "ln": true, "exp": true,
	"sin": true, "cos": true, "tan": true,
	"max": true, "min": true, "lim": true, "det": true, "arg": true,
}

var latexTextWrappers = map[string]bool{
	"text": true, "mathrm": true, "mathbf": true, "mathit": true,
	"textrm": true, "textbf": true, "mathsf": true, "texttt": true,
	"operatorname": true, "mathcal": true, "mathbb": true, "mbox": true,
}

var latexSkipModifiers = map[string]bool{
	"left": true, "right": true, "big": true, "Big": true,
	"bigg": true, "Bigg": true, "displaystyle": true, "textstyle": true,
	"scriptstyle": true, "limits": true, "nolimits": true,
}

var unicodeSuperscripts = map[rune]rune{
	'0': '⁰', '1': '¹', '2': '²', '3': '³', '4': '⁴',
	'5': '⁵', '6': '⁶', '7': '⁷', '8': '⁸', '9': '⁹',
	'+': '⁺', '-': '⁻', '−': '⁻', '=': '⁼', '(': '⁽', ')': '⁾',
	'n': 'ⁿ', 'i': 'ⁱ',
}

var unicodeSubscripts = map[rune]rune{
	'0': '₀', '1': '₁', '2': '₂', '3': '₃', '4': '₄',
	'5': '₅', '6': '₆', '7': '₇', '8': '₈', '9': '₉',
	'+': '₊', '-': '₋', '−': '₋', '=': '₌', '(': '₍', ')': '₎',
	'i': 'ᵢ', 'n': 'ₙ', 'x': 'ₓ',
}

// formatLaTeXExprToUnicode converts a LaTeX math body (without outer $ delimiters)
// into readable scientific Unicode text.
func formatLaTeXExprToUnicode(tex string) string {
	raw := renderLaTeXTokens(tex, false)
	return cleanLaTeXSpaces(raw)
}

func renderLaTeXTokens(tex string, textMode bool) string {
	var b strings.Builder
	b.Grow(len(tex))
	n := len(tex)

	for i := 0; i < n; {
		ch := tex[i]

		switch ch {
		case '~':
			b.WriteByte(' ')
			i++
			continue

		case '{':
			inner, next := readLaTeXBracedGroup(tex, i)
			b.WriteString(renderLaTeXTokens(inner, textMode))
			i = next
			continue

		case '}':
			i++
			continue

		case '^':
			arg, next := readLaTeXScriptArg(tex, i+1)
			i = next
			trimmedArg := strings.TrimSpace(arg)
			if trimmedArg == `\circ` || trimmedArg == "°" {
				b.WriteString("°")
				continue
			}
			val := cleanLaTeXSpaces(renderLaTeXTokens(arg, false))
			if sup, ok := toUnicodeSuperscript(val); ok {
				b.WriteString(sup)
			} else if val != "" {
				if strings.ContainsAny(val, " \t") {
					b.WriteString("^(" + val + ")")
				} else {
					b.WriteString("^" + val)
				}
			}
			continue

		case '_':
			if textMode {
				b.WriteByte('_')
				i++
				continue
			}
			arg, next := readLaTeXScriptArg(tex, i+1)
			i = next
			val := cleanLaTeXSpaces(renderLaTeXTokens(arg, false))
			if sub, ok := toUnicodeSubscript(val); ok {
				b.WriteString(sub)
			} else if val != "" {
				b.WriteString("_" + val)
			}
			continue

		case '\\':
			if i+1 >= n {
				i++
				continue
			}
			nxt := tex[i+1]
			// Single-character control symbols (spacing and escaped punctuation).
			if !isASCIILetter(nxt) {
				switch nxt {
				case ' ', ',', ';', ':':
					b.WriteByte(' ')
				case '!':
					// thin negative space: omit
				case '%', '_', '&', '#', '{', '}', '$':
					b.WriteByte(nxt)
				case '\\':
					b.WriteByte(' ')
				default:
					b.WriteByte(nxt)
				}
				i += 2
				continue
			}

			// Multi-letter control sequence \cmd.
			j := i + 1
			for j < n && isASCIILetter(tex[j]) {
				j++
			}
			cmd := tex[i+1 : j]
			i = j

			if cmd == "quad" || cmd == "qquad" {
				b.WriteByte(' ')
				continue
			}
			if latexSkipModifiers[cmd] {
				continue
			}
			if latexTextWrappers[cmd] {
				i = skipSpaces(tex, i)
				if i < n && tex[i] == '{' {
					inner, next := readLaTeXBracedGroup(tex, i)
					b.WriteString(renderLaTeXTokens(inner, true))
					i = next
				}
				continue
			}
			if cmd == "frac" || cmd == "dfrac" || cmd == "tfrac" {
				i = skipSpaces(tex, i)
				num, next1 := readLaTeXScriptArg(tex, i)
				next1 = skipSpaces(tex, next1)
				den, next2 := readLaTeXScriptArg(tex, next1)
				i = next2
				numStr := cleanLaTeXSpaces(renderLaTeXTokens(num, false))
				denStr := cleanLaTeXSpaces(renderLaTeXTokens(den, false))
				if strings.ContainsAny(numStr, " +-") {
					numStr = "(" + numStr + ")"
				}
				if strings.ContainsAny(denStr, " +-") {
					denStr = "(" + denStr + ")"
				}
				b.WriteString(numStr + "/" + denStr)
				continue
			}
			if cmd == "sqrt" {
				i = skipSpaces(tex, i)
				if i < n && tex[i] == '[' {
					if endBr := strings.IndexByte(tex[i+1:], ']'); endBr >= 0 {
						i = i + 1 + endBr + 1
						i = skipSpaces(tex, i)
					}
				}
				rad, next := readLaTeXScriptArg(tex, i)
				i = next
				radStr := cleanLaTeXSpaces(renderLaTeXTokens(rad, false))
				if strings.ContainsAny(radStr, " +-*/") {
					b.WriteString("√(" + radStr + ")")
				} else {
					b.WriteString("√" + radStr)
				}
				continue
			}
			if op, ok := latexBinaryOpMap[cmd]; ok {
				b.WriteByte(' ')
				b.WriteString(op)
				b.WriteByte(' ')
				continue
			}
			if sym, ok := latexSymbolMap[cmd]; ok {
				b.WriteString(sym)
				continue
			}
			if latexFuncNames[cmd] {
				b.WriteString(cmd)
				continue
			}
			// Unknown LaTeX command: keep readable name without leading backslash.
			b.WriteString(cmd)
			continue
		}

		r, sz := utf8.DecodeRuneInString(tex[i:])
		b.WriteRune(r)
		i += sz
	}
	return b.String()
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func skipSpaces(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i
}

func readLaTeXBracedGroup(s string, openIdx int) (string, int) {
	if openIdx >= len(s) || s[openIdx] != '{' {
		return "", openIdx
	}
	depth := 1
	i := openIdx + 1
	for i < len(s) && depth > 0 {
		if s[i] == '\\' && i+1 < len(s) {
			i += 2
			continue
		}
		if s[i] == '{' {
			depth++
		} else if s[i] == '}' {
			depth--
			if depth == 0 {
				return s[openIdx+1 : i], i + 1
			}
		}
		i++
	}
	return s[openIdx+1:], len(s)
}

func readLaTeXScriptArg(s string, start int) (string, int) {
	i := skipSpaces(s, start)
	if i >= len(s) {
		return "", i
	}
	if s[i] == '{' {
		return readLaTeXBracedGroup(s, i)
	}
	if s[i] == '\\' && i+1 < len(s) {
		if !isASCIILetter(s[i+1]) {
			return s[i : i+2], i + 2
		}
		j := i + 1
		for j < len(s) && isASCIILetter(s[j]) {
			j++
		}
		return s[i:j], j
	}
	_, sz := utf8.DecodeRuneInString(s[i:])
	return s[i : i+sz], i + sz
}

func toUnicodeSuperscript(s string) (string, bool) {
	if s == "" {
		return "", false
	}
	var b strings.Builder
	for _, r := range s {
		if r == ' ' {
			continue
		}
		sr, ok := unicodeSuperscripts[r]
		if !ok {
			return "", false
		}
		b.WriteRune(sr)
	}
	if b.Len() == 0 {
		return "", false
	}
	return b.String(), true
}

func toUnicodeSubscript(s string) (string, bool) {
	if s == "" {
		return "", false
	}
	var b strings.Builder
	for _, r := range s {
		if r == ' ' {
			continue
		}
		sr, ok := unicodeSubscripts[r]
		if !ok {
			return "", false
		}
		b.WriteRune(sr)
	}
	if b.Len() == 0 {
		return "", false
	}
	return b.String(), true
}

func cleanLaTeXSpaces(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := true
	for _, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	out := strings.TrimSpace(b.String())
	out = strings.ReplaceAll(out, "( ", "(")
	out = strings.ReplaceAll(out, " )", ")")
	out = strings.ReplaceAll(out, " ,", ",")
	out = strings.ReplaceAll(out, " ;", ";")
	return out
}
