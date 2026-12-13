# AsterNous Harness 内核深层架构设计（对标业界权威工程实践）

- **状态**: `设计定稿待评审 [设计提议]`
- **日期**: 2026-12-13
- **适用范围**: `D:\L\AI\AsterNous`（`pkg/model`、`pkg/tx`、`pkg/runtime`、`pkg/compaction`）
- **核心参考来源**:
  1. **Anthropic**: *Effective context engineering for AI agents* / *Effective harnesses for long-running agents* / *Unhobbling Agent Harnesses*
  2. **Manus**: *Context Engineering for AI Agents: Lessons from Building Manus*
  3. **OpenAI**: *Harness engineering: leveraging Codex in an agent-first world* & *Codex App Server Protocol* (`thread/turn/item`)
  4. **LangChain**: *Improving Deep Agents with Harness Engineering*
  5. **Can Bölük / OMP**: *The Harness Problem*（Hashline 编辑、Session Tree、Steering、Compaction）

---

## 1. 权威原则对照：现状 vs 深层内核缺口

| 权威工程法则 | AsterNous 已有基础 | 当前真实深层缺口 | 目标加固方案 |
|---|---|---|---|
| **KV-Cache 前缀绝对稳定**（Manus 第一法则：缓存命中差 5×–10× 成本与延迟） | 固定 4 正交原语 (`read`/`edit`/`calc`/`viz`) | `pkg/runtime/workspace.go` 把动态 `WorkspaceLedger`/`DiskHash`/`Dirty`/`Focus` 拼在顶部，**每轮破坏缓存前缀**；`pkg/model` 尚未透传 `cache_control` 与 `CachedInputTokens` | **冷热严格分离**：静态前缀只放 L0 + 4 工具 Schema + L1 Skill 索引；动态状态全部以 `<system-reminder>` 追加在最新 Turn 末尾（**Tail Recitation**） |
| **实时控制流：Steering / Doom-Loop / Keep Errors**（LangChain / OMP / Manus） | Eino `adk.ChatModelAgent` + `turn_loop` | 缺少 **中途插话纠偏队列**、**连续失败熔断器**、**Token/轮数预算护栏**，以及面向 MyGo UI 的统一流式 Event Bus | 新增 `ControlPlane` 中间件管线：`DoomLoopGuard`（连错 3 次停机反思）、`SteeringQueue`、`BudgetGuard`、统一 `HarnessEvent` 流、保留原始可操作报错 |
| **非线性会话树 Session Tree**（Pi / OMP / Codex） | `pkg/tx/checkpoint.go` 仅支持审批中断恢复 | 科学设计天然分叉（比较方案 A/B 或回退），扁平 `id.chk` 不支持树状分支与回放 | 拆清三层持久化：`.asterlab/sessions/<sid>.jsonl`（**Append-Only Session Tree**）+ `.chk`（中断恢复）+ `.asterlab/tx/wal.jsonl`（文件 Intent WAL） |
| **Trace-Driven 闭环可观测性**（LangChain / OpenAI） | `pkg/eval` R7.1 离线评测骨架 | 缺少运行期结构化执行轨迹，无法量化缓存命中率、工具耗时分布、压缩前后 Token 与拒批率 | `.asterlab/traces/<sid>.jsonl` 结构化轨迹流，直接对接 `pkg/eval` 做回归归因 |
| **Unhobbling 减法原则 & `ModelProfile`**（Anthropic 2026） | 统一硬边界与软提示混在一起 | 强模型不需要弱模型的繁琐流程提示（会涨价 50%–90% 且降智） | 拆分 **永不卸载的物理/数据硬边界**（量纲、`ExpectedHash`、Intent WAL、SSRF、`ModeLab`、人工审批）与 **按模型家族切换的 `ModelProfile`** |
| **只读 Research Sub-Context**（Anthropic *Context Engineering*） | `pkg/source` 溢出落盘 | 一次深读多篇论文/说明书仍会污染主会话窗口导致 Context Rot | 只读子上下文（仅暴露 `read` + `calc`，无 `edit` 写权限），综合后只回传结构化 `EvidenceRef`（`source://ref-xxx` + 逐字引文） |

---

## 2. 冷热上下文架构（KV-Cache 保护 + Tail Recitation）

```text
┌─────────────────────────────────────────────────────────────────────────┐
│ COLD PREFIX (字节级永不变 · 命中 Prompt Cache)                            │
│  [1] L0 极简核心原则（< 400 tokens，无时间戳、无哈希、无文档状态）        │
│  [2] 固定 4 工具 Schema：read / edit / calc / viz（Mask, Don't Remove）  │
│  [3] Level 1 Skill 索引（4 个核心 Skill 的 name + 1 句触发描述 ~320 tok） │
├─────────────────────────────────────────────────────────────────────────┤
│ APPEND-ONLY CONVERSATION HISTORY                                        │
│  Turn 1..N（保留原始报错与已压缩摘要；不回头篡改历史前缀）                │
├─────────────────────────────────────────────────────────────────────────┤
│ HOT TAIL RECITATION (仅追加在最新 User Turn 末尾的 <system-reminder>)    │
│  [4] L1 科学不变量：UserConstraint / ConfirmedDecision / RejectedOption  │
│  [5] L2 LiveDocument 状态：DiskHash / Dirty / Undo 提醒                  │
│  [6] L3 当前光标焦点（StepID / BlockID）                                 │
└─────────────────────────────────────────────────────────────────────────┘
```

### `pkg/model` Prompt Caching 契约扩展
- `DialectAnthropic`：在 System 前缀最后一块与最后一轮工具定义自动附加 `cache_control: {"type": "ephemeral"}`，解析 `cache_read_input_tokens` / `cache_creation_input_tokens`。
- `DialectOpenAI`：支持 `prompt_cache_key`（按 `session_id` 稳定路由），解析 `usage.prompt_tokens_details.cached_tokens`。
- `schema.TokenUsage`（或扩展元信息）统一暴露 `CachedInputTokens`，写入 Trace 用于实测缓存命中率。

---

## 3. 实时控制面、Event Bus 与中间件管线（`pkg/runtime`）

### 3.1 统一流式事件总线（对齐 Codex App Server `thread/turn/item`）
MyGo 桌面/移动五端 UI 不直接耦合 Eino 内部事件，统一订阅强类型 `HarnessEvent`：
- `TurnStarted` / `TurnCompleted` / `TurnCancelled`
- `TextDelta` / `ThinkingDelta`
- `ToolStarted` / `ToolResult`（含 `SourceID`、是否溢出、`IsError`）
- `ApprovalRequired`（携带 `DiffPreview`、`ExpectedHash`、`InterruptID`）
- `ContextCompacted` / `BudgetWarning` / `DoomLoopTriggered`

### 3.2 四道确定性运行时护栏
1. **Steering Queue**：用户在中途发送新指令时，写入线程安全队列；Harness 在当前工具执行边界或流式取消点通过 Eino `adk` 抢占/追加下一轮输入，不损坏工具调用配对。
2. **Doom-Loop Circuit Breaker**：记录最近 N 次 `(tool_name, normalized_args, error_code)`；同工具同参数连续失败 `>= 3` 次（如反复 `hashline mismatch` 或量纲不匹配）立即熔断并注入纠偏提示（如要求先 `read("asterml://current/raw")`），严禁无休止重试。
3. **Keep Errors in Context**：工具报错返回精简、可操作的原始错误（例如第几行锚点漂移、实际缺失什么单位），不静默吞错。
4. **Budget Guard**：单次 Run 最大 Tool 步数（默认 `24`）与单会话 Token/费用软硬阈值，超限前给出优雅收尾机会。

---

## 4. 三层分离持久化模型（`pkg/tx`）

| 存储位置 | 职责 | 格式与语义 |
|---|---|---|
| `.asterlab/sessions/<session_id>.jsonl` | **非线性 Session Tree** | Append-Only JSONL；每条含 `entry_id`、`parent_id`、`kind`（`user`/`assistant`/`tool`/`compaction`/`branch_summary`/`doc_snapshot`）、`doc_hash`；支持 **Branch（方案 A/B 分叉）** 与 **Rewind（回退）** |
| `.asterlab/sessions/checkpoints/<cp_id>.chk` | **Eino ADK 运行时断点** | 原子写入的 `DiskCheckPointStore`，仅用于 `StatefulInterrupt` 审批挂起与进程重启恢复 |
| `.asterlab/tx/wal.jsonl` | **文档修改 Intent WAL** | 两阶段 `PENDING -> WriteFileAtomic -> COMMITTED`，独立于 `.asterlab/cache/` |
| `.asterlab/traces/<session_id>.jsonl` | **观测与归因轨迹** | 记录每 Turn 延迟、Cached Tokens、工具耗时、报错码与审批结果，喂给 `pkg/eval` |

---

## 5. Unhobbling 边界与 `ModelProfile`

- **永不卸载的硬边界**（与模型强弱无关）：
  1. `pkg/scimath` 量纲守恒与单位校验；
  2. `pkg/tx` `ExpectedHash` + `LiveDocument.Dirty` + `ModeLab` 写保护 + Intent WAL；
  3. `pkg/source` SSRF 防护、假 PDF 拦截、`VaultRoot` 路径 containment；
  4. `edit` 人工审批门禁（未经确认绝不改写正式实验文档）。
- **按 `ModelProfile` 可开关的能力脚手架**：
  - `ThinkingEffort`（`off | low | medium | high`）
  - `CompactThresholdRatio`（如小窗口模型 `0.65`，百万上下文模型 `0.82`）
  - `InjectStepReminder`（强推理模型关闭冗余步骤提示，避免 Unhobbling 反噬）

---

## 6. 只读 Research Sub-Context

当主会话需要同时检索/精读多篇文献与试剂说明书时，主 Agent（或通过内部受控子循环）启动一个 **无 `edit` 权限的只读 Research Sub-Context**（仅挂载 `read` + `calc` + 独立临时上下文窗口）：
- 子上下文内部消化 JATS XML 全文、网页与 PDF 摘录；
- 完成后只向主会话返回结构化 `EvidenceRef` 列表（`source://ref-xxx` + DOI/PMID + `Retracted` 标记 + 逐字原文引文），从源头上避免主对话被长文献塞爆。
