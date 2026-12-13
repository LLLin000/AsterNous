# R3.1 / R5.1 · 科学上下文工程与 Intent WAL 持久事务报告

- **状态**: L0–L5 上下文分层与保真压缩 `[设计提议]`；现有 `cmd-journal` / `LiveDocument` 缺口 `[已实现]`；Intent WAL + 混合 `edit` + 5 类故障注入 `[已测试]`（隔离 PoC）
- **日期**: 2026-12-13

---

## 1. R3.1 · L0–L5 科学上下文分层与信息保真 `[设计提议]`

1. **为什么普通 `ContextEnvelope` 不够**：仅靠磁盘 `doc_hash` + 选区只能解决“从哪里读”，不能解决“何时读、未保存草稿怎么对齐、长会话压缩不丢参数”。
2. **L0–L5 分层装配**：
   - **L0 System**：科学红线、4 正交工具原语（`read`/`edit`/`calc`/`viz`）与当前激活 Skill；
   - **L1 Project & Workspace**：研究目标 + `UserConstraint` / `ConfirmedDecision` / `OpenQuestion` / `RejectedOption`；
   - **L2 Experiment**：`SciGraph` + `ProjectSchedule` + `AssessDocument`。**强制优先检查 `LiveDocument.Dirty`**：若内存存在未保存草稿，标明 `unsaved_draft` 并阻断基于旧磁盘哈希的写入；
   - **L3 Focus**：当前选中 `StepID` / `ModuleID` / `Well` 与对应 `line:hash` 锚点；
   - **L4 Working**：近期对话与工具调用结果（超阈值自动溢出至 `source://`）；
   - **L5 On-demand**：通过 `read("source://...")` / `read("vault://...")` / `read("asset://...")` 按需精读。
3. **科学保真 Compaction 红线**：压缩只摘要闲聊与已落地的探索过程；所有**带单位数值、样本数 `n`、时间约束、`RejectedOption` 以及未入文档的 `ConfirmedDecision`** 必须锚定在 L1 或从 L2 权威数据源重读，绝不依赖自由文本摘要记忆。

---

## 2. R5.1 · 现有持久层源码审计缺口 `[已实现]`

对 `b3d2904` 的核验发现以下真实事务风险：
1. **写后崩溃窗口**：`internal/astercmd/executor.go:850-857` 先执行原子写 `.asterml`，再调用 `saveJournal`；若两者之间进程被杀，重启无法得知该 `idempotency_key` 是否已落地。
2. **Cache 清理丢幂等**：`cmd/asterlab/main.go:513` 将 `cmd-journal.json` 置于可丢弃的 `.asterlab/cache/` 下，且上限 200 条；用户或系统清理缓存会直接抹除已执行操作的幂等账本。
3. **未保存草稿与外部变更感知不足**：`internal/vault/live_doc.go:178-195` 在 `ParseErr != nil` 时跳过写盘（`Dirty = true`），且 `ReloadIfExternalChanged` 依赖 `ModTime` 而非 SHA-256。

---

## 3. Intent WAL + Harness Gate + 混合 `edit` 故障注入实测 `[已测试]`

在隔离模块 [`research/poc/intent-wal-poc/`](./poc/intent-wal-poc/wal.go) 中实现了：
- **OMP 风格混合 `edit`**（散文行使用 `line:hash` 锚点，结构化 fenced 块使用稳定 `target_id` Patch，并经格式校验）；
- **Harness Gate 治理层**（幂等查重 → `LiveDocument.Dirty` 拦截 → `expected_hash` 冲突拦截 → 用户审批 → 两阶段 Intent WAL）；
- **持久目录分离**：账本迁出 `.asterlab/cache/`，固定写入 `.asterlab/tx/wal.jsonl`。

`CGO_ENABLED=0 go test -v ./...` 6 项测试全部 `PASS`，`GOOS=linux GOARCH=arm64 go build ./...` **退出码 0**（完整日志见 [`research/evidence/intent-wal-poc.txt`](./evidence/intent-wal-poc.txt)）：

| 故障/场景 | 注入方式 | 实测结果 | 状态 |
|---|---|---|---|
| **混合 `edit` 精确锚点** | `HashlineTag(3, line)` + `TargetBlockID: "calc-1"`；错误 hash `3:0000` | 合法组合精准修改；错误 hash 立即报 `hashline mismatch` 快速失败 | `[已测试]` |
| **写后立即崩溃** | `WriteFileAtomic` 写 `.asterml` 后、`COMMITTED` 追加前注入 `ErrSimulatedCrash` | 重启 `Recover()` 比对磁盘 SHA-256 == `next_hash`，补记 `COMMITTED`；重放同 `idempotency_key` **0 次重复写盘** | `[已测试]` |
| **清理 `.asterlab/cache/`** | 彻底删除 `.asterlab/cache/` 后重放同 `idempotency_key` | `.asterlab/tx/wal.jsonl` 完好无损，命中去重（`WritesCount = 0`） | `[已测试]` |
| **外部并发改写** | 绕过 Harness 直接修改磁盘 `.asterml` | Harness Gate 拦截并返回 `CONFLICT`，**0 次静默覆盖** | `[已测试]` |
| **`LiveDocument` 脏缓冲** | `EditUnsaved(...)` 置 `Dirty = true` 后尝试提交 | `RefreshContext` 提示 `UnsavedDraft`，Gate 阻断旧磁盘哈希提交（`UNSAVED_DRAFT`） | `[已测试]` |
| **用户 `Undo` 感知** | AI 提交后用户将文件恢复为原内容 | 下次 `RefreshContext` 检出 `current_hash != LastCommittedHash`，触发 `UserUndidAI` 显式提醒 | `[已测试]` |

---

## 4. 尚未验证的跨端同步边界 `[尚未验证]`

- 手机与电脑同时离线编辑并经 `internal/syncengine` 合并时的三方冲突解决与 `wal.jsonl` 跨端同步策略，需在 G2/G5 阶段接入真实 `syncengine` 做多端对照测试。
