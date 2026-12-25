# 03 · AsterNous Frontend UI Architecture (MyGo + AsterUI + Multi-Format Chat)

> **状态标签**：架构方向与组件边界已对齐 Harness vNext & AsterViz v3（`AsterUI/agent` + `AsterCore/vizui` + `AsterNous/ui`）；无头 Signal/EventBus 投影单测已通过 `[Headless Unit Test]`；桌面/移动端真实窗口像素验收标记为 `[待实机验证]`。  
> **关联规范**：[`01-harness-kernel-architecture.md`](01-harness-kernel-architecture.md)、[`AsterCore/docs/asterviz-next-rfc.md`](../../../AsterCore/docs/asterviz-next-rfc.md)

---

## 1. 四仓解耦金字塔与依赖边界

为确保 **AsterNous 既是可独立运行/开源的科研 Agent 运行时，又是 AsterLab 的内置核心**，UI 与底层科学内核按单向依赖拆仓：

```
底层纯库：  AsterCore (Pure-Go Science)     +   AsterUI (90/10 MyGo 1.0 UI Kit + agent/)
                   ▲                                   ▲
渲染与内核：  AsterCore/vizui (原生科学块/围栏) +   AsterNous (零 GUI Harness SDK)
                   ▲                                   ▲
前端壳层：                 AsterNous/ui (独立聊天子模块 + 预览)
                                       ▲
顶层产品：                 AsterLab (桌面/移动工作台 + Run + LAN Sync)
```

- **`AsterNous` 根 `go.mod` 保持零 GUI 依赖**：不引入 `egoist/mygo` 或 `AsterUI`，保证纯服务端、CLI、无头基准与 `CGO_ENABLED=0` 跨端编译纯净。
- **`AsterUI/agent` 沉淀通用 Agent 控件**：吸收 DeepSeek Harness、OMP 与 Alma 的交互原语，严格遵守 AsterLab `90/10` 黑白灰纸面、4px 栅格、四档圆角与无嵌套边框规范。
- **`AsterCore/vizui` 承担人机同源科学渲染**：同时服务 AsterLab 笔记（Design/Run）与 AsterNous 聊天内 ```` ```asterlab ```` 原位预览、多格式围栏封装与 `labsticker` 矢量器皿。
- **`AsterNous/ui` 作为独立子模块**：通过 `ui/go.mod` 连接 `AsterNous`、`AsterCore/vizui`、`AsterUI/agent` 与 `mygo@v1.0.0-beta.14`，既自带 `ui/cmd/asternous-ui` 独立桌面预览，又可被 AsterLab 主程序直接 `import`。

---

## 2. MyGo 官方与生态底座核验

| 组件 / 仓库 | 锁定版本 | 核心能力 | 架构结论 |
|---|---|---|---|
| `github.com/egoist/mygo` | `v1.0.0-beta.14`（四仓统一锁定） | 原生提供 `ui/markdown.Stream` 与可插拔 `markdown.Options`（`Code` 按语言接管围栏含流式 `Open` 态、`Math`/`InlineMath`、`LoadImage` 异步图、`Preview`/`LinkIcon`/`CodeLink`、`Block`、`ShareSelection`）、`ui/editor.ParsePatch`、`ui/collapsible`、`ui/list`、`ui/mobile` | **直接底座** |
| `github.com/LLLin000/AsterUI` | 本地主线 + `agent/` | 基于 `mygo@v1.0.0-beta.14` Signals，提供 `tokens`、`components`、`craft`（`SidePeek`、`MobileNavBar`、`MobileSheet`、`MobileListGroup`）、`icons/lucide` 与 `agent/` 包 | **直接复用** |
| `stencil-hq/tern` | 架构参考 | 聊天内多格式围栏升级（统一图框：源码切换 / 复制 / 放大 / 流式保护 / 失败退回代码块）+ 工具侧通道媒体路径节点（`media` / `attachment`） | **吸收渲染范式，原生落地于 `mygo/ui/markdown.Options`** |
| `yetone/alma` | 架构参考（同源 MyGo） | `SendKey` 消息统一身份与 Tombstone 合并账本、首字静默 10 秒计时器、小动画统一 30fps 节拍避免长期锁住 GPU 显存 | **吸收运行时 UI 稳定性设计** |

---

## 3. 聊天内多格式渲染管线（零新 DSL，纯 Markdown + 侧通道媒体）

彻底退场旧版 69 组件 `viz` 工具与 `PartScene`/`PartInlineViz` 私有 JSON DSL，聊天区统一收敛为**三条正交渲染通道**：

### 3.1 Markdown 围栏与行内增强（通过 `mygo/ui/markdown.Options` 注册）

1. **```` ```asterlab ```` / ```` ```asterml ````（原生科学块）**：通过 `Options.Code` 路由至 `AsterCore/vizui`，默认以 `WidgetSize: small/compact` 呈现，支持一键切换 `body` 展开、`源码` 查看、以及一键**插入当前笔记**（经 `docengine` 事务并支持 `Undo`）；流式未闭合时（`b.Open == true`）保持克制代码块，闭合后升级；解析失败静默退回普通代码块。
2. **```` ```svg ````（矢量示意图）**：原生矢量绘制，自动检测亮/暗底板防不可见（Tern `Backdrop::of_svg` 范式），支持点击灯箱放大、`源码` 切换与 `复制`，损坏时退回代码块。
3. **LaTeX 数学公式（`$...$`、`$$...$$`、```` ```math ````/```` ```latex ````）**：经 `Options.Math` 与 `Options.InlineMath` 原位排版，选区复制保持 `$tex$` 源码。
4. **```` ```diff ````（代码与文档差异）**：经 `Options.Code["diff"]` 复用 `editor.ParsePatch` 渲染语义着色 Diff。
5. **表格与 ```` ```csv ````/```` ```tsv ````**：GFM 表格原生排版 + CSV/TSV 围栏渲染为可横向滚动的紧凑数据表。
6. **Obsidian Callout（`> [!NOTE]`/`[!WARNING]`/`[!CAUTION]`）**：经 `Options.Block` 渲染为克制单侧色条提示块（不引入非标准 `:::tabs`/`:::columns` 指令）。
7. **科学证据芯片与跳转（`doi://`、`pmid://`、`vault://`、`pantry://`、`file.asterml:L42`）**：经 `Options.Preview` 悬停预览、`LinkIcon`、`LinkColor` 与 `CodeLink` 统一承接，点击在右侧 `SidePeek`（桌面）或 `MobileSheet`（移动）打开。

### 3.2 侧通道媒体与高自由度逃生舱（Tern `media` + `minis://` 范式）

- `eval` 或 `read` 产出的本地图像（`png`/`jpg`/`webp`/`svg`）以**会话相对路径媒体节点**附着在当前 Turn，经 `Options.LoadImage` 异步解码原位展示（支持点击放大与一键归档至 `./assets/`），**绝不把 Base64 塞入 LLM 对话历史**。
- 当用户需要高自由度自定义交互分析页或动态仪表盘时，桌面端 `eval` 生成注入 AsterLab 主题 CSS 变量的自包含单文件 **`.html`**，聊天流展示简洁附件卡片，点击由系统浏览器打开（零 WebView 侵入 MyGo 进程）。

### 3.3 结构化人机交互原语（`ask_user` & 审批卡）

- 全部轻量点选、确认、参数补填统一收归 **`ask_user` 卡片**（替代旧版为交互而造的 JSON 控件 DSL）；
- `edit` 写盘提案统一走 **`ApprovalCard`**（显示目标 URI、`expected_hash` 徽标、Unified Diff 与 `Approve & Commit` 主按钮；等待用户响应期间运行时看门狗自动暂停计时）。

---

## 4. 对话画布、轨迹与五组设置映射

| 模块 | AsterNous / AsterUI 对应实现 | 核心状态与交互语义 |
|---|---|---|
| `ui-chat` | `AsterUI/agent.UserBubble` + `AssistantTurn` + `AsterNous/ui.RenderChat` | 4 档密度 `TranscriptViewMode`（`compact`/`standard`/`detailed`/`verbose`）、2 种折叠时机（`completion`/`next-input`）、`FoldedReplies`（`all`/`final`）、页脚 `UsageBar`（tokens + KV-Cache 命中率） |
| `ui-trajectory` + `ui-tool` | `AsterUI/agent.Trajectory` | 单一分组容器 + `1px` 发丝线分隔（禁止行内嵌套边框卡片）；按 **4+1 原语**（`read`/`edit`/`eval`/`delegate`/`ask_user`）展示状态图标、耗时毫秒数、错误信息及展开原始输出 |
| `ui-approval` | `AsterUI/agent.ApprovalCard` + `ModeLabBanner` | 订阅 `EventApprovalRequired` 并启动水合 `Session.PendingApproval()`；ModeLab 实验执行期自动锁定非授权写入并提示 |
| `ui-reference` | `AsterUI/agent.CitationBar` + `markdown.Options.Preview` | 可点击 `doi://`、`pmid://`、`pmc://`、`source://`、`vault://`、`pantry://` 证据芯片，支持悬停预览与 `SidePeek`/`MobileSheet` 展开 |
| `ui-session` | `ChatStore` 会话树操作 | 接通 `Session.Branch` / `Session.Rewind` 非破坏性分叉与回退 |
| Settings §1–§5 | Models & Credentials（Write-Only Key）、Agent Loop & Display、Knowledge & Search、Safety & ModeLab、Session Trace | 保持单层分组容器，零大框套小框；Session Trace 后续接入科研版 `Rearview` 封闭词表隐私足迹 |

---

## 5. MyGo 运行时 UI 稳定性红线（吸收 Alma 同源经验）

1. **`SendKey` 消息统一身份与 Tombstone 合并账本**：用户发送后立刻以唯一 `SendKey` 占位，SSE 增量、历史回放与断线重连按同一身份幂等合并，并用 Tombstone 记录已撤回/分叉消息，杜绝重复气泡或闪烁跳动。
2. **首字静默 10 秒诚实计时器**：思考模型首字延迟超过 10s 时，在占位区平稳显示 `思考中… 24s · 约 XXK tokens`（不弹报错、不闪烁）。
3. **动画 30fps 统一节拍**：加载指示、shimmer 与折叠过渡统一锁 30fps 共享节拍器，防止多个独立 ticker 在长会话中长期锁死 GPU 帧提交与显存。
4. **跨消息选区与零工程黑话**：启用 `markdown.Options.ShareSelection` + `markdown.CopyData`；界面默认零 `SC-xx`/`blk-`/原始英文枚举。

---

## 6. 桌面端与移动端（`402×874`）响应规范

- **桌面端（`>= 680dp`）**：居中阅读流画布（`max-width: 760dp`）+ 顶部单行导航切换（`Chat` / `Settings` / `Mobile 402×874` 预览）+ 右侧可选 `SidePeek` 查看证据/Diff/放大科学块。设置页采用双栏/分组容器，严禁大框套小框。
- **移动端（`< 680dp`，基准 `402×874`）**：全画布对话流，科学块自动切换 `compact` 密度，底部输入栏与 `EffortPicker` 自动换行，审批 Diff 与设置详情遵循 Obsidian 两级导航（`craft.MobileListGroup` → `craft.MobileNavBar` 顶部 `Back | Title | Save`）。
- **视觉红线**：全部颜色、字号、4px 栅格间距、4 档圆角与图标框取自 `AsterUI/tokens`，零硬编码 `Hex`、零阴影堆叠、零非 4px 间距。
