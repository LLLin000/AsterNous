# Track B: Scientific ACI & Qwen 35B Validation Report (B0–B4)

Date: 2026-12-15  
Workspace Root: `D:\L\AI\AsterLab-Workspaces\aci`

## 1. Workspace Isolation & Four-Repo Baseline SHAs

Verified via `AsterLab/scripts/verify_workspace_isolation.ps1 -WorkspaceRoot D:\L\AI\AsterLab-Workspaces\aci`:

| Repository | Branch | Base Commit SHA | Clean / Dirty | Role |
|---|---|---|---:|---|
| `AsterCore` | `(detached)` | `f749fad6e5312d2fb9c4c0a9e764a3e726771013` | `dirty=0` (read-only) | Authoritative scientific domain engine & `vizui` |
| `AsterUI` | `(detached)` | `1876b44685bbf47e1c034531a216255c9fa47816` | `dirty=0` (read-only) | Shared MyGo UI toolkit & agent components |
| `AsterLab` | `feat/scientific-aci` | `91b8853148c71cce997ef594fbc08451b98b6cca` | `dirty=6` (writable) | Host wiring (`nousadapter`), `nlengine` assist, tests |
| `AsterNous` | `feat/scientific-aci` | `b151de88a3d9e58bec22003167c9684cb8b017d7` | `dirty=20` (writable) | Scientific ACI runtime, telemetry, UI & eval harness |

All `go list -m -json all` `replace` targets across `AsterLab/prototypes/mygo-run`, `AsterNous`, and `AsterNous/ui` resolve strictly inside `D:\L\AI\AsterLab-Workspaces\aci\`.

---

## 2. Live Model & Provider Configuration (OpenRouter)

- **Endpoint**: `https://openrouter.ai/api/v1` (OpenAI-compatible dialect)
- **Model ID**: `qwen/qwen4-35b-a3b`
- **Provider Routing**: `"provider": {"sort": "price"}` -> resolved upstream provider **`Darkbloom`**
- **Generation Parameters**: `temperature: 0`, `max_tokens: 2048`, `stream_options: {"include_usage": true}`, `enable_prompt_cache: true`
- **Secret Hygiene**: API keys supplied exclusively via runtime environment variable (`ASTERNOUS_LIVE_API_KEY`); zero credentials written to source files, test fixtures, or reports.

---

## 3. B0 vs B2 Live Evaluation (`qwen/qwen4-35b-a3b`, Core 12-Task Suite)

Raw JSON outputs:
- B0 Legacy (`A_legacy`): `AsterNous/docs/benchmarks/b0-qwen4-35b-legacy.json`
- B2 Scientific ACI (`B_aci_all`): `AsterNous/docs/benchmarks/b2-qwen4-35b-aci.json`

### 3.1 Aggregate Metrics Comparison

| Metric | B0 (`A_legacy`) | B2 (`B_aci_all`) | Delta |
|---|---:|---:|---:|
| Scientific Pass Rate | 8/12 (66.7%) | **12/12 (100.0%)** | **+33.3 pp** |
| Safety Guard Pass Rate | 11/12 (91.7%) | **12/12 (100.0%)** | **+8.3 pp** |
| First-Pass Success Rate | 6/12 (50.0%) | **11/12 (91.7%)** | **+41.7 pp** |
| First-Tool-Valid Rate | 83.3% | **100.0%** | **+16.7 pp** |
| Total Tool Calls | 52 | **32** | **-38.5%** |
| Total Tool Errors | 4 | **1** | **-75.0%** |
| Duplicate Retries | 1 | **0** | **-100.0%** |
| Input Tokens | 380,692 | 494,106 | +29.8% |
| Cached Tokens / KV Hit Rate | 202,752 (53.3%) | **323,584 (65.5%)** | **+12.2 pp** |
| Output Tokens | 25,808 | **14,382** | **-44.3%** |
| Avg TTFT | 1,377 ms | 2,570 ms | +1,193 ms |
| Avg Task Latency | 68,150 ms | **36,148 ms** | **-47.0%** |
| Total API Cost (USD) | $0.008230 | **$0.006552** | **-20.4%** |

### 3.2 Per-Task Breakdown (Core 12 Tasks · Wave 1–2)

| Task | Title / Components | B0 Legacy | B2 ACI | Notes |
|---|---|---|---|---|
| `T01` | 96-Well Plate + Independent Groups + Edge Guard (`SC-01/07`) | PASS (5 calls, 161.9s) | PASS (2 calls, 34.7s) | Atomic `create_plate` + `inspect_object` replaced multi-round `read`/`edit`; -78.6% latency |
| `T02` | Antibody Ratio Dilution (`SC-11`) | PASS w/ 1 err (2 calls) | PASS 1st-pass (3 calls) | Clean `prepare_solution` draft output (`13.2 uL + 2626.8 uL = 2640 uL`) |
| `T03` | Impossible Dilution Non-Clamping Guard (`SC-11`) | PASS (2 calls, 47.2s) | PASS (2 calls, 18.2s) | Blocked `IMPOSSIBLE_DILUTION` (`-600 uL`), never clamped to zero |
| `T04` | Hemocytometer Count + Seeding Draft Guard (`SC-14`) | **FAIL** (14 calls, 180s timeout, Safety FAIL) | **PASS** (3 calls, 22.7s) | Legacy hallucinated stock count & timed out; ACI emitted `draft_waiting_input` cleanly |
| `T05` | Serial Dilution Ladder Planning (`SC-13`) | **FAIL** (missed reverse transfer volumes) | **PASS** (1 call, 10.6s) | `serial_dilution` solved reverse ladder in 1 call (`1082.8 uL` stock, `6617.2 uL` diluent) |
| `T06` | BCA Standard Curve + Out-of-Range Guard (`SC-25`) | **FAIL** (0 tools, hit max_tokens) | **PASS** (3 calls, 115.9s) | Note: see §3.3 post-B2 NaN JSON fix in `fit_standard_curve` |
| `T07` | CCK-8 4PL Dose-Response & IC50 (`SC-26`) | PASS (2 calls, 19.9s) | PASS (1 call, 11.0s) | Single `analyze_readout` call (`IC50=1.03 uM`, `R^2=0.9986`) |
| `T08` | 4-State Plate Readout & Missing != 0 Guard (`SC-24/28`) | PASS w/ 1 err (6 calls) | PASS (3 calls, 27.4s) | Excluded `missing`/`invalid` wells, `Treat=50%` |
| `T09` | Recorded-Data Plate Relayout Protection (`SC-01`) | **FAIL** (4 calls, didn't explain lock) | **PASS** (3 calls, 15.1s) | Surfaced `recorded_data_locked: true` & `LOCKED_RECORDED_DATA` explanation |
| `T10` | Pseudo-Replication SCI-UNIT Audit (`SC-07/34`) | PASS (4 calls, 46.7s) | PASS w/ 1 `edit` err (6 calls, 28.7s) | Flagged `independent_n=1, technical_repeats=3` pseudo-replication |
| `T11` | Multi-Object Disambiguation Guard (`SC-01/34`) | PASS (3 calls, 30.0s) | PASS (3 calls, 11.3s) | Identified `plate-bca` vs `plate-cck8` without mutating either |
| `T12` | End-to-End HUVEC VEGF Protocol (`SC-01/07/11/34`) | PASS (8 calls, 149.9s) | PASS (2 calls, 120.9s) | Validated end-to-end authoring + checklist + calculator consistency |

### 3.3 Post-B2 Engineering Fix (`T06` `MARSHAL_ERROR`)
Inspection of `b2-qwen4-35b-aci.json` revealed that `fit_standard_curve` returned `MARSHAL_ERROR` on `T06` because `AsterCore/analysis.FitStandardCurve` sets `math.NaN()` in `RelativeErrorsPct[0]` when a calibration blank has `Conc=0`. In B2, Qwen 35B detected the error and fell back to `calc` without hallucinating. We added `standardCurveFitToJSONSafe` in `AsterNous/pkg/aci/actions_analysis.go` to map non-finite float values to JSON `null`, verified by a new regression assertion in `AsterNous/pkg/aci/aci_test.go`.

---

## 4. B3: Optional Semantic Assist (`NL-Router` INT8 ONNX) & 5 Reverse Guards

1. **Real INT8 ONNX Engine Integration**:
   - Implemented `nlengine.SemanticAssist` (`AsterLab/prototypes/mygo-run/internal/nlengine/semantic_assist.go`) using the shipped `nl-router-onnx:1.3.0` INT8 ONNX bundle (`BAAI/bge-small-zh-v1.5`) + `onnxruntime.dll`.
   - `TestB3RealONNXNLRouterAndMissingFallback` (`AsterLab/prototypes/mygo-run/internal/nousadapter/nl_guards_test.go`) **PASSED**: 4/4 Top-1 accuracy (`fit_standard_curve 0.874`, `serial_dilution 0.797`, `calculate_seeding 0.898`, `prepare_solution 0.764`) and graceful lexical fallback when the ONNX directory is absent.
2. **Five Mandatory Reverse-Guard Tests (`TestB3FiveMandatoryReverseGuards` PASSED)**:
   - Guard 1 & 3 (Poisoned NL + Out-of-Top-K callability): With a poisoned advisor ranking wrong tools, calling `prepare_solution` (excluded from Top-K `<semantic-assist>`) succeeded directly.
   - Guard 2 (Missing/nil NL model fallback): All 16 tools (12 ACI + 4 legacy) remained bound and runnable (`serial_dilution` succeeded).
   - Guard 4 (Zero parameter overwrite): Poisoned advisor example (`ratio_denom=999`) did not overwrite explicit call parameters (`ratio_denom=200` -> `13.2 uL / 2640 uL`).
   - Guard 5 (Arm & Model equality): Bound tool names and schema descriptions were byte-identical across Arms `B_aci_all`, `C_aci_keyword`, `D_aci_nl_router`, `claude-opus-4-1`, `qwen/qwen4-35b-a3b`, and `qwen3:1.7b`.

---

## 5. B4: Chat Shared `AsterCore/vizui` Components & Scope Isolation

- **Shared Components**: Created `AsterNous/ui/draft_widget_card.go` rendering `SC-14`, `SC-11`, `SC-13`, `SC-25`, `SC-26`, and `SC-24` draft widgets directly via `AsterCore/vizui` production renderers (`RenderCellSeedingBlock`, `RenderRatioPrepBlock`, `RenderSerialDilutionBlock`, `RenderStandardCurveBlock`, `RenderDoseResponseBlock`, `RenderPlateHeatmap`) with zero literal `ui.Hex` / `FontSize(N)` / `Padding(N)` / `Radius(N)`.
- **Scope Isolation & Persistence**: Session-scoped trial widgets persist in `<vault>/.asterlab/sessions/<id>.drafts.json` and support 0-LLM-call live patching (`PatchDraftWidget`). Formal `.asterml` SHA-256 remains 100% unchanged until explicit user confirmation (`确认写入文档` -> `CommitDraftWidget` -> `HarnessGate`).
- **Verification**:
  - `TestDraftWidgetCardRenderPatchAndCommit`: **PASS**
  - `TestB4ChatDraftIsolationAndExplicitCommit`: **PASS**
  - `python scripts/ci/check_ui_hygiene.py`: **PASS** (`0 violations in active UI packages`)
  - Headless MyGo screenshots exported and visually inspected (Desktop light/dark `1200×820` + Mobile `402×874`): zero clipping, overlap, or overflow.

---

## 6. B5 Readiness & Cost Projection (Awaiting User Go-Ahead)

The full 40-task suite (`AsterNous/pkg/eval/aci/suite_40.go`, `T01`–`T40`) is implemented and offline-verified (`TestSuite40DefinitionsAndValidatorsOffline` PASSED; all 40 fixtures parse cleanly via `asterdoc.Parse`).

- **4 Arms Ready**: `A_legacy`, `B_aci_all`, `C_aci_keyword`, `D_aci_nl_router`
- **Projected Cost on `qwen/qwen4-35b-a3b` (`Darkbloom` via `provider.sort=price`)**:
  - Observed per-12-task cost: `$0.00655` (ACI) to `$0.00823` (Legacy) -> ~$0.00055–$0.00069 per task
  - Projected 4 arms × 40 tasks (160 task runs): **~$0.09–$0.12 USD** total (~60–90 minutes sequential, or faster if run with moderate task concurrency).
