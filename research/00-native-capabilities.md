# G0 · AsterLab 原生能力审计与事务/渲染基线

- **状态**: `[已实现]` 代码审计基线（Research Gate Round 2 · 未批准生产修改）
- **日期**: 2026-12-13
- **审计工作区**: `D:\L\AI\Cindy\CellPlanner-ProductStudy\cellplanner-replica`
- **分支 / HEAD**: `chore/mygo-v1-migration` @ `b3d2904`
- **工具链**: `go version go1.27.3 windows/amd64` · `github.com/egoist/mygo v1.0.0-beta.4` · `github.com/LLLin000/AsterUI v0.0.0-20261208031404-9426a2a6a711`

---

## 1. RFC 假设与仓库真实状态的校准

| 维度 | 原 RFC 假设 | 仓库真实状态（`b3d2904`） | 状态标签 |
|---|---|---|---|
| **核心语言与真源** | 猜测仍存在 Rust Core / SQLite `records` / `Runs.dll` | 已按 [ADR-0002](../docs/adr/0002-asterml-vault-pure-go-core.md) 与 [ADR-0003](../docs/adr/0003-vault-run-ledger-and-scigraph-continuity.md) **全面 Pure-Go 化**。`.asterml` 本地 Vault 是唯一事实源（SSOT）；一文件对应一次实验档案；`.asterlab/cache/index.json` 为可丢弃重建加速缓存 | `[已实现]` |
| **命令总线与 CLI** | 担心 GUI 回调（`OnUpdateModule` 等）与 CLI 分裂 | 桌面 UI、移动端与 [`cmd/asterlab`](../prototypes/mygo-run/cmd/asterlab/main.go) 共用 [`internal/astercmd`](../prototypes/mygo-run/internal/astercmd/registry.go) 语义命令总线（带 `ExpectedHash`、`IdempotencyKey`、`ClientRef`、`ModeLab` 写守卫） | `[已实现]` |
| **科学引擎** | 需盘点上下文与时间能力 | 已有 [`SciGraph`](../prototypes/mygo-run/internal/asterdoc/scigraph.go)、[`ProjectSchedule`](../prototypes/mygo-run/internal/asterdoc/schedule.go)、[`scimath`](../prototypes/mygo-run/internal/scimath/units.go)、[`AssessDocument`](../prototypes/mygo-run/internal/astercore/diagnostic.go)、[`DiagnoseDocument`](../prototypes/mygo-run/internal/asterdoc/readiness.go)（`SCI-01..07`） | `[已实现]` |
| **五端构建流水线** | 待核验移动端真实构建能力 | [`.github/workflows/release.yml`](../.github/workflows/release.yml) 已包含 Windows/macOS/Linux + Android (`.apk`/`.aab`) + iOS unsigned (`.ipa`) 构建；[`mygo.json`](../prototypes/mygo-run/mygo.json) 配置了 iOS 17+ / Android minSdk 26 与相机/相册权限 | `[已实现]`（真机 Harness 运行 `[尚未验证]`） |
| **动态科学 UI** | 待核验 AsterViz/SEP 是否可用 | `internal/asterviz` + `internal/manuscript` 已实现 Level 1–3 投影及 1 个 Level 4 单场景（PBS 稀释），但**尚未支持通用声明式交互状态绑定** | `[部分支持]` |
| **内置 AI / Harness** | 待核验现有模型能力 | 仅有 Windows-only 离线 INT8 ONNX 行级路由器（`internal/nlengine`）与实验性 `QueryJevDecisionAsync`；无内置多轮对话、LLM Provider 抽象、持久会话或外部知识检索 | `[缺失]` |

---

## 2. 核心包真实能力清单（逐项核验）

### 2.1 `internal/astercmd`（语义命令总线）
- **源码**: [`registry.go`](../prototypes/mygo-run/internal/astercmd/registry.go), [`executor.go`](../prototypes/mygo-run/internal/astercmd/executor.go)
- **能力** `[已实现]`:
  - `DefaultRegistry()` 注册了覆盖 `insert` / `step` / `relation` / `lab` / `edit` 的闭环命令，含 `AllowInLab` 权限标记与 `InputSchema`。
  - `ExecuteBatch(source, BatchRequest)` 支持 `PreviewOnly` 干跑、`ExpectedHash`（SHA-256 乐观锁）、`ClientRef` 批内引用解析、`ModeLab` 写守卫。
  - `ExecuteBatchOnFile(absPath, journalPath, req)` 通过 `asterdoc.WriteFileAtomic` 原子落盘并记录幂等回执。
- **缺口** `[部分支持]`: 见第 4 节事务与持久性裂缝。

### 2.2 `internal/asterdoc` & `internal/astercore`（解析、SciGraph、调度与诊断）
- **源码**: [`asterdoc.go`](../prototypes/mygo-run/internal/asterdoc/asterdoc.go), [`scigraph.go`](../prototypes/mygo-run/internal/asterdoc/scigraph.go), [`schedule.go`](../prototypes/mygo-run/internal/asterdoc/schedule.go), [`readiness.go`](../prototypes/mygo-run/internal/asterdoc/readiness.go), [`diagnostic.go`](../prototypes/mygo-run/internal/astercore/diagnostic.go), [`analyze.go`](../prototypes/mygo-run/internal/astercore/analyze.go)
- **能力** `[已实现]`:
  - `BuildSciGraph(doc)` 编译单文档科学网络（`SciContainer`、`SciUnit`、`BiologicalUnit`、`SciGroup`、`SciReagent`、`SciAnchor`、`SciCalcOutput`），并提供 `ContextAt(offset)` 与 `CompactSummary(offset)`。
  - `ProjectSchedule` & `PreviewReschedule` 严格区分 `PlannedAt` / `ActualAt` / `ForecastAt` 与正交维度 `ActionKind` / `TimeConstraint` / `StepStatus`。
  - `AssessDocument` 分级输出 `blocking` / `needs_confirmation` / `advisory`（遵守 `freeform-first` 与 100%-certain-only 阻断原则）。
  - `AnalyzeDocument` 执行确定性 CCK-8 / RT-qPCR ΔΔCq / 描述统计投影。

### 2.3 `internal/scimath`（单位与公式引擎）
- **源码**: [`units.go`](../prototypes/mygo-run/internal/scimath/units.go), [`expr.go`](../prototypes/mygo-run/internal/scimath/expr.go)
- **能力** `[已实现]`: `DimensionOf`、`Convert`（体积/质量/质量浓度/摩尔浓度/时间）、`ConvertConcWithMW`（基于 `MW` 桥接质量浓度与摩尔浓度）、LaTeX 与四则 AST 解析求值。
- **关键缺口** `[缺失]`:
  - `expr.go` 当前是**无量纲 `float64` 标量求值**，不追踪变量与中间结果的物理单位。若在 AsterViz 中直接组合 `V_1 = C_2 * V_2 / C_1`（如 `10 mg/mL` 与 `50 ug/mL` 混用）或 `V_solvent = V_2 - V_1`（`4.5 mL - 22.5 uL`），纯 AST 求值不会自动对齐量纲，**升级为 Quantity-Aware Evaluator 是 Level 4 动态计算的前置条件**。

### 2.4 `internal/asterviz` & `internal/manuscript`（动态科学可视化与手稿）
- **源码**: [`declarative.go`](../prototypes/mygo-run/internal/asterviz/declarative.go), [`scene.go`](../prototypes/mygo-run/internal/asterviz/scene.go), [`resolver.go`](../prototypes/mygo-run/internal/asterviz/resolver.go), [`renderer_mygo.go`](../prototypes/mygo-run/internal/asterviz/renderer_mygo.go), [`human_scene_controls.go`](../prototypes/mygo-run/internal/asterviz/human_scene_controls.go), [`composition.go`](../prototypes/mygo-run/internal/manuscript/composition.go), [`projection.go`](../prototypes/mygo-run/internal/manuscript/projection.go), [`asterviz_bridge.go`](../prototypes/mygo-run/internal/manuscript/asterviz_bridge.go)
- **能力** `[已实现]`:
  - Level 1–3 视觉原语（容器、孔板、数据图、时间轴、比例条、浓度梯队）、`Sequence`/`Parallel`/`Association`/`Alignment` 编排、`Micro`/`Compact`/`Body`/`Operate` 4 级语义缩放。
  - `ParseDeclarativeScene` / `ParseDeclarativeSceneStrict` 白名单校验（64 节点上限、XSS 过滤、`SafeFallbackSceneSpec`）+ `HumanSceneController`。
  - `RenderCalculatorVerticalSlice` 实现了 **PBS 稀释单场景**的垂直切片交互。
- **关键缺口（距 Level 4 通用交互工作台）** `[部分支持]` / `[缺失]`:
  1. `declarative.go` 的 `allowedBindTargets` 仅硬编码 7 个固定键（`stock_ml`, `pipette_ul`, `total_ml`, `deviation_h`, `group_filter`, `metric_view`）及 `module:<id>.<field>` / `well:<id>`，**缺少通用输入变量（`inputs`）+ `scimath` 派生表达式（`derived`）+ 跨组件状态绑定**。
  2. **缺少通用声明式交互渲染器**：`RenderCalculatorVerticalSlice` 绑定了 Go 结构体 `DilutionParams`，无法直接渲染 LLM 临时组合的任意计算/孔板/日程交互图版。
  3. **入文档转换是降级实现**：[`seh_vertical_slice_test.go:915-925`](../prototypes/mygo-run/seh_vertical_slice_test.go#L915-L925) 将编辑后的场景 JSON 直接塞入 `prose` 块，而非编译为标准 `group_table` + `plate` + `calculator` 模块。

### 2.5 `internal/vault`、`internal/syncengine`、`internal/nlengine`、`internal/state`、`cmd/asterlab`
- `internal/vault` (`live_doc.go`, `index.go`, `vault.go`) `[已实现]`: `LiveDocument` 100 步 Undo/Redo 与原子写盘；`VaultIndex` 增量索引、今日四分区议程、Pantry/Vivarium 反查。
- `internal/syncengine` (`sync.go`, `manifest.go`, `webdav.go`, `onedrive.go`, `gdrive.go`) `[已实现]`: `.asterlab/sync-manifest.json` 驱动的多后端同步、冲突副本保留（`.sync-conflict-*`）与大图预览按需拉取。
- `internal/nlengine` (`ort_windows.go`, `ort_other.go`) `[部分支持]`: 离线 INT8 ONNX 仅在 Windows 启用，非 Windows（Linux/macOS/Android/iOS）为错误桩。
- `internal/state/deeplink.go` `[已实现]`: 解析 `asterlab://run/...`、`asterlab://open?...`、`asterlab://pantry?...`。
- `cmd/asterlab/main.go` `[已实现]`: 暴露 `tools`、`cmd.list`、`cmd.describe`、`vault.*`、`asterdoc.*` 等 16 个无头 JSON 子命令（固定退出码 0/2/3/4/5）。

---

## 3. R0.4 启发式与正则路径分类审计

| 代码位置 | 当前逻辑 | 分类判定 | 处置建议 |
|---|---|---|---|
| `internal/asterdoc/nl_suggest.go` (`ExpandCompactSlot`) / `plate_layout.go` / `scimath` | 确定性单位换算、公式展开、按行/列排孔、Zone AST 门禁 | **合法确定性语法/布局算法** | **保留**，作为无模型原生基石与 Harness 工具后端 |
| `internal/asterdoc/nl_suggest.go` (`localRouteSentence`, `extractMultiReagentMixSuggestion`, `isMultiParamConditionSentence`) | 正则识别“稀释/交替/孔板/PCR”句式，作为无 ONNX/无云模型时的 `Alt+Hover` 兜底 | **离线兜底启发式** | **冻结不扩**，仅作无网兜底；复杂语义理解交给 Scientific Harness |
| `internal/asterdoc/readiness.go:220,418,671` (`reProseStatClaim`, `reProseWellCount`) | 用正则扫描自由正文中的“显著/协同”报 `SCI-05`，或从正文猜“每组 N 孔”报 `SCI-01` | **开放语义推测（易误报）** | **建议迁移**：从静态强制诊断逐步让位给按需触发的 Harness `Design Critique` Skill |

---

## 4. R5.1 事务边界与持久性源码级裂缝（已核验）

1. **幂等账本放在可丢弃缓存目录**：`cmd/asterlab/main.go:513` 将 `cmd-journal.json` 存放在 `.asterlab/cache/cmd-journal.json`，且 `saveJournal`（`executor.go:885`）截断仅保留 200 条。但 `.asterlab/cache/` 按 ADR-0002 / `beta-scope.md` 属于可随时删除重建的目录，清理缓存或跨端同步后会丢失幂等记录。
2. **写盘与记账之间的崩溃窗口**：`ExecuteBatchOnFile`（`executor.go:850-857`）先执行 `WriteFileAtomic` 覆盖 `.asterml`，后写 `cmd-journal.json`。若在两步之间崩溃，磁盘已变更而 Journal 无记录；若重试方未带 `ExpectedHash` 将导致重复执行。
3. **`LiveDocument` 脏缓冲区与磁盘 `doc_hash` 割裂**：`ApplySourceDraft`（`live_doc.go:178-195`）在中间语法不合法时跳过 `writeLocked()` 仅置 `ld.Dirty = true`，导致内存源码与磁盘版本不一致；`ReloadIfExternalChanged`（`live_doc.go:253`）仅用 `ModTime` 而非 SHA-256 判重。
4. **部分提案确认的 `ClientRef` 依赖断裂风险**：若 UI 允许在单条包含 `ClientRef`（如先建组再分孔）的 `BatchRequest` 中局部勾选取消前置操作，将导致后续引用失败——确认粒度必须是独立事务单元。
