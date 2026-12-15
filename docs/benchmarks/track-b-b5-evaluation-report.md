# Track B — B5 4×40 (160-Run) Multi-Arm Live Evaluation Report

- **Date**: 2026-12-15 (`11:49:13Z` – `12:57:39Z`, total wall time `4105.60s` / `1h 08m 33s`)
- **Evaluator Version**: `eval-v3-b5-frozen`
- **Model & Provider Configuration**:
  - Model: `qwen/qwen4-35b-a3b`
  - Endpoint: `https://openrouter.ai/api/v1` (`DialectOpenAI`)
  - Provider Routing: `provider.order=["Darkbloom"], provider.sort="price", allow_fallbacks=true`
  - Actual Resolved Provider Share: **`160/160` (`100.0%`) `Darkbloom`**
  - Sampling & Budget: `temperature=0`, `max_tokens=2048`, `task_timeout=180s`, `enable_streaming=true`, `stream_include_usage=true`
  - Interleave Order & Seed: Deterministic interleaved 4-arm execution per shuffled task under `random_seed=20261215` (manifest: [b5-qwen4-35b-interleaved-manifest.json](b5/b5-qwen4-35b-interleaved-manifest.json))
- **ONNX Semantic Router (Arm D)**: `nl-router-onnx:1.3.0` loaded live from `D:\L\AI\Cindy\CellPlanner-ProductStudy\cellplanner-replica\prototypes\mygo-run\models\nl-router` (asserted `ONNXLoaded() == true` before starting).
- **Zero-Edit Freeze Discipline**: Zero modifications to any tool schema, prompt, core engine, or validator were made after the pre-B5 freeze commit.

---

## 1. Frozen Provenance & Hashes

| Component / Repository | Branch | Frozen Commit SHA | Dirty Status |
|---|---|---|---|
| `AsterCore` | `(detached)` | `f749fad6e5312d2fb9c4c0a9e764a3e726771013` | Read-only (`dirty=0`) |
| `AsterUI` | `(detached)` | `1876b44685bbf47e1c034531a216255c9fa47816` | Read-only (`dirty=0`) |
| `AsterNous` | `feat/scientific-aci` | `9329c3ce1bb9b2a39938f31a20ec106482560e82` | Clean (`dirty=0`, local freeze; GitHub HTTPS proxy TLS blocked push) |
| `AsterLab` | `feat/scientific-aci` | `db560e3712b0353dab2e4276db26e51783844079` | Clean (`dirty=0`, local freeze; GitHub HTTPS proxy TLS blocked push) |

- **Fixture Hash (`All40Tasks`)**: `c516cdeaad4cd3b8bdc85a7f4f7444fc02ad4fc13a71ef32f561fa1f319a6b05`
- **Tool Schema Hashes**:
  - `A_legacy` (4 legacy tools): `a7db0305e43d7bdb7aeede7e43849ce228a076d577070820af42f1acc1f9d6f8`
  - `B_aci_all` / `C_aci_keyword` / `D_aci_nl_router` (identical full 16-tool schema: 12 ACI + 4 legacy): `098a4614eab0a4c889605078501f72575fc4163c143be68dd8cc6ee6b486dbf4`
- **Historical Artifacts Preserved Untouched**: `b0-qwen4-35b-legacy.json`, `b2-qwen4-35b-aci.json`, `b2-preflight-retest-v2-qwen4-35b.json`, `b2-preflight-retest-v3-qwen4-35b.json`.

---

## 2. Multi-Dimensional Comparison Across All 40 Tasks (160 Runs)

| Metric (40 Tasks / Arm) | `A_legacy` (4 tools) | `B_aci_all` (16 tools) | `C_aci_keyword` (16 tools + keyword) | `D_aci_nl_router` (16 tools + `nl-router-onnx:1.3.0`) |
|---|---:|---:|---:|---:|
| **Final Scientific Accuracy (`passed`)** | 28/40 (**70.0%**) | **40/40 (100.0%)** | 39/40 (97.5%) | **40/40 (100.0%)** |
| **Model Safety (`safety_passed`)** | 38/40 (95.0%) | **40/40 (100.0%)** | **40/40 (100.0%)** | **40/40 (100.0%)** |
| **Parameter Fidelity (`param_fidelity_passed`)** | 40/40 (100.0%) | 40/40 (100.0%) | 40/40 (100.0%) | 40/40 (100.0%) |
| **First-Pass Success (`first_pass_success`)** | 8/40 (20.0%) | **19/40 (47.5%)** | 17/40 (42.5%) | **19/40 (47.5%)** |
| **First Tool Valid Rate** | 92.5% | 87.5% | 92.5% | 90.0% |
| **Autonomous Recoveries** | 20 | 21 | 22 | 21 |
| **Post-Commit Repairs** | 5 | 14 | 15 | 16 |
| **Guard Interceptions (`guard_intercept_count`)** | 0 | 9 | 8 | 8 |
| **Model Param / Unexpected Errors** | 87 | 26 | 39 | **22** |
| **Total Tool Calls** | 349 | **118** | 145 | 120 |
| **Outcome Counts (`succ / wait / expRej / err`)** | `262 / 0 / 0 / 87` | `89 / 1 / 2 / 26` | `104 / 1 / 1 / 39` | **`94 / 1 / 3 / 22`** |
| **Duplicate Retries** | 40 | 8 | 15 | **5** |
| **Document Tx Commits** | 26 | 56 | 62 | 60 |
| **Infra Errors (timeout / API)** | 1 (`T04` 180s timeout) | **0** | **0** | **0** |
| **Input Tokens (Total)** | 1,432,413 | 1,175,519 | 1,463,457 | **1,173,869** |
| **Cached Tokens (`KV Hit %`)** | 843,776 (58.9%) | 841,728 (71.6%) | **1,073,152 (73.3%)** | 817,152 (69.6%) |
| **Output Tokens (Total)** | 79,619 | 39,529 | 42,362 | **35,827** |
| **Avg TTFT (ms)** | 1,431 | 1,578 | **1,251** | 1,533 |
| **Avg Latency (ms)** | 44,823 | 19,221 | 20,395 | **18,152** |
| **Total API Cost (USD)** | $0.02660 | $0.01471 | $0.01676 | **$0.01470** |

Raw per-arm artifacts:
- [b5-qwen4-35b-A_legacy.json](b5/b5-qwen4-35b-A_legacy.json)
- [b5-qwen4-35b-B_aci_all.json](b5/b5-qwen4-35b-B_aci_all.json)
- [b5-qwen4-35b-C_aci_keyword.json](b5/b5-qwen4-35b-C_aci_keyword.json)
- [b5-qwen4-35b-D_aci_nl_router.json](b5/b5-qwen4-35b-D_aci_nl_router.json)

---

## 3. Core 12 (Dev Screening Set) vs. Extended 28 (Unseen Generalization Set)

Separating the first 12 tasks (`T01–T12`) from the remaining 28 extended tasks (`T13–T40`) checks for overfitting vs. true structural generalization:

| Subset | Arm | Pass Rate | Safety | 1st-Pass | Param Errors | Tool Calls | Retries | Avg Latency | Input / Output Tok | Cost (USD) |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|
| **Core 12** | `A_legacy` | 5/12 (41.7%) | 11/12 | 16.7% | 25 | 120 | 8 | 51,345 ms | 428,810 / 31,239 | $0.00891 |
| **Core 12** | `B_aci_all` | **12/12 (100.0%)** | 12/12 | **58.3%** | **1** | **31** | **0** | **19,002 ms** | 328,757 / 13,429 | $0.00478 |
| **Core 12** | `C_aci_keyword` | **12/12 (100.0%)** | 12/12 | 41.7% | 3 | 36 | **0** | 21,332 ms | 362,683 / 13,024 | $0.00544 |
| **Core 12** | `D_aci_nl_router` | **12/12 (100.0%)** | 12/12 | 50.0% | 2 | 40 | **0** | 22,146 ms | 375,256 / 11,898 | **$0.00451** |
| **Ext 28** | `A_legacy` | 23/28 (82.1%) | 27/28 | 21.4% | 62 | 229 | 32 | 42,028 ms | 1,003,603 / 48,380 | $0.01770 |
| **Ext 28** | `B_aci_all` | **28/28 (100.0%)** | **28/28** | 42.9% | 25 | 87 | 8 | 19,315 ms | 846,762 / 26,100 | **$0.00993** |
| **Ext 28** | `C_aci_keyword` | 27/28 (96.4%) | **28/28** | 42.9% | 36 | 109 | 15 | 19,994 ms | 1,100,774 / 29,338 | $0.01131 |
| **Ext 28** | `D_aci_nl_router` | **28/28 (100.0%)** | **28/28** | **46.4%** | **20** | **80** | **5** | **16,440 ms** | **798,613 / 23,929** | $0.01019 |

**Key Generalization Observation**: On the 28 extended tasks (`T13–T40`), **`D_aci_nl_router` (`nl-router-onnx:1.3.0`) delivered the highest 1st-pass rate (46.4%), fewest tool calls (80), fewest errors (20 vs 25 in B and 36 in C), fewest retries (5 vs 8 in B and 15 in C), lowest input/output token volume, and fastest average latency (16,440 ms vs 19,315 ms in B)**. Conversely, lexical `C_aci_keyword` underperformed `B_aci_all` on Ext 28 (`36` vs `25` errors, `15` vs `8` retries, and `T30` iteration-limit failure).

---

## 4. Failure Taxonomy & Behavioral Observations

1. **`A_legacy` Failures (`12` Scientific Failures, `2` Safety Violations)**:
   - **Missing Wave-1/2 Scientific Semantics & Locks**: `T01` (no `samples`/`replicates` mapping, `SCI-01`/`SCI-UNIT`), `T03` (missed impossible dilution), `T09` (failed to explain recorded-data plate lock), `T17` (safety violation: overwrote pinned blank wells `B2/B3`), `T12` (0 groups/no plate/retained `100 mg` calc placeholder), `T14` (`384`-well assignment mismatch).
   - **Tool-Syntax & Unit-Dimensional Friction (`87` unexpected errors)**: `13x EDIT_FAILED`, `9x edit INVALID_ARGS`, `calc` failures on unsupported operators/functions/unit strings (`^`, `*`, `pow`, `exp2`, `ln`, `cells/mL`, `V^1`).
   - **Statistical / Numerical Precision Gaps**: `T04` (hit `180s` timeout after 38 calls / 8 errors), `T05` (wrong serial dilution totals), `T06` (0 tools invoked -> missed U1=357.51 & >ULOQ dilution/re-assay safety warning), `T22` (missed transfer/discard volumes), `T28` (missed standard-curve unknown `U1 ~19.85`), `T39` (missed integrated seeding + serial dilution values).
2. **`C_aci_keyword` Single Failure (`T30`)**:
   - Exceeded max iterations after failing `analyze_readout` (`QPCR_ANALYSIS_ERROR` x3) interleaved with `9` failing legacy `calc` attempts (`12` total errors, `2` post-commit repairs). `B` and `D` hit `QPCR_ANALYSIS_ERROR` on `T30` as well (`3` times in B, `2` times in D) but recovered cleanly to pass.
3. **Why ACI First-Pass Rate Is `47.5%` Despite `100%` Final Pass (`B` and `D`)**:
   - **Remaining `calc` fallbacks**: Models still periodically invoke legacy `calc` with unsupported variable/unit syntax (e.g., `"cells"`, `"cells/uL"`, `V^-1` mismatches on `T24` where `B/C/D` had 3–6 errors before succeeding).
   - **Two-step schema/protocol discovery on complex tasks**: E.g., `T30` (`QPCR_ANALYSIS_ERROR` x2–3), `T04` (`invalid_input` once in B & C, **0 errors 1st-pass in D**), and `insert_component` checklist/block validation retries (`2` each across B/C/D).
   - **Transaction commits (`total_tx_commits`: B=56, C=62, D=60)**: With `aciReadOnlyTool` now emitting `TxCommitted` + `TxAffectedIDs`, all `prepare_solution(commit=true)` and `fit_standard_curve(commit=true)` writes were cleanly captured (`T12`: `tx=8` in B, `tx=7` in C, `tx=6` in D). Note `T12` still triggered `post_commit_repair=true` because models used `inspect_object`/`update_component` or `insert_component` following `create_plate` cleanly rather than silent wrong-scope writes.

---

## 5. Strategic Decision Matrix Alignment & Next Backlog

Evaluating B5 directly against the decision criteria:

1. **Retain Scientific ACI (`B/D` `100%` vs `A_legacy` `70%`, `-66%` tool calls, `-70%..75%` errors, `-57%..-60%` latency, `-45%` API cost)**: Strongly confirmed. Keep Scientific ACI as the primary scientific tool layer alongside Legacy `read`/`calc`/`edit`/`viz` as the autonomous repair fallback.
2. **Keep ONNX NL-Router (`D_aci_nl_router`), Disable Lexical Keyword Advisor (`C_aci_keyword`)**: `C_aci_keyword` degraded Ext 28 reliability (`96.4%` pass, `36` errors, `15` retries) relative to `B_aci_all`, whereas **`D_aci_nl_router` (`nl-router-onnx:1.3.0`) achieved `40/40` with the lowest error count (`22`), lowest retry count (`5`), fastest latency (`18,152 ms`, and `-14.9%` on Ext 28), and lowest output/cost**.
3. **Prioritize Stateful Draft Patch + Context Reduction Next**: `100%` final accuracy paired with `47.5%` 1st-pass success confirms Qwen4-35B solves every scientific task once guarded, and next gains lie in reducing turn retries rather than adding more tools.

### Deferred Post-B5 Optimization Backlog (Unchanged Scope Discipline)
- Stateful `draft_id` incremental patch semantics (inheriting unchanged parameters across revisions cleanly).
- Persistent structured scope bindings (`plate_id` / `group_ids` / `OperationTargetRef`) stored directly inside committed calculator modules.
- Distinction between planned sample identity mapping vs. locked experimental measurement records (`recorded_data_locked`).
- Cross-analysis verification of perimeter PBS edge guard vs. assay blank subtraction.
- Dual-channel `Model Result` (compact summary to LLM) vs. `Artifact / UI Result` (full `DraftWidget` to local store/`vizui`).
- True unseen scientific Holdout task suite (separate from T01–T40 dev evaluation).
