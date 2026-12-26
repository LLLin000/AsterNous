# AsterNous

**Aster + Nous（理性 / 科学心智）** — **AsterLab 的 Pure-Go Scientific Design Harness**。

AsterNous 致力于将 AsterLab 现有的 Pure-Go 科学基础设施（`asterdoc`、`SciGraph`、`ProjectSchedule`、`scimath`、`astercmd`、`AsterViz`、`Vault`）组织成一个跨 **Windows / macOS / Linux / Android / iOS** 五端同构、零外部 Sidecar、可长期渐进推演的智能科研设计系统。

---

## 选定架构路线（ADR-G1 `[设计提议]`）

| 层级 | 技术选型与原则 |
|---|---|
| **Durable Harness 底座** | `github.com/cloudwego/eino` (`v0.9.23`, `adk` + `compose`) —— 复用 `ChatModelAgent`、`turn_loop`、`cancel`、`StatefulInterrupt`、持久化 `CheckPointStore`、`reduction` / `summarization` / `skill` / `toolsearch` 中间件 |
| **模型协议层** | **轻量 Pure-Go `net/http` `ToolCallingChatModel` 适配器**（覆盖 OpenAI Chat / Responses、Anthropic Messages、Google Gemini）—— 明确禁用拖入 AWS SDK / gRPC / OTel 的重型 `eino-ext` 模型子包 |
| **正交工具原语** | OMP 风格 **4 正交原语**：`read`（统一 `source://` 信封） / `edit`（`line:hash` + 稳定 `target_id`） / `calc`（Quantity-Aware `scimath`） / `viz`（AsterViz v2 声明式动态画布） |
| **治理与持久事务** | **Harness Gate 解耦**：`LiveDocument.Dirty` 检查 → `ExpectedHash` 冲突拦截 → `ModeLab` 写保护 → 用户审批中断 → `.asterlab/tx/wal.jsonl` 两阶段 Intent WAL 原子提交 |

---

## 文档与研究索引

### 1. 嵌入与内核定稿文档（[`docs/`](./docs/)）
- **[docs/INTEGRATION.md](./docs/INTEGRATION.md)** — AsterLab MyGo 五端嵌入指南（`asternous.OpenSession`、事件流审批门禁、持久化目录契约与 iOS/Android 构建边界）
- **[01-harness-kernel-architecture.md](./docs/design/01-harness-kernel-architecture.md)** — 对标 Anthropic / Manus / OpenAI Codex / LangChain / OMP 的 Harness 内核深层架构（KV-Cache 冷热分离与尾部注入、ControlPlane / Doom-Loop / Steering、Append-Only Session Tree、Trace 闭环、Unhobbling 与只读 Research Sub-Context）
- **[02-scientific-skills-benchmark-and-design.md](./docs/design/02-scientific-skills-benchmark-and-design.md)** — 5 家成熟科研 Skill 生态横向对比与 AsterNous 极简 4 核心基础设施 Skill 设计（`agentskills.io` 三级渐进披露）

> **Go 公共入口**：[`asternous.go`](./asternous.go) · **CLI**：[`cmd/asternous`](./cmd/asternous/main.go) · **全栈端到端集成测试**：[`integration_test.go`](./integration_test.go)

### 2. G0–G1 调研报告与决策文档（[`research/`](./research/)）
- **[ADR-G1-scientific-harness-selection.md](./research/ADR-G1-scientific-harness-selection.md)** — G1 正式技术选型决策草案（含六端兼容审计、否决方案依据与 G2 准入清单）
- **[00-native-capabilities.md](./research/00-native-capabilities.md)** & [`capabilities.json`](./research/capabilities.json) — AsterLab 现有 Pure-Go 能力基线（G0 源码审计）
- **[01-harness-comparison.md](./research/01-harness-comparison.md)** — Go Harness 候选框架对比、六端交叉编译实测与 `eino/adk` 选型结论
- **[02-architecture-and-workspace.md](./research/02-architecture-and-workspace.md)** — Scientific Design Workspace 与总体分层蓝图
- **[03-context-and-transactions.md](./research/03-context-and-transactions.md)** — L0–L5 科学上下文工程与 Intent WAL 持久事务报告
- **[04-generative-ui.md](./research/04-generative-ui.md)** — AsterViz v2（Level 4）深度审计与三场景交互 PoC 报告
- **[05-tool-security-and-knowledge.md](./research/05-tool-security-and-knowledge.md)** — Native Tools First、统一 `source://` 与科研网站避坑架构

### 2. 隔离 PoC 与原始实测日志（[`research/poc/`](./research/poc/) & [`research/evidence/`](./research/evidence/)）
- [`research/poc/eino-adk-poc/`](./research/poc/eino-adk-poc/adk_poc_test.go) · [`eino-adk-poc.txt`](./research/evidence/eino-adk-poc.txt) — `eino/adk` 4 原语 + 审批恢复 + 六端编译实测
- [`research/poc/asterviz-v2-poc/`](./research/poc/asterviz-v2-poc/scene.go) · [`asterviz-v2-poc.txt`](./research/evidence/asterviz-v2-poc.txt) — Quantity-Aware `scimath` + 3 场景 0-LLM 联动 + `.asterml` 无损编译
- [`research/poc/intent-wal-poc/`](./research/poc/intent-wal-poc/wal.go) · [`intent-wal-poc.txt`](./research/evidence/intent-wal-poc.txt) — 混合 `edit` + 5 类 R5.1 故障注入实测
- [`research/poc/knowledge-probe/`](./research/poc/knowledge-probe/source.go) · [`knowledge-probe.txt`](./research/evidence/knowledge-probe.txt) — 统一 `source://` 7 组真实科研 API 探测
- [`research/poc/harness-lifecycle-poc/`](./research/poc/harness-lifecycle-poc/looprig_test.go) · [`harness-lifecycle.txt`](./research/evidence/harness-lifecycle.txt) — `looprig` vs `eino` vs 薄基线生命周期对照

### 3. 原始 RFC 文档（[`docs/rfc/`](./docs/rfc/)）
- **[docs/rfc/README.md](./docs/rfc/README.md)** — AsterLab Scientific Harness RFC 原始总览（含 `01`–`05` 分卷与设计配图）

---

## 致谢（Acknowledgments）

AsterNous 的交互人体工学与 Harness 基础设施受到多个优秀开源项目的启发，完整致谢清单请参阅 **[ACKNOWLEDGMENTS.md](./ACKNOWLEDGMENTS.md)**。

