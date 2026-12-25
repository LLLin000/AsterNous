# AsterNous Harness 内核深层架构设计（对标业界权威工程实践）

- **状态**: `v2 已落地运行 · vNext 演进定稿（2026-12-25）`
- **日期**: 2026-12-25
- **适用范围**: `AsterNous`（`pkg/model`、`pkg/tx`、`pkg/runtime`、`pkg/compaction`、`pkg/control`、`pkg/source`、`ui`）
- **核心参考来源**:
  1. **Anthropic**: *Effective context engineering for AI agents* / *Effective harnesses for long-running agents* / *Unhobbling Agent Harnesses*
  2. **Manus**: *Context Engineering for AI Agents: Lessons from Building Manus*
  3. **OpenAI**: *Harness engineering: leveraging Codex in an agent-first world* & *Codex App Server Protocol* (`thread/turn/item`)
  4. **LangChain**: *Improving Deep Agents with Harness Engineering*
  5. **Can Bölük / OMP & pi-mono**: *The Harness Problem*（Hashline 编辑、Session Tree、Steering、Compaction、纯循环脊柱）
  6. **yetone/alma (`server-go` + `desktop-native` MyGo + 513 篇生产 Postmortem)**：游标式 `toolclear`、4 段交接单与标识符校验、Usage-Anchored 防空压决策、流式五道护栏、无向量兜底记忆、`Rearview` 封闭词表隐私足迹、MyGo `SendKey` 状态账本与 GPU 动画节拍
  7. **OpenMinis/OpenMinis**：分级循环检测（含 `repeated_validation_error`）、会话相对统一媒体 URI、`Native Offload` 思路（明确拒绝 GPL 传染的 iSH/PRoot 手机 Linux 沙盒）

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

---

## 7. 当前已落地基线（v2）与下一阶段 Harness vNext 架构演进（2026-12-25）

### 7.1 已落地基线（`AsterNous @ feat/megaswarm-unified-v1`）
- **纯 Go 无 Eino-ADK 统一循环**：`pkg/runtime/loop.go` 实现 `pi-mono` 风格 `runLoop`（并发只读工具批次 + 串行写工具单中间件 + 纯 JSON `LoopCheckpoint` + 真回合内 `SteeringQueue.Drain()` + 写后自动附带 `SciGraph` 诊断）。
- **收敛为 5 个正交科学原语**：`read`（含 `reagent://` 与 19.12 KB `reagent-kb-v1.0.0` + 5 直连/9 粘贴厂商适配器）、`edit`（HarnessGate + Intent WAL）、`compute`（7 类强类型科研 ACI 计算，Draft-first）、`viz`（0-LLM 交互场景 IR）、`delegate`（只读子循环，产物持久化在 `agent://<id>`）。
- **认证与 UI**：22 家已验证 Provider、独立根层 `/login` 与 `/model` 浮层、统一 `ApprovalMode`（`AskEveryTime` / `SessionSmart` / `AutoEdit`）。

### 7.2 Harness vNext 演进清单（对标 Alma & OpenMinis 精挑细选，坚持零膨胀）

#### A. 明确吸收的核心工程机制（Wave A / B / C）
1. **Wave A — 压缩四件套 + 五道流式护栏 + 代理兼容（Pure-Go 零依赖，最高优先级）**：
   - **`pkg/compaction` 升级**：
     - 游标式旧工具输出归档清理（`toolclear`）：先于摘要把最新 3 条之外 `> 600` 字符的旧 `read` 结果落盘并替换为单行归档引用，固定 `toolOutputsClearedThrough` 游标保 KV-Cache 前缀稳定；
     - **Usage-Anchored 估算 + 防空压滞回状态机**：以上轮真实 `PromptTokens` 为锚点，若某次压缩收益不足则暂停至上下文再增长 `min(50k, 10% window)` 再重武装；
     - **全退出路径落盘中途压缩**：正常完成、用户停止、看门狗中止、报错、中途插话均持久化已发生的回合内压缩；
     - **科研版 4 段交接单**（`## Active work` 置顶 → `## Constraints` → `## Decisions` 含 `✗ 勿重试` → `## Context`）+ **仅针对标识符（DOI/PMID/货号/浓度/BlockID/`draft_id`）逐字校验**（禁止整句强补回导致滚雪球膨胀）+ 压缩后首次生成隐式 `<system-reminder>` 恢复提示。
   - **`pkg/control` & `pkg/runtime` 五道护栏**：
     - 双层静默看门狗（`streamMs` / `toolMs` / `chattyMs` 死链检测，**SSE keepalive 绝不重置主超时**，且**等待用户审批 `ApprovalRequired` 期间暂停计时**）；
     - 成功态复读熔断（剥离 `*Ms`/`*At` 后比对 `(tool, args, state, output)`）+ **OpenMinis 分级循环检测**（新增 `repeated_validation_error`：同一工具连续 3 次参数校验错即打断纠偏，专治 `compute` 多参反复填错）；
     - 流式工具参数退化掐断（末尾 16 KB 周期 ≤ 256 字符复读立即截断并纠偏）；
     - 思考链死循环熔断（32 KB 窗口内 200B 精确重复 ≥ 4 次且跨度 ≥ 4 KB）；
     - `cache_control` 遇到严格中转站 4xx 或 200 SSE 首帧报错时按 `(endpoint, model)` 自动降级剥离 + Gemini `thoughtSignature` 兼容。
2. **Wave B — MyGo 聊天体验与隐私可观测性**：
   - **`AsterNous/ui`**：引入 Alma 同源 MyGo 经验——`SendKey` 统一消息身份与 Tombstone 合并账本（防切换/同步丢气泡或双浮）、首字静默 10 秒计时器（`思考中… 24s · 约 XXK tokens`）、MyGo 小动画 30fps 统一节拍防止长期锁住 GPU 显存。
   - **科研版 `Rearview` 隐私足迹账本**：封闭词表（只记 `turn>read>compute!>edit ✓`）+ 只降不升诚实回执（`✓/?/!`）+ 分钟级时间 + 零自动上传，对接脱敏诊断包。
   - **会话相对统一媒体 URI**（借鉴 `minis://`）：统一聊天附件、图库引用与工具溢出归档寻址。
3. **Wave C — 双模型分层与跨实验实验室记忆**：
   - 可选 `ToolModel` 槽位（带独立超时，未配置时回退主模型）承接记忆提取、标题与 SOP/Skill 提炼；
   - **Vault 原生跨实验记忆（绝不强绑 Embedding）**：存为明文 JSONL/Markdown 随 LAN Sync 同步，无向量模型时直复用 `AsterLab` 0.025ms 中英文 N-gram 索引兜底。

#### B. 桌面端 vs 移动端“同核三层差异化执行”原则（拒绝手机 Linux 虚拟机）
- **明确不采用**：不引入 Alma 的“纯 Bash CLI 替换 5 原语”、不引入 Node 双进程 Sidecar、不引入前置 LLM `toolanalysis`（5 原语前缀已稳定），**严禁引入 GPLv3/v2 传染的 iSH / PRoot / BusyBox 手机 Linux 沙盒**。
- **三层差异化设计**：
  1. **L1 共享科学内核（五端 100% 同效）**：5 正交科研原语覆蓋 ~90% 核心科研工作。
  2. **L2 轻量通用脚本沙盒（五端 100% 同效、零 GPL）**：内嵌 Pure-Go 沙盒脚本（如 `go.starlark.net` 类 Python 语法，BSD-3 协议，~1 MB，限步限内存，只挂载当前实验/会话沙盒目录），毫秒解决奇葩仪器表清洗、自定义批处理与统计计算等长尾脏活。
  3. **L3 端专属差异化上限**：
     - **桌面端**：可选开启（默认关、逐次审批）**本机科研环境桥**，直接调用用户本机已有的 Python (`scipy`/`pandas`/`scanpy`) / R (`ggplot2`/`metafor`) / CLI / 外部 MCP；
     - **移动端**：聚焦实验台原生传感器优势（相机 OCR 试剂瓶/胶图、系统锁屏倒计时闹钟、系统分享面板、语音记偏离），并通过**已落地的局域网直连（LAN Sync）**把重型 Python/R/MCP 任务一键委派给同局域网已配对的桌面主机执行并回显结果。
