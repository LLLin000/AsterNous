# AsterNous RC1 Live Scientific Evaluation Report

**Date**: 2026-12-13  
**Test Suite**: [`pkg/eval/rc1_live_eval_test.go`](../pkg/eval/rc1_live_eval_test.go) (`TestRC1LiveScientificGeneration`)  
**Search Backend**: Live Exa (`EXA_API_KEY` configured) + PubMed / Europe PMC / OpenAlex / Crossref  

---

## 1. Executive Summary

We executed 4 unseen natural-language scientific tasks with **zero pre-baked scene fixtures** and **zero hand-written target JSON** in the prompts across two live model runs:

1. **Run B (Post-Fix, Primary Audited Model)**: **`meta/muse-ember-1.1:free`** via OpenRouter (`https://openrouter.ai/api/v1`, OpenAI dialect), after shipping `AsterCore` `ValidateComposedScene` render-parity gating (`e7b0a02` / `vizui/v0.7.1`), `BudgetGuard.ResetTurnSteps()`, `handleLitSearch` fallback chain, and explicit `read` URI hints.
   - **Task 1 (Multilayer Scaffold)**: **PASS** (`62,218 ms`, 20 tool calls, 13 self-repaired errors, `in=206,157 / cached=167,024 / out=13,935`). Exported scene rendered in `vizui` with **zero red error boxes**, clean 4-layer schematic (`GelMA 120 um`, `HAMA 80 um`, `PCL mesh 150 um`, `Ti6Al4V substrate`), interactive steppers, and deterministic 0-LLM-call `PatchSceneState` recompute (`350 -> 430`).
   - **Task 2 (Assay Planning Change)**: **FAIL** (`172,123 ms`, `in=289,613 / cached=257,132 / out=27,386`, 12 errors). `calc` succeeded (`2300 uL / 2.3 mL`, `96-well` & `5 mL` checked), but `ledger_has_entries=false` because the model confused `ledger://current` with `astercmd` (`block.remove`) and hit the 24-step turn budget.
   - **Task 3 (Literature / Datasheet Lookup)**: **FAIL** (`161,581 ms`, `in=419,137 / cached=318,228 / out=9,732`, 7 errors). Successfully called `source://search/web?q=...`, `source://search/lit?q=...`, `doi://10.1117/1.NPh.9.3.031916`, `pmc://PMC9125696`, and vendor PDFs/pages (`emulatebio.com`, `thermofisher.com`), while gracefully surviving Europe PMC timeouts, but failed `ledger_has_evidence_ref` / `ledger_has_open_question` after `read` reported `unknown astercmd "ledger.upsert"` and the 24-step budget expired.
   - **Task 4 (BCA Standard Curve)**: **FAIL** (`173,900 ms`). Hit `adk` `[NodeRunError] run node[ChatModel] pre processor fail: exceeds max iterations` before completing scene composition.

2. **Run A (Pre-Fix Baseline)**: **`deepseek-chat`** (`https://api.deepseek.com/v1`, OpenAI dialect).
   - **3 of 4 tasks passed** programmatic checks via self-repair (**Tasks 1, 2, 4**), while **Task 3 failed** on invalid guessed URIs + Europe PMC timeouts + 24-step budget exhaustion.
   - Visual PNG inspection of Run A's exported scenes revealed component binding defects (`ratio_bar: missing "total" volume binding` in Task 1; `standard_curve requires >= 2 calibration points` in Task 4), which motivated adding `ValidateComposedScene` in `AsterCore` (`e7b0a02`).

---

## 2. Side-by-Side Live Telemetry

### Run B — `meta/muse-ember-1.1:free` (OpenRouter, Post-Fix)

| Task | Status | First-Pass | Repaired | Tool Calls | Errors | Input Tokens | Cached Tokens | Output Tokens | Latency (ms) | Observed Root Cause / Notes |
|---|---|---|---|---:|---:|---:|---:|---:|---:|---|
| **Task 1**: Multilayer Material Structure | **PASS** | No | Yes | 20 | 13 | 206,157 | 167,024 | 13,935 | 62,218 | Repaired trailing-underscore keys (`inputs_`/`components_`) & `calc` unit syntax; rendered clean PNG with **0 red error boxes**; `PatchSceneState` `350 -> 430` passed. |
| **Task 2**: Sample & Assay Planning | **FAIL** | No | No | 26 | 12 | 289,613 | 257,132 | 27,386 | 172,123 | `calc` (`2300 uL / 2.3 mL`) and plate/tube checks passed, but `edit` called `block.remove` instead of `ledger.upsert` until hitting `26/24` budget. |
| **Task 3**: CD31 Literature Lookup | **FAIL** | No | No | 25 | 7 | 419,137 | 318,228 | 9,732 | 161,581 | Real `source://search/web`, `source://search/lit`, `doi://`, `pmc://`, PDFs retrieved despite Europe PMC timeouts; failed to write `ledger://current` (`unknown astercmd "ledger.upsert"`). |
| **Task 4**: BCA Standard Curve | **FAIL** | No | No | — | — | — | — | — | 173,900 | Aborted with `[NodeRunError] exceeds max iterations` in `eino` ChatModel loop. |

### Run A — `deepseek-chat` (Pre-Fix Baseline)

| Task | Status | First-Pass | Repaired | Tool Calls | Errors | Input Tokens | Cached Tokens | Output Tokens | Latency (ms) | Observed Root Cause / Notes |
|---|---|---|---|---:|---:|---:|---:|---:|---:|---|
| **Task 1**: Multilayer Material Structure | **PASS** | No | Yes | 24 | 9 | 505,617 | 478,464 | 16,825 | 46,005 | Programmatic checks passed, but rendered PNG showed `ratio_bar: missing "total" volume binding`. |
| **Task 2**: Sample & Assay Planning | **PASS** | No | Yes (Turn 1) | 28 | 5 | 94,215 | 90,880 | 2,180 | 24,967 | Turn 1 committed 11 ledger entries; Turn 2 hit `25/24` shared budget (fixed post-run via `ResetTurnSteps()`). |
| **Task 3**: CD31 Literature Lookup | **FAIL** | No | No | 24+ | 11 | 129,777 | 120,704 | 2,299 | 108,477 | Guessed `source://`/`pmid://`/`doi://` URIs and hit Europe PMC timeout before committing ledger entries. |
| **Task 4**: BCA Standard Curve | **PASS** | No | Yes | 18 | 6 | 254,711 | 240,512 | 14,521 | 44,480 | Bound all 6 exact points & flagged `OD 2.450` out-of-range, but rendered PNG showed `standard_curve requires >= 2 calibration points`. |

---

## 3. Visual Inspection Findings

1. **`meta/muse-ember-1.1:free` Task 1 (`rc1_muse_ember_task1__multilayer_osteochondral_scaffold.png`)**:
   - **Result**: Clean render, **zero red error banners**, `Schematic · Not to scale` pill displayed, proportional 4-layer stack (`GelMA 120 um`, `HAMA 80 um`, `PCL mesh 150 um`, `Ti6Al4V substrate`), interactive steppers, derived readout (`350`), and green constraint banner (`Total functional layer thickness <= 500 um`).
2. **Next Priority Fix Identified from Live Audit**:
   - `EditTool.Info()` in `pkg/runtime/tools.go` must explicitly document `uri="ledger://current"` and `command_id` values `ledger.upsert` / `ledger.resolve` / `ledger.remove` (with `args: {id, kind, summary, source_uri}`), because models naturally look at `EditTool` schema rather than `BuildStaticPrefix` alone and otherwise probe `cmd://describe/ledger.upsert` (which only lists `astercmd` document commands).
