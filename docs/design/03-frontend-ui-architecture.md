# 03 · AsterNous Frontend UI Architecture (DeepSeek Harness + MyGo + AsterUI)

> **状态标签**：架构设计与组件落库已完成（`asterui/agent` + `AsterNous/ui`）；无头 Signal/EventBus 投影单测已通过 `[Headless Unit Test]`；桌面/移动端真实窗口视觉截图验收标记为 `[尚未验证]`。

---

## 1. 四仓解耦金字塔与依赖边界

为确保 **AsterNous 既是可独立运行/开源的项目，又是 AsterLab 的内置核心**，UI 与底层科学内核均按单向依赖拆仓：

```
底层纯库：  astercore (Pure-Go Science)   +   asterui (90/10 MyGo 1.0 UI Kit + agent/)
                   ▲                                 ▲
智能运行时：  AsterNous (Harness SDK)     +   AsterNous/ui (隔离子模块 + 独立预览)
                   ▲                                 ▲
顶层产品：                 AsterLab (五端工作台 + Run + SyncEngine)
```

- **`AsterNous` 根 `go.mod` 保持零 GUI 依赖**：不引入 `egoist/mygo` 或 `asterui`，保证纯服务端、CLI、无头测试与 `CGO_ENABLED=0` 六端交叉编译纯净。
- **`AsterUI/agent` 沉淀通用 Agent 控件**：在 `github.com/LLLin000/AsterUI/agent` 中吸收 DeepSeek Harness 与 Onevra 的交互原语，严格遵守 AsterLab `90/10` 黑白灰纸面、4px 栅格、四档圆角与无嵌套边框规范。
- **`AsterNous/ui` 作为独立子模块**：通过 `ui/go.mod` 连接 `AsterNous`、`asterui/agent` 与 `mygo@v1.0.0-beta.4`，既自带 `ui/cmd/asternous-ui` 独立桌面预览，又可被 AsterLab 主程序直接 `import`。

---

## 2. MyGo 官方与生态 Agent 组件核验

| 组件 / 仓库 | 核验版本 | 能力与兼容性 | 架构结论 |
|---|---|---|---|
| `github.com/egoist/mygo` | `v1.0.0-beta.4`（AsterLab 锁定）/ `v1.0.0-beta.12`（最新） | 原生提供 `ui/markdown.Stream`（按词/句/行/段流式渲染 + LaTeX + 表格 + 代码高亮）、`ui/collapsible`、`ui/list`、`ui/editor`、`ui/mobile`、`ui/chart`、`examples/markdown-chat`、`examples/effort-slider` | **直接底座** |
| `github.com/LLLin000/AsterUI` | 本地主线 + 新增 `agent/` | 基于 `mygo@v1.0.0-beta.4` Signals，提供 `tokens`、`components`、`craft`（`SidePeek`、`MobileNavBar`、`MobileSheet`、`MobileListGroup`）、`icons/lucide` 与新吸收的 `agent/` 包 | **直接复用** |
| `github.com/oneo-me/onevra` | `source/v0.2026.18` / `v0.2026.19`（★352） | `components/chat` 提供 `Turn` / `Activity` / `Status`、`EffortPicker`、`Summary`、`Meter` / `Quota`、`Shimmer`，但基于旧版 `mygo v0.7.4` 立即模式，与 `v1.0.0-beta.4` Signals 不兼容 | **吸收交互语义，不直接 `import`** |
| `github.com/smallnest/uix` | GitHub `main`（★33, MIT） | 社区组件覆盖 `thinking` / `log` / `composer` / `questionnaire` | **按需参考** |

---

## 3. DeepSeek Harness (`deepseek-ai/deepseek-harness`) 前端架构映射

参考 `deepseek-ai/deepseek-harness/packages/client` 的模块化职责划分，AsterNous UI 收敛为 **对话画布 + 五组设置**，并针对科研场景补充 **AsterViz 内嵌槽位** 与 **ModeLab 只读盾牌**：

| DeepSeek Harness 模块 | AsterNous / AsterUI 对应实现 | 核心状态与交互语义 |
|---|---|---|
| `ui-chat` | `asterui/agent.UserBubble` + `AssistantTurn` + `AsterNous/ui.RenderChat` | 支持 4 档详情密度 `TranscriptViewMode`（`compact`/`standard`/`detailed`/`verbose`）、2 种折叠时机 `CollapseTiming`（`completion` 完成后立即折起 / `next-input` 下一条输入时折起）、`FoldedReplies`（`all`/`final`）与页脚 `UsageBar`（`compact`/`detailed`，展示 tokens + KV Cache 命中率） |
| `ui-trajectory` + `ui-tool` | `asterui/agent.Trajectory` | 单一分组容器 + `1px` 发丝线分隔（禁止行内嵌套边框卡片）；按 `read`/`calc`/`viz`/`edit` 展示运行态图标、耗时毫秒数、错误信息及展开原始输出 |
| `ui-approval` | `asterui/agent.ApprovalCard` + `ModeLabBanner` | 订阅 `EventApprovalRequired` 并在启动时通过 `Session.PendingApproval()` 水合挂起提案；显示 `URI`、`expected_hash` 徽标、等宽 Unified Diff 与单一 Primary CTA（`Approve & Commit`）；ModeLab 激活时自动锁定写入并提示 |
| `ui-reference` | `asterui/agent.CitationBar` | 可点击 `doi://`、`pmid://`、`pmc://`、`source://`、`asset://` 证据芯片，点击可在右侧 `SidePeek`（桌面）或 `MobileSheet`（移动）打开原文/摘录 |
| `ui-session` / `ui-session-panel` | `ChatStore` 会话树操作 | 接通 `Session.Branch` / `Session.Rewind`，支持非破坏性方案分叉与回退 |
| `ui-settings-models` | Settings §1 Models & Credentials | Dialect（`openai`/`anthropic`/`gemini`）、BaseURL、Model ID、Failover Model、**Write-Only API Key 输入框**（`agent.WriteOnlySecretField` + `MaskSecret`，保存后永不回显明文） |
| `ui-settings-agent-loop` | Settings §2 Agent Loop & Display | Reasoning Effort（`Off`/`Low`/`Medium`/`High`）、压缩前消息阈值、Tool Step 预算上限、Token 预算、Transcript 密度与折叠时机 |
| `ui-settings-web-search` | Settings §3 Knowledge & Search | 搜索后端（`Exa` / `DuckDuckGo` 回退）、Write-Only Exa API Key、原生学术库开关（PubMed / Europe PMC / Crossref / SciCrunch / PubChem）、Lazy MCP 扩展列表 |
| `ui-permission-presets` | Settings §4 Safety & ModeLab | ModeLab 实验执行期只读盾牌开关、文档编辑审批策略（默认 `Always Ask`）、密钥脱敏开关 |
| `ui-settings-session-log` | Settings §5 Session Trace | 实时展示 `Session.TraceSummary()`（总轮次、工具调用数、错误率、KV Cache 命中率） |

---

## 4. 桌面端与移动端（`402×874`）响应规范

- **桌面端（`>= 680dp`）**：居中阅读流画布（对话内容区 `max-width: 760dp`）+ 顶部单行导航切换（`Chat` / `Settings` / `Mobile 402×874` 预览）+ 右侧可选 `SidePeek` 查看证据/Diff/AsterViz。设置页采用双栏/分组容器，严禁大框套小框。
- **移动端（`< 680dp`，基准 `402×874`）**：全画布对话流，底部输入栏与 `EffortPicker` 自动换行，审批 Diff 与设置详情遵循 Obsidian 风格两级导航（`craft.MobileListGroup` -> `craft.MobileNavBar` 顶部 `Back | Title | Save`）。
- **视觉红线**：全部颜色、字号、4px 栅格间距、4 档圆角与图标框均取自 `asterui/tokens`，零硬编码 `Hex`、零阴影堆叠、零非 4px 间距。
