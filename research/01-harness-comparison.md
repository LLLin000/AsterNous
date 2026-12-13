# R1.1 · Go Harness 候选框架实测对比报告

- **状态**: `[已测试]` 隔离依赖/CGO/交叉编译实测（五端真机与 Turn 崩溃故障注入 `[尚未验证]`）
- **日期**: 2026-12-13
- **原始证据**: [`research/evidence/harness-deps.txt`](./evidence/harness-deps.txt)
- **交叉编译基准**: `CGO_ENABLED=0 GOOS=linux GOARCH=arm64`（空 Go `main` 基准体积 = `2,342,424` bytes ≈ `2.23 MB`）

---

## 1. 7 大 Go 候选框架实测对比矩阵

| 候选 | 真实分类 | 许可 | 实测版本 | 传递模块数 | CGO 包数 | `CGO_ENABLED=0` ARM64 编译 | 体积增量（相对空 `main`） | 核心评估结论 |
|---|---|---|---|---:|---:|---|---|---|
| **`github.com/looprig/harness`**<br>(`pkg/loop` + `storage`) | **Go 原生 Durable Harness** | Apache 2.0 | `v0.45.3` | 67 | **0** | **OK** (`5.49 MB`) | **`+3.15 MB`** | **重点候选 #1**：极轻量、零 CGO、原生 `Loop/Rig/Session`、`pkg/journal`、`pkg/gate`、`AccessGate`、`ApprovalRequestFunc`、`read_tool_result` 溢出机制，最契合 AsterLab 持久与确认需求 `[已测试]` |
| **`github.com/cloudwego/eino`**<br>(`adk`) | **Go Agent 与图框架** | Apache 2.0 | `v0.9.23` | 77 | **0** | **OK** (`11.51 MB`) | `+9.17 MB` | **重点候选 #2**：生态最成熟、Apache 2.0、原生 `WithGraphInterrupt` + Checkpoint + `WithCancel` + `eino-ext` 多模型适配器；但需补写 AsterLab 自有持久 Session/Compaction 层 `[已测试]` |
| **`github.com/scitrera/agent-harness-go`**<br>(`pkg/harness`) | **可嵌入 Go Runtime** | Apache 2.0 | `v0.0.2` | 60 | **0** | **OK** (`5.71 MB`) | `+3.37 MB` | 体积轻量且具备 `Session`、`HistoryStore`、`compaction`、`turnjournal`、`steering` 目录结构；但当前仅 `v0.0.2` 极早期版本，稳定性风险较高 `[已测试]` |
| **`github.com/digitallysavvy/go-ai`**<br>(`pkg/ai`) | **Model SDK**（`pkg/harness` 为外部编码 Agent 桥） | Apache 2.0 | `v0.5.3` | 80 | **0** | **OK** (`10.82 MB`) | `+8.48 MB` | **可作为“薄自研 Harness”的模型/流式 Tool Call 底座**（统一 OpenAI/Anthropic/Google 流）；其 `pkg/harness` 定位是驱动外部 CLI Agent，不用于手机内置运行时 `[已测试]` |
| **`google.golang.org/adk/v2`**<br>(`agent`) | **图运行时 Agent 框架** | Apache 2.0 | `v2.9.2` | 133 | **0** | **OK** (`19.58 MB`) | `+17.24 MB` | 功能完整但引入 `grpc` / `otel` / `genai` 等 133 个传递模块，对移动端偏重 `[已测试]` |
| **`github.com/sausheong/harness`**<br>(`runtime`) | **轻量 Agent Harness** | MIT | `v0.6.4` | 129 | **0** | **OK** (`29.21 MB`) | **`+26.86 MB`** | 虽为 MIT 且含 `compaction`/`budget`，但 `runtime` 链路拉入 `chromedp` / `stagehand` 等浏览器自动化重依赖，导致 ARM64 体积暴增 26.8 MB，不适合移动端 `[已测试]` |
| **`github.com/microsoft/agent-framework-go`**<br>(`agent`) | **企业多 Agent 框架** | MIT | `v0.4.0` | 70+ | — | `go mod tidy` 失败 | — | 拉取期间触发 `proxy.golang.org` `unexpected EOF`（其传递依赖包含 `azcore`、`azcosmos`、`copilot-sdk`、`ag-ui`、`a2a-go` 等大量企业云端 SDK），明显重于 AsterLab 本地优先需求 `[部分验证]` |

*(注：Pi Durable 因属于 Node.js/TS 运行时，引入外部 JS 引擎+跨进程桥接不符合 AsterLab 已确立的 Pure-Go 五端单栈，保留作设计哲学参照，不参与 Go 二进制构建。)*

---

## 2. 源码 API 核验要点（来自 `go doc` 与模块目录）

1. **`looprig/harness` (`v0.45.3`)**：
   - 架构由独立纯 Go 模块组成：`core@v0.13.4`、`inference@v0.15.3`、`storage@v0.9.3`、`fsstore@v0.6.4`、`sessionstore@v0.15.3`。
   - `pkg/loop` 直接内置 `ApprovalRequestFunc`（人工门禁回调）、`RequestUserInputFunc`、`AccessGate`、`DefaultMaterializedToolResultBytes` + `ReadToolResultToolName = "read_tool_result"`（天然契合大输出溢出按需读取）、`OccupancyBasisPoints`（上下文占用预算）与 `RequestFingerprint`。
   - **待下一轮故障注入实测项** `[尚未验证]`：多模型实际 Streaming Tool Call 拼装、长会话 Compaction 接口、`fsstore` 在移动端沙盒与断电恢复中的表现。
2. **`cloudwego/eino` (`v0.9.23`)**：
   - `adk` 包提供 `Agent`、`WithCancel()`、`AsyncIterator` 事件流、`SessionValues`；配合 `compose` 图编排和 `WithGraphInterrupt` 可实现暂停等确认。
   - **待下一轮实测项** `[尚未验证]`：叠加 `eino-ext`（OpenAI/Anthropic/Gemini）后的实际移动端体积增量、以及 JSONL 会话持久化与 Compaction 的自研工作量。
3. **`go-ai` (`v0.5.3`) + 薄自研对照基线**：
   - `pkg/ai` 提供统一的 `ai.GenerateText` / `ai.StreamText` 与 `provider.ChunkTypeText` 流式模型抽象，可用来快速搭出零框架锁定的对照组。

---

## 3. 决赛圈推荐（不在此处定稿生产 ADR）

基于上述实测数据，淘汰 `sausheong/harness`（`+26.86 MB` 含 `chromedp`）、`adk-go`（`+17.24 MB` 偏重）、`microsoft/agent-framework-go`（Azure 企业生态过重）与 `scitrera`（`v0.0.2` 过早）。

建议进入 **下一阶段 Turn 恢复 + 故障注入 PoC** 的 **3 个决赛候选**：
1. **`github.com/looprig/harness`**（Durable-first 首选考察对象，仅 `+3.15 MB`）；
2. **`github.com/cloudwego/eino`**（成熟度首选考察对象，`+9.17 MB`，需加 `eino-ext` 实测）；
3. **`github.com/digitallysavvy/go-ai/pkg/ai` + 最小自研 Loop**（可控基线）。

---

## 4. 决赛三选一：生命周期、审批门禁与恢复 PoC 实测 `[已测试]`

在隔离模块 [`research/poc/harness-lifecycle-poc/`](./poc/harness-lifecycle-poc/) 中使用确定性 Mock LLM 与 `CGO_ENABLED=0` 完成 6 项离线实测（全部 `PASS`，耗时 `0.405s`，且 `GOOS=linux GOARCH=arm64 go test -c` **退出码 0**；原始日志见 [`research/evidence/harness-lifecycle.txt`](./evidence/harness-lifecycle.txt)）：

| 维度 | `looprig/harness` `v0.45.3` | `cloudwego/eino` `v0.9.23` | 最小纯 Go 基线 |
|---|---|---|---|
| **工具审批门禁 (`read` 放行 / `edit` 拦截)** | `[已测试]` 原生 `gate.NewInteractiveEvaluator` + `event.PermissionRequested` + `RespondGate(ApprovalApprove/Deny)`；拒绝时文件零改动 | `[已测试]` 通过 `compose.StatefulInterrupt` + `ResumeWithData` 实现暂停与批准/拒绝；需用户自行封装节点与审批协议 | `[已测试]` 需手写 `pending_edit` 状态机 |
| **持久化与重启恢复** | `[已测试]` `rig.RestoreSession(ctx, sid)` 重建会话且**不重放历史 `edit`**；注意开箱即用存储为 `memstore` + `storage.Composite` 接口，端侧落盘需自行实现 `storage` 后端 | `[已测试]` `WithCheckPointStore(diskCheckpointStore)` + `WithCheckPointID` 跨新编译图恢复并精确执行一次；**实测坑**：所有中断/恢复结构体必须在 `init()` 注册 `schema.Register[T]()`，否则 gob 失败 | `[已测试]` 追加写 `session.jsonl`（~65 LoC），但缺流式 Tool Call 拼装、上下文压缩、Steering 与大输出溢出 |
| **大输出溢出与工具契约** | `[已测试]` 内建 `read_tool_result` 溢出读取机制（默认阈值 `32 MiB`）与严格的 `tool.Definition` 名称校验 | `[设计提议]` 需在工具节点外自行封装溢出落盘 | `[尚未实现]` 需全部自研 |
| **Go 1.27 / 移动端工程摩擦** | `[已测试]` 0 警告、增量仅 `+3.15 MB`、原生为 Durable Harness 而生 | `[已测试]` Go 1.27 下打印 `sonic/ast` 版本回退警告（回退 `encoding/json`），增量 `+9.17 MB` | 可控但研发面大 |

---

## 5. 六端交叉编译兼容审计与 G1 最终选型结论 `[已测试]` / `[设计提议]`

在 `CGO_ENABLED=0` 下对候选模块的六大发行目标（`windows/amd64`、`darwin/arm64`、`linux/amd64`、`linux/arm64`、`android/arm64`、`ios/arm64`）执行 `go build -mod=readonly` 实测后，结论由“偏好 `looprig/harness`”修正为 **选型方案 B：`cloudwego/eino` (`adk` + `compose`) + 轻量 Pure-Go 模型适配器**：

| 模块 | `windows/amd64` | `darwin/arm64` | `linux/amd64` | `linux/arm64` | `android/arm64` | `ios/arm64` | 关键源码/生态发现 |
|---|---|---|---|---|---|---|---|
| **`looprig/harness` `v0.45.3`** | ✅ | ✅ | ✅ | ✅ | ❌ 失败 | ❌ 失败 | `internal/sessionruntime/collab_broker_{linux,darwin}.go` 漏写 `&& !android`/`!ios`，与 `collab_broker_peer_other.go` 重声明冲突；`gh api` 实测仅 4 Stars / 单人维护（`inventivepotter`） |
| **`looprig/fsstore` `v0.6.4`** | ⚠️ 运行必挂 | ✅ | ✅ | ✅ | ✅ | ✅ | `flock_unsupported.go` 在 `!unix`（含 Windows）上 fail-closed 报错 `advisory file locking is not supported` |
| **`looprig/inference` `v0.15.3`** | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | 0 第三方重依赖，纯净协议层；可作轻模型适配器参考 |
| **`cloudwego/eino` `v0.9.23`** | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | `adk` 已内建 `turn_loop`、`cancel`、`retry`/`failover`、`middlewares/reduction`、`middlewares/summarization`、`middlewares/skill`、`dynamictool/toolsearch`；注意 **禁用重型 `eino-ext/components/model/claude`**（会拖入 AWS SDK / gRPC / OTel） |

### `eino/adk` 4 正交原语 + Harness Gate 端到端 PoC `[已测试]`

在隔离模块 [`research/poc/eino-adk-poc/`](./poc/eino-adk-poc/adk_poc_test.go) 中验证（`CGO_ENABLED=0 go test -v ./...` 耗时 `0.360s` 全过，且 6 端 `go build ./...` 全部 `EXIT=0`，原始日志见 [`research/evidence/eino-adk-poc.txt`](./evidence/eino-adk-poc.txt)）：
- **`TestEinoADK_FourPrimitives_ApproveAndResumeFromDisk`**：`read` / `calc` / `viz` 自动放行各执行 1 次，`edit` 通过 `tool.StatefulInterrupt` 挂起并持久化到磁盘 `CheckPointStore`，新建 `adk.Runner` 实例调用 `ResumeWithParams` 批准后精确写入 1 次。**实测工程注意点**：`tool.StatefulInterrupt` 的 info/state 结构体必须注册 `schema.Register[T]()`（避免 `map[string]any` 触发 gob 未注册错误）。
- **`TestEinoADK_EditRejected_FileUntouched`**：用户拒绝后文件零改动。
- **正式 ADR 草案**：见 [`research/ADR-G1-scientific-harness-selection.md`](./ADR-G1-scientific-harness-selection.md)。
- **诚实边界**：`iOS / Android` 真机安装、后台挂起恢复与系统 Keychain 凭据读取仍为 `[尚未验证]`，留待 G2 真机验证门。
