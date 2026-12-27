# AsterNous Harness 内核深层架构设计（对标业界权威工程实践）

- **状态**: `v2 已落地运行 · vNext 演进定稿（2026-12-25）`
- **日期**: 2026-12-25
- **适用范围**: `AsterNous`（`pkg/model`、`pkg/tx`、`pkg/runtime`、`pkg/compaction`、`pkg/control`、`pkg/source`、`ui`）
- **核心参考来源**:
  1. **Anthropic**: *Effective context engineering for AI agents* / *Effective harnesses for long-running agents* / *Unhobbling Agent Harnesses*
  2. **Manus**: *Context Engineering for AI Agents: Lessons from Building Manus*
  3. **OpenAI**: *Harness engineering: leveraging Codex in an agent-first world* & *Codex App Server Protocol* (`thread/turn/item`)
  4. **LangChain**: *Improving Deep Agents with Harness Engineering*
  5. **Can Bölük / OMP (`can1357/oh-my-pi`) & `pi-mono`**：`InternalUrlRouter` 对称可读写 `SchemeSpec`、Hashline 编辑、Session Tree、Steering、`read-supersede`、持久化 `eval` 内核与纯循环脊柱
  6. **yetone/alma (`server-go` + `desktop-native` MyGo + 516 篇生产 Postmortem)**：游标式 `toolclear`、4 段交接单与标识符校验、Usage-Anchored 防空压决策、流式五道护栏、无向量兜底记忆、`Rearview` 封闭词表隐私足迹、MyGo `SendKey` 状态账本与 GPU 动画节拍
  7. **OpenMinis/OpenMinis**：分级循环检测（含 `repeated_validation_error`）、校准型 Outbound 上下文计量、两级 Offload-before-Compact、会话相对统一媒体 URI（`minis://`）、`ModelImageGate` 与极简 `UserAsk`（明确拒绝 GPL 传染的 iSH/PRoot 手机 Linux 沙盒）
  8. **Google A2UI 1.0 (`a2ui-project/a2ui`) & OpenAI Intelligent UI (`DIL` / `<AppBlock>`, 2026-12-18)**：验证了 BYOK 多模型笔记本不应自研私有 UI DSL 或流式 JS Reconciler；确立「原生 ```` ```asterlab ```` 块 + `eval` 出图/HTML 逃生舱 + 极简 `ask_user`」零新 DSL 聊天呈现方案

---

## 1. 权威原则对照：现状 vs 深层内核缺口

| 权威工程法则 | AsterNous 已有基础 | 当前真实深层缺口 | 目标加固方案 |
|---|---|---|---|
| **KV-Cache 前缀绝对稳定**（Manus 第一法则：缓存命中差 5×–10× 成本与延迟） | 纯 Go `runLoop` + 冷热上下文分离 | v2 期间 `compute` 膨胀至 ~75 个扁平参数、`viz` 焊入 10.8 KB / 69 组件私有 JSON Schema，冷前缀白烧 2,500+ tokens | **极简正交原语收敛**：退场 `compute` 与 `viz` 私有 DSL，静态冷前缀只放 L0 + 6 个极简原语 Schema（`read`/`edit`/`act`/`eval`/`delegate`/`ask_user`）+ L1 Skill 索引；动态状态一律 Tail Recitation |
| **实时控制流：Steering / Doom-Loop / Keep Errors**（LangChain / OMP / Manus / Alma） | `ControlPlane` + `SteeringQueue` + `DoomLoopGuard` + `BudgetGuard` | 缺少成功态复读、流式参数退化、思考链死循环、等待人工审批感知的 `watchdog`、参数校验连错打断 | Wave A 补齐五道流式护栏 + `cache_control` 严格代理自动剥离 + Gemini `thoughtSignature` 兼容 |
| **非线性会话树 Session Tree**（Pi / OMP / Codex） | `.asterlab/sessions/<sid>.jsonl` + `LoopCheckpoint` + Intent WAL | 中途压缩在取消/报错/看门狗退出路径未全量落盘，缺乏游标式 `toolclear` | Wave A 补齐压缩四件套（游标 `toolclear`、Usage-Anchored 防空压滞回、全退出路径落盘、4 段科研交接单） |
| **Trace-Driven 闭环可观测性**（LangChain / OpenAI / Alma） | `.asterlab/traces/<sid>.jsonl` + `pkg/eval/aci` 40 题基准 | 缺少端侧隐私足迹摘要与真流量缓存命中率观测 | 科研版 `Rearview` 封闭词表隐私足迹 + 基准透明 usage 统计代理 |
| **Unhobbling 减法原则 & `ModelProfile`**（Anthropic 2026） | 永不卸载硬边界 + `ModelProfile` | 强模型与本地/开源中等模型混用同一套繁重工具提示与桌面代码限制 | 拆分 **永不卸载的物理/数据硬边界**（`ExpectedHash`、`PolicyAbortOnPinned`、Intent WAL、SSRF、`ModeLab`、审批与 `ForceApproval` 门禁）与 **按模型家族切换的 `ModelProfile`**；桌面端不阉割代码执行 |
| **只读 Research Sub-Context**（Anthropic *Context Engineering*） | `delegate` 只读子循环（产物落 `agent://<id>`） | 多文件深读仍需配合 `read-supersede` 防主窗口膨胀 | 保留 `delegate` + `read-supersede` 重复读取自动裁剪 |

---

## 2. 冷热上下文架构（KV-Cache 保护 + Tail Recitation）

```text
┌─────────────────────────────────────────────────────────────────────────┐
│ COLD PREFIX (字节级永不变 · 命中 Prompt Cache)                            │
│  [1] L0 极简核心原则（< 400 tokens，无时间戳、无哈希、无文档状态）        │
│  [2] 固定 6 个极简原语 Schema：read / edit / act / eval / delegate / ask_user │
│  [3] Level 1 Skill 索引（核心 Skill 的 name + 1 句触发描述 ~320 tok）    │
├─────────────────────────────────────────────────────────────────────────┤
│ APPEND-ONLY CONVERSATION HISTORY                                        │
│  Turn 1..N（保留原始报错与已压缩摘要；游标 toolclear 仅单调前移）        │
├─────────────────────────────────────────────────────────────────────────┤
│ HOT TAIL RECITATION (仅追加在最新 User Turn 末尾的 <system-reminder>)    │
│  [4] L1 科学不变量：UserConstraint / ConfirmedDecision / RejectedOption  │
│  [5] L2 LiveDocument 状态：DiskHash / Dirty / ModeLab 提醒              │
│  [6] L3 当前光标焦点（StepID / BlockID / Active View）                   │
└─────────────────────────────────────────────────────────────────────────┘
```

### `pkg/model` Prompt Caching 契约扩展
- `DialectAnthropic`：在 System 前缀最后一块与最后一轮工具定义自动附加 `cache_control: {"type": "ephemeral"}`，解析 `cache_read_input_tokens` / `cache_creation_input_tokens`；遇严格中转站 4xx / 200 SSE 首帧报错时按 `(endpoint, model)` 自动降级剥离。
- `DialectOpenAI`：支持 `prompt_cache_key`（按 `session_id` 稳定路由），解析 `usage.prompt_tokens_details.cached_tokens`。
- `DialectGemini`：完整透传 `thoughtSignature` 与缓存统计。
- `schema.TokenUsage` 统一暴露 `CachedInputTokens`，写入 Trace 用于实测缓存命中率。

---

## 3. 实时控制面、Event Bus 与中间件管线（`pkg/runtime`）

### 3.1 统一流式事件总线（对齐 Codex App Server `thread/turn/item`）
MyGo 桌面/移动五端 UI 统一订阅强类型 `HarnessEvent`：
- `TurnStarted` / `TurnCompleted` / `TurnCancelled`
- `TextDelta` / `ThinkingDelta`
- `ToolStarted` / `ToolResult`（含 `SourceID`、是否溢出、`IsError`）
- `ApprovalRequired`（携带 `DiffPreview`、`ExpectedHash`、`InterruptID`）
- `UserQuestionRequired`（`ask_user` 极简结构化提问卡）
- `ContextCompacted` / `BudgetWarning` / `DoomLoopTriggered`

### 3.2 确定性运行时护栏
1. **Steering Queue**：用户在中途发送新指令时，写入线程安全队列；Harness 在当前工具执行边界通过 `runLoop` 抢占/折叠下一轮输入，不损坏工具调用配对。
2. **Doom-Loop & 分级循环熔断**：同时覆盖连续报错（`DoomLoopGuard`）、成功态复读（`repeatcall`）、连续 3 次参数校验错（`repeated_validation_error`）、流式参数周期退化（`runaway`）与思考链死循环（`reasoningloop`）。
3. **Keep Errors in Context**：工具报错返回精简、可操作的原始错误（例如锚点漂移、锁孔拦截、缺必填项），不静默吞错。
4. **Budget Guard & UserWait-Aware Watchdog**：单次 Run 最大 Tool 步数与 Token 阈值；双层静默看门狗在等待人工审批或 `ask_user` 回复期间自动暂停计时。

---

## 4. 三层分离持久化模型（`pkg/tx`）

| 存储位置 | 职责 | 格式与语义 |
|---|---|---|
| `.asterlab/sessions/<session_id>.jsonl` | **非线性 Session Tree** | Append-Only JSONL；每条含 `entry_id`、`parent_id`、`kind`（`user`/`assistant`/`tool`/`compaction`/`branch_summary`/`doc_snapshot`）、`doc_hash`；支持 Branch 与 Rewind |
| `.asterlab/sessions/checkpoints/<cp_id>.json` | **纯 Go `LoopCheckpoint`** | 原子写入的 JSON 断点，用于审批/`ask_user` 挂起与进程重启恢复 |
| `.asterlab/tx/wal.jsonl` | **文档修改 Intent WAL** | 两阶段 `PENDING -> WriteFileAtomic -> COMMITTED`，独立于 `.asterlab/cache/` |
| `.asterlab/traces/<session_id>.jsonl` | **观测与归因轨迹** | 记录每 Turn 延迟、Cached Tokens、工具耗时、报错码与审批结果，喂给 `pkg/eval` |

---

## 5. Unhobbling 边界与 `ModelProfile`

- **永不卸载的硬边界**（与模型强弱无关）：
  1. `AsterCore/scimath` & `SciGraph` 量纲守恒与物理校验（随 `docengine` 写入自动生效）；
  2. `pkg/tx` `ExpectedHash` + `LiveDocument.Dirty` + `PolicyAbortOnPinned` + `ModeLab` 写保护 + Intent WAL；
  3. `pkg/source` SSRF 防护、假 PDF 拦截、`VaultRoot` 路径 containment；
  4. 统一 `ApprovalMode` 审批门禁（`AskEveryTime` / `SessionSmart` / `AutoEdit`）。
- **按 `ModelProfile` 可开关的能力脚手架**：
  - `ThinkingEffort`（`off | low | medium | high`）
  - `CompactThresholdRatio`（如小窗口模型 `0.65`，百万上下文模型 `0.82`）
  - `InjectStepReminder`（强推理模型关闭冗余步骤提示，避免 Unhobbling 反噬）

---

## 6. 只读 Research Sub-Context（`delegate`）

当主会话需要同时检索/精读多篇文献、试剂说明书或跨多份 Vault 笔记汇总时，主 Agent 通过 `delegate` 启动一个 **无 `edit` 权限的只读子循环**（复用 `runLoop`，仅挂载 `read` 与独立临时上下文窗口）：
- 子上下文内部消化 JATS XML 全文、网页、PDF 与多份实验文档；
- 完成后将结构化产物持久化在 `agent://<id>`，主会话只消费高信噪比摘要与 `EvidenceRef`（`source://ref-xxx` + DOI/PMID + 逐字引文），从源头避免 Context Rot。

---

## 7. 当前基线（v2）与 Harness vNext 最终架构定稿（2026-12-25）

### 7.1 产品哲学与 Harness 定位（第一原则）
- **AsterLab 是「后端语义连通的科研笔记本」，不是强迫用户走四阶段流程的 LIMS**：用户按自然白纸 Markdown（`# / ## / ### / ####`）自由记录，后端通过 `SciGraph`、`docengine`、`VaultIndex` 与 **Tier-1 KB 级纯 Go 微模型家族**（`heading-kb` 10 KB、`reagent-kb` 19 KB、`ingest-classifier`、`sop-kb` + 原生 OCR、`labguide`）静默连起语义；严禁强加用户行为。
- **「Harness 管理数据，后端存在工具来计算」**：Harness 的职责是读写并操控整个语义笔记本的数据与状态，绝不再为每种湿实验公式/换算（预混液、离心机、稀释、铺板、标曲……）单独造臃肿的 LLM 工具 Schema；文档内响应式计算由后端 `docengine`/`SciGraph` 在写入时自动重算回传，开放算账/数据分析/作图统一交给 `eval`。
- **绝不为了软件定位而弱化桌面端 Harness**：桌面端拥有与顶级 Coding Agent 同等不打折的代码/脚本执行上限，同时天然长在 AsterLab 的语义内核与全软件操控总线之上；移动端按物理形态自然差异化。

### 7.2 当前代码基线（`AsterNous @ 90a73be`）与收敛目标
- **已落地底座**：`pkg/runtime/loop.go` 纯 Go 无 Eino `runLoop`（并发只读批次 + 串行写中间件 + 纯 JSON `LoopCheckpoint` + 真回合内 `SteeringQueue.Drain()` + 写后自动附带 `SciGraph` 诊断）、19.12 KB `reagent-kb-v1.0.0` + 厂商适配器、22 家已验证 Provider、独立根层 `/login` 与 `/model` 浮层。
- **v2 暴露出的待清包袱**：
  1. `compute` 单个工具堆积了 ~75 个扁平参数，既增加 LLM 填错负担（易触发反复校验错），又让后端每添一种换算都要同步维护工具 Schema，违背 Core Cap Rule；
  2. `viz` 将 248 行 / 10.8 KB 的 69 组件私有 JSON DSL Schema 焊死在冷前缀中，B5 实测中 B/C/D 臂 **0 次调用**、A 臂调用 24 次失败率 **>54%**（连续 `VIZ_BINDING_ERROR`）；
  3. `edit` 目前仅覆盖单文档与 `ledger://current`，尚未按 OMP 风格覆盖全软件子系统写入与操控。

### 7.3 工具层终局收敛：正交「6 极简原语」与全软件统一控制面

正式退场 75 参数 `compute`、独立 `calc` 与 69 组件 `viz` 私有 DSL 工具，顶层工具永久锁定为 **6 个正交极简原语**（`read` / `edit` / `act` / `eval` / `delegate` / `ask_user`）：

| # | 原语 | 定位与核心能力 | 关键边界与内核契约 |
|---|---|---|---|
| **1** | **`read(uri)`** | **纯 URL 只读查询与渐进式发现**：统一读全软件语义资源与外部知识（`asterml://`、`vault://`、`vivarium://`、`pantry://`、`calendar://`、`timer://`、`run://`、`labguide://`、`gallery://`、`krt://`、`ui://`、`app://`、`cfg://`、`help://actions[/<domain>]`、`reagent://`、`source://`、`doi/pmid/pmc://`、`skill://`、`agent://`、`mcp://`、`cmd://`、`scheme://index`） | 由 `pkg/host/uri.go` 的 **`ParsedURI`** + **`ParseWorkspaceURI`** 统一解析 5 种选择器（`collection` / `single` / `subresource` 含切片展开如 `animals/1,2,4`、`slots/A1..A6` / `multi_id` / `selection`）与过滤微语法（OR `a,b`、NOT `!x`、区间 `min-max`/`a..b`、比较符 `>=`/`<=`/`>`/`<`/`!=`、`min_*`/`max_*`、默认 `limit=30`），共享 `MatchFilter` / `MatchStringFilter` / `MatchFloatFilter` 并 100% 兼容历史别名；支持 `read-supersede` 重读裁剪 |
| **2** | **`edit(uri, ...)`** | **纯 `.md` 科学笔记（唯一格式）与 `ledger://` 原子编辑**：结构化块增改、锚点替换与 `docengine` 事务（含 `TogglePinned` / `RebindTargetScope` / `Undo`） | 走 `HarnessGate` + `ExpectedHash` + `PolicyAbortOnPinned` + `ModeLab` + Intent WAL，写后由后端 `docengine`/`SciGraph` 自动重算并回传诊断；对遗留非文档 `WorkspaceMutateHost` URI 保留 100% 向后兼容转发 |
| **3** | **`act(action, target, params)`** | **领域级全软件操控原语**：覆盖 10 域 67 个真实用户动作（`vivarium` 12、`pantry` 14、`calendar` 4、`gallery` 4、`krt` 4、`timer` 5、`run` 4、`vault` 10、`ui` 9、`cfg` 1），由 `read("help://actions[/<domain>]")` 渐进式披露 | 经 `pkg/host/host.go` 的可选扩展接口 **`WorkspaceActionHost`**（`PrepareWorkspaceAction` / `CommitWorkspaceAction` + 纯 JSON `ActionRequest` / `WorkspaceEditPrepared` / `WorkspaceEditResult`）执行；由 `pkg/runtime/tool_act.go` 的 **`ActionRegistry`** 校验动作（拼错返回自愈式同域动作列表）并分级管控 `WriteTierAuto` vs `WriteTierApproval`；**`run.unblind` 与 `vault.seal` 设置 `PendingWrite.ForceApproval = true`**，在 `executeSingleTool` 中无视 `ApprovalAutoEdit`/`ApprovalSessionSmart` 强制挂起人工审批；`LoopCheckpoint` 持久化 `PreparedAction` 以支持跨重启恢复 |
| **4** | **`eval`** | **统一计算、数据分析、表格清洗、批量处理与出图**（取代 `compute` 与 `calc`） | **桌面端**：绝不阉割！直接开放用户电脑原生能力（Python / R / Shell，走统一 `ApprovalMode` 审批，不设“默认关闭”或繁琐档位切换）；仅在裸机完全未装 Python 时自动无缝回落内置纯 Go ES6 JS（`goja`，MIT，限步限内存），保证基础算账与 CSV 整理永不罢工；后端 `AsterCore` 确定性算法按需经 `asterlab` CLI 或轻桥接供脚本调用。<br>**手机端**：自然差异化，仅保留轻量纯 Go 内置 `eval`（`goja`），坚决拒绝 GPL 传染的 iSH/PRoot，暂不做跨设备 LAN 算力委派 |
| **5** | **`delegate`** | 只读子循环，复用 `runLoop`，用于多篇文献精读与跨多文件汇总 | 仅暴露 `read`，产物落 `agent://<id>` |
| **6** | **`ask_user`** | 极简结构化提问卡（对标 Alma `user-question` / OpenMinis `UserAsk` / OMP `ask`） | 仅支持单选 / 多选 / 极短文本或数值输入（~15 行 Schema），用于候选试剂确认、方案分叉选择、缺参补齐 |

### 7.4 聊天呈现与动态渲染定稿（零新 DSL 三件套）

经系统调研 Google A2UI 1.0（Express DSL）与 OpenAI Intelligent UI（后训练 GPT-6 写 `DIL` + 服务端实时编译器 + 沙盒 JS Worker Reconciler + `<AppBlock>` HTML 逃生舱），结合 AsterLab 为 BYOK 多模型、无 WebView MyGo 本地笔记本的架构现实，明确拍板：
- **明确不做**：下线 69 组件私有 JSON `viz` 工具；**不做 Google A2UI Express DSL（含 DSL + `.md` 拼接层）**；**不做 OpenAI `DIL` 流式编译器与 JS Reconciler**（避免高昂工程复杂度与 `__dilSafe` 静默吞错污染科研数据）。
- **聊天呈现收敛为「零新 DSL 多格式管线」（详见 `AsterCore/docs/asterviz-next-rfc.md` v3 & `03-frontend-ui-architecture.md`）**：借鉴 `stencil-hq/tern` 的「Markdown 围栏升级原生图框（源码切换 / 复制 / 放大 / 流式保护 / 解析失败自动退回代码块）+ 侧通道媒体路径节点」范式，直接落在 `mygo@v1.0.0-beta.14` 的 `ui/markdown.Options` 上：
  1. **原生 ```` ```asterlab ```` 块与科研多格式围栏**：模型在正文直接输出 ```` ```asterlab ````（复用 `AsterCore/vizui` 原生渲染为可预览科学卡片，支持一键插入当前笔记，人机同源、零新语法、计算走确定性 `SciGraph`/`scimath`）、```` ```svg ````（原生矢量示意图 + 暗亮底板适配 + 灯箱放大，覆盖未预设示意图）、LaTeX 公式、```` ```diff ````、```` ```csv ````/```` ```tsv ```` 表格、Obsidian `> [!NOTE]` Callout 与 `doi://`/`pmid://`/`vault://` 悬停证据芯片（**明确不引入** 3D/音视频/TikZ/WebView/非标准 `:::tabs` 膨胀项）；
  2. **侧通道媒体 & 定制交互逃生舱**：`eval` / `read` 产出的 **PNG / SVG** 通过会话相对媒体 URI（`Options.LoadImage`）原位内联显示（支持一键归档 `./assets/`，不把 Base64 塞入上下文）；极少数需要高自由度自定义交互小工具时，桌面端 `eval` 输出注入 AsterLab 主题 CSS 变量的自包含单文件 **`.html`**，点一下用系统浏览器打开（零 WebView 侵入 MyGo）；
  3. **极简 `ask_user` 卡片**：承接全部轻量点选、确认与参数补填交互。

### 7.5 Harness vNext 分波实施清单（对标 Alma & OpenMinis 精挑细选，坚持零膨胀）

1. **Wave A（P0 · 运行时稳定底座 + 6 极简原语收敛，最高优先级）**：
   - **压缩四件套（`pkg/compaction` + `pkg/runtime/session.go`）**：
     - 游标式旧工具输出归档清理（`toolclear`）：先于摘要把最新 3 条之外 `> 600` 字符的旧 `read` 输出落盘并替换为单行归档指针，固定 `toolOutputsClearedThrough` 游标保 KV-Cache 前缀稳定；
     - **校准型 Outbound 上下文计量 + Usage-Anchored 防空压滞回状态机**：结合 OpenMinis 按模型校准系数与 Alma 真实 `PromptTokens` 锚点，收益不足时暂停至再增长 `min(50k, 10% window)` 再重武装；
     - **全退出路径落盘中途压缩**：正常完成、用户停止、看门狗中止、报错、中途插话均持久化已发生的回合内压缩（清理逻辑不复用已取消 turn `ctx`）；
     - **科研版 4 段交接单**（`## Active work` 置顶 → `## Constraints` → `## Decisions` 含 `✗ 勿重试` → `## Context`）+ **仅针对标识符（DOI/PMID/货号/浓度/BlockID）逐字校验** + 压缩后首次生成隐式 `<system-reminder>` 恢复提示。
   - **五道流式护栏（`pkg/control` + `pkg/runtime/loop.go` + `pkg/model`）**：
     - 双层静默看门狗 `watchdog`（`streamMs`/`toolMs`/`chattyMs` 死链检测，**SSE keepalive 绝不重置主超时**，且**等待审批 / `ask_user` 期间暂停计时**）；
     - 成功态复读熔断 `repeatcall`（剥离 `*Ms`/`*At` 后比对 `(tool, args, state, output)`）+ **OpenMinis `repeated_validation_error`**（同一工具连续 3 次参数校验错即打断纠偏）；
     - 流式工具参数退化掐断 `runaway`（末尾 16 KB 周期 ≤ 256 复读立即截断并纠偏）；
     - 思考链死循环熔断 `reasoningloop`（32 KB 内 200B 精确重复 ≥ 4 次且跨度 ≥ 4 KB）；
     - `cache_control` 严格中转站 4xx / 200 SSE 首帧报错自动降级剥离 + Gemini `thoughtSignature` 兼容。
   - **工具层瘦身与 Read/Edit/Act 统一层**：下线 75 参 `compute` 与 10.8 KB `viz` 工具，落地 6 原语 `read`（`pkg/host/uri.go` `ParsedURI` + `help://actions`）/ `edit`（纯 `.md` 唯一科学笔记格式与兼容转发）/ `act`（`WorkspaceActionHost` + 67 动作 `ActionRegistry` + `ForceApproval`）/ `eval`（桌面原生 + 无 Python `goja` 兜底；手机纯 Go `goja`）/ `delegate` / `ask_user` + 聊天区 ```` ```asterlab ```` 原位渲染与媒体内联。
2. **Wave B（P1 · 全软件 `WorkspaceBus` + MyGo 聊天体验与隐私可观测性）**：
   - 在 `AsterLab/prototypes/mygo-run/internal/nousadapter` 落地 1 条 `WorkspaceBus` + N 个可插拔 `DomainAdapter`，67/67 动作全直连真实存储（零影子文件）并由契约测试强校验；
   - **`AsterNous/ui`**：引入 Alma 同源 MyGo 经验——`SendKey` 统一消息身份与 Tombstone 合并账本、首字静默 10 秒计时器（`思考中… 24s · 约 XXK tokens`）、MyGo 小动画 30fps 统一节拍防止长期锁住 GPU 显存；
   - **科研版 `Rearview` 隐私足迹账本**：封闭词表（`turn>read>eval!>edit ✓`）+ 只降不升诚实回执（`✓/?/!`）+ 分钟级时间 + 零自动上传，对接脱敏诊断包；
   - **会话相对统一媒体 URI**（借鉴 `minis://`）+ `ModelImageGate`（EXIF 纠偏 / 尺寸与 MIME 统一门禁）。
3. **Wave C（P2 · 可选 `ToolModel` 与 Vault 原生跨实验记忆）**：
   - 可选 `ToolModel` 槽位（带独立超时，未配置时回退主模型）承接记忆提取、标题与 SOP/Skill 提炼；
   - **Vault 原生跨实验记忆（绝不强绑 Embedding）**：存为明文 JSONL/Markdown 随 LAN Sync 同步，无向量模型时直复用 `AsterLab` 0.025 ms 中英文 N-gram 索引兜底。

