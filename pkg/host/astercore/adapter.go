// Package astercore provides the production Host Capability adapter backed by
// the authoritative github.com/LLLin000/AsterCore scientific kernel
// (asterdoc, scimath, asterviz) combined with AsterNous's transactional
// LiveDocument and HarnessGate.
package astercore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/LLLin000/AsterCore/astercmd"
	"github.com/LLLin000/AsterCore/asterdoc"
	"github.com/LLLin000/AsterCore/asterviz"
	"github.com/LLLin000/AsterCore/asterviz/ir"
	"github.com/LLLin000/AsterCore/asterviz/registry"
	"github.com/LLLin000/AsterCore/docengine"
	corescimath "github.com/LLLin000/AsterCore/scimath"

	"github.com/LLLin000/AsterNous/pkg/asterml"
	"github.com/LLLin000/AsterNous/pkg/host"
	"github.com/LLLin000/AsterNous/pkg/host/standalone"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

type coreHost struct {
	doc      *tx.LiveDocument
	gate     *tx.HarnessGate
	fallback *host.Host
	mu       sync.RWMutex
	scenes   map[string]*asterviz.InteractiveScene
	sceneIRs map[string]*ir.DocumentIR
}

var (
	_ host.DocumentHost    = (*coreHost)(nil)
	_ host.ComputeHost     = (*coreHost)(nil)
	_ host.VizHost         = (*coreHost)(nil)
	_ host.StateVizHost    = (*coreHost)(nil)
	_ host.SceneStoreHost  = (*coreHost)(nil)
	_ host.SceneMutateHost = (*coreHost)(nil)
	_ host.SceneIRHost     = (*coreHost)(nil)
	_ host.WorkspaceHost   = (*coreHost)(nil)
)

func (h *coreHost) SnapshotScenes() ([]byte, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if len(h.scenes) == 0 {
		return nil, nil
	}
	m := make(map[string]json.RawMessage, len(h.scenes))
	for id, sc := range h.scenes {
		s, err := sc.SnapshotJSON()
		if err != nil {
			return nil, err
		}
		m[id] = json.RawMessage(s)
	}
	return json.Marshal(m)
}

func (h *coreHost) RestoreScenes(raw []byte) error {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.scenes == nil {
		h.scenes = make(map[string]*asterviz.InteractiveScene)
	}
	if h.sceneIRs == nil {
		h.sceneIRs = make(map[string]*ir.DocumentIR)
	}
	for id, spec := range m {
		sc, err := asterviz.ComposeInteractiveScene(id, spec)
		if err != nil {
			return fmt.Errorf("restore scene %s: %w", id, err)
		}
		h.scenes[id] = sc
		delete(h.sceneIRs, id)
	}
	return nil
}

// NewHost returns a host.Host backed by the authoritative astercore scientific
// kernel (asterdoc, scimath, asterviz) and doc/gate for transactional edits.
func NewHost(doc *tx.LiveDocument, gate *tx.HarnessGate) *host.Host {
	if gate != nil {
		if gate.ApplyMetaFn == nil {
			gate.ApplyMetaFn = ApplyOpsWithMeta
		}
		if gate.ApplyFn == nil {
			gate.ApplyFn = ApplyOps
		}
	}
	h := &coreHost{
		doc:      doc,
		gate:     gate,
		fallback: standalone.NewHost(doc, gate),
		scenes:   make(map[string]*asterviz.InteractiveScene),
		sceneIRs: make(map[string]*ir.DocumentIR),
	}
	return &host.Host{Docs: h, Compute: h, Viz: h, Workspace: h}
}

// --- DocumentHost ---

func (h *coreHost) Path() string {
	if h.doc == nil {
		return ""
	}
	return h.doc.Path
}

func (h *coreHost) DiskHash() string {
	if h.doc == nil {
		return ""
	}
	return h.doc.DiskHash
}

func (h *coreHost) Dirty() bool {
	return h.doc != nil && h.doc.Dirty
}

func (h *coreHost) ModeLab() bool {
	return h.gate != nil && h.gate.ModeLab
}

func (h *coreHost) RefreshContext() (tx.ContextNotice, error) {
	if h.doc == nil {
		return tx.ContextNotice{}, fmt.Errorf("astercore host: nil document")
	}
	return h.doc.RefreshContext()
}

func (h *coreHost) Inspect(uri string) (string, error) {
	if h.doc == nil {
		return "", fmt.Errorf("astercore host: nil document")
	}
	src := h.doc.Buffer
	if strings.TrimSuffix(uri, "/") == "asterml://current/raw" {
		return asterml.ReadURI(src, uri)
	}
	doc, err := asterdoc.Parse(src)
	if err != nil {
		// Graceful fallback for informal markdown/fenced drafts without full AsterML frontmatter.
		return asterml.ReadURI(src, uri)
	}
	graph := asterdoc.BuildSciGraph(doc)
	meta := asterdoc.InspectExperiment(src, nil)
	diags := asterdoc.DiagnoseDocument(doc, graph)
	warnings := asterdoc.CrossModuleWarnings(doc)

	switch uri {
	case "asterml://current/objects":
		b, _ := json.MarshalIndent(map[string]any{
			"engine":     "astercore",
			"modules":    len(doc.Modules),
			"containers": len(graph.Containers),
			"groups":     len(graph.Groups),
			"reagents":   len(graph.Reagents),
			"meta":       meta,
		}, "", "  ")
		return string(b), nil
	case "asterml://current/graph":
		b, _ := json.MarshalIndent(map[string]any{
			"engine":       "astercore",
			"modules":      graph.Modules,
			"groups":       graph.Groups,
			"containers":   graph.Containers,
			"reagents":     graph.Reagents,
			"calc_outputs": graph.CalcOutputs,
		}, "", "  ")
		return string(b), nil
	case "asterml://current/schedule":
		b, _ := json.MarshalIndent(map[string]any{
			"engine": "astercore",
			"steps":  graph.Steps,
		}, "", "  ")
		return string(b), nil
	case "asterml://current/assess":
		b, _ := json.MarshalIndent(map[string]any{
			"engine":      "astercore",
			"diagnostics": diags,
			"warnings":    warnings,
			"readiness":   meta,
		}, "", "  ")
		return string(b), nil
	default:
		return asterml.ReadURI(src, uri)
	}
}

func (h *coreHost) PreviewEdit(expectedHash string, ops []tx.EditOp) (string, error) {
	if h.doc == nil {
		return "", fmt.Errorf("astercore host: nil document")
	}
	src := h.currentSource()
	if expectedHash != "" {
		if cur := tx.SHA256Hex([]byte(src)); tx.NormalizeHash(cur) != tx.NormalizeHash(expectedHash) {
			return "", fmt.Errorf("%w: disk=%s expected=%s", tx.ErrConflict, shortHash(cur), shortHash(expectedHash))
		}
	}
	next, err := ApplyOps(src, ops, h.ModeLab())
	if err != nil {
		return "", err
	}
	return tx.UnifiedDiff(src, next, h.doc.Path), nil
}

// ApplyOps executes mixed semantic astercmd operations and surgical hybrid text
// operations in order.
func ApplyOps(src string, ops []tx.EditOp, modeLab bool) (string, error) {
	res, err := ApplyOpsWithMeta(src, ops, modeLab)
	if err != nil {
		return "", err
	}
	return res.NextSource, nil
}

// ApplyOpsWithMeta executes mixed semantic astercmd operations and surgical
// hybrid text operations in order, returning NextSource plus CreatedIDs,
// AffectedIDs, and DiffSummary aggregated from astercmd.ExecuteBatch.
func ApplyOpsWithMeta(src string, ops []tx.EditOp, modeLab bool) (tx.ApplyResult, error) {
	if modeLab && len(ops) == 0 {
		return tx.ApplyResult{}, tx.ErrModeLabShield
	}
	out := tx.ApplyResult{
		NextSource: src,
		CreatedIDs: map[string]string{},
	}
	// Stratum-3 seal guard: Agent cannot apply Design edits onto a sealed document.
	if !modeLab {
		if env, envErr := asterdoc.ParseEnvelope(src); envErr == nil && env != nil && env.Frontmatter.Seal != nil {
			if strings.TrimSpace(env.Frontmatter.Seal.DesignSHA256) != "" || strings.TrimSpace(env.Frontmatter.Seal.ExecutionSHA256) != "" {
				return tx.ApplyResult{}, &docengine.ErrSealedDesign{Target: "agent_edit"}
			}
		}
		if eng, engErr := docengine.New(src); engErr == nil && eng.IsSealed() {
			return tx.ApplyResult{}, &docengine.ErrSealedDesign{Target: "agent_edit"}
		}
	}
	// Capture pre-edit pinned wells so Agent mutations enforce docengine.PolicyAbortOnPinned.
	beforePinnedPlates := snapshotPinnedPlates(src)
	affectedSeen := map[string]bool{}
	working := src
	mode := astercmd.ModeEdit
	if modeLab {
		mode = astercmd.ModeLab
	}
	for i := 0; i < len(ops); {
		if ops[i].CommandID != "" {
			j := i
			batchOps := make([]astercmd.Operation, 0, 4)
			for j < len(ops) && ops[j].CommandID != "" {
				cmdArgs := make(map[string]any, len(ops[j].Args)+2)
				for k, v := range ops[j].Args {
					cmdArgs[k] = v
				}
				if targetID := strings.TrimSpace(ops[j].TargetBlockID); targetID != "" {
					if v, ok := cmdArgs["module_id"]; !ok || strings.TrimSpace(fmt.Sprint(v)) == "" {
						cmdArgs["module_id"] = targetID
					}
					lowCmd := strings.ToLower(strings.TrimSpace(ops[j].CommandID))
					if strings.Contains(lowCmd, "plate") {
						if v, ok := cmdArgs["plate_id"]; !ok || strings.TrimSpace(fmt.Sprint(v)) == "" {
							cmdArgs["plate_id"] = targetID
						}
					}
					if strings.HasPrefix(lowCmd, "step.") {
						if v, ok := cmdArgs["step_id"]; !ok || strings.TrimSpace(fmt.Sprint(v)) == "" {
							cmdArgs["step_id"] = targetID
						}
					}
				}
				batchOps = append(batchOps, astercmd.Operation{
					CommandID: ops[j].CommandID,
					Args:      cmdArgs,
					ClientRef: ops[j].ClientRef,
				})
				j++
			}
			res := astercmd.ExecuteBatch(working, astercmd.BatchRequest{
				Mode:       mode,
				Operations: batchOps,
			})
			if !res.OK {
				if res.Error != nil {
					if res.Error.Code == "MODE_BLOCKED" {
						return tx.ApplyResult{}, fmt.Errorf("%w: %s", tx.ErrModeLabShield, res.Error.Message)
					}
					return tx.ApplyResult{}, fmt.Errorf("astercmd [%s] %s: %s", res.Error.Code, res.Error.CommandID, res.Error.Message)
				}
				return tx.ApplyResult{}, fmt.Errorf("astercmd batch failed")
			}
			working = res.NextSource
			for k, v := range res.CreatedIDs {
				out.CreatedIDs[k] = v
			}
			for _, id := range res.AffectedIDs {
				if id != "" && !affectedSeen[id] {
					affectedSeen[id] = true
					out.AffectedIDs = append(out.AffectedIDs, id)
				}
			}
			out.DiffSummary = append(out.DiffSummary, res.DiffSummary...)
			i = j
			continue
		}
		if modeLab {
			return tx.ApplyResult{}, tx.ErrModeLabShield
		}
		var err error
		working, err = tx.ApplyHybridEdit(working, []tx.EditOp{ops[i]})
		if err != nil {
			return tx.ApplyResult{}, err
		}
		i++
	}
	// Enforce PolicyAbortOnPinned against pre-edit human-pinned wells.
	if len(beforePinnedPlates) > 0 {
		if conflictErr := detectAgentPinnedConflicts(beforePinnedPlates, working); conflictErr != nil {
			return tx.ApplyResult{}, conflictErr
		}
	}
	// Re-materialize Stratum-1 FillOps + CacheMeta.SolverDigest on affected/stale plates.
	rematSrc, rematErr := rematerializeFillOpPlates(working, affectedSeen)
	if rematErr == nil && rematSrc != "" {
		working = rematSrc
	}
	out.NextSource = working
	return out, nil
}

type pinnedPlateSnapshot struct {
	plate     *asterdoc.Plate
	pinnedSet map[string]bool
	fillOps   map[string]string
}

func snapshotPinnedPlates(src string) []pinnedPlateSnapshot {
	doc, err := asterdoc.Parse(src)
	if err != nil || doc == nil {
		return nil
	}
	var out []pinnedPlateSnapshot
	visit := func(m asterdoc.Module) {
		if m.Kind != "plate" {
			return
		}
		p := modulePlate(m)
		if p == nil || p.ID == "" {
			return
		}
		pinned := p.EffectivePinnedWellSet()
		if len(pinned) == 0 {
			return
		}
		opsSig := make(map[string]string, len(p.FillOps))
		for _, op := range p.FillOps {
			b, _ := json.Marshal(op)
			opsSig[op.ID] = string(b)
		}
		out = append(out, pinnedPlateSnapshot{plate: p, pinnedSet: pinned, fillOps: opsSig})
	}
	for _, m := range doc.Modules {
		visit(m)
		if m.Kind == "step" && m.Data != nil {
			if blks, ok := m.Data["blocks"].([]any); ok {
				for _, rb := range blks {
					if bm, ok := rb.(map[string]any); ok {
						id, _ := bm["id"].(string)
						kind, _ := bm["kind"].(string)
						visit(asterdoc.Module{Kind: kind, ID: id, Data: bm})
					}
				}
			}
		}
	}
	return out
}

func modulePlate(m asterdoc.Module) *asterdoc.Plate {
	if m.Plate != nil {
		return m.Plate
	}
	if m.Data != nil {
		if raw, err := json.Marshal(m.Data); err == nil {
			var p asterdoc.Plate
			if json.Unmarshal(raw, &p) == nil && p.ID != "" {
				return &p
			}
		}
	}
	return nil
}

func detectAgentPinnedConflicts(before []pinnedPlateSnapshot, afterSrc string) error {
	afterDoc, err := asterdoc.Parse(afterSrc)
	if err != nil || afterDoc == nil {
		return nil
	}
	afterPlates := map[string]*asterdoc.Plate{}
	visit := func(m asterdoc.Module) {
		if m.Kind == "plate" {
			if p := modulePlate(m); p != nil && p.ID != "" {
				afterPlates[p.ID] = p
			}
		}
	}
	for _, m := range afterDoc.Modules {
		visit(m)
		if m.Kind == "step" && m.Data != nil {
			if blks, ok := m.Data["blocks"].([]any); ok {
				for _, rb := range blks {
					if bm, ok := rb.(map[string]any); ok {
						id, _ := bm["id"].(string)
						kind, _ := bm["kind"].(string)
						visit(asterdoc.Module{Kind: kind, ID: id, Data: bm})
					}
				}
			}
		}
	}
	for _, snap := range before {
		ap := afterPlates[snap.plate.ID]
		conflicts := map[string]bool{}
		if ap == nil {
			for uw := range snap.pinnedSet {
				conflicts[uw] = true
			}
		} else {
			afterPinned := ap.EffectivePinnedWellSet()
			bpGroups := snap.plate.WellGroups()
			apGroups := ap.WellGroups()
			for uw := range snap.pinnedSet {
				if !afterPinned[uw] {
					conflicts[uw] = true
					continue
				}
				if bpGroups[uw] != apGroups[uw] ||
					snap.plate.Roles[uw] != ap.Roles[uw] ||
					snap.plate.Samples[uw] != ap.Samples[uw] ||
					snap.plate.Replicates[uw] != ap.Replicates[uw] {
					conflicts[uw] = true
					continue
				}
				for layer, lm := range snap.plate.Layers {
					afterVal := ""
					if ap.Layers != nil && ap.Layers[layer] != nil {
						afterVal = ap.Layers[layer][uw]
					}
					if lm[uw] != afterVal {
						conflicts[uw] = true
						break
					}
				}
				for layer, lm := range ap.Layers {
					beforeVal := ""
					if snap.plate.Layers != nil && snap.plate.Layers[layer] != nil {
						beforeVal = snap.plate.Layers[layer][uw]
					}
					if lm[uw] != beforeVal {
						conflicts[uw] = true
						break
					}
				}
			}
			// Also detect any pinned override that was removed, unpinned, or altered.
			afterOvByKey := make(map[string]asterdoc.CellOverride, len(ap.Overrides))
			for _, ov := range ap.Overrides {
				k := strings.ToUpper(strings.TrimSpace(ov.Well)) + "\x00" + strings.ToLower(strings.TrimSpace(ov.Layer))
				afterOvByKey[k] = ov
			}
			for _, ov := range snap.plate.Overrides {
				if !ov.Pinned {
					continue
				}
				uw := strings.ToUpper(strings.TrimSpace(ov.Well))
				k := uw + "\x00" + strings.ToLower(strings.TrimSpace(ov.Layer))
				aov, ok := afterOvByKey[k]
				if !ok || !aov.Pinned || aov.Value != ov.Value {
					conflicts[uw] = true
				}
			}
			// Also detect any new/modified FillOp whose wells intersect human-pinned wells.
			for _, op := range ap.FillOps {
				if !op.IsEnabled() {
					continue
				}
				b, _ := json.Marshal(op)
				if prevSig, existed := snap.fillOps[op.ID]; existed && prevSig == string(b) {
					continue
				}
				for _, tok := range op.Wells {
					for _, w := range expandWellTokenUpper(tok) {
						if snap.pinnedSet[w] {
							conflicts[w] = true
						}
					}
				}
			}
		}
		if len(conflicts) > 0 {
			wells := make([]string, 0, len(conflicts))
			for uw := range conflicts {
				wells = append(wells, uw)
			}
			sort.Strings(wells)
			return &docengine.ErrPinnedWellConflict{PlateID: snap.plate.ID, Wells: wells}
		}
	}
	return nil
}

func expandWellTokenUpper(token string) []string {
	t := strings.ToUpper(strings.TrimSpace(token))
	if t == "" {
		return nil
	}
	if !strings.Contains(t, ":") {
		return []string{t}
	}
	parts := strings.SplitN(t, ":", 2)
	if len(parts[0]) < 2 || len(parts[1]) < 2 {
		return []string{t}
	}
	r1 := int(parts[0][0] - 'A')
	r2 := int(parts[1][0] - 'A')
	var c1, c2 int
	if _, err := fmt.Sscanf(parts[0][1:], "%d", &c1); err != nil {
		return []string{t}
	}
	if _, err := fmt.Sscanf(parts[1][1:], "%d", &c2); err != nil {
		return []string{t}
	}
	if r1 > r2 {
		r1, r2 = r2, r1
	}
	if c1 > c2 {
		c1, c2 = c2, c1
	}
	var out []string
	for r := r1; r <= r2; r++ {
		for c := c1; c <= c2; c++ {
			out = append(out, fmt.Sprintf("%c%d", 'A'+r, c))
		}
	}
	return out
}

func rematerializeFillOpPlates(src string, affected map[string]bool) (string, error) {
	doc, err := asterdoc.Parse(src)
	if err != nil || doc == nil {
		return src, err
	}
	params := map[string]asterdoc.QuantityVal{}
	type plateRef struct {
		plate *asterdoc.Plate
		owner string
	}
	var plates []plateRef
	visit := func(m asterdoc.Module, owner string) {
		switch m.Kind {
		case "param_table":
			rows, _ := m.Data["rows"].([]any)
			for _, raw := range rows {
				rm, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				k := strings.TrimSpace(fmt.Sprint(rm["key"]))
				if k == "" || k == "<nil>" {
					continue
				}
				unit, _ := rm["unit"].(string)
				if n, ok := asterdoc.NumericValue(rm["value"]); ok {
					params[k] = asterdoc.QuantityVal{Value: n, Unit: strings.TrimSpace(unit)}
				}
				if act, ok := asterdoc.NumericValue(rm["actual"]); ok {
					params[k] = asterdoc.QuantityVal{Value: act, Unit: strings.TrimSpace(unit)}
				}
			}
		case "plate":
			if p := modulePlate(m); p != nil && p.ID != "" && len(p.FillOps) > 0 {
				plates = append(plates, plateRef{plate: p, owner: owner})
			}
		}
	}
	for _, m := range doc.Modules {
		visit(m, "")
		if m.Kind == "step" && m.Data != nil {
			if blks, ok := m.Data["blocks"].([]any); ok {
				for _, rb := range blks {
					if bm, ok := rb.(map[string]any); ok {
						id, _ := bm["id"].(string)
						kind, _ := bm["kind"].(string)
						visit(asterdoc.Module{Kind: kind, ID: id, Data: bm}, m.ID)
					}
				}
			}
		}
	}
	if len(plates) == 0 {
		return src, nil
	}
	working := src
	for _, pr := range plates {
		mp, mErr := docengine.MaterializePlate(pr.plate, params, docengine.EngineVersion)
		if mErr != nil {
			return working, mErr
		}
		if !affected[pr.plate.ID] && pr.plate.CacheMeta != nil && pr.plate.CacheMeta.SolverDigest == mp.SolverDigest {
			continue
		}
		p := mp.Plate
		props := map[string]any{
			"groups": p.Groups,
		}
		if len(p.Roles) > 0 {
			props["roles"] = p.Roles
		} else {
			props["roles"] = nil
		}
		if len(p.Samples) > 0 {
			props["samples"] = p.Samples
		}
		if len(p.Replicates) > 0 {
			props["replicates"] = p.Replicates
		}
		if len(p.Layers) > 0 {
			props["layers"] = p.Layers
		} else {
			props["layers"] = nil
		}
		if len(p.PinnedWells) > 0 {
			props["pinned_wells"] = p.PinnedWells
		} else {
			props["pinned_wells"] = nil
		}
		if len(p.FillOps) > 0 {
			props["fill_ops"] = p.FillOps
		} else {
			props["fill_ops"] = nil
		}
		if len(p.Overrides) > 0 {
			props["overrides"] = p.Overrides
		} else {
			props["overrides"] = nil
		}
		if p.CacheMeta != nil {
			props["cache_meta"] = p.CacheMeta
		}
		var uErr error
		if pr.owner != "" {
			working, uErr = asterdoc.UpdateStepBlockInSource(working, pr.owner, pr.plate.ID, props)
		} else {
			working, uErr = doc.UpdateModule(pr.plate.ID, props)
		}
		if uErr != nil {
			return working, uErr
		}
		doc, uErr = asterdoc.Parse(working)
		if uErr != nil {
			return working, uErr
		}
	}
	return working, nil
}

func (h *coreHost) vaultRoot() string {
	if h.gate != nil && h.gate.WALPath != "" {
		// WALPath is <vaultRoot>/.asterlab/tx/wal.jsonl
		dir := filepath.Dir(filepath.Dir(filepath.Dir(h.gate.WALPath)))
		if dir != "" && dir != "." {
			return dir
		}
	}
	if h.doc != nil && h.doc.Path != "" {
		return filepath.Dir(h.doc.Path)
	}
	return ""
}

func (h *coreHost) CommitEdit(expectedHash, idempotencyKey string, ops []tx.EditOp) (tx.CommitResult, error) {
	if h.doc == nil {
		return tx.CommitResult{}, fmt.Errorf("astercore host: nil document")
	}
	if h.gate == nil {
		return tx.CommitResult{}, fmt.Errorf("astercore host: nil harness gate")
	}
	prevApprove := h.gate.ApproveFn
	if prevApprove == nil {
		h.gate.ApproveFn = func(string) bool { return true }
		defer func() { h.gate.ApproveFn = prevApprove }()
	}
	return h.gate.ExecuteEdit(h.doc, expectedHash, idempotencyKey, ops)
}

func (h *coreHost) Recover() (int, error) {
	if h.gate == nil {
		return 0, nil
	}
	return h.gate.Recover()
}

func (h *coreHost) currentSource() string {
	if h.doc.Path != "" {
		if b, err := os.ReadFile(h.doc.Path); err == nil {
			return string(b)
		}
	}
	return h.doc.Buffer
}

func shortHash(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

// --- ComputeHost ---

func (h *coreHost) Eval(expr string, vars map[string]host.QuantityInput, displayUnit string) (host.ComputeResult, error) {
	qVars := make(map[string]corescimath.Quantity, len(vars))
	scalars := make(map[string]float64, len(vars))
	hasUnits := false
	for name, v := range vars {
		q, err := corescimath.NewQuantity(v.Value, v.Unit)
		if err != nil {
			return host.ComputeResult{}, err
		}
		qVars[name] = q
		scalars[name] = v.Value
		hasUnits = hasUnits || v.Unit != ""
	}
	q, err := corescimath.EvalQuantity(expr, qVars)
	if err == nil {
		targetUnit := displayUnit
		if targetUnit == "" {
			targetUnit = q.DisplayUnit
		}
		formatted, err := corescimath.FormatQuantity(q, targetUnit)
		if err != nil {
			return host.ComputeResult{}, err
		}
		return host.ComputeResult{Formatted: formatted, Base: q.Base, Dim: q.Dim.String()}, nil
	}
	if hasUnits || displayUnit != "" || strings.Contains(strings.ToLower(err.Error()), "dimensional") || strings.Contains(strings.ToLower(err.Error()), "unit") {
		return host.ComputeResult{}, err
	}
	val, scalarErr := corescimath.Eval(expr, scalars)
	if scalarErr != nil {
		return host.ComputeResult{}, err
	}
	return host.ComputeResult{Formatted: corescimath.FormatNumber(val), Base: val, Dim: "scalar"}, nil
}

// --- VizHost ---

func (h *coreHost) Catalog() (string, error) {
	vizCat := asterviz.BuiltinCapabilityCatalog()
	catBytes, err := json.Marshal(vizCat)
	if err != nil {
		return "", err
	}
	var out map[string]any
	if err := json.Unmarshal(catBytes, &out); err != nil {
		return "", err
	}
	reg := asterdoc.BuiltinRegistry()
	descs := reg.Descriptors()
	docModules := make([]map[string]any, 0, len(descs))
	for _, d := range descs {
		docModules = append(docModules, map[string]any{
			"name":        d.Kind,
			"schema":      d.Schema,
			"category":    d.Category,
			"description": d.Description,
		})
	}
	out["doc_modules"] = docModules
	b, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (h *coreHost) Schema(component string) (string, error) {
	want := strings.ToLower(strings.TrimSpace(component))
	if want == "" {
		b, err := asterviz.InteractiveSceneSchemaJSON()
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	if b, err := asterviz.ComponentSchemaJSON(want); err == nil {
		return string(b), nil
	}
	for _, d := range asterdoc.BuiltinRegistry().Descriptors() {
		if strings.EqualFold(d.Kind, want) {
			b, err := json.Marshal(d)
			if err != nil {
				return "", err
			}
			return string(b), nil
		}
	}
	return h.fallback.Viz.Schema(component)
}

func (h *coreHost) ReplaceSceneSnapshot(sceneID string, snapshotJSON []byte) (string, error) {
	sc, err := asterviz.ComposeInteractiveScene(sceneID, snapshotJSON)
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	if h.scenes == nil {
		h.scenes = make(map[string]*asterviz.InteractiveScene)
	}
	if h.sceneIRs == nil {
		h.sceneIRs = make(map[string]*ir.DocumentIR)
	}
	h.scenes[sceneID] = sc
	delete(h.sceneIRs, sceneID)
	h.mu.Unlock()
	b, err := sc.SnapshotJSON()
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (h *coreHost) Compose(sceneID string, specJSON json.RawMessage) (string, error) {
	sc, err := asterviz.ComposeInteractiveScene(sceneID, specJSON)
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sceneIRs == nil {
		h.sceneIRs = make(map[string]*ir.DocumentIR)
	}
	h.scenes[sceneID] = sc
	delete(h.sceneIRs, sceneID)
	b, err := sc.SnapshotJSON()
	return string(b), err
}

func (h *coreHost) Patch(sceneID, inputID string, value float64) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if sc := h.scenes[sceneID]; sc != nil {
		if err := sc.PatchInput(inputID, value); err != nil {
			return "", err
		}
		h.syncSceneIRStateLocked(sceneID, inputID, value)
		b, err := sc.SnapshotJSON()
		return string(b), err
	}
	return h.fallback.Viz.Patch(sceneID, inputID, value)
}

func (h *coreHost) PatchState(sceneID, stateID string, value any) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if sc := h.scenes[sceneID]; sc != nil {
		if err := sc.PatchState(stateID, value); err != nil {
			return "", err
		}
		h.syncSceneIRStateLocked(sceneID, stateID, value)
		b, err := sc.SnapshotJSON()
		return string(b), err
	}
	if sv, ok := h.fallback.Viz.(host.StateVizHost); ok {
		return sv.PatchState(sceneID, stateID, value)
	}
	return "", fmt.Errorf("unknown scene_id %q", sceneID)
}

func (h *coreHost) CompileToAsterML(sceneID string) (string, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if sc := h.scenes[sceneID]; sc != nil {
		return sc.CompileToAsterML()
	}
	return h.fallback.Viz.CompileToAsterML(sceneID)
}

// --- SceneIRHost ---
// Self-contained canonical DocumentIR validation and patch application using
// AsterCore/asterviz/ir + registry.DefaultRegistry(). Can delegate to
// AsterCore/asterviz/runtime.Runtime once that package lands.

func (h *coreHost) GetSceneIR(sceneID string) (string, error) {
	sceneID = strings.TrimSpace(sceneID)
	if sceneID == "" {
		return "", fmt.Errorf("scene_id is required")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	doc, err := h.ensureSceneIRLocked(sceneID)
	if err != nil {
		return "", err
	}
	return formatSceneIRResponse(doc, registry.DefaultRegistry(), nil)
}

func (h *coreHost) ApplyScenePatch(sceneID string, patchBatchJSON string) (string, error) {
	sceneID = strings.TrimSpace(sceneID)
	if sceneID == "" {
		return "", fmt.Errorf("scene_id is required")
	}
	var batch ir.PatchBatch
	dec := json.NewDecoder(bytes.NewReader([]byte(patchBatchJSON)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&batch); err != nil {
		return "", fmt.Errorf("INVALID_PATCH_BATCH: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return "", fmt.Errorf("INVALID_PATCH_BATCH: unexpected trailing data")
	}
	if err := ir.ValidateBatchEnvelope(batch); err != nil {
		return "", fmt.Errorf("INVALID_PATCH_BATCH: %w", err)
	}

	reg := registry.DefaultRegistry()

	h.mu.Lock()
	defer h.mu.Unlock()
	cur, err := h.ensureSceneIRLocked(sceneID)
	if err != nil {
		return "", err
	}
	if batch.ExpectRev != nil && *batch.ExpectRev != cur.Rev {
		return "", fmt.Errorf("REV_CONFLICT: scene %q is at rev %d, expected %d", sceneID, cur.Rev, *batch.ExpectRev)
	}

	next := cur.Clone()
	changedNodeSet := map[string]bool{}
	changedFields := make([]string, 0, len(batch.Ops))

	for i, op := range batch.Ops {
		if err := validateAndApplyIROp(next, reg, batch.Author, op, changedNodeSet, &changedFields); err != nil {
			return "", fmt.Errorf("op[%d] (%s): %w", i, op.Op, err)
		}
	}

	rep := ir.ValidateDocumentIR(next, reg.Get)
	if !rep.OK() {
		return "", fmt.Errorf("IR_VALIDATION_FAILED: %s", rep.Error())
	}

	prevRev := cur.Rev
	next.Rev = prevRev + 1
	h.sceneIRs[sceneID] = next

	changedNodes := make([]string, 0, len(changedNodeSet))
	for id := range changedNodeSet {
		changedNodes = append(changedNodes, id)
	}
	sort.Strings(changedNodes)

	summary := map[string]any{
		"applied_ops":    len(batch.Ops),
		"author":         batch.Author,
		"changed_fields": changedFields,
		"changed_nodes":  changedNodes,
		"prev_rev":       prevRev,
		"rev":            next.Rev,
	}
	return formatSceneIRResponse(next, reg, summary)
}

func (h *coreHost) ensureSceneIRLocked(sceneID string) (*ir.DocumentIR, error) {
	if h.sceneIRs == nil {
		h.sceneIRs = make(map[string]*ir.DocumentIR)
	}
	if doc := h.sceneIRs[sceneID]; doc != nil {
		return doc, nil
	}
	sc := h.scenes[sceneID]
	if sc == nil {
		return nil, fmt.Errorf("unknown scene_id %q", sceneID)
	}
	doc := liftInteractiveSceneToIR(sceneID, sc, registry.DefaultRegistry())
	h.sceneIRs[sceneID] = doc
	return doc, nil
}

func (h *coreHost) syncSceneIRStateLocked(sceneID, stateID string, value any) {
	doc := h.sceneIRs[sceneID]
	if doc == nil {
		return
	}
	for i := range doc.StateDecls {
		if doc.StateDecls[i].ID == stateID {
			doc.StateDecls[i].Value = value
			doc.Rev++
			return
		}
	}
}

func liftInteractiveSceneToIR(sceneID string, sc *asterviz.InteractiveScene, reg *registry.Registry) *ir.DocumentIR {
	rev := sc.Revision
	if rev == 0 {
		rev = 1
	}
	docID := safeIRID(sceneID, "scene")
	doc := &ir.DocumentIR{
		SchemaVersion: ir.SchemaVersionV1,
		ID:            docID,
		Title:         sc.Spec.Title,
		Rev:           rev,
		Nodes:         make(map[string]*ir.ComponentInstance),
	}

	seenState := map[string]bool{}
	for _, st := range sc.Spec.State {
		if !ir.IsValidID(st.ID) || seenState[st.ID] {
			continue
		}
		seenState[st.ID] = true
		decl := ir.StateDecl{
			ID:        st.ID,
			Label:     st.Label,
			Type:      normalizeIRStateType(string(st.Type)),
			Value:     st.Value,
			Unit:      st.Unit,
			Options:   append([]string(nil), st.Options...),
			Ephemeral: st.Ephemeral,
		}
		if st.Min != 0 {
			v := st.Min
			decl.Min = &v
		}
		if st.Max != 0 {
			v := st.Max
			decl.Max = &v
		}
		if st.Step != 0 {
			v := st.Step
			decl.Step = &v
		}
		doc.StateDecls = append(doc.StateDecls, decl)
	}
	for _, in := range sc.Spec.Inputs {
		if !ir.IsValidID(in.ID) || seenState[in.ID] {
			continue
		}
		seenState[in.ID] = true
		stType := ir.StateNumber
		if in.Unit != "" {
			stType = ir.StateQuantity
		}
		decl := ir.StateDecl{
			ID:    in.ID,
			Label: in.Label,
			Type:  stType,
			Value: in.Value,
			Unit:  in.Unit,
		}
		if in.Min != 0 {
			v := in.Min
			decl.Min = &v
		}
		if in.Max != 0 {
			v := in.Max
			decl.Max = &v
		}
		if in.Step != 0 {
			v := in.Step
			decl.Step = &v
		}
		doc.StateDecls = append(doc.StateDecls, decl)
	}

	for _, d := range sc.Spec.Derived {
		if !ir.IsValidID(d.ID) || strings.TrimSpace(d.Expr) == "" {
			continue
		}
		doc.DerivedDecls = append(doc.DerivedDecls, ir.DerivedDecl{
			ID:    d.ID,
			Label: d.Label,
			Expr:  d.Expr,
			Unit:  d.Unit,
		})
	}

	orderedIDs := make([]string, 0, len(sc.Spec.Components))
	rawChildren := make(map[string][]string)
	for i, c := range sc.Spec.Components {
		id := strings.TrimSpace(c.ID)
		if !ir.IsValidID(id) {
			id = fmt.Sprintf("comp_%d", i+1)
		}
		if _, exists := doc.Nodes[id]; exists {
			id = fmt.Sprintf("%s_%d", id, i+1)
		}
		node := &ir.ComponentInstance{
			ID:     id,
			DefID:  strings.TrimSpace(c.Type),
			Origin: ir.OriginBuiltin,
			Title:  c.Label,
		}
		if len(c.Props) > 0 {
			node.Props = cloneAnyMap(c.Props)
		}
		if len(c.Bindings) > 0 {
			node.Bindings = make(map[string]string, len(c.Bindings))
			for k, v := range c.Bindings {
				node.Bindings[k] = v
			}
		}
		if c.Density != "" {
			node.Layout.Density = ir.NormalizeDensity(string(c.Density))
		}
		if c.WidthMode != "" {
			node.Layout.WidthMode = string(c.WidthMode)
		}
		if c.Columns > 0 {
			node.Layout.ColSpan = c.Columns
		}
		if len(c.Children) > 0 {
			rawChildren[id] = append([]string(nil), c.Children...)
		}
		doc.Nodes[id] = node
		orderedIDs = append(orderedIDs, id)
	}
	for id, children := range rawChildren {
		node := doc.Nodes[id]
		if node == nil {
			continue
		}
		slotName := defaultSlotForDef(reg, node.DefID)
		valid := make([]string, 0, len(children))
		for _, cid := range children {
			if _, ok := doc.Nodes[cid]; ok {
				valid = append(valid, cid)
			}
		}
		if len(valid) > 0 {
			if node.SlotChildren == nil {
				node.SlotChildren = make(map[string][]string)
			}
			node.SlotChildren[slotName] = valid
		}
	}

	if len(doc.Nodes) == 0 && len(sc.Nodes) > 0 {
		for i, n := range sc.Nodes {
			id := strings.TrimSpace(n.ID)
			if !ir.IsValidID(id) {
				id = fmt.Sprintf("node_%d", i+1)
			}
			if _, exists := doc.Nodes[id]; exists {
				id = fmt.Sprintf("%s_%d", id, i+1)
			}
			node := &ir.ComponentInstance{
				ID:     id,
				DefID:  strings.TrimSpace(n.Kind),
				Origin: ir.OriginBuiltin,
				Title:  n.Label,
			}
			if len(n.Bindings) > 0 {
				node.Bindings = make(map[string]string, len(n.Bindings))
				for k, v := range n.Bindings {
					node.Bindings[k] = v
				}
			}
			doc.Nodes[id] = node
			orderedIDs = append(orderedIDs, id)
		}
	}

	if len(doc.Nodes) == 0 {
		doc.Nodes["root"] = &ir.ComponentInstance{
			ID:     "root",
			DefID:  "column",
			Origin: ir.OriginBuiltin,
			Title:  sc.Spec.Title,
		}
		doc.Root = "root"
	} else if sc.Spec.Root != "" && doc.Nodes[sc.Spec.Root] != nil {
		doc.Root = sc.Spec.Root
	} else {
		doc.Root = orderedIDs[0]
	}

	return doc
}

func validateAndApplyIROp(
	doc *ir.DocumentIR,
	reg *registry.Registry,
	author string,
	op ir.PatchOp,
	changedNodes map[string]bool,
	changedFields *[]string,
) error {
	var def *ir.ComponentDef
	switch op.Op {
	case ir.OpAddNode:
		if op.Node == nil {
			return fmt.Errorf("add_node requires node payload")
		}
		if _, ok := reg.Get(op.Node.DefID); !ok {
			return fmt.Errorf("unknown component definition %q", op.Node.DefID)
		}
		if op.ParentID != "" {
			if parent := doc.Nodes[op.ParentID]; parent != nil {
				def, _ = reg.Get(parent.DefID)
			}
		}
	case ir.OpMoveInSlot:
		if parent := doc.Nodes[op.ParentID]; parent != nil {
			def, _ = reg.Get(parent.DefID)
		}
	case ir.OpSetProp, ir.OpRebind, ir.OpSetLayout, ir.OpRemoveNode, ir.OpUpgradeDef, ir.OpForkCustom:
		node, ok := doc.Nodes[op.NodeID]
		if !ok || node == nil {
			return fmt.Errorf("node %q not found", op.NodeID)
		}
		def, _ = reg.Get(node.DefID)
	}

	if err := ir.ValidatePatchOp(op, doc, def); err != nil {
		return err
	}

	switch op.Op {
	case ir.OpSetProp:
		node := doc.Nodes[op.NodeID]
		if node.Props == nil {
			node.Props = make(map[string]any)
		}
		node.Props[op.Field] = op.Value
		node.UpdatedBy = author
		changedNodes[op.NodeID] = true
		*changedFields = append(*changedFields, op.NodeID+".props."+op.Field)

	case ir.OpSetLayout:
		node := doc.Nodes[op.NodeID]
		if err := applyLayoutPatch(&node.Layout, op.Field, op.Value); err != nil {
			return err
		}
		node.UpdatedBy = author
		changedNodes[op.NodeID] = true
		if op.Field != "" {
			*changedFields = append(*changedFields, op.NodeID+".layout."+op.Field)
		} else {
			*changedFields = append(*changedFields, op.NodeID+".layout")
		}

	case ir.OpRebind:
		node := doc.Nodes[op.NodeID]
		if node.Bindings == nil {
			node.Bindings = make(map[string]string)
		}
		node.Bindings[op.Field] = op.Value.(string)
		node.UpdatedBy = author
		changedNodes[op.NodeID] = true
		*changedFields = append(*changedFields, op.NodeID+".bindings."+op.Field)

	case ir.OpAddNode:
		cp := op.Node.Clone()
		if cp.Origin == "" {
			cp.Origin = ir.OriginBuiltin
		}
		cp.UpdatedBy = author
		doc.Nodes[cp.ID] = cp
		if op.ParentID != "" {
			parent := doc.Nodes[op.ParentID]
			if parent.SlotChildren == nil {
				parent.SlotChildren = make(map[string][]string)
			}
			children := parent.SlotChildren[op.Slot]
			if op.Index >= 0 && op.Index < len(children) {
				children = insertStringAt(children, op.Index, cp.ID)
			} else {
				children = append(children, cp.ID)
			}
			parent.SlotChildren[op.Slot] = children
			parent.UpdatedBy = author
			changedNodes[op.ParentID] = true
		} else if doc.Root == "" {
			doc.Root = cp.ID
		}
		changedNodes[cp.ID] = true
		*changedFields = append(*changedFields, "nodes."+cp.ID)

	case ir.OpRemoveNode:
		delete(doc.Nodes, op.NodeID)
		for pid, p := range doc.Nodes {
			if p == nil || len(p.SlotChildren) == 0 {
				continue
			}
			for slotName, children := range p.SlotChildren {
				next := removeString(children, op.NodeID)
				if len(next) != len(children) {
					p.SlotChildren[slotName] = next
					changedNodes[pid] = true
				}
			}
		}
		changedNodes[op.NodeID] = true
		*changedFields = append(*changedFields, "remove:"+op.NodeID)

	case ir.OpMoveInSlot:
		for pid, p := range doc.Nodes {
			if p == nil || len(p.SlotChildren) == 0 {
				continue
			}
			for slotName, children := range p.SlotChildren {
				next := removeString(children, op.NodeID)
				if len(next) != len(children) {
					p.SlotChildren[slotName] = next
					changedNodes[pid] = true
				}
			}
		}
		parent := doc.Nodes[op.ParentID]
		if parent.SlotChildren == nil {
			parent.SlotChildren = make(map[string][]string)
		}
		children := parent.SlotChildren[op.Slot]
		idx := op.Index
		if idx > len(children) {
			idx = len(children)
		}
		parent.SlotChildren[op.Slot] = insertStringAt(children, idx, op.NodeID)
		parent.UpdatedBy = author
		changedNodes[op.ParentID] = true
		changedNodes[op.NodeID] = true
		*changedFields = append(*changedFields, op.ParentID+".slot_children."+op.Slot)

	case ir.OpSetStateDecl:
		decl := op.StateDecl.Clone()
		replaced := false
		for i := range doc.StateDecls {
			if doc.StateDecls[i].ID == decl.ID {
				doc.StateDecls[i] = decl
				replaced = true
				break
			}
		}
		if !replaced {
			doc.StateDecls = append(doc.StateDecls, decl)
		}
		*changedFields = append(*changedFields, "state_decls."+decl.ID)

	case ir.OpRemoveStateDecl:
		target := op.NodeID
		if target == "" {
			target = op.Field
		}
		next := make([]ir.StateDecl, 0, len(doc.StateDecls))
		removed := false
		for _, st := range doc.StateDecls {
			if st.ID == target {
				removed = true
				continue
			}
			next = append(next, st)
		}
		if !removed {
			return fmt.Errorf("state_decl %q not found", target)
		}
		doc.StateDecls = next
		*changedFields = append(*changedFields, "remove_state:"+target)

	case ir.OpUpgradeDef:
		if _, ok := reg.GetVersion(op.DefID, op.DefVersion); !ok {
			return fmt.Errorf("component definition %s@%d not found", op.DefID, op.DefVersion)
		}
		node := doc.Nodes[op.NodeID]
		node.DefID = op.DefID
		node.DefVersion = op.DefVersion
		node.UpdatedBy = author
		changedNodes[op.NodeID] = true
		*changedFields = append(*changedFields, op.NodeID+".def_id")

	case ir.OpForkCustom:
		node := doc.Nodes[op.NodeID]
		node.DefID = op.DefID
		node.Origin = ir.OriginCustom
		node.UpdatedBy = author
		changedNodes[op.NodeID] = true
		*changedFields = append(*changedFields, op.NodeID+".def_id")
	}
	return nil
}

func applyLayoutPatch(layout *ir.LayoutOverride, field string, value any) error {
	switch field {
	case "", "layout":
		if typed, ok := value.(ir.LayoutOverride); ok {
			*layout = typed.Clone()
			return nil
		}
		m, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("set_layout expects LayoutOverride or map, got %T", value)
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if err := applyLayoutPatch(layout, k, m[k]); err != nil {
				return err
			}
		}
		return nil
	case "density":
		s, ok := value.(string)
		if !ok || !ir.DensityLevel(s).Valid() {
			return fmt.Errorf("invalid layout.density %v", value)
		}
		layout.Density = ir.DensityLevel(s)
	case "width_mode":
		s, ok := value.(string)
		if !ok {
			return fmt.Errorf("layout.width_mode must be string, got %T", value)
		}
		layout.WidthMode = s
	case "col_span":
		f, ok := value.(float64)
		if !ok {
			return fmt.Errorf("layout.col_span must be numeric, got %T", value)
		}
		layout.ColSpan = int(f)
	case "order":
		f, ok := value.(float64)
		if !ok {
			return fmt.Errorf("layout.order must be numeric, got %T", value)
		}
		layout.Order = int(f)
	case "collapsed":
		b, ok := value.(bool)
		if !ok {
			return fmt.Errorf("layout.collapsed must be bool, got %T", value)
		}
		layout.Collapsed = b
	case "hidden":
		b, ok := value.(bool)
		if !ok {
			return fmt.Errorf("layout.hidden must be bool, got %T", value)
		}
		layout.Hidden = b
	case "extra":
		m, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("layout.extra must be map[string]any, got %T", value)
		}
		layout.Extra = cloneAnyMap(m)
	default:
		return fmt.Errorf("unknown layout field %q", field)
	}
	return nil
}

func formatSceneIRResponse(doc *ir.DocumentIR, reg *registry.Registry, summary map[string]any) (string, error) {
	canon, err := doc.CanonicalJSON()
	if err != nil {
		return "", err
	}
	var payload map[string]any
	dec := json.NewDecoder(bytes.NewReader(canon))
	dec.UseNumber()
	if err := dec.Decode(&payload); err != nil {
		return "", err
	}
	lockedHints := collectLockedFieldHints(doc, reg)
	if len(lockedHints) > 0 {
		payload["locked_fields"] = lockedHints
	}
	if len(summary) > 0 {
		payload["summary"] = summary
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		return "", err
	}
	return string(bytes.TrimSuffix(buf.Bytes(), []byte("\n"))), nil
}

func collectLockedFieldHints(doc *ir.DocumentIR, reg *registry.Registry) map[string][]string {
	if doc == nil || reg == nil {
		return nil
	}
	hints := map[string][]string{}
	for id, node := range doc.Nodes {
		if node == nil {
			continue
		}
		def, ok := reg.Get(node.DefID)
		if !ok || def == nil {
			continue
		}
		seen := map[string]bool{}
		var fields []string
		for _, f := range def.LockedFields {
			if f != "" && !seen[f] {
				seen[f] = true
				fields = append(fields, f)
			}
		}
		for _, ps := range def.PropsSchema {
			if ps.Mutability == ir.MutabilityScientificLocked && ps.Name != "" && !seen[ps.Name] {
				seen[ps.Name] = true
				fields = append(fields, ps.Name)
			}
		}
		for _, bs := range def.Bindings {
			if bs.ScientificLocked && bs.Name != "" && !seen[bs.Name] {
				seen[bs.Name] = true
				fields = append(fields, bs.Name)
			}
		}
		if len(fields) > 0 {
			sort.Strings(fields)
			hints[id] = fields
		}
	}
	if len(hints) == 0 {
		return nil
	}
	return hints
}

func defaultSlotForDef(reg *registry.Registry, defID string) string {
	if reg != nil {
		if def, ok := reg.Get(defID); ok && def != nil && len(def.Slots) > 0 {
			for _, sl := range def.Slots {
				if sl.Name == "children" {
					return "children"
				}
			}
			return def.Slots[0].Name
		}
	}
	return "children"
}

func normalizeIRStateType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ir.StateNumber, ir.StateQuantity, ir.StateBool, ir.StateEnum, ir.StateSelection, ir.StateCollection:
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ir.StateNumber
	}
}

func safeIRID(raw, fallback string) string {
	trimmed := strings.TrimSpace(raw)
	if ir.IsValidID(trimmed) {
		return trimmed
	}
	var b strings.Builder
	for i, r := range trimmed {
		isAlpha := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		isDigit := r >= '0' && r <= '9'
		isSym := r == '.' || r == '_' || r == '-'
		if i == 0 && !isAlpha {
			b.WriteByte('s')
		}
		if isAlpha || isDigit || isSym {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
		if b.Len() >= 64 {
			break
		}
	}
	out := b.String()
	if ir.IsValidID(out) {
		return out
	}
	return fallback
}

func cloneAnyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		cp := make(map[string]any, len(m))
		for k, v := range m {
			cp[k] = v
		}
		return cp
	}
	var cp map[string]any
	if err := json.Unmarshal(raw, &cp); err != nil {
		cp = make(map[string]any, len(m))
		for k, v := range m {
			cp[k] = v
		}
	}
	return cp
}

func insertStringAt(slice []string, idx int, item string) []string {
	out := make([]string, 0, len(slice)+1)
	out = append(out, slice[:idx]...)
	out = append(out, item)
	out = append(out, slice[idx:]...)
	return out
}

func removeString(slice []string, target string) []string {
	out := make([]string, 0, len(slice))
	for _, s := range slice {
		if s != target {
			out = append(out, s)
		}
	}
	return out
}
