# AsterNous RC1 Live Scientific Evaluation Report

**Date**: 2026-12-13  
**Model**: `deepseek-chat` (`https://api.deepseek.com/v1`, OpenAI dialect)  
**Search Backend**: Live Exa (`EXA_API_KEY` configured) + PubMed / Europe PMC / Crossref  
**Test Suite**: [`pkg/eval/rc1_live_eval_test.go`](../pkg/eval/rc1_live_eval_test.go) (`TestRC1LiveScientificGeneration`)  
**Exported Scenes**: `rc1_eval_scenes.json` (2 scenes exported: `task1__scaffold-multilayer`, `task4__bca-curve`)

---

## 1. Executive Summary

We executed 4 unseen natural-language scientific tasks with **zero pre-baked scene fixtures** and **zero hand-written target JSON** in the prompts against the live `deepseek-chat` model and live external search providers.

**Key engineering findings surfaced during live execution**:
1. **Before Wave 4A runtime fixes**: `eino`'s `ToolsNode` aborted the entire turn on the first tool error (`[NodeRunError]`), causing all 4 tasks to fail immediately on their first recoverable tool mistake (e.g., `skill://` instead of `skill://index`, `source://` instead of `source://search/...`, or `calc` batch dimension mapping).
2. **After Wave 4A runtime fixes** (adding `ToolCallMiddlewares` in `pkg/runtime/harness.go` to return `[TOOL_ERROR]` strings to the LLM while preserving `compose.ExtractInterruptInfo` / `IsInterruptRerunError` for `EditTool` approvals, plus mapping `"dimensionless"` / `"V^1"` / `"L^3"` / `"M^1"` / `"L^1"` / `"T^1"` / `"N^1"` in `calcBaseUnit` in `pkg/runtime/tools.go`):
   - **3 of 4 tasks passed** all programmatic scientific checks via self-repair (**Tasks 1, 2, 4**).
   - **Task 3 failed** because the model burned its 24-step tool budget (`[BUDGET_EXCEEDED] 24/24`) guessing external URI formats (`pmid://`, `doi://`, `rrid://`, `source://`) and hitting Europe PMC HTTP timeouts before writing `EvidenceRef` / `OpenQuestion` entries to `ledger://current`.
   - **0 of 4 tasks achieved first-pass success** without tool errors (every task hit 5–11 tool errors before self-correcting or exhausting budget).
   - **Visual PNG inspection** of the two rendered `vizui` scenes revealed component-level binding errors (`ratio_bar: missing "total" volume binding` in Task 1; `standard_curve requires >= 2 calibration points` in Task 4) that `ValidateSceneSpecStrict` did not reject at `viz(compose)` time.

---

## 2. Live LLM Telemetry Table

| Task | Status | First-Pass | Repaired | Tool Calls | Errors | Input Tokens | Cached Tokens | Output Tokens | Latency (ms) | Failure / Repair Notes |
|---|---|---|---|---:|---:|---:|---:|---:|---:|---|
| **Task 1**: Multilayer Material Structure + Live Parameter Binding | **PASS** | No | Yes | 24 | 9 | 505,617 | 478,464 | 16,825 | 46,005 | Self-repaired `calc` unit syntax (`um` -> `μm`/dimensionless), `viz` missing child (`cap_note`), and `edit` JSON; 0-LLM-call `PatchSceneState` deterministically updated total thickness (`350 -> 430`). |
| **Task 2**: Sample & Assay Planning Change | **PASS** (programmatic checks) | No | Yes (Turn 1) | 28 | 5 | 94,215 | 90,880 | 2,180 | 24,967 | Turn 1 committed 11 entries to `ledger://current`; Turn 2 hit `[BUDGET_EXCEEDED] 25/24` on `edit`/`read`/`calc` after `read` exploration, though response text still reported 2300 uL / 2.3 mL, 96-well plate, and 5 mL tube checks. |
| **Task 3**: Literature / Datasheet Lookup & Evidence Citation | **FAIL** | No | No | 24+ | 11 | 129,777 | 120,704 | 2,299 | 108,477 | External `read` called, but model guessed invalid URIs (`source://`, `pmid://`, `doi://`, `rrid://`, `mcp://`) and hit Europe PMC `context deadline exceeded`; exhausted 24/24 tool budget before writing `EvidenceRef` or `OpenQuestion` to `ledger://current`. |
| **Task 4**: User Real-Data-Driven Standard Curve | **PASS** | No | Yes | 18 | 6 | 254,711 | 240,512 | 14,521 | 44,480 | Self-repaired `calc` (`^` invalid char, dimensional mismatch), `edit` (`ledger.upsert` missing args), and `viz` (`OD` unknown unit, `'` in expr); bound all 6 exact points and flagged OD `2.450` as out-of-range (`>2000 ug/mL`, never clamped). |

---

## 3. Visual Rendering & Scientific Correctness Audit

Real headless PNGs of the LLM-generated scenes were rendered via `vizui.RenderInteractiveSceneCard` (`AsterCore/vizui`) and inspected:

1. **Task 1 (`task1__scaffold-multilayer`, 1100×820)**:
   - **What worked**: Interactive steppers for `GelMA thickness (um)` (120), `HAMA thickness (um)` (80), `PCL mesh thickness (um)` (150), and `Ti6Al4V substrate (um)` (1000) rendered cleanly; proportional stacked layer schematic (`GelMA 120 um (chondral)`, `HAMA 80 um (transitional)`, `PCL mesh 150 um (intermediate)`, `Ti6Al4V substrate (reference)`) rendered with clear separation; `PatchSceneState` deterministically recomputed derived total thickness from `350` to `430` with 0 LLM calls.
   - **Visual defect**: `FIG 2 Functional thickness budget vs cap` rendered a red component error banner: `ratio_bar: ratio_bar: missing "total" volume binding`. The model used `ratio_bar` for a length budget without the `"total"` binding required by `vizui`.

2. **Task 4 (`task4__bca-curve`, 1100×820)**:
   - **What worked**: All 6 exact BCA standards `(0, 0.085)` through `(2000, 2.210)` were bound in the scene JSON; OLS equation (`OD562 = 0.0010665·[protein ug/mL] + 0.12871 | R² = 0.9953`), `OD 0.510 -> 357.5 ug/mL`, and the green constraint banner (`Unknown #2 OD 2.450 exceeds top standard; result must be reported as censored '>2000 ug/mL', never clamped to 2000`) rendered clearly.
   - **Visual defect**: The `standard_curve` widget rendered a red component error banner: `standard_curve: standard_curve requires >= 2 calibration points`, and derived metric cards displayed raw IDs (`d_u1`, `d_u2_excess_od_in_conc_units`) without formatted values.

---

## 4. Comparison Notes: AsterNous vs. Plain GPT+Notes vs. Traditional Lab Tools

| Dimension | Plain GPT + Notes | Traditional Lab Tools (Excel / Benchling / GraphPad) | AsterNous Scientific Harness (RC1 Observed) |
|---|---|---|---|
| **Interactive Parameter Binding** | Static text/code; manual copy-paste on every parameter change | Rigid pre-built spreadsheets; no natural-language composition | Model composes live `asterviz` scene; subsequent parameter changes (`PatchSceneState`) recompute deterministically with **0 LLM calls**. |
| **Dimensional & Math Safety** | Silent unit errors or hallucinated arithmetic | Formula-safe once authored, but manual unit conversion | `calc` + `scimath` caught `OD` / `um` / `^` / dimensional mismatches at runtime, forcing the model to repair rather than emit wrong units. |
| **Design Ledger & Provenance** | Scattered chat history; decisions lost across turns | Structured forms, but high friction for exploratory design | `ledger://current` persists `ConfirmedFact`, `ConfirmedDecision`, `EvidenceRef`, `OpenQuestion` across turns/restarts (when within the 24-step tool budget). |
| **Current RC1 Gaps vs. Ideal** | Faster single-turn prose (no tool-schema roundtrips) | Zero schema-guessing errors | High tool-call overhead (18–28 calls/task) and schema-guessing errors (5–11 errors/task); `viz` strict validation must catch `ratio_bar`/`standard_curve` binding errors at compose time; default 24-step budget is tight for multi-turn + literature tasks. |
