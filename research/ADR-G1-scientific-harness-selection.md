# ADR-G1 · AsterLab Scientific Harness 技术选型与总体架构决策（草案）

- **状态**: `草案待评审 [设计提议]`（已完成 G0 源码审计 + G1 全部隔离 PoC；尚未动用生产代码）
- **日期**: 2026-12-13
- **适用范围**: `AsterLab` Windows / macOS / Linux / Android / iOS 五端 Pure-Go 客户端（基于 `go 1.27.3` + `mygo@v1.0.0-beta.4`）

---

## 1. 背景与决策驱动力

1. **Pure-Go 五端同构与零 Sidecar**：`prototypes/mygo-run/` 为 100% Pure-Go 架构（Rust Core / `Runs.dll` 已按 ADR-0002 退役）。移动端不得默认依赖外部 Node.js / Python / Chromium 进程，且断网时原生科学功能必须 100% 可用。
2. **聚焦科学领域护城河，不重造通用 Agent 基础设施**：自研高质量 Turn Loop（流式 Tool Call 拼装、抢占插话、并发流式取消、两阶段工具结果卸载、上下文摘要、Checkpoint 审批恢复）约需 6,000+ 行高并发状态机代码，易演变为平行子项目。
3. **工具面必须正交克制（科研领域的 OMP）**：拒绝类 MCP 的领域 RPC 堆砌（`asterml_inspect` / `asterml_propose` 等），将模型工具面收敛为 **4 个正交原语 + Harness Gate 解耦**。

---

## 2. 最终选型决策：`Eino (adk + compose) 底座 + 轻量 Pure-Go 模型适配器`

### 2.1 通用 Durable Harness 底座：`github.com/cloudwego/eino` (`v0.9.23`, Apache-2.0)

- **复用核心能力**：
  - `adk.ChatModelAgent` + `turn_loop.go` + `cancel.go`：多轮推理、流式响应、用户中途插话/抢占与并发安全取消；
  - `retry_chatmodel` + `failover_chatmodel`：模型调用重试与故障转移；
  - `tool.StatefulInterrupt` + `adk.Runner` + 持久化 `CheckPointStore`：工具审批挂起、状态落盘与跨重启恢复；
  - `adk/middlewares/reduction`：两阶段工具大输出截断与卸载（对接 `source://ref-xxx` 句柄）；
  - `adk/middlewares/summarization`（通过 `FinalizeFunc` 挂载科学保真 Compaction，锚定单位/样本数/时间约束/`RejectedOption`）；
  - `adk/middlewares/skill` + `dynamictool/toolsearch` + `patchtoolcalls`：Skill 按需加载、工具惰性发现与残缺调用修补。
- **已知小瑕疵**：Go `1.27` 下 `bytedance/sonic` 会打印一行版本回退至 `encoding/json` 的 stderr 警告（功能无损）。

### 2.2 模型协议层：轻量 Pure-Go `net/http` `model.ToolCallingChatModel` 适配器（禁用重型 `eino-ext`）

- **明确禁止直接引入 `eino-ext/components/model/*` 重型子模块**：经核验 `eino-ext/components/model/claude` 会拖入 `aws-sdk-go-v2`、`grpc` 与 `otel`，导致移动端包体积与依赖树失控。
- **采用方案**：实现极薄一层 Pure-Go `net/http` 适配器对接 `eino/components/model.ToolCallingChatModel`（覆盖 OpenAI Chat / Responses 及兼容端点 DeepSeek/Qwen/Ollama、Anthropic Messages、Google Gemini），仅保留标准库 HTTP/SSE 与最小 JSON 编解码（可借鉴 `looprig/inference` 经过 schema 测试的纯净编解码设计）。

### 2.3 工具面：OMP 风格 4 正交原语 + Harness Gate 解耦

| 原语 | 职责 | 治理与安全边界 |
|---|---|---|
| `read(uri, options?)` | 唯一观测与检索入口（统一 `source://` 信封：`vault://`、`asterml://current/{raw,graph,objects,schedule,assess}`、`workspace://current`、`source://search/{lit,web,vault}`、`doi://`、`pmid://`、`pmc://`、`rrid://`、`pubchem://`、`https://`、`asset://`、`asterviz://catalog`、`skill://`、`mcp://`） | 只读免审批；`https://` 经 `net.Dialer` 拦截 SSRF；`vault://`/`asset://` 校验 symlink containment；大文本溢出自动分片 |
| `edit(uri, edits[])` *(+ `write`)* | `.asterml` 混合文档外科手术式编辑（Markdown 散文/步骤用 `line:hash` 锚点；结构化 fenced 块用稳定 `target_id` Patch 并经 `asterdoc.Parse` 校验） | **Harness Gate 透明拦截**：`LiveDocument.Dirty` 检查 → `ExpectedHash` 并发冲突检查 → `ModeLab` 写保护 → `tool.StatefulInterrupt` 用户确认 → `.asterlab/tx/wal.jsonl` 两阶段 Intent WAL 原子提交 |
| `calc(expr, vars)` | Pure-Go Quantity-Aware `scimath` 与 `astercore` 求值器（替代移动端 `bash`/`eval`） | 确定性量纲代数，拦截混量纲相加（如 `mL + mg`） |
| `viz(action, payload)` | AsterViz v2 声明式科学画布（`compose` / `patch` / `compile_to` `.asterml`） | `inputs` + `derived` 本地零 LLM 重算，约束告警实时触发 |

---

## 3. 否决方案与实测依据

| 候选方案 | 实测结论 | 否决/不直接采用理由 |
|---|---|---|
| **`looprig/harness` `v0.45.3`（原版直接采用）** | `[已测试]` 生命周期、门禁与 `+3.15 MB` 增量表现优秀，但六端实测暴露硬伤 | ① `internal/sessionruntime/collab_broker_{linux,darwin}.go` 漏写 `!android`/`!ios`，**`android/arm64` 与 `ios/arm64` 直接编译失败**；② `fsstore` 无 Windows 文件锁实现，**Windows 运行必报错**；③ 4 Stars / 单人维护，`v0.x` 演进风险高 |
| **纯 `looprig/inference` + 全自研 Loop（方案 C）** | `[已测试]` `inference` 六端编译全绿且零第三方重依赖 | 需手写 ~6,000 LoC 的抢占、流式取消、工具卸载、摘要与恢复状态机，偏离“专注科学领域层”原则 |
| **`sausheong/harness` `v0.6.4`** | `[已测试]` `+26.86 MB` | 强拖入 `chromedp`/`stagehand`，不适合 Pure-Go 移动端 |
| **`google.golang.org/adk/v2` `v2.9.2`** | `[已测试]` `+17.24 MB` | 133 个模块，拖入 gRPC / OTel |
| **`microsoft/agent-framework-go` `v0.4.0`** | `[部分验证]` | 拖入 Azure Cosmos / Copilot / OTel 企业生态，`go mod tidy` 超时失败 |
| **Pi Durable (Node/TS)** | `[设计评估]` | 需在 Go 五端应用外维护 JS 运行时与 IPC 桥 |

---

## 4. 证据与状态台账（诚实边界）

| 项目 | 当前状态 | 证据入口 |
|---|---|---|
| G0 现有 Pure-Go Core 能力基线（`astercmd`/`SciGraph`/`ProjectSchedule`/`scimath`/`LiveDocument`） | `[已实现]` | [`research/00-native-capabilities.md`](./00-native-capabilities.md) |
| G1-A 六端交叉编译与 `eino/adk` 4 原语 + 审批恢复 PoC | `[已测试]` | [`research/poc/eino-adk-poc/`](./poc/eino-adk-poc/adk_poc_test.go) · [`research/evidence/eino-adk-poc.txt`](./evidence/eino-adk-poc.txt) |
| G1-B Quantity-Aware `scimath` + AsterViz v2 三场景 PoC | `[已测试]` | [`research/poc/asterviz-v2-poc/`](./poc/asterviz-v2-poc/scene.go) · [`research/evidence/asterviz-v2-poc.txt`](./evidence/asterviz-v2-poc.txt) |
| G1-C 统一 `source://` 7 组真实科研 API 探测 | `[已测试]` | [`research/poc/knowledge-probe/`](./poc/knowledge-probe/source.go) · [`research/evidence/knowledge-probe.txt`](./evidence/knowledge-probe.txt) |
| G1-D Intent WAL + `LiveDocument` 5 类故障注入 PoC | `[已测试]` | [`research/poc/intent-wal-poc/`](./poc/intent-wal-poc/wal.go) · [`research/evidence/intent-wal-poc.txt`](./evidence/intent-wal-poc.txt) |
| `iOS / Android` 真机安装、后台挂起恢复与 Keychain 凭据读取 | `[尚未验证]` | 留待 G2 真机验证门 |
| MyGo 桌面宽屏 & `402×874` 移动视口 AsterViz v2 渲染截图验收 | `[尚未验证]` | 留待 G3 UI 门禁 |
| 同模型 A/B/C 真实科研任务对照评测（R7.1） | `[尚未验证]` | 留待 G6 验收 |

---

## 5. 进入 G2 生产实现前的准入清单

1. 评审并批准本 ADR（确认 **Eino `adk` + 轻量 Pure-Go 模型适配器 + 4 正交原语**）。
2. 为 `prototypes/mygo-run/` 拆出 G2 首批工程卡（在 Kandev 建卡）：
   - `CheckPointStore` 落盘实现（存入 `.asterlab/sessions/`，与 `.asterlab/tx/wal.jsonl` 同级受保护目录）；
   - Pure-Go `ToolCallingChatModel` 适配器（OpenAI / Anthropic / Gemini + 系统凭据存储）；
   - `internal/scimath` Quantity-Aware 升级与 `internal/astercmd` Intent WAL 迁移。
