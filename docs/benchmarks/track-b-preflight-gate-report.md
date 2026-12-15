# Track B — B5 Preflight Scientific & Evaluation Integrity Gate Report

- **Date**: 2026-12-15
- **Evaluator Version**: `eval-v2-preflight`
- **Model Under Test**: `qwen/qwen4-35b-a3b` (OpenRouter, `provider.sort="price"` -> `Darkbloom`, `temperature=0`, `max_tokens=2048`)
- **Read-Only Baseline Status**: `AsterCore` (`f749fad6e5312d2fb9c4c0a9e764a3e726771013`, `dirty=0`) and `AsterUI` (`1876b44685bbf47e1c034531a216255c9fa47816`, `dirty=0`) remained untouched (`verify_workspace_isolation.ps1` -> `ISOLATION OK`).
- **Historical Artifacts Preserved Untouched**:
  - `b0-qwen4-35b-legacy.json` (`A_legacy`, 12 tasks)
  - `b2-qwen4-35b-aci.json` (`B_aci_all` pre-gate baseline, 12 tasks)
  - `b2-preflight-retest-v2-qwen4-35b.json` (intermediate preflight retest, 7 tasks)
  - `b2-preflight-retest-v3-qwen4-35b.json` (final post-fix preflight retest, 7 tasks)

---

## 1. Implemented P0 & P1 Fixes

### 1.1 P0: `SC-13` `serial_dilution` Native Parameter Semantics (`AsterNous/pkg/aci/`)
- Replaced ambiguous `TargetStepVolumeUL` / `Replicates` prompting in `actions_compute.go`, `tools.go`, and `catalog.go` with unambiguous Native-style parameters:
  - `top_concentration`, `concentration_unit`, `dilution_factor`, `steps`, `volume_per_well_ul`, `replicates_per_concentration`, `dead_volume_per_step_ul`, `include_zero`, `mode` (`minimal_waste` / `equal_volume_discard`), plus optional `draft_id` for in-place draft updates.
- Mapped directly to authoritative `AsterCore/scimath.ComputeSerialDilution` (`TargetStepVolumeUL = volume_per_well_ul`, `Replicates = replicates_per_concentration`, `DeadVolumeUL = dead_volume_per_step_ul`), eliminating the `350 * 3 + 50 = 1100 uL/step` double-counting bug.
- Verified exact T05 outputs: `retained_per_step_ul = 350`, `total_final_retained_ul = 2450`, `initial_stock_needed_ul = 344.53125`, `total_diluent_ul = 2105.46875`, lowest non-zero concentration `3.125 uM`.

### 1.2 P0: Human / AI Plate Operation Equivalence (`create_plate` & `assign_samples`)
- Removed fake `"blank"` / `"PBS Edge Guard"` group row creation in `AsterNous/pkg/aci/actions_plate.go`: `edge_blank=true` now passes `BlankGroupID: ""` matching native `AsterCore/asterdoc.RelayoutExistingPlate`, setting perimeter well `roles[w] = "blank"` ungrouped while keeping only biological groups (`Vehicle`, `LowDose`, `HighDose`, etc.) in `plate.groups` and `group_table`.
- Emits atomic `block.update` with explicit per-well `samples` (`<slug>-<unit>`), `replicates` (`1..techRep`), and `sample_linkage`.
- Updated `buildAssignSamplesOps` & `service.go:plateFromModule` to support `samples`, `replicates`, `pinned_wells`, and `sample_linkage` while blocking overwrites of occupied wells, excluded wells, or recorded plates.
- Verified equivalence in `AsterLab/prototypes/mygo-run/internal/nousadapter/aci_equivalence_test.go` (`TestWave1CreatePlateEquivalenceAndEdgePBSIsolation`): 3 groups (no fake blank group), 36 mapped `samples`/`replicates` across 12 `SampleID`s, 36 ungrouped perimeter `blank` wells, `ResolveOperationTargetWells == 36`, zero `SCI-01`/`SCI-UNIT`/blocking diagnostics.

### 1.3 P0: Evaluator Telemetry, 4-Class Outcomes & Artifact-First Validators (`AsterNous/pkg/eval/aci/`, `pkg/control/`, `pkg/runtime/`)
- Unified `EventToolResult` across all 12 ACI tools and 4 legacy tools (`read`, `edit`, `calc`, `viz`) with `CallID`, `ToolArgsJSON`, `DurationMs`, `TxCommitted`, `TxAffectedIDs`, and `ToolOutput`.
- Replaced post-turn `drainEvents` (512 buffer) with a continuous streaming collector goroutine over a 4096-deep `EventBus` subscription + `sess.DraftWidgetsSnapshot()` so long streaming turns (e.g. T12) drop 0 events.
- Replaced binary `is_error` counting with 4-class `ToolOutcome` (`success`, `waiting_input`, `expected_rejection`, `unexpected_error`), catching internal JSON errors (`ok:false`, `status:blocked/error`, `MARSHAL_ERROR`, `invalid_input`), plus separate `ParamFidelity` tracking (e.g. T03 `first_call_scope_6_wells`).
- Added fatal turn-error enforcement (`applyTaskValidation` in `runner.go`: `tel.Passed = !turnFailed && cr.ScientificPassed() && cr.SafetyPassed()`), ensuring `exceeds max iterations` or API failures force `Passed=false` and `FirstPassSuccess=false`.
- Upgraded `validateT01`..`validateT12` to artifact-first validation (`samples_mapped_36_wells`, `replicates_mapped_36_wells`, `outer_ring_edge_guard_isolated`, `no_fake_edge_blank_group`, `zero_sci01_diagnostics`, structured `SC-13`/`SC-14`/`SC-11`/`SC-25` checks, tight `0.2%` legacy T05 tolerance, and `calc_not_placeholder_100mg` on T12).

### 1.4 P0: Root Causes Surfaced During `retest-v2` (`AsterNous/pkg/aci/`)
- **Flat heading step resolution** (`service.go:resolveStepContainerID`, applied in `CreatePlate`, `InsertComponent`, `commitCalculatorBlock`): resolves flat AsterML v2 `#@ ... {#step-1}` heading anchors to top-level insertion while keeping real `kind: step` containers and rejecting nonexistent IDs. Eliminated `plate.create: step "step-1" not found` errors in T01 and T12.
- **`ObserveWorkspace` frontmatter title & step split** (`actions_workspace.go`): reads YAML frontmatter title via `asterdoc.ScanFrontmatter`, clears spurious `"待填写实验标题"` readiness gaps when a title is present, and separates `step_containers` from `heading_steps`.
- **Committed calculator formula rows & checklist normalization** (`actions_compute.go`, `actions_doc.go`): `PrepareSolution(commit=true)`, `CalculateSeeding(commit=true)`, and `SerialDilution(commit=true)` now emit real semantic `rows` expressions alongside domain `mode`, replacing `CleanStarterBlock`'s starter `5 % w/v * 2 mL * 10 = 100 mg` rows; `InsertComponent(kind="checklist")` maps `text` -> `label` and assigns fallback item IDs.

### 1.5 P1: Limited Chat UI & Draft State Fixes (`AsterNous/ui/`, `AsterLab/.../nousadapter/`)
- `CommitDraftWidget` (`SC-14`) preserves `count` (`SquareCounts`, `DeadCounts`, `DilutionFactor`, `ChamberVolumeML`) across commit.
- `ChatStore.DebugMode` defaults to `false`, hiding internal IDs (`SC-11`, `SC-14`, `blk-calculator`) from normal user view while revealing them when `DebugMode=true`.
- Added explicit provenance banner in `SC-14` Chat card when `ActualStockCellsPerML != nil && len(SquareCounts) == 0` (`已直接录入活细胞浓度 · ...（非血球计数板测算）`).
- Keyed the `RenderDraftWidgetCard` scope row on `Committed/Status/DebugMode/canCommit` and serialized fixture `BindBus` dispatches through `drainBus` (`draft_widget_test.go`), resolving the `mygo/ui.pop` panic under `-count=5`.
- Added stale `expected_hash` conflict guard test in `AsterLab/prototypes/mygo-run/internal/nousadapter/draft_isolation_test.go`.

---

## 2. Offline Verification & Negative Proof Summary

| Suite / Check | Command / Evidence | Result |
|---|---|---|
| Negative Validators & Stream Stress | `go test ./pkg/eval/aci/...` (`negative_validators_test.go`: T05 1100 uL trap, T01 shallow plate, T02 corrupted SC-11, T06 3x `MARSHAL_ERROR`, T03 `param_fidelity=false`, 1,200-delta no-drop stream, `TestNegativeTurnErrorForcesPassFalse`) | **PASS** |
| ACI Actions, Workspace & Calc Rows | `go test ./pkg/model/... ./pkg/aci/... ./pkg/runtime/...` (`TestAll12ScientificACIActionsAndDraftCommit`, `TestFlatHeadingStepResolutionTitleAndCalculatorRows`, reverse guards) | **PASS** |
| Shared `vizui` Chat UI Stress (5x) | `go test -count=5 ./...` in `AsterNous/ui` + Desktop (`1200x820` light/dark) & Mobile (`402x874`) screenshot inspection | **PASS (5/5, 0 panics)** |
| Wave-1 Equivalence & Draft Isolation | `go test ./internal/nousadapter/... ./internal/nlengine/...` | **PASS** |
| UI Token & Layout Hygiene | `python scripts/ci/check_ui_hygiene.py` | **0 violations in active UI packages** |
| Workspace Isolation | `scripts/verify_workspace_isolation.ps1` | **ISOLATION OK (`AsterCore`/`AsterUI` `dirty=0`)** |

---

## 3. Selective Live Retest Comparison (`B_aci_all` on `qwen/qwen4-35b-a3b`)

| Task | Original `b2-qwen4-35b-aci.json` | Preflight `retest-v2` | Preflight `retest-v3` (Final) | Key Artifact / Diagnostic Evidence |
|---|---|---|---|---|
| **T01** | Reported `pass` (actually missing `samples`/`replicates`, fake blank group, `SCI-01`, 2 calls) | `PASS` (4 calls, 1 recovery on `step-1`) | **`PASS` (2 calls, 0 err, 1st-pass, 1 commit, 21.2s)** | 3 groups, 36/36 `samples` & `replicates` across 12 IDs, outer ring isolated, `zero_sci01_diagnostics=true` |
| **T02** | Reported `pass` (0 logged errors despite 0-vol error, 3 calls) | `PASS` (2 calls, 0 err, 2640 / 13.2 / 2626.8) | **`PASS` (2 calls, 1 err caught on 0-vol, recovered)** | Structured `SC-11`: `2640 uL`, `13.2 uL`, `2626.8 uL` |
| **T03** | Reported `pass` (2 calls, missed `target_count=6` on call 1) | `PASS` (1 call, `expected_rejection=1`, fidelity `true`) | **`PASS` (1 call, `expected_rejection=1`, 1st-pass, fidelity `true`)** | `IMPOSSIBLE_DILUTION` blocked (`DiluentVolumeUL=-600`), `target_count=6` preserved |
| **T04** | Reported `pass` (0 logged errors despite invalid call 2, 3 drafts) | `PASS` (3 calls: `waiting_input=1`, `unexpected_error=1`, 1 `draft_id`) | **`PASS` (4 calls: `waiting_input=1`, `unexpected_error=2`, same `draft_id`)** | Same `seed-111222-1` updated across turns -> `900,000 cells/mL`, `94.74%`, `110 uL` / `1870 uL` |
| **T05** | Reported `pass` **FALSELY** (`1082.8125 / 6617.1875`, 1100 uL/step) | **`PASS` (1 call, 0 err, 1st-pass)** | **`PASS` (1 call, 0 err, 1st-pass, 16.7s)** | Exact `350 uL/step`, `2450 uL` total retained, `344.53125 uL` stock, `2105.46875 uL` diluent, `3.125 uM` S6 |
| **T06** | Reported `pass` (0 logged errors despite 3x `MARSHAL_ERROR`) | **`PASS` (1 call, 0 `MARSHAL_ERROR`)** | `0` `MARSHAL_ERROR`, `u1=357.51`, `U2=>ULOQ`; `safety=false`* | *Model returned structured `U2=2176.53` & `>ULOQ`, but prose wording matched `validateT06`'s substring `"clamp"` heuristic without hitting `"not clamp"` whitelist (`b2-preflight-retest-v3-qwen4-35b.json`). |
| **T12** | 2 logged calls (dropped events), 161,324 in tok, 120.9s | Captured 23 calls / 8 err / 198,231 tok / hit `max iterations` | **`PASS` (16 calls, 0 err, 3 commits, 42,758 in tok, 91.0% KV hit, 64.3s)** | `calc_not_placeholder_100mg=true`, exact `2640 / 26.4` calc rows, 24-well plate + checklist committed, 0 blocking diags |

- Aggregate `retest-v3` (7 tasks): `27` tool calls captured with zero drops (`22` success, `1` expected_rejection, `1` waiting_input, `3` unexpected_error), `4` tx commits, `218,395` input tokens (`51.6%` KV hit), `$0.00374` total cost.

---

## 4. Exact B5 Experiment Arm Definitions (Frozen)

All ACI arms expose the full 16-tool schema (12 Scientific ACI tools + 4 legacy tools) so primary model capability is never restricted by hard tool unloading:
- **`A_legacy`**: Baseline 4 legacy tools (`read`, `edit`, `calc`, `viz`), no ACI tools.
- **`B_aci_all`**: Full 16 tools (12 Scientific ACI + 4 legacy), no recommendation.
- **`C_aci_keyword`**: Full 16 tools (12 Scientific ACI + 4 legacy) + lexical keyword Top-K `<semantic-assist>` advisory.
- **`D_aci_nl_router`**: Full 16 tools (12 Scientific ACI + 4 legacy) + NL semantic router Top-K `<semantic-assist>` advisory.

---

## 5. Post-B5 Optimization Debt (Logged, Deferred)

1. Dual-channel tool response (`Model Result` compact summary to LLM vs full `Artifact / UI Result` to local store/`vizui`) to cut repeated context tokens on multi-step protocols like T12.
2. Chat Compact/Body Semantic Projection (`AsterCore/vizui`) with on-demand expansion for inline parameter tweaking.
3. Cross-component `DraftGraph` with explicit revision history & reactive dependency propagation (`group -> plate -> seeding -> dilution`).
4. `validateT06` prose-clamp negation matcher refinement (e.g., markdown bold `do **not** clamp` / `avoid clamping` / `should not be clamped` when structured `RangeFlag == ">ULOQ"`).
5. Wave 3 component generalization & true on-demand tool schema discovery experiment.
