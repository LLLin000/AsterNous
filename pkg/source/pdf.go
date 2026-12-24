package source

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

type PDFParseResult struct {
	Markdown   string  `json:"markdown"`
	Engine     string  `json:"engine"`
	Pages      int     `json:"pages"`
	Confidence float64 `json:"confidence"`
}

type PDFParser interface {
	ParsePDF(ctx context.Context, raw []byte, filename string) (PDFParseResult, error)
}

type RemotePDFParser struct {
	Endpoint    string
	BearerToken string
	Client      *http.Client
	Engine      string
}

func (p *RemotePDFParser) ParsePDF(ctx context.Context, raw []byte, filename string) (PDFParseResult, error) {
	body, err := json.Marshal(struct {
		Filename      string `json:"filename"`
		ContentBase64 string `json:"content_base64"`
	}{Filename: filename, ContentBase64: base64.StdEncoding.EncodeToString(raw)})
	if err != nil {
		return PDFParseResult{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.Endpoint, bytes.NewReader(body))
	if err != nil {
		return PDFParseResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if p.BearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+p.BearerToken)
	}
	client := p.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return PDFParseResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return PDFParseResult{}, fmt.Errorf("PDF parser: HTTP %d", resp.StatusCode)
	}
	var result PDFParseResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return PDFParseResult{}, err
	}
	if result.Engine == "" {
		result.Engine = p.Engine
	}
	return result, nil
}

// --- Pure-Go PDF text extraction with UTF-16BE BOM & /ToUnicode CMap ---------

type pdfStreamObj struct {
	objNum int
	dict   string
	data   []byte
}

type pdfCMap struct {
	// Keyed by (byteLen << 32) | code so 1-byte and 2-byte codes never collide.
	entries   map[uint64]string
	widths    []int // sorted descending (e.g. [2, 1])
	hasWidth2 bool
	hasWidth1 bool
}

func newPDFCMap() *pdfCMap {
	return &pdfCMap{entries: map[uint64]string{}}
}

func (m *pdfCMap) set(width int, code uint32, val string) {
	if width <= 0 || width > 4 || val == "" {
		return
	}
	key := (uint64(width) << 32) | uint64(code)
	m.entries[key] = val
	if width == 2 && !m.hasWidth2 {
		m.hasWidth2 = true
		m.rebuildWidths()
	} else if width == 1 && !m.hasWidth1 {
		m.hasWidth1 = true
		m.rebuildWidths()
	}
}

func (m *pdfCMap) rebuildWidths() {
	m.widths = m.widths[:0]
	if m.hasWidth2 {
		m.widths = append(m.widths, 2)
	}
	if m.hasWidth1 {
		m.widths = append(m.widths, 1)
	}
}

func (m *pdfCMap) empty() bool {
	return m == nil || len(m.entries) == 0
}

func (m *pdfCMap) mergeFrom(other *pdfCMap) {
	if other == nil {
		return
	}
	for k, v := range other.entries {
		if _, exists := m.entries[k]; !exists {
			m.entries[k] = v
			w := int(k >> 32)
			if w == 2 && !m.hasWidth2 {
				m.hasWidth2 = true
			} else if w == 1 && !m.hasWidth1 {
				m.hasWidth1 = true
			}
		}
	}
	m.rebuildWidths()
}

// decodeHexBytes maps raw hex-literal bytes using the CMap. Returns (text, matchedAny).
func (m *pdfCMap) decodeHexBytes(b []byte) (string, bool) {
	if m.empty() || len(b) == 0 {
		return "", false
	}
	var out strings.Builder
	matched := 0
	total := 0
	i := 0
	for i < len(b) {
		found := false
		// Try 2-byte CID mapping first when available.
		if m.hasWidth2 && i+1 < len(b) {
			code := uint32(b[i])<<8 | uint32(b[i+1])
			if s, ok := m.entries[(uint64(2)<<32)|uint64(code)]; ok {
				out.WriteString(s)
				matched++
				total++
				i += 2
				found = true
			}
		}
		if !found && m.hasWidth1 {
			code := uint32(b[i])
			if s, ok := m.entries[(uint64(1)<<32)|uint64(code)]; ok {
				out.WriteString(s)
				matched++
				total++
				i++
				found = true
			}
		}
		if !found {
			// Preserve printable ASCII if unmapped in a 1-byte gap, otherwise advance 2 bytes for CID streams.
			if m.hasWidth2 && !m.hasWidth1 && i+1 < len(b) {
				total++
				i += 2
			} else {
				c := b[i]
				if c >= 0x20 && c < 0x7F {
					out.WriteByte(c)
				}
				total++
				i++
			}
		}
	}
	return out.String(), matched > 0
}

var (
	rePDFObjNum    = regexp.MustCompile(`(\d+)\s+\d+\s+obj\b`)
	rePDFToUnicode = regexp.MustCompile(`/ToUnicode\s+(\d+)\s+\d+\s+R`)
	rePDFFontRef   = regexp.MustCompile(`/([A-Za-z0-9_+.-]+)\s+(\d+)\s+\d+\s+R`)
	rePDFTF        = regexp.MustCompile(`/([A-Za-z0-9_+.-]+)\s+[+-]?\d+(?:\.\d+)?\s+Tf\b`)
	reBFCharBlock  = regexp.MustCompile(`(?s)beginbfchar\s*(.*?)\s*endbfchar`)
	reBFRangeBlock = regexp.MustCompile(`(?s)beginbfrange\s*(.*?)\s*endbfrange`)
	reBFCharPair   = regexp.MustCompile(`<([0-9A-Fa-f\s]+)>\s*<([0-9A-Fa-f\s]+)>`)
	reBFRangeEntry = regexp.MustCompile(`<([0-9A-Fa-f\s]+)>\s*<([0-9A-Fa-f\s]+)>\s*(?:<([0-9A-Fa-f\s]+)>|\[(.*?)\])`)
	reHexToken     = regexp.MustCompile(`<([0-9A-Fa-f\s]+)>`)
)

func parsePDFHexRaw(hexStr string) ([]byte, int, bool) {
	clean := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
			return -1
		}
		return r
	}, hexStr)
	if len(clean) == 0 {
		return nil, 0, false
	}
	if len(clean)%2 == 1 {
		clean += "0"
	}
	out := make([]byte, 0, len(clean)/2)
	for i := 0; i+1 < len(clean); i += 2 {
		v, err := strconv.ParseUint(clean[i:i+2], 16, 8)
		if err != nil {
			return nil, 0, false
		}
		out = append(out, byte(v))
	}
	return out, len(out), true
}

func decodeUTF16BEBytes(b []byte) string {
	if len(b) < 2 {
		return ""
	}
	// Trim odd trailing byte if malformed.
	n := len(b) &^ 1
	u16 := make([]uint16, 0, n/2)
	for i := 0; i < n; i += 2 {
		u16 = append(u16, binary.BigEndian.Uint16(b[i:i+2]))
	}
	return string(utf16.Decode(u16))
}

func parseToUnicodeCMap(data []byte) *pdfCMap {
	s := string(data)
	if !strings.Contains(s, "beginbfchar") && !strings.Contains(s, "beginbfrange") {
		return nil
	}
	cm := newPDFCMap()

	// 1. beginbfchar ... endbfchar
	for _, blk := range reBFCharBlock.FindAllStringSubmatch(s, -1) {
		for _, m := range reBFCharPair.FindAllStringSubmatch(blk[1], -1) {
			srcBytes, srcLen, ok1 := parsePDFHexRaw(m[1])
			dstBytes, _, ok2 := parsePDFHexRaw(m[2])
			if !ok1 || !ok2 || srcLen == 0 || srcLen > 4 || len(dstBytes) < 2 {
				continue
			}
			var code uint32
			for _, by := range srcBytes {
				code = (code << 8) | uint32(by)
			}
			if str := decodeUTF16BEBytes(dstBytes); str != "" {
				cm.set(srcLen, code, str)
			}
		}
	}

	// 2. beginbfrange ... endbfrange
	for _, blk := range reBFRangeBlock.FindAllStringSubmatch(s, -1) {
		// Normalize newlines inside array brackets for matching.
		body := strings.ReplaceAll(strings.ReplaceAll(blk[1], "\r", " "), "\n", " ")
		for _, m := range reBFRangeEntry.FindAllStringSubmatch(body, -1) {
			loBytes, loLen, ok1 := parsePDFHexRaw(m[1])
			hiBytes, hiLen, ok2 := parsePDFHexRaw(m[2])
			if !ok1 || !ok2 || loLen == 0 || loLen > 4 || loLen != hiLen {
				continue
			}
			var lo, hi uint32
			for _, by := range loBytes {
				lo = (lo << 8) | uint32(by)
			}
			for _, by := range hiBytes {
				hi = (hi << 8) | uint32(by)
			}
			if hi < lo || hi-lo > 4096 {
				continue
			}
			if m[3] != "" {
				// Sequential range: <lo> <hi> <dstStart>
				dstBytes, _, ok3 := parsePDFHexRaw(m[3])
				if !ok3 || len(dstBytes) < 2 || len(dstBytes)%2 != 0 {
					continue
				}
				if len(dstBytes) == 2 {
					base := uint32(binary.BigEndian.Uint16(dstBytes))
					for c := lo; c <= hi; c++ {
						uv := uint16(base + (c - lo))
						var pair [2]byte
						binary.BigEndian.PutUint16(pair[:], uv)
						cm.set(loLen, c, decodeUTF16BEBytes(pair[:]))
					}
				} else {
					// Multi-unit UTF-16BE target: increment final 16-bit code unit.
					last := binary.BigEndian.Uint16(dstBytes[len(dstBytes)-2:])
					buf := append([]byte(nil), dstBytes...)
					for c := lo; c <= hi; c++ {
						binary.BigEndian.PutUint16(buf[len(buf)-2:], last+uint16(c-lo))
						cm.set(loLen, c, decodeUTF16BEBytes(buf))
					}
				}
			} else if m[4] != "" {
				// Array form: <lo> <hi> [ <d1> <d2> ... ]
				toks := reHexToken.FindAllStringSubmatch(m[4], -1)
				for idx, tok := range toks {
					c := lo + uint32(idx)
					if c > hi {
						break
					}
					dstBytes, _, ok3 := parsePDFHexRaw(tok[1])
					if !ok3 || len(dstBytes) < 2 {
						continue
					}
					cm.set(loLen, c, decodeUTF16BEBytes(dstBytes))
				}
			}
		}
	}

	if cm.empty() {
		return nil
	}
	return cm
}

func isCMapStream(data []byte) bool {
	return bytes.Contains(data, []byte("beginbfchar")) ||
		bytes.Contains(data, []byte("beginbfrange")) ||
		bytes.Contains(data, []byte("begincmap"))
}

// buildFontCMapTable maps PDF font resource names (e.g. "F1", "F2") to their
// parsed /ToUnicode CMaps using indirect object references.
func buildFontCMapTable(raw []byte, cmapsByObj map[int]*pdfCMap) map[string]*pdfCMap {
	if len(cmapsByObj) == 0 {
		return nil
	}
	// First locate Font objects that declare /ToUnicode <obj> 0 R.
	fontObjToCMap := map[int]*pdfCMap{}
	allObjs := rePDFObjNum.FindAllSubmatchIndex(raw, -1)
	for idx, loc := range allObjs {
		objNum, err := strconv.Atoi(string(raw[loc[2]:loc[3]]))
		if err != nil {
			continue
		}
		start := loc[1]
		end := len(raw)
		if idx+1 < len(allObjs) {
			end = allObjs[idx+1][0]
		}
		seg := raw[start:end]
		if st := bytes.Index(seg, []byte("stream")); st >= 0 {
			seg = seg[:st]
		}
		if len(seg) > 4096 {
			seg = seg[:4096]
		}
		if m := rePDFToUnicode.FindSubmatch(seg); m != nil {
			if target, err := strconv.Atoi(string(m[1])); err == nil {
				if cm, ok := cmapsByObj[target]; ok {
					fontObjToCMap[objNum] = cm
				}
			}
		}
	}
	if len(fontObjToCMap) == 0 {
		return nil
	}
	// Next bind resource names (e.g. /F2 7 0 R) to those Font objects.
	byName := map[string]*pdfCMap{}
	for _, m := range rePDFFontRef.FindAllSubmatch(raw, -1) {
		fName := string(m[1])
		refNum, err := strconv.Atoi(string(m[2]))
		if err != nil {
			continue
		}
		if cm, ok := fontObjToCMap[refNum]; ok {
			byName[fName] = cm
		}
	}
	return byName
}

// ExtractPDFText extracts text from BT..ET Tj/TJ operators in stream blocks,
// decompressing /FlateDecode streams with zlib and decoding UTF-16BE BOM
// strings and /ToUnicode CMaps (beginbfchar / beginbfrange) for CJK vendor PDFs.
func ExtractPDFText(raw []byte) (string, bool, float64) {
	var streams []pdfStreamObj
	cmapsByObj := map[int]*pdfCMap{}
	mergedCMap := newPDFCMap()

	rest := raw
	offset := 0
	for {
		i := bytes.Index(rest, []byte("stream"))
		if i < 0 {
			break
		}
		absPos := offset + i
		after := i + len("stream")
		// skip CRLF or LF after 'stream' keyword
		if after < len(rest) && rest[after] == '\r' {
			after++
		}
		if after < len(rest) && rest[after] == '\n' {
			after++
		}
		end := bytes.Index(rest[after:], []byte("endstream"))
		if end < 0 {
			break
		}
		data := rest[after : after+end]
		dictStart := absPos - 2048
		if dictStart < 0 {
			dictStart = 0
		}
		dict := string(raw[dictStart:absPos])
		objNum := 0
		if matches := rePDFObjNum.FindAllStringSubmatch(dict, -1); len(matches) > 0 {
			last := matches[len(matches)-1]
			objNum, _ = strconv.Atoi(last[1])
		}

		stream := data
		if strings.Contains(dict, "/FlateDecode") {
			if dec, err := decompressZlib(data); err == nil {
				stream = dec
			} else {
				trimmed := bytes.TrimRight(data, "\r\n")
				if dec2, err2 := decompressZlib(trimmed); err2 == nil {
					stream = dec2
				} else {
					stream = nil
				}
			}
		}
		if stream != nil {
			if isCMapStream(stream) {
				if cm := parseToUnicodeCMap(stream); cm != nil {
					if objNum > 0 {
						cmapsByObj[objNum] = cm
					}
					mergedCMap.mergeFrom(cm)
				}
			} else {
				streams = append(streams, pdfStreamObj{objNum: objNum, dict: dict, data: stream})
			}
		}
		advance := after + end + len("endstream")
		rest = rest[advance:]
		offset += advance
	}

	fontCMaps := buildFontCMapTable(raw, cmapsByObj)
	var sb strings.Builder
	for _, st := range streams {
		extractBTTextWithCMaps(st.data, fontCMaps, mergedCMap, &sb)
	}
	text := sb.String()
	readable, ratio := ProbeTextReadability(text)
	return text, readable, ratio
}

func decompressZlib(data []byte) ([]byte, error) {
	r, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, 32<<20))
}

func extractBTText(stream []byte, sb *strings.Builder) {
	extractBTTextWithCMaps(stream, nil, nil, sb)
}

func extractBTTextWithCMaps(stream []byte, fontCMaps map[string]*pdfCMap, mergedCMap *pdfCMap, sb *strings.Builder) {
	s := string(stream)
	var pending []string
	var activeCMap *pdfCMap
	flushSingle := func() {
		for _, p := range pending {
			sb.WriteString(p)
		}
		pending = nil
	}
	i := 0
	for i < len(s) {
		c := s[i]
		// Detect font switch: /F2 10 Tf
		if c == '/' && len(fontCMaps) > 0 {
			if loc := rePDFTF.FindStringSubmatchIndex(s[i:]); loc != nil && loc[0] == 0 {
				fName := s[i+loc[2] : i+loc[3]]
				if cm, ok := fontCMaps[fName]; ok {
					activeCMap = cm
				} else {
					activeCMap = nil
				}
				i += loc[1]
				continue
			}
		}
		switch {
		case c == '(':
			str, n := parsePDFLiteral(s[i:])
			pending = append(pending, decodePDFStringBytes([]byte(str), activeCMap, mergedCMap, false))
			i += n
		case c == '<' && i+1 < len(s) && s[i+1] != '<':
			rawBytes, n := parsePDFHexBytes(s[i:])
			if n > 0 {
				pending = append(pending, decodePDFStringBytes(rawBytes, activeCMap, mergedCMap, true))
				i += n
			} else {
				i++
			}
		case c == 'B' && i+1 < len(s) && s[i+1] == 'T' && wordBoundary(s, i, 2):
			i += 2
		case c == 'E' && i+1 < len(s) && s[i+1] == 'T' && wordBoundary(s, i, 2):
			pending = nil
			i += 2
		case c == 'T' && i+1 < len(s) && s[i+1] == 'j' && wordBoundary(s, i, 2):
			flushSingle()
			sb.WriteString("\n")
			i += 2
		case c == 'T' && i+1 < len(s) && s[i+1] == 'J' && wordBoundary(s, i, 2):
			flushSingle()
			sb.WriteString("\n")
			i += 2
		case (c == '\'' || c == '"'):
			flushSingle()
			sb.WriteString("\n")
			i++
		case c == 'T' && i+1 < len(s) && s[i+1] == '*' && wordBoundary(s, i, 2):
			sb.WriteString("\n")
			i += 2
		default:
			i++
		}
	}
}

func decodePDFStringBytes(b []byte, activeCMap, mergedCMap *pdfCMap, isHex bool) string {
	if len(b) == 0 {
		return ""
	}
	// 1. Explicit UTF-16BE BOM (FE FF) works for both hex and literal strings.
	if len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF {
		return decodeUTF16BEBytes(b[2:])
	}
	// 2. For hex strings, prefer active font's /ToUnicode CMap, then merged fallback CMap.
	if isHex {
		if !activeCMap.empty() {
			if txt, ok := activeCMap.decodeHexBytes(b); ok {
				return txt
			}
		}
		if !mergedCMap.empty() {
			if txt, ok := mergedCMap.decodeHexBytes(b); ok {
				return txt
			}
		}
	}
	return string(b)
}

func wordBoundary(s string, i, n int) bool {
	if i > 0 {
		p := s[i-1]
		if isPDFAlnum(p) {
			return false
		}
	}
	if i+n < len(s) {
		if isPDFAlnum(s[i+n]) {
			return false
		}
	}
	return true
}
func isPDFAlnum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// parsePDFLiteral parses ( ... ) handling nesting and escapes; returns decoded string and consumed length.
func parsePDFLiteral(s string) (string, int) {
	var b strings.Builder
	depth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 0 {
			depth = 1
			continue
		}
		if c == '\\' && i+1 < len(s) {
			n := s[i+1]
			switch n {
			case 'n':
				b.WriteByte('\n')
				i++
			case 'r':
				b.WriteByte('\r')
				i++
			case 't':
				b.WriteByte('\t')
				i++
			case 'b':
				b.WriteByte('\b')
				i++
			case 'f':
				b.WriteByte('\f')
				i++
			case '(', ')', '\\':
				b.WriteByte(n)
				i++
			case '\n':
				i++
			case '\r':
				i++
				if i+1 < len(s) && s[i+1] == '\n' {
					i++
				}
			default:
				if n >= '0' && n <= '7' {
					j := i + 1
					val := 0
					cnt := 0
					for j < len(s) && cnt < 3 && s[j] >= '0' && s[j] <= '7' {
						val = val*8 + int(s[j]-'0')
						j++
						cnt++
					}
					b.WriteByte(byte(val))
					i = j - 1
				} else {
					b.WriteByte(n)
					i++
				}
			}
			continue
		}
		if c == '(' {
			depth++
			b.WriteByte(c)
		} else if c == ')' {
			depth--
			if depth == 0 {
				return b.String(), i + 1
			}
			b.WriteByte(c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String(), len(s)
}

func parsePDFHexBytes(s string) ([]byte, int) {
	end := strings.IndexByte(s, '>')
	if end < 0 {
		return nil, 0
	}
	b, _, ok := parsePDFHexRaw(s[1:end])
	if !ok {
		return nil, 0
	}
	return b, end + 1
}

func parsePDFHex(s string) (string, int) {
	b, n := parsePDFHexBytes(s)
	if n == 0 {
		return "", 0
	}
	return string(b), n
}

func attachReagentProfileFromPDFText(rec *SourceRecord, text, uri string) {
	if rec == nil || strings.TrimSpace(text) == "" {
		return
	}
	prof := extractReagentProfileFromPDFText(text, uri)
	if reagentMeaningfulFieldCount(prof) < 2 {
		return
	}
	if rec.Metadata.Extra == nil {
		rec.Metadata.Extra = map[string]any{}
	}
	rec.Metadata.Extra["reagent_profile"] = prof
	if summary := formatReagentProfileSummary(prof); summary != "" {
		rec.Excerpt = "[Reagent Profile]\n" + summary + "\n\n" + truncateRunes(text, DefaultExcerpt)
	}
}

// finishPDF populates rec FullText/Content-related metadata from raw PDF bytes.
// Returns finished record via r.finish.
func (r *Router) finishPDF(ctx context.Context, rec *SourceRecord, raw []byte, uri string, o ReadOptions) (*SourceRecord, error) {
	if rec.Metadata.Extra == nil {
		rec.Metadata.Extra = map[string]any{}
	}
	if parser := r.Config.PDFParser; parser != nil {
		if parsed, err := parser.ParsePDF(ctx, raw, uri); err == nil && strings.TrimSpace(parsed.Markdown) != "" {
			rec.FullText = parsed.Markdown
			rec.Metadata.Extra["pdf_extraction"] = parsed.Engine
			rec.Metadata.Extra["pdf_pages"] = parsed.Pages
			rec.Metadata.Extra["pdf_confidence"] = parsed.Confidence
			attachReagentProfileFromPDFText(rec, parsed.Markdown, uri)
			return r.finish(rec, o)
		}
	}
	text, readable, ratio := ExtractPDFText(raw)
	rec.Metadata.Extra["garble_ratio"] = ratio
	rec.Metadata.Extra["readable"] = readable
	if readable && strings.TrimSpace(text) != "" {
		rec.FullText = text
		rec.Metadata.Extra["pdf_extraction"] = "text"
		attachReagentProfileFromPDFText(rec, text, uri)
		// ByteLen/SHA from text (not raw) so extracted text is not spilled-truncated.
		return r.finish(rec, o)
	} else {
		rec.Metadata.Extra["needs_vision"] = "true"
		resolved := false
		if r.Config.PDFVisionFallback != nil {
			if vtext, err := r.Config.PDFVisionFallback(ctx, raw, uri); err == nil && strings.TrimSpace(vtext) != "" {
				rec.FullText = vtext
				rec.Metadata.Extra["pdf_extraction"] = "vision"
				resolved = true
			}
		}
		if !resolved {
			rec.FullText = fmt.Sprintf("[PDF binary %d bytes cached; extract via text probe or page-level VLM]", len(raw))
		} else {
			attachReagentProfileFromPDFText(rec, rec.FullText, uri)
			return r.finish(rec, o)
		}
	}
	rec.rawHash = raw
	rec.rawLen = len(raw)
	return r.finish(rec, o)
}
