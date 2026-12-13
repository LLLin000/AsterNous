# R2/R3/R4/R6 · AsterLab Scientific Design Harness 总体架构蓝图

- **状态**: `[设计提议]`（基于 G0 审计、Knowledge 实测与 Go Harness 候选实测收敛；待完成 G1 剩余 PoC 后提交 ADR 批准）
- **日期**: 2026-12-13

---

## 1. 总体分层与核心原则

定位：**科研领域的 OMP（Native Tools First + Unified `source://` + Provider Abstraction + First-class AsterML/AsterViz）**。  
通用 Agent 基础设施尽量复用选定的 Pure-Go Durable Harness；AsterLab 的研发精力集中投在 **Scientific Design Workspace、L0–L5 科学上下文与保真压缩、AsterViz v2 动态科学表达、以及 Intent WAL 持久事务** 四个科学领域层。

```text
[ Native UI (MyGo v1.0 · Windows/macOS/Linux/Android/iOS 同构) ]
  ├── 自由手稿 / ModeLab / Calendar（无模型 100% 独立可用）
  ├── Scientific Design Workspace 面板（事实/约束/候选/证据/未决/否定/提案）
  └── Built-in Chat + AsterViz v2 动态画布（本地调参零 LLM · 一键 compile_to 入文档）
            │
            ▼
[ AsterLab 科学领域层（Pure Go · 核心护城河） ]
  ├── 1. Scientific Design Workspace（8 种科学信息状态账本，不另建平行数据库）
  ├── 2. L0-L5 Context Engine & 科学参数保真 Compactor（优先读 LiveDocument 脏缓冲）
  ├── 3. Native Tools First（4 正交原语 read / edit / calc / viz + Harness Gate + 可选 MCP）
  ├── 4. AsterViz v2 Runtime（Quantity-Aware scimath + 14 受约束原语 + compile_to）
  ├── 5. Composable Scientific Skills（8 类通用科研方法 Skill，Markdown+YAML 按需加载）
  └── 6. Durable Commit Coordinator（Intent WAL @ .asterlab/tx/ + ExpectedHash + ModeLab）
            │
            ▼
[ Pure-Go Durable Harness 底座（决赛候选：looprig/harness vs eino vs go-ai 薄基线） ]
            │
            ▼
[ 现有 Pure-Go Core（补齐 scimath 量纲求值与 WAL 后直接复用） ]
  └── asterdoc / SciGraph / ProjectSchedule / scimath / astercmd / astercore / asterviz / vault / syncengine
```

---

## 2. Scientific Design Workspace 与 L0–L5 分层上下文（R3.1 / R6.1）

1. **8 种科学信息状态账本**（存 `.asterlab/workspaces/<doc_id>.json` 或与 Session 绑定，不污染 `.asterml` 原文）：
   - `ConfirmedFact`（已绑定 `.asterml` 或 `LiveDocument`）
   - `UserConstraint`（硬约束，如“明晚 20:00 扫片”、“仅有 12 孔板”）
   - `CandidateOption`（并行比较中的候选方案）
   - `EvidenceRef`（绑定 `source://ref-xxx` 句柄、DOI/URL 与页码摘录）
   - `AISuggestion`（未确认建议，绝不越权落盘）
   - `ConfirmedDecision`（用户已确认但尚未入文档的决定）
   - `OpenQuestion`（显式未决项）
   - `RejectedOption`（已否定方案：**压缩时强制保留**，防止长对话后复推被否方案）
2. **L0–L5 上下文装配与脏缓冲区对齐**：
   - **L0**：科学红线 + 工具权限 + 当前激活 Skill；
   - **L1**：研究目标 + `UserConstraint` / `ConfirmedDecision` / `OpenQuestion` / `RejectedOption`；
   - **L2**：实时 `SciGraph` + `ProjectSchedule` + `AssessDocument`。**若 `LiveDocument.Dirty == true`，优先读取内存 `LiveDocument.Source` 并标明 `unsaved_draft`，阻断基于旧磁盘哈希的写入提案**；
   - **L3**：当前光标/选中的 `StepID` / `ModuleID` / `Well` 上下文；
   - **L4**：近期 Working 对话与工具结果；
   - **L5**：按需通过 `read("source://...")` / `read("vault://...")` / `read("asset://...")` / `read("asterml://current/...")` 拉取；对 `workspace://current` 的约束/决策/否定方案更新由 `edit`（经 Harness Gate）持久化，不另造 `design_state` RPC。
3. **科学保真 Compaction**：长会话压缩只摘要闲聊与已落地探索过程；所有带单位数值、独立 `n`、时间约束及 `RejectedOption` 锚定在 L1，或重新从 L2 权威数据源重读，绝不依赖自由文本摘要记忆。

---

## 3. AsterViz v2（Level 4）与 Quantity-Aware `scimath` 升级（R4.1）

针对 G0 审计发现的“无量纲标量求值”与“硬编码 7 个绑定键”缺口，提出以下最小通用升级：
1. **`scimath` 升级为 Quantity-Aware Evaluator**：输入携带 `{value, unit}`，加减法自动同量纲换算（`4.5 mL - 22.5 uL = 4477.5 uL`）并拦截跨量纲相加（`mL + mg`），乘除法自动推导出复合量纲指数，彻底消灭数量级错误。
2. **`DeclarativeScenePayload` 升级（向后兼容 v1）**：
   - 增加 `inputs[]`（声明交互控件：`slider` / `stepper` / `input` / `pill` + `unit` + 范围）；
   - 增加 `derived[]`（绑定 Quantity-Aware `scimath` 表达式，实时重算，**0 LLM 调用**）；
   - 开放 `14 个受约束科学原语`（`vessel`、`pipette`、`plate_grid`、`timeline_axis`、`chart`、`ratio_bar`、`dilution_ladder`、`latex_formula`、`input_control`、`kpi_metric`、`comparison_table`、`evidence_card`、`layout`），支持跨组件绑定（例如改“每组复孔数”同步刷新孔板高亮与总配制量）；
   - 增加 `compile_to` 契约：将聊天中的交互式草稿无损编译为标准 `astercmd.BatchRequest`（写入 `group_table` + `plate` + `calculator`），替代目前写入 `prose` 块的降级方式。

---

## 4. 跨平台部署、持久化与下一步 G1 剩余 PoC（R2.1 / R5.1 / R7.1）

- **移动端独立性**：Pure-Go Harness + 原生 HTTP 联网能力随 `mygo` 一起编译进 iOS/Android 二进制，API Key 存系统 Keychain/Keystore，**不依赖桌面电脑在线**；断网时无模型原生编辑、计时、记录、本地计算 100% 可用；Vault 数据同步继续复用 `internal/syncengine`，会话与 `tx/wal.jsonl` 采用独立同步策略。
- **G1 进入 G2 前的剩余实测项（必须全部拿到真实证据后再批准生产 ADR）**：
  1. **Harness 决赛三选一故障注入 PoC**：用 `looprig/harness`、`cloudwego/eino`、`go-ai` 薄基线跑通同一条“流式输出 → 工具调用 → 暂停等用户确认 → 进程 Kill 重启恢复”链路；
  2. **AsterViz v2 Level 4 三场景 PoC**：用真实 MyGo UI 跑通 ① 样本/玻片分配、② `10 mg/mL → 50 µg/mL, 4.5 mL` + `4 组 × 3 复孔 × 100 µL × 20%` 用量规划、③ 跨天时间约束，截图验证且零 LLM 调参；
  3. **Intent WAL 崩溃恢复测试**：验证 `.asterlab/tx/wal.jsonl` 在写后崩溃、清理 `.asterlab/cache/`、外部并发改写与用户 `Undo` 下的幂等安全性；
  4. **R7.1 同模型 A/B/C 对照基线**：用脱敏 IF / Biofilm / LDH 场景对比 Plain Chat vs Contextual Chat vs Scientific Harness。
