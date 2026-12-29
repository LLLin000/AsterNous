package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LLLin000/AsterNous/pkg/host"
)

func TestMermaidTool_ValidateAndRenderCoreAndPeleDiagrams(t *testing.T) {
	samples := []struct {
		name string
		src  string
		want string
	}{
		{"flowchart", "flowchart LR\n  A[\"样本接收\"] --> B[\"质控\"]\n  B --> C[\"检测\"]", "flowchart"},
		{"sequence", "sequenceDiagram\n  A->>B: 请求\n  B-->>A: 响应", "sequenceDiagram"},
		{"state", "stateDiagram-v2\n  [*] --> 运行中\n  运行中 --> 完成", "stateDiagram-v2"},
		{"pie", "pie title 样本分布\n  \"阳性\" : 40\n  \"阴性\" : 60", "pie"},
		{"gantt", "gantt\n  title 实验周期\n  section 准备\n  铺板 :a1, 2026-12-01, 2d", "gantt"},
		{"mindmap", "mindmap\n  root((课题))\n    设计\n    验证", "mindmap"},
		{"class", "classDiagram\n  class Sample {\n    +id string\n  }", "classDiagram"},
		{"er", "erDiagram\n  COHORT ||--o{ CAGE : contains", "erDiagram"},
		{"timeline", "timeline\n  title 里程碑\n  D0 : 造模\n  D7 : 取材", "timeline"},
		{"xychart", "xychart-beta\n  title 趋势\n  x-axis [D0, D1, D2]\n  line [1, 2, 3]", "xychart-beta"},
		{"quadrant", "quadrantChart\n  title 优先级\n  A: [0.3, 0.6]", "quadrantChart"},
		{"gitGraph", "gitGraph\n  commit\n  branch dev\n  checkout dev\n  commit", "gitGraph"},
		{"sankey", "sankey-beta\n筛选,入组,120\n筛选,排除,30\n入组,完成,112", "sankey-beta"},
		{"radar", "radar-beta\n  title 多指标对比\n  axis 灵敏度, 特异性, 稳定度\n  curve A{80, 90, 85}", "radar-beta"},
		{"treemap", "treemap-beta\n\"实验预算\"\n  \"试剂\": 60\n  \"耗材\": 40", "treemap-beta"},
		{"journey", "journey\n  title 实验流程\n  section 准备\n    配液: 4: 研究员", "journey"},
		{"kanban", "kanban\n  待办\n    id1[备液]", "kanban"},
		{"block", "block-beta\n  a[\"模块A\"] b[\"模块B\"]", "block-beta"},
		{"architecture", "architecture-beta\n  service api(server)[API]\n  service db(database)[DB]\n  api:R --> L:db", "architecture-beta"},
		{"packet", "packet-beta\n  0-7: \"Header\"\n  8-15: \"Payload\"", "packet-beta"},
		{"C4Context", "C4Context\n  Person(u, \"研究员\")\n  System(s, \"AsterLab\")\n  Rel(u, s, \"使用\")", "C4Context"},
		{"C4Container", "C4Container\n  Container(app, \"桌面端\", \"Go\")", "C4Container"},
		{"C4Component", "C4Component\n  Component(c, \"Mermaid 引擎\", \"Go\")", "C4Component"},
		{"C4Dynamic", "C4Dynamic\n  Component(a, \"UI\")\n  Component(b, \"Core\")\n  Rel(a, b, \"Compile\")", "C4Dynamic"},
		{"requirement", "requirementDiagram\n  requirement r1 {\n    id: 1\n    text: zero xss\n  }", "requirementDiagram"},
	}

	for _, tc := range samples {
		t.Run(tc.name, func(t *testing.T) {
			res := RenderMermaid(MermaidRequest{Source: tc.src, Theme: "dark"}, "")
			if !res.OK {
				t.Fatalf("expected OK for %s, got err=%q diags=%+v", tc.name, res.Error, res.Diagnostics)
			}
			if res.DiagramType != tc.want {
				t.Fatalf("diagram_type mismatch for %s: got %q want %q", tc.name, res.DiagramType, tc.want)
			}
			if !res.NonQuantitative || !strings.Contains(res.BoundaryNotice, "NON-QUANTITATIVE") {
				t.Fatalf("expected XC-2026-007 non_quantitative marker for %s", tc.name)
			}
			if !strings.HasPrefix(res.SVG, "<svg ") || !strings.HasSuffix(res.SVG, "</svg>") {
				t.Fatalf("expected valid SVG output for %s, got prefix=%q", tc.name, res.SVG[:min(len(res.SVG), 40)])
			}
			if strings.Contains(strings.ToLower(res.SVG), "<script") {
				t.Fatalf("SVG must never contain <script> for %s", tc.name)
			}
			if (tc.want == "xychart-beta" || tc.want == "pie") && len(res.Warnings) == 0 {
				t.Fatalf("expected XC-2026-007 non-quantitative warning for %s", tc.want)
			}
		})
	}
}

func TestMermaidTool_AutoDirectionAndFencedInput(t *testing.T) {
	fenced := "```mermaid\nflowchart LR\n  A[\"样本\"] --> B[\"提取\"] --> C[\"定量\"]\n```"

	narrow := ValidateMermaid(MermaidRequest{
		Source:         fenced,
		ContainerWidth: 360,
	})
	if !narrow.OK {
		t.Fatalf("narrow validate failed: %+v", narrow)
	}
	if !narrow.AutoFlipped || narrow.EffectiveDirection != "TD" {
		t.Fatalf("expected narrow 360px drawer to auto-flip LR->TD, got auto_flipped=%v dir=%q", narrow.AutoFlipped, narrow.EffectiveDirection)
	}
	if narrow.SVG != "" {
		t.Fatalf("validate should omit SVG by default")
	}

	wide := ValidateMermaid(MermaidRequest{
		Source:         fenced,
		ContainerWidth: 1100,
	})
	if !wide.OK || wide.AutoFlipped || wide.EffectiveDirection != "LR" {
		t.Fatalf("expected wide 1100px view to stay LR, got auto_flipped=%v dir=%q ok=%v", wide.AutoFlipped, wide.EffectiveDirection, wide.OK)
	}

	locked := ValidateMermaid(MermaidRequest{
		Source:         fenced,
		ContainerWidth: 360,
		AutoDirection:  boolPtr(false),
	})
	if !locked.OK || locked.AutoFlipped || locked.EffectiveDirection != "LR" {
		t.Fatalf("expected auto_direction=false to keep LR, got auto_flipped=%v dir=%q ok=%v", locked.AutoFlipped, locked.EffectiveDirection, locked.OK)
	}
}

func TestMermaidTool_LineNumberedDiagnosticsAndSafetyLimits(t *testing.T) {
	// Unsupported diagram reports exact line number.
	badKind := ValidateMermaid(MermaidRequest{
		Source: "\n\nunknownDiagram\n  A --> B",
	})
	if badKind.OK || len(badKind.Diagnostics) == 0 || badKind.Diagnostics[0].Line != 3 {
		t.Fatalf("expected error diagnostic on line 3 for unknownDiagram, got %+v", badKind)
	}

	// Empty input.
	empty := ValidateMermaid(MermaidRequest{Source: "   \n  "})
	if empty.OK || len(empty.Diagnostics) == 0 || empty.Diagnostics[0].Line != 1 {
		t.Fatalf("expected line 1 error for empty source, got %+v", empty)
	}

	// Source length cap.
	huge := "flowchart LR\n" + strings.Repeat("  A --> B\n", 6000)
	tooLong := ValidateMermaid(MermaidRequest{Source: huge})
	if tooLong.OK || !strings.Contains(tooLong.Error, "上限") {
		t.Fatalf("expected source length limit rejection, got %+v", tooLong)
	}

	// MaxNodes safety cap (>400 nodes rejected/degraded even if caller asks for 9999).
	var b strings.Builder
	b.WriteString("flowchart TD\n")
	for i := 0; i < 420; i++ {
		fmt.Fprintf(&b, "  N%d[\"节点%d\"] --> N%d[\"节点%d\"]\n", i, i, i+1, i+1)
	}
	overNodes := ValidateMermaid(MermaidRequest{
		Source:   b.String(),
		MaxNodes: 9999,
	})
	if overNodes.OK {
		t.Fatalf("expected >400 nodes to be rejected by hard safety cap, got node_count=%d diags=%+v", overNodes.NodeCount, overNodes.Diagnostics)
	}
}

func TestMermaidTool_XSSAndXXESanitizer(t *testing.T) {
	// 1. Direct Mermaid XSS vectors & malicious click javascript: URL.
	xssMermaid := "flowchart LR\n  A[\"<script>alert(1)</script><img onerror=alert(2)>\"] --> B[\"ok\"]\n  click A \"javascript:alert(3)\"\n"
	res := RenderMermaid(MermaidRequest{Source: xssMermaid}, "")
	if !res.OK {
		t.Fatalf("expected sanitized render success, got %+v", res)
	}
	low := strings.ToLower(res.SVG)
	for _, bad := range []string{"<script", "onerror=", "javascript:", "<foreignobject"} {
		if strings.Contains(low, bad) {
			t.Fatalf("rendered SVG leaked unsafe token %q: %s", bad, res.SVG)
		}
	}

	// 2. Unit-test the belt-and-suspenders XML allowlist sanitizer directly.
	dirty := `<!DOCTYPE svg [<!ENTITY lol "boom">]><svg xmlns="http://www.w3.org/2000/svg" width="100" height="100" onload="alert(1)"><script>alert(2)</script><foreignObject><div>x</div></foreignObject><a href="https://evil.example"><text x="1" y="1">x</text></a><rect x="0" y="0" width="10" height="10" fill="url(#ok) url(http://evil.example/a)" xlink:href="javascript:alert(3)" onclick="alert(4)"/><text x="5" y="12">safe</text></svg>`
	clean, stripped, err := sanitizeMermaidSVG(dirty)
	if err != nil {
		t.Fatalf("sanitizeMermaidSVG failed: %v", err)
	}
	if len(stripped) == 0 {
		t.Fatalf("expected sanitizer to report stripped items")
	}
	cleanLow := strings.ToLower(clean)
	for _, bad := range []string{"<!doctype", "<!entity", "<script", "<foreignobject", "onload=", "onclick=", "javascript:", "evil.example", "http://evil"} {
		if strings.Contains(cleanLow, bad) {
			t.Fatalf("sanitized SVG still contains %q: %s", bad, clean)
		}
	}
	if !strings.Contains(clean, "safe") {
		t.Fatalf("sanitizer dropped safe text node: %s", clean)
	}
}

func TestMermaidTool_ActDispatchAndSafeSVGExport(t *testing.T) {
	vault := t.TempDir()
	outside := t.TempDir()

	// Must work in-process even with Workspace == nil!
	h, err := NewScientificHarness(context.Background(), HarnessConfig{
		VaultRoot: vault,
		Host:      &host.Host{},
	})
	if err != nil {
		t.Fatalf("NewScientificHarness: %v", err)
	}
	if len(h.Tools) != 6 {
		t.Fatalf("expected 6 converged primitives preserved, got %d", len(h.Tools))
	}
	var actTool LoopTool
	for _, tl := range h.Tools {
		if tl.Name == "act" {
			actTool = tl
		}
	}
	if actTool.Name != "act" {
		t.Fatal("missing act tool")
	}

	// Bare filename defaults to assets/consort.svg inside vaultRoot.
	pw, err := actTool.PrepareWrite(context.Background(), "m1", `{"action":"mermaid.render","params":{"source":"sankey-beta\n筛选,入组,80\n筛选,排除,20","theme":"light","export_path":"consort.svg"}}`)
	if err != nil {
		t.Fatalf("act mermaid.render failed: %v", err)
	}
	if pw == nil || pw.BlockedOutput == "" {
		t.Fatalf("expected immediate auto-tier output for mermaid.render, got %+v", pw)
	}
	var out MermaidResult
	if err := json.Unmarshal([]byte(pw.BlockedOutput), &out); err != nil {
		t.Fatalf("unmarshal mermaid.render output: %v", err)
	}
	if !out.OK || out.DiagramType != "sankey-beta" || out.ExportedPath != "assets/consort.svg" {
		t.Fatalf("unexpected mermaid.render result: %+v", out)
	}
	data, err := os.ReadFile(filepath.Join(vault, "assets", "consort.svg"))
	if err != nil || !strings.HasPrefix(string(data), "<svg ") {
		t.Fatalf("expected exported SVG on disk, err=%v len=%d", err, len(data))
	}

	// Path traversal, absolute path, and non-.svg extension must be blocked.
	for _, badPath := range []string{"../escape.svg", filepath.Join(outside, "abs.svg"), "assets/bad.html"} {
		res := RenderMermaid(MermaidRequest{Source: "flowchart LR\n  A --> B", ExportPath: badPath}, vault)
		if res.OK {
			t.Fatalf("expected export_path %q to be rejected, got %+v", badPath, res)
		}
	}

	// Symlink escape inside vaultRoot must be blocked.
	linkDir := filepath.Join(vault, "escape_link")
	if err := os.Symlink(outside, linkDir); err == nil {
		res := RenderMermaid(MermaidRequest{Source: "flowchart LR\n  A --> B", ExportPath: "escape_link/out.svg"}, vault)
		if res.OK {
			t.Fatalf("expected symlink escape export_path to be rejected, got %+v", res)
		}
	}

	// help://actions/mermaid and help://cards/mermaid must be discoverable.
	rt := &ReadTool{}
	actHelp, err := rt.InvokableRun(context.Background(), `{"uri":"help://actions/mermaid"}`)
	if err != nil || !strings.Contains(actHelp, "mermaid.validate") || !strings.Contains(actHelp, "XC-2026-007") {
		t.Fatalf("help://actions/mermaid missing expected docs: err=%v out=%s", err, actHelp)
	}
	cardHelp, err := rt.InvokableRun(context.Background(), `{"uri":"help://cards/mermaid"}`)
	if err != nil || !strings.Contains(cardHelp, "workflow_dag") || !strings.Contains(cardHelp, "sankey-beta") {
		t.Fatalf("help://cards/mermaid missing expected docs: err=%v out=%s", err, cardHelp)
	}
}

func boolPtr(v bool) *bool { return &v }
