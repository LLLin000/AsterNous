package source

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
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

// ExtractPDFText extracts text from BT..ET Tj/TJ operators in stream blocks,
// decompressing /FlateDecode streams with zlib.
func ExtractPDFText(raw []byte) (string, bool, float64) {
	var sb strings.Builder
	rest := raw
	for {
		i := bytes.Index(rest, []byte("stream"))
		if i < 0 {
			break
		}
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
		// dictionary immediately before stream determines filter
		dictStart := i - 2048
		if dictStart < 0 {
			dictStart = 0
		}
		dict := string(rest[dictStart:i])
		stream := data
		if strings.Contains(dict, "/FlateDecode") {
			if dec, err := decompressZlib(data); err == nil {
				stream = dec
			} else {
				// try trimming trailing newline before endstream
				trimmed := bytes.TrimRight(data, "\r\n")
				if dec2, err2 := decompressZlib(trimmed); err2 == nil {
					stream = dec2
				} else {
					stream = nil
				}
			}
		}
		if stream != nil {
			extractBTText(stream, &sb)
		}
		rest = rest[after+end+len("endstream"):]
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
	s := string(stream)
	var pending []string
	flushSingle := func() {
		for _, p := range pending {
			sb.WriteString(p)
		}
		pending = nil
	}
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == '(':
			str, n := parsePDFLiteral(s[i:])
			pending = append(pending, str)
			i += n
		case c == '<' && i+1 < len(s) && s[i+1] != '<':
			str, n := parsePDFHex(s[i:])
			if n > 0 {
				pending = append(pending, str)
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

func parsePDFHex(s string) (string, int) {
	end := strings.IndexByte(s, '>')
	if end < 0 {
		return "", 0
	}
	hexStr := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
			return -1
		}
		return r
	}, s[1:end])
	if len(hexStr)%2 == 1 {
		hexStr += "0"
	}
	var b []byte
	for i := 0; i+1 < len(hexStr); i += 2 {
		v, err := strconv.ParseUint(hexStr[i:i+2], 16, 8)
		if err != nil {
			return "", 0
		}
		b = append(b, byte(v))
	}
	return string(b), end + 1
}

// applyPDFText populates rec FullText/Content-related metadata from raw PDF bytes.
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
			return r.finish(rec, o)
		}
	}
	text, readable, ratio := ExtractPDFText(raw)
	rec.Metadata.Extra["garble_ratio"] = ratio
	rec.Metadata.Extra["readable"] = readable
	if readable && strings.TrimSpace(text) != "" {
		rec.FullText = text
		rec.Metadata.Extra["pdf_extraction"] = "text"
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
			return r.finish(rec, o)
		}
	}
	rec.rawHash = raw
	rec.rawLen = len(raw)
	return r.finish(rec, o)
}
