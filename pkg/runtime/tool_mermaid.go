package runtime

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/LLLin000/AsterCore/mermaid"
)

const (
	mermaidDefaultMaxNodes      = 400
	mermaidDefaultMaxEdges      = 1200
	mermaidDefaultMaxDepth      = 16
	mermaidDefaultMaxSourceLen  = 50000
	mermaidDefaultMaxOutputLen  = 4000000
	mermaidDefaultBreakpointPx  = 540
	mermaidNonQuantNoticeBanner = "[NON-QUANTITATIVE ILLUSTRATION: DO NOT CITE AS MEASURED DATA]"
	mermaidXC007QuantWarning    = "XC-2026-007: xychart-beta/pie 仅作非定量示意，严禁冒充定量统计拟合（如 standard_curve/dose_response/group_compare）或实测结果"
)

// MermaidRequest configures in-process validation and vector SVG rendering via
// the pure-Go zero-dependency AsterCore/mermaid engine.
type MermaidRequest struct {
	Source              string  `json:"source"`
	Theme               string  `json:"theme,omitempty"`                // light | warm | dark | oled
	ContainerWidth      float32 `json:"container_width,omitempty"`      // viewport width in px for AutoDirection (e.g. 360 drawer, 402 mobile)
	AutoDirection       *bool   `json:"auto_direction,omitempty"`       // defaults to true when ContainerWidth > 0
	DirectionBreakpoint float32 `json:"direction_breakpoint,omitempty"` // default 540
	MaxNodes            int     `json:"max_nodes,omitempty"`            // capped at 400
	MaxEdges            int     `json:"max_edges,omitempty"`            // capped at 1200
	MaxDepth            int     `json:"max_depth,omitempty"`            // capped at 16
	IncludeSVG          *bool   `json:"include_svg,omitempty"`          // defaults to false for validate, true for render
	ExportPath          string  `json:"export_path,omitempty"`          // optional vault-relative .svg path (bare filename goes under assets/)
	ShowDotGrid         bool    `json:"show_dot_grid,omitempty"`
	IncludeBackground   *bool   `json:"include_background,omitempty"` // defaults to true
}

// MermaidDiagnostic reports a line-numbered syntax/layout/limit diagnostic.
type MermaidDiagnostic struct {
	Line     int    `json:"line"`
	Column   int    `json:"column,omitempty"`
	Severity string `json:"severity"` // info | warning | error
	Message  string `json:"message"`
}

// MermaidResult is the structured JSON payload returned by mermaid.validate / mermaid.render.
type MermaidResult struct {
	OK                 bool                `json:"ok"`
	DiagramType        string              `json:"diagram_type"`
	NodeCount          int                 `json:"node_count"`
	EdgeCount          int                 `json:"edge_count"`
	Width              float32             `json:"width,omitempty"`
	Height             float32             `json:"height,omitempty"`
	EffectiveDirection string              `json:"effective_direction,omitempty"`
	AutoFlipped        bool                `json:"auto_flipped"`
	Diagnostics        []MermaidDiagnostic `json:"diagnostics,omitempty"`
	Warnings           []string            `json:"warnings,omitempty"`
	SVG                string              `json:"svg,omitempty"`
	SVGBytes           int                 `json:"svg_bytes,omitempty"`
	ExportedPath       string              `json:"exported_path,omitempty"`
	Hash               string              `json:"hash,omitempty"`
	NonQuantitative    bool                `json:"non_quantitative"`
	BoundaryNotice     string              `json:"boundary_notice"`
	CompileUS          int64               `json:"compile_us"`
	Error              string              `json:"error,omitempty"`
}

// ValidateMermaid runs microsecond in-process syntax & layout validation across
// all supported Mermaid diagram families without writing files or emitting SVG
// (unless req.IncludeSVG is explicitly set to true).
func ValidateMermaid(req MermaidRequest) MermaidResult {
	return runMermaid(req, false, "")
}

// RenderMermaid compiles, validates, renders a sanitized pure-vector SVG, and
// optionally writes it inside vaultRoot (strictly rejecting path traversal,
// non-.svg extensions, and unsafe XML/script payloads).
func RenderMermaid(req MermaidRequest, vaultRoot string) MermaidResult {
	return runMermaid(req, true, vaultRoot)
}

func runMermaid(req MermaidRequest, isRender bool, vaultRoot string) MermaidResult {
	start := time.Now()
	src := stripMermaidFence(req.Source)

	res := MermaidResult{
		DiagramType:     "unknown",
		NonQuantitative: true,
		BoundaryNotice:  mermaidNonQuantNoticeBanner,
	}

	if strings.TrimSpace(src) == "" {
		res.Error = "Mermaid 源码为空，请提供有效的图表定义"
		res.Diagnostics = []MermaidDiagnostic{{
			Line:     1,
			Severity: "error",
			Message:  res.Error,
		}}
		res.CompileUS = time.Since(start).Microseconds()
		return res
	}

	if len(src) > mermaidDefaultMaxSourceLen {
		res.Error = fmt.Sprintf("Mermaid 源码超出安全长度上限（%d > %d 字节）", len(src), mermaidDefaultMaxSourceLen)
		res.Diagnostics = []MermaidDiagnostic{{
			Line:     1,
			Severity: "error",
			Message:  res.Error,
		}}
		res.CompileUS = time.Since(start).Microseconds()
		return res
	}

	autoDir := req.ContainerWidth > 0
	if req.AutoDirection != nil {
		autoDir = *req.AutoDirection
	}
	bp := req.DirectionBreakpoint
	if bp <= 0 {
		bp = mermaidDefaultBreakpointPx
	}

	opt := mermaid.LayoutOptions{
		ContainerWidth:      req.ContainerWidth,
		AutoDirection:       autoDir,
		DirectionBreakpoint: bp,
		MaxNodes:            clampPositiveMax(req.MaxNodes, mermaidDefaultMaxNodes),
		MaxEdges:            clampPositiveMax(req.MaxEdges, mermaidDefaultMaxEdges),
		MaxDepth:            clampPositiveMax(req.MaxDepth, mermaidDefaultMaxDepth),
		MaxSourceLen:        mermaidDefaultMaxSourceLen,
		MaxOutputLen:        mermaidDefaultMaxOutputLen,
	}

	sg, err := mermaid.Compile(src, opt)
	res.CompileUS = time.Since(start).Microseconds()
	if sg == nil {
		res.Error = fmt.Sprintf("Mermaid 编译失败：%v", err)
		res.Diagnostics = []MermaidDiagnostic{{
			Line:     1,
			Severity: "error",
			Message:  res.Error,
		}}
		return res
	}

	res.DiagramType = sg.Kind.String()
	res.NodeCount = len(sg.Nodes)
	res.EdgeCount = len(sg.Edges)
	res.Width = sg.Width
	res.Height = sg.Height
	res.AutoFlipped = sg.AutoFlipped
	res.EffectiveDirection = mermaidDirectionLabel(sg.EffectiveDirection, sg.Kind)
	if sg.Hash != 0 {
		res.Hash = fmt.Sprintf("%016x", sg.Hash)
	}

	hasError := err != nil || sg.Degraded || sg.HasErrors()
	for _, d := range sg.Diagnostics {
		sev := "info"
		switch d.Severity {
		case mermaid.DiagWarning:
			sev = "warning"
			res.Warnings = append(res.Warnings, d.Message)
		case mermaid.DiagError:
			sev = "error"
			hasError = true
		}
		res.Diagnostics = append(res.Diagnostics, MermaidDiagnostic{
			Line:     d.Line,
			Column:   d.Column,
			Severity: sev,
			Message:  d.Message,
		})
	}

	// Enforce XC-2026-007 non-quantitative boundary notice for chart-like Mermaid kinds.
	if sg.Kind == mermaid.DiagramXYChart || sg.Kind == mermaid.DiagramPie {
		res.Warnings = append(res.Warnings, mermaidXC007QuantWarning)
	}

	if hasError {
		res.OK = false
		if err != nil {
			res.Error = err.Error()
		}
		for _, d := range res.Diagnostics {
			if d.Severity == "error" && d.Message != "" {
				res.Error = d.Message
				break
			}
		}
		return res
	}

	res.OK = true

	wantSVG := isRender
	if req.IncludeSVG != nil {
		wantSVG = *req.IncludeSVG
	}
	wantExport := strings.TrimSpace(req.ExportPath) != ""
	if !wantSVG && !wantExport {
		return res
	}

	pal := mermaid.ThemeByName(req.Theme)
	includeBG := true
	if req.IncludeBackground != nil {
		includeBG = *req.IncludeBackground
	}
	rawSVG := sg.ToSVGWithOptions(pal, mermaid.SVGOptions{
		IncludeBackground: includeBG,
		ShowDotGrid:       req.ShowDotGrid,
		MaxOutputLen:      mermaidDefaultMaxOutputLen,
	})
	cleanSVG, stripped, sanErr := sanitizeMermaidSVG(rawSVG)
	if sanErr != nil {
		res.OK = false
		res.Error = fmt.Sprintf("SVG 安全净化失败：%v", sanErr)
		return res
	}
	if len(stripped) > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("已移除 SVG 中 %d 项不安全标签/属性", len(stripped)))
	}

	if wantSVG {
		res.SVG = cleanSVG
		res.SVGBytes = len(cleanSVG)
	}
	if wantExport {
		absPath, relPath, pErr := resolveSafeSVGExportPath(vaultRoot, req.ExportPath)
		if pErr != nil {
			res.OK = false
			res.Error = pErr.Error()
			return res
		}
		if mkErr := os.MkdirAll(filepath.Dir(absPath), 0o755); mkErr != nil {
			res.OK = false
			res.Error = fmt.Sprintf("创建 SVG 导出目录失败：%v", mkErr)
			return res
		}
		// Re-verify parent directory does not escape vaultRoot via symlink after creation.
		if _, _, vErr := verifyWithinVault(vaultRoot, absPath); vErr != nil {
			res.OK = false
			res.Error = vErr.Error()
			return res
		}
		if wErr := os.WriteFile(absPath, []byte(cleanSVG), 0o644); wErr != nil {
			res.OK = false
			res.Error = fmt.Sprintf("写入 SVG 文件失败：%v", wErr)
			return res
		}
		res.ExportedPath = relPath
		res.SVGBytes = len(cleanSVG)
	}
	return res
}

func clampPositiveMax(v, capVal int) int {
	if v <= 0 || v > capVal {
		return capVal
	}
	return v
}

func mermaidDirectionLabel(d mermaid.Direction, kind mermaid.DiagramKind) string {
	switch kind {
	case mermaid.DiagramFlowchart, mermaid.DiagramState, mermaid.DiagramClass, mermaid.DiagramER:
		switch d {
		case mermaid.DirLR:
			return "LR"
		case mermaid.DirRL:
			return "RL"
		case mermaid.DirBT:
			return "BT"
		default:
			return "TD"
		}
	default:
		return ""
	}
}

// stripMermaidFence trims optional surrounding ```mermaid ... ``` or ~~~mermaid ... ~~~
// fences so Agents can pass either raw diagram source or fenced Markdown blocks.
func stripMermaidFence(src string) string {
	s := strings.TrimPrefix(src, "\xef\xbb\xbf")
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "```") && !strings.HasPrefix(trimmed, "~~~") {
		return s
	}
	lines := strings.Split(trimmed, "\n")
	if len(lines) < 2 {
		return trimmed
	}
	head := strings.TrimSpace(lines[0])
	fenceChar := head[0]
	fenceLen := 0
	for fenceLen < len(head) && head[fenceLen] == fenceChar {
		fenceLen++
	}
	if fenceLen < 3 {
		return trimmed
	}
	tail := strings.TrimSpace(lines[len(lines)-1])
	if len(tail) >= fenceLen && strings.Trim(tail, string(fenceChar)) == "" {
		return strings.TrimSpace(strings.Join(lines[1:len(lines)-1], "\n"))
	}
	return strings.TrimSpace(strings.Join(lines[1:], "\n"))
}

// resolveSafeSVGExportPath validates exportPath strictly inside vaultRoot/assets
// (or any safe vault-relative subdirectory ending in .svg), blocking absolute
// paths, .. traversal, non-.svg extensions, and symlink escapes.
func resolveSafeSVGExportPath(vaultRoot, exportPath string) (absPath, relPath string, err error) {
	root := strings.TrimSpace(vaultRoot)
	if root == "" {
		return "", "", fmt.Errorf("未配置工作区根目录，无法导出 SVG 文件")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", "", fmt.Errorf("解析工作区根目录失败：%w", err)
	}
	raw := strings.TrimSpace(exportPath)
	raw = strings.TrimPrefix(raw, "vault://")
	raw = strings.ReplaceAll(raw, "\\", "/")
	if raw == "" || strings.HasPrefix(raw, "/") {
		return "", "", fmt.Errorf("export_path 必须为工作区内的相对 .svg 路径")
	}
	if strings.Contains(raw, "\x00") {
		return "", "", fmt.Errorf("export_path 包含非法空字符")
	}
	// Bare filename defaults to assets/<name>.svg to keep workspace root clean.
	if !strings.Contains(raw, "/") {
		raw = "assets/" + raw
	}
	cleanRel := filepath.Clean(filepath.FromSlash(raw))
	if cleanRel == "." || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) || filepath.IsAbs(cleanRel) {
		return "", "", fmt.Errorf("export_path 不允许越出工作区目录：%q", exportPath)
	}
	if !strings.EqualFold(filepath.Ext(cleanRel), ".svg") {
		return "", "", fmt.Errorf("export_path 仅支持 .svg 文件扩展名：%q", exportPath)
	}
	candidate := filepath.Join(absRoot, cleanRel)
	return verifyWithinVault(absRoot, candidate)
}

func verifyWithinVault(vaultRoot, candidate string) (string, string, error) {
	absRoot, err := filepath.Abs(vaultRoot)
	if err != nil {
		return "", "", err
	}
	absCand, err := filepath.Abs(candidate)
	if err != nil {
		return "", "", err
	}
	realRoot := absRoot
	if r, rErr := filepath.EvalSymlinks(absRoot); rErr == nil {
		realRoot = r
	}
	// Check nearest existing ancestor of candidate to prevent symlink escapes.
	checkDir := absCand
	var tail []string
	for {
		if _, statErr := os.Lstat(checkDir); statErr == nil {
			break
		}
		parent := filepath.Dir(checkDir)
		if parent == checkDir {
			break
		}
		tail = append([]string{filepath.Base(checkDir)}, tail...)
		checkDir = parent
	}
	realCheck := checkDir
	if r, rErr := filepath.EvalSymlinks(checkDir); rErr == nil {
		realCheck = r
	}
	finalPath := realCheck
	for _, seg := range tail {
		finalPath = filepath.Join(finalPath, seg)
	}
	rel, err := filepath.Rel(realRoot, finalPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", "", fmt.Errorf("export_path 越出工作区安全边界")
	}
	return finalPath, filepath.ToSlash(rel), nil
}

// allowedSVGElements aligns with XC-2026-007 §3.3 pure-vector allowlist.
var allowedSVGElements = map[string]bool{
	"svg": true, "g": true, "defs": true, "title": true, "desc": true, "metadata": true,
	"rect": true, "circle": true, "ellipse": true, "line": true, "polyline": true, "polygon": true,
	"path": true, "text": true, "tspan": true,
	"lineargradient": true, "radialgradient": true, "stop": true,
	"clippath": true, "mask": true, "marker": true, "pattern": true, "symbol": true, "use": true,
}

// sanitizeMermaidSVG enforces strict XML allowlist sanitization (matching
// XC-2026-007 §3.3) using Go's encoding/xml streaming decoder with entity
// expansion disabled, guaranteeing zero script/XSS/XXE/SSRF payloads.
func sanitizeMermaidSVG(raw string) (string, []string, error) {
	if len(raw) > mermaidDefaultMaxOutputLen {
		return "", nil, fmt.Errorf("SVG 超出最大字节上限（%d）", mermaidDefaultMaxOutputLen)
	}
	dec := xml.NewDecoder(strings.NewReader(raw))
	dec.Strict = true
	dec.Entity = map[string]string{} // disable custom XML entity expansion (anti-XXE / Billion Laughs)

	var out bytes.Buffer
	out.Grow(len(raw))
	enc := xml.NewEncoder(&out)

	var stripped []string
	skipDepth := 0
	var skipStack []string

	for {
		tok, err := dec.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", stripped, err
		}
		switch t := tok.(type) {
		case xml.Directive:
			low := strings.ToLower(string(t))
			if strings.Contains(low, "doctype") || strings.Contains(low, "entity") {
				stripped = append(stripped, "directive:doctype/entity")
				continue
			}
			stripped = append(stripped, "directive")
		case xml.ProcInst:
			stripped = append(stripped, "pi:"+t.Target)
		case xml.StartElement:
			local := strings.ToLower(t.Name.Local)
			if skipDepth > 0 {
				skipDepth++
				skipStack = append(skipStack, local)
				continue
			}
			if !allowedSVGElements[local] {
				stripped = append(stripped, "tag:"+local)
				skipDepth = 1
				skipStack = append(skipStack, local)
				continue
			}
			cleanAttrs := make([]xml.Attr, 0, len(t.Attr))
			for _, a := range t.Attr {
				attrLocal := strings.ToLower(a.Name.Local)
				valLow := strings.ToLower(strings.TrimSpace(a.Value))
				if strings.HasPrefix(attrLocal, "on") {
					stripped = append(stripped, "attr:"+attrLocal)
					continue
				}
				if strings.Contains(valLow, "javascript:") ||
					strings.Contains(valLow, "vbscript:") ||
					strings.Contains(valLow, "data:text/html") ||
					strings.Contains(valLow, "data:image/svg+xml") {
					stripped = append(stripped, "attr-url:"+attrLocal)
					continue
				}
				if attrLocal == "href" {
					if !strings.HasPrefix(valLow, "#") {
						stripped = append(stripped, "attr-ext-href:"+attrLocal)
						continue
					}
				}
				if hasExternalCSSURL(valLow) {
					stripped = append(stripped, "attr-ext-url:"+attrLocal)
					continue
				}
				cleanAttrs = append(cleanAttrs, a)
			}
			t.Attr = cleanAttrs
			if err := enc.EncodeToken(t); err != nil {
				return "", stripped, err
			}
		case xml.EndElement:
			if skipDepth > 0 {
				skipDepth--
				if len(skipStack) > 0 {
					skipStack = skipStack[:len(skipStack)-1]
				}
				continue
			}
			if err := enc.EncodeToken(t); err != nil {
				return "", stripped, err
			}
		case xml.CharData:
			if skipDepth > 0 {
				continue
			}
			if err := enc.EncodeToken(t); err != nil {
				return "", stripped, err
			}
		case xml.Comment:
			// Omit comments cleanly.
		}
	}
	if err := enc.Flush(); err != nil {
		return "", stripped, err
	}
	return out.String(), stripped, nil
}

// hasExternalCSSURL reports whether a lowercased CSS/SVG attribute value contains
// any url(...) reference that is not a pure same-document fragment url(#id).
func hasExternalCSSURL(valLow string) bool {
	rest := valLow
	for {
		idx := strings.Index(rest, "url(")
		if idx < 0 {
			return false
		}
		after := strings.TrimSpace(rest[idx+4:])
		if len(after) > 0 && (after[0] == '\'' || after[0] == '"') {
			after = strings.TrimSpace(after[1:])
		}
		if !strings.HasPrefix(after, "#") {
			return true
		}
		end := strings.IndexByte(after, ')')
		if end < 0 {
			return true
		}
		rest = after[end+1:]
	}
}

// runMermaidAct handles in-process `mermaid.validate` and `mermaid.render`
// actions inside `act(...)`, without requiring an external WorkspaceActionHost.
func runMermaidAct(spec ActionSpec, target string, params map[string]any, vaultRoot string) (string, error) {
	var req MermaidRequest
	if len(params) > 0 {
		raw, err := json.Marshal(params)
		if err != nil {
			return "", codedErr("INVALID_ARGS", "malformed mermaid params: "+err.Error(), `pass {"source":"flowchart LR\n  A --> B"}`)
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			return "", codedErr("INVALID_ARGS", "malformed mermaid params: "+err.Error(), `pass {"source":"flowchart LR\n  A --> B","theme":"light"}`)
		}
	}
	if strings.TrimSpace(req.ExportPath) == "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(target)), "vault://") {
		req.ExportPath = strings.TrimPrefix(strings.TrimSpace(target), "vault://")
	}

	var res MermaidResult
	if spec.Action == "mermaid.validate" {
		res = ValidateMermaid(req)
	} else {
		res = RenderMermaid(req, vaultRoot)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(res); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}
