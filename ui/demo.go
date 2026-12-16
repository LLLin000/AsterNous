package ui

import (
	"encoding/json"
	"time"

	"github.com/LLLin000/AsterCore/scimath"
	"github.com/LLLin000/AsterUI/agent"
	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/aci"
	"github.com/LLLin000/AsterNous/pkg/control"
)

// SeedDemoTranscript populates store with a representative scientific design
// conversation (trajectory, Markdown + Unicode math, compact-by-default
// DraftWidgetCard, citations, and inline unified-diff approval).
func SeedDemoTranscript(store *ChatStore) {
	store.Sessions.Set([]SessionMeta{
		{ID: "default", Title: "免疫荧光染色方案", DocID: "exp-if.asterml", TurnCount: 1, UpdatedAt: time.Now()},
		{ID: "sess-biofilm", Title: "生物膜 MIC 孔板", DocID: "biofilm.asterml", TurnCount: 3, UpdatedAt: time.Now().Add(-2 * time.Hour)},
	})
	store.ActiveSessionID.Set("default")
	store.SelectedModel.Set("deepseek-chat")
	store.AddAttachment(PendingAttachment{
		ID:       "att-demo-1",
		Name:     "anti-CD31-datasheet.pdf",
		Kind:     "pdf",
		MIMEType: "application/pdf",
		Data:     []byte("%PDF-1.4 demo"),
	})

	asst := store.BeginUserTurn("设计 4 组免疫荧光染色（每组 4 复孔，100 µL/孔，20% 余量），并将复孔数调整为 4。", "demo-1")
	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventThinkingDelta,
		TurnID: "demo-1",
		Text:   "先读取当前 AsterML 实验文档确认现有分组与复孔数，再执行量纲安全配液计算并生成写入预览。",
	})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventToolStarted, TurnID: "demo-1", ToolName: "read"})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventToolResult, TurnID: "demo-1", ToolName: "read"})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventToolStarted, TurnID: "demo-1", ToolName: "prepare_solution"})
	store.ApplyEvent(control.HarnessEvent{Kind: control.EventToolResult, TurnID: "demo-1", ToolName: "prepare_solution"})

	// Enrich trajectory rows with realistic timings and targets.
	asst.Activities.Set([]agent.ActivityItem{
		{ID: "read-1", ToolName: "read", Detail: "exp-if.asterml", Status: agent.StatusCompleted, DurationMs: 38},
		{ID: "prep-2", ToolName: "prepare_solution", Detail: "1:200 · 16 孔 × 100 µL × 1.2", Status: agent.StatusCompleted, DurationMs: 4},
	})

	store.ApplyEvent(control.HarnessEvent{
		Kind:   control.EventTextDelta,
		TurnID: "demo-1",
		Text: "### 工作液配制摘要\n\n" +
			"- **实验规模**：4 组 × 4 复孔 = **16 孔**\n" +
			"- **净需求体积**：`16 × 100 µL = 1.60 mL`\n" +
			"- **含 20% 余量**：`1.60 mL × 1.2 = 1.92 mL`\n\n" +
			"下方试算卡片支持点按「调整参数 ▾」本地重算，确认无误后点击「确认写入文档」。",
	})

	ratioIn := scimath.RatioDilutionInput{
		Mode:              "simple_dilution",
		RatioDenom:        200,
		VolumePerTargetUL: 100,
		TargetCount:       16,
		OveragePct:        20,
	}
	ratioRes := scimath.ComputeRatioDilution(ratioIn)
	inRaw, _ := json.Marshal(struct {
		StockLabel   string                     `json:"stock_label"`
		DiluentLabel string                     `json:"diluent_label"`
		Input        scimath.RatioDilutionInput `json:"input"`
	}{
		StockLabel:   "一抗母液",
		DiluentLabel: "1% BSA/PBS 封闭液",
		Input:        ratioIn,
	})
	resRaw, _ := json.Marshal(ratioRes)
	store.HydrateDrafts([]*asternous.DraftWidget{{
		DraftID:    "demo-draft-if-ab",
		Revision:   1,
		Component:  "SC-11",
		Title:      "免疫荧光一抗工作液配制",
		Status:     aci.StatusDraft,
		InputJSON:  inRaw,
		ResultJSON: resRaw,
	}})

	asst.Citations.Set([]agent.CitationItem{
		{ID: "c1", Label: "exp-if.asterml", URI: "asterml://current/objects"},
		{ID: "c2", Label: "实验设计规范", URI: "skill://experimental-design"},
	})
	store.ApplyEvent(control.HarnessEvent{
		Kind:        control.EventApprovalRequired,
		TurnID:      "demo-1",
		InterruptID: "demo-int-1",
		DiffPreview: "--- exp-if.asterml\n+++ exp-if.asterml\n@@ -12,1 +12,1 @@\n-replicates: 3\n+replicates: 4\n",
	})
	if ap := asst.Approval.Peek(); ap != nil {
		cp := *ap
		cp.URI = "exp-if.asterml"
		cp.ExpectedHash = "a8f3c210e4b1"
		asst.Approval.Set(&cp)
	}
	store.Usage.Set(agent.UsageSnapshot{
		InputTokens:      1840,
		CachedTokens:     1420,
		OutputTokens:     195,
		ToolSteps:        2,
		MaxToolSteps:     24,
		EstimatedCostUSD: 0.0038,
	})
	store.Trace.Set(TraceSnapshot{
		TotalTurns:   1,
		ToolCalls:    2,
		ToolErrors:   0,
		CacheHitRate: 0.772,
	})
}
