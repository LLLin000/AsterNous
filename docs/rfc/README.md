# AsterLab Scientific Harness — RFC 001

**状态：Proposed / Research Gate（尚未批准实施）**  
**日期：2026-12-11**  
**读者：AsterLab 产品负责人、架构与开发 Agent**

## 交付意图

AsterLab 从单纯的科学实验执行器发展为科学设计与执行环境：用户可以在同一工作空间中讨论、设计、编辑、计算、执行与复盘实验。无模型时依然是完整、自由、可靠的科学笔记本；有模型时，由专用 Scientific Harness 提供科学理解、上下文、交互式生成与受控工具调用。外部 Agent 是额外入口，而不是日常问答的先决条件。

**本文不是实现授权。先审计现有代码、完成候选方案研究和纵向 PoC，再由负责人批准技术选型和开发范围。** 不默认采用 Pi Durable，不默认部署云端，不默认改变全栈 Go Core，不新建重复的科学数据层。

![整体架构](images/01-architecture.png)

## 阅读顺序

| 文件 | 内容 |
|---|---|
| [01-product-and-boundary.md](01-product-and-boundary.md) | 产品定位、真实需求、无 AI 与 AI 的功能边界 |
| [02-architecture-and-contracts.md](02-architecture-and-contracts.md) | Harness、上下文、工具、状态、证据、安全与跨平台契约 |
| [03-interaction-and-rendering.md](03-interaction-and-rendering.md) | 内置交互、AsterViz、动态渲染、自由笔记与 Run |
| [04-research-brief.md](04-research-brief.md) | 给 Agent 的开放研究任务、候选路线、交付与决策门槛 |
| [05-roadmap-and-evaluation.md](05-roadmap-and-evaluation.md) | 研发路线、真实场景验收、对照实验与停止条件 |
| `images/` | 六张 PNG 架构/流程示意图与对应 SVG 源图（可独立引用） |

## 给接收本包的 Agent

1. 先定位真实开发工作区、当前分支、HEAD、未提交文件与权威文档；不要以旧 main README 为当前系统事实。
2. 优先读现有 AsterML、AsterDoc、AsterViz、SEP、Go Core、Vault、Run、Agent API、命令/组件注册表及移动端实际实现；对比 RFC 的能力需求，逐项列出现有、部分、缺失、冲突。
3. 按 04 的任务研究候选 Harness，特别是 Pi Durable 的真实平台限制、部署与恢复语义。所有技术事实必须有版本和来源，关键结论必须有运行证据。
4. 输出建议与反证、权衡、最小 PoC 及测试结果，不凭设计稿宣称现有能力；未获批准不进行生产级重构，不合并、不推送。

## 证据边界

本 RFC 根据用户近期实验对话及 AsterLab 历史设计讨论编写。此前曾读取远端 `feat/adr-0003-workspace-loop` 的 `prototypes/mygo-run/go.mod`、`internal/asterdoc/view.go`（实际路径位于 `prototypes/mygo-run` 下）与 `AGENT_API.md`：可见显式渲染/编辑回调、运行记录回调及结构化命令契约。远端 main 的 README 曾仍描述旧 Rust 架构；本地最新 SEP/AsterViz 与后续分支未经本次逐文件核验。所有架构图均为目标示意，不是实际 UI 截图；接口名称、状态枚举和指标均为建议，须与现有实现对齐。Pi Durable 等候选框架的现行版本、许可和支持能力由 Research Gate 验证，不将未经验证的特性作为既定事实。
