package aci

import (
	"context"
	"strings"
	"testing"

	"github.com/LLLin000/AsterCore/asterdoc"
)

func TestMinimalComputeActions_DraftCommitAndGuards(t *testing.T) {
	ctx := context.Background()
	initial := "---\nasterml: \"2.1\"\nid: exp-min\ntitle: Minimal ACI\nstage: planned\n---\n\n# Minimal\n"
	svc, _, readDisk := openTestService(t, initial, false)
	svc.cfg.AutoApproveEdit = true
	docSrc := readDisk()

	// 1. Centrifuge: minimal preset + rcf -> rpm=11237
	cDraft := svc.Centrifuge(ctx, CentrifugeReq{Rotor: "f45", RCF: 12000, TempC: 4, DurationMin: 15})
	if !cDraft.OK || cDraft.Status != StatusDraft {
		t.Fatalf("centrifuge draft failed: %+v", cDraft)
	}
	if strings.Contains(cDraft.DraftWidget.AsterMLPreview, "formula:") {
		t.Fatalf("centrifuge preview should omit formula boilerplate:\n%s", cDraft.DraftWidget.AsterMLPreview)
	}
	if cBad := svc.Centrifuge(ctx, CentrifugeReq{Rotor: "f45", RPM: 3000, RCF: 12000}); cBad.OK {
		t.Fatalf("expected conflicting rpm/rcf rejected")
	}
	cCommit := svc.Centrifuge(ctx, CentrifugeReq{Rotor: "f45", RCF: 12000, Commit: true})
	if !cCommit.OK || cCommit.Status != StatusCommitted {
		t.Fatalf("centrifuge commit failed: %+v", cCommit)
	}

	// 2. GroupMasterMix: minimal unit-driven components
	mmDraft := svc.GroupMasterMix(ctx, MasterMixReq{
		ReactionCount: 16, ReactionVolUL: 20, OveragePct: 10,
		Components: []MasterMixComponentReq{
			{Name: "2X SYBR Mix", Stock: 2, Target: 1, Unit: "X"},
			{Name: "Forward Primer", Stock: 10, StockUnit: "uM", Target: 400, Unit: "nM"},
			{Name: "RNase-free Water", Role: "water"},
		},
	})
	if !mmDraft.OK || mmDraft.Status != StatusDraft {
		t.Fatalf("group_mastermix draft failed: %+v", mmDraft)
	}
	if strings.Contains(mmDraft.DraftWidget.AsterMLPreview, "sample_count:") {
		t.Fatalf("mastermix preview should omit legacy sample_count:\n%s", mmDraft.DraftWidget.AsterMLPreview)
	}
	mmCommit := svc.GroupMasterMix(ctx, MasterMixReq{
		ReactionCount: 16, ReactionVolUL: 20, OveragePct: 10,
		Components: []MasterMixComponentReq{
			{Name: "2X SYBR Mix", Stock: 2, Target: 1, Unit: "X"},
			{Name: "RNase-free Water", Role: "water"},
		},
		Commit: true,
	})
	if !mmCommit.OK || mmCommit.Status != StatusCommitted {
		t.Fatalf("group_mastermix commit failed: %+v", mmCommit)
	}

	// 3. ReagentBudget: zero columns boilerplate + stock_unit cross-unit check
	bDraft := svc.ReagentBudget(ctx, ReagentBudgetReq{
		Items: []asterdoc.ReagentBudgetItem{
			{Name: "PBS", RequiredQty: 50, Unit: "mL", AvailableStock: 0.25, StockUnit: "L"},
			{Name: "Trypsin", RequiredQty: 20, Unit: "mL", AvailableStock: 8, Critical: true},
		},
	})
	if !bDraft.OK || bDraft.Status != StatusDraft {
		t.Fatalf("reagent_budget draft failed: %+v", bDraft)
	}
	resMap := bDraft.Result.(map[string]any)
	if resMap["shortage_count"].(int) != 1 {
		t.Fatalf("expected 1 shortage (PBS 0.25 L covers 50 mL), got %+v", resMap)
	}
	if strings.Contains(bDraft.DraftWidget.AsterMLPreview, "columns:") {
		t.Fatalf("reagent_budget preview should omit columns boilerplate:\n%s", bDraft.DraftWidget.AsterMLPreview)
	}
	bCommit := svc.ReagentBudget(ctx, ReagentBudgetReq{
		Items:  []asterdoc.ReagentBudgetItem{{Name: "PBS", RequiredQty: 50, Unit: "mL", AvailableStock: 0.25, StockUnit: "L"}},
		Commit: true,
	})
	if !bCommit.OK || bCommit.Status != StatusCommitted {
		t.Fatalf("reagent_budget commit failed: %+v", bCommit)
	}

	// 4. AliquotTransfer: zero columns/dest_count duplication
	aDraft := svc.AliquotTransfer(ctx, AliquotTransferReq{
		Rows: []AliquotTransferRowReq{
			{SourceID: "WT-1", StockVolUL: 300, DeadVolUL: 15, AliquotVolUL: 80, DestIDs: []string{"A", "B", "C"}},
		},
	})
	if !aDraft.OK || aDraft.Status != StatusDraft {
		t.Fatalf("aliquot_transfer draft failed: %+v", aDraft)
	}
	if strings.Contains(aDraft.DraftWidget.AsterMLPreview, "dest_count:") || strings.Contains(aDraft.DraftWidget.AsterMLPreview, "columns:") {
		t.Fatalf("aliquot_transfer preview should omit columns and dest_count:\n%s", aDraft.DraftWidget.AsterMLPreview)
	}
	aCommit := svc.AliquotTransfer(ctx, AliquotTransferReq{
		Rows:   []AliquotTransferRowReq{{SourceID: "WT-1", StockVolUL: 300, DeadVolUL: 15, AliquotVolUL: 80, DestIDs: []string{"A", "B", "C"}}},
		Commit: true,
	})
	if !aCommit.OK || aCommit.Status != StatusCommitted {
		t.Fatalf("aliquot_transfer commit failed: %+v", aCommit)
	}

	// Final document must parse cleanly through asterdoc.Parse with all 4 committed modules!
	docSrc = readDisk()
	doc, err := asterdoc.Parse(docSrc)
	if err != nil {
		t.Fatalf("committed document failed asterdoc.Parse: %v\n%s", err, docSrc)
	}
	if len(doc.Modules) != 4 {
		t.Fatalf("expected 4 committed modules, got %d", len(doc.Modules))
	}
}
