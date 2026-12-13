# AsterLab Scientific Experience RC1 — Audit & GitHub Delivery Index

**Date**: 2026-12-13  
**Scope**: Cross-repository RC1 readiness audit across `AsterCore`, `AsterUI`, `AsterNous`, and `AsterLab`.

---

## 1. Repository & Dependency Hygiene Audit

| Repository | Branch / Tag | Role | Key Hygiene / Boundary Checks |
|---|---|---|---|
| **`LLLin000/AsterCore`** | `main` (`vizui/v0.7.1`) | Pure-Go scientific kernel (`asterdoc`, `astercmd`, `asterviz`, `scimath`, `schedule`, `analysis`, `vault`) + shared `vizui` renderer | Root `go.mod` depends ONLY on `gopkg.in/yaml.v3 v3.0.1`; `vizui/go.mod` has **0 `replace` directives**; `CGO_ENABLED=0 go vet ./... && go test -count=1 ./...` passes across all 8 root packages + `vizui`. |
| **`LLLin000/AsterUI`** | `main` | Native MyGo 1.0 design system, tokens, icons, agent UI toolkit | Pure UI library with zero scientific business logic. |
| **`LLLin000/AsterNous`** | `main` | Embeddable Pure-Go Scientific Design Harness + `ui/` adapter | Root `go.mod` has **0 UI dependencies** (`AsterCore` + `eino`); `go vet ./... && go test -count=1 ./...` passes across all 14 root test packages + `ui/`. |
| **`LLLin000/AsterLab`** | `feat/asternous-integration` | Desktop/Mobile scientific workbench integrating `AsterCore`, `AsterUI`, `AsterNous` | Real `nousadapter.LiveController`, `OnNousInsertAsterML`, `ModeLab` shield verified by `TestRC1WorkbenchClosedLoop`; `python scripts/ci/check_ui_hygiene.py` passes with **0 violations in active UI packages**. |

---

## 2. Core RC1 Deliverables

1. **Single Source of Truth Capability Exposure**:
   - `AsterCore/asterviz/catalog.go`: `BuiltinCapabilityCatalog()`, `InteractiveSceneJSONSchema()`, `ValidateSceneSpecStrict()`, `ValidateComposedScene()` (render-parity validation against real `vizui` projection resolvers).
   - `AsterNous/pkg/runtime/tools.go`: `VizTool.Info()` generated directly from `asterviz.InteractiveSceneJSONSchema()` (no hand-maintained duplicate catalog/schema), returning `VIZ_SCHEMA_ERROR` / `VIZ_BINDING_ERROR` for LLM self-repair.
2. **Unified Geometry Scale & Nested Human Co-authoring**:
   - `AsterCore/asterviz/geometry.go` & `AsterCore/vizui/geometry_canvas.go`: unified `GeometryViewport` (`schematic` vs `quantitative` physical scale + pixel-exact anchors + live `$state` / `$derived` bindings).
   - `AsterCore/vizui/coauthor_editor.go`: recursive nested node selection, inline text edit, catalog `+ Insert`, data binding switcher, `UndoEdit`/`RedoEdit`, and `OnSceneMutated` persistence.
3. **Scientific Design Ledger (`ledger://`) & Search Resilience**:
   - `AsterNous/pkg/runtime/workspace.go`, `pkg/runtime/tools.go`, `pkg/control/events.go`, `ui/chat_view.go`: 8-state `WorkspaceLedger`, `ledger://current` read/edit, `EventLedgerUpdated`, collapsible Design Ledger strip, `BudgetGuard.ResetTurnSteps()`, and `handleLitSearch` fallback chain (`Europe PMC -> OpenAlex -> Crossref -> Exa`).
4. **Live Evaluation & RFC Audit Reports**:
   - Live LLM Telemetry & Visual Audit: [`docs/rc1-evaluation-report.md`](rc1-evaluation-report.md)
   - Scientific Harness RFC Audit: [`docs/rc1-rfc-audit.md`](rc1-rfc-audit.md)
   - Live Eval Suite: [`pkg/eval/rc1_live_eval_test.go`](../pkg/eval/rc1_live_eval_test.go)

---

## 3. Security & Secret Scan Verification

- All repositories, `docs/`, and exported scene JSON artifacts were scanned for common provider API key and personal access token prefixes with **0 matches** (`SECRET_SCAN_EXIT=1`).
- API keys in `AsterNous/ui` remain write-only in memory (`ChatStore.SetAPIKey`) or in-memory env fallback (`ASTERNOUS_API_KEY`, `OPENROUTER_API_KEY`, `DEEPSEEK_API_KEY`, `OPENAI_API_KEY`), never persisted to settings files.
