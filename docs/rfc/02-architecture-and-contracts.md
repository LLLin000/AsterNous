# 02 · 系统架构与契约

[返回目录](README.md)

## 1. 逻辑分层（不指定进程数或部署位置）

![总体架构](images/01-architecture.png)

| 层 | 职责 | 禁止职责 |
|---|---|---|
| Native client | Notebook / Run / Agenda / Analysis / 内置聊天的 UI，用户操作 | 将模型输出直接当业务状态 |
| Interaction protocol | 流式文本、组件、工具状态、提案、确认、取消、恢复 | 让渲染器直接执行任意代码或写入 |
| Scientific Harness | 会话、上下文装配、推理循环、Skills、工具发现、证据与交互 | 持有第二份权威实验数据库 |
| Runtime adapter | 模型适配、会话持久化、工具调用、恢复、流事件 | 将框架内部消息结构泄露为 Core 数据契约 |
| Tool bridge | 调用已有 Go Core / 文档 / 计算 / 搜索能力，权限、审计 | 绕过校验与版本控制直接写文件 |
| Native Core | 权威科学数据、表达、计算、事务、实际事件、版本 | 试图理解自由文本或决定科学合理性 |
| AsterViz / SEP | 共享组件、显式语义投影、布局与交互 | 自行推测科学事实或维持独立业务状态 |

内置与外部 Agent 均可调用同一业务能力；两者在会话、身份、权限、任务范围上不同。保留现有外部 Agent API，不要求外部工具改用内置 Harness。框架可以替换，业务契约不能依赖其私有消息格式。现有 Go Core 不因选用 TypeScript/Python 等 Harness 就被重写。

## 2. 原生能力注册与审计

先调查 `AsterML`、`AsterDoc`、`AsterViz`、`SEP`、Vault、Go Core、Run、Agent CLI / API 与当前移动端原型。优先找真实运行入口、单元/集成测试，不以旧文档推断已实现。机器可读能力清单应尽量从命令/组件注册表生成，人工补充语义和权限：

```yaml
# 示例，仅说明契约；不得直接当作已存在的 API
capability_id: example.edit_parameter
status: implemented | partial | planned
semantic_input: explicit_parameter_and_value
execution: native
read_only: false
human_entrypoint: <verified>
embedded_entrypoint: <verified_or_missing>
external_entrypoint: <verified_or_missing>
mobile_entrypoint: <verified_or_missing>
input_schema: <reference>
output_schema: <reference>
permission_scope: document.write
confirmation: required
revision_policy: optimistic_concurrency
idempotency: <verified>
implementation: <path_and_commit>
tests: <actual_test_evidence>
```

先复用 `OnUpdateModule`、`OnAssignWells`、`OnRecordActualParam` 等真实语义入口（若当前仍在），以及已存在的强类型命令和结构化诊断；不为聊天重新开发一套科学编辑接口。GUI 回调不自动等同于可被 Harness 调用的 Core API；通过审计确定命令背后真实的进程边界、原子提交与并发行为。不能使用的能力应明确告知模型，而不是给它虚构工具。

## 3. Context Engine

![上下文与权威状态](images/04-context.png)

### 3.1 上下文层级

- Workspace：当前项目、明确可访问的文档/Protocol、资料与相关实验索引。
- Experiment：目标文档/修订、当前分组、参数、步骤及明确关联对象。
- Run：关联设计快照、运行 ID、实际操作记录、未执行事项、记录时间。
- Focus：用户选中的段落、组件、参数、表格、样本、步骤、当前附件。
- Conversation：近期消息、用户明确确认/否决的决定、未决提案与任务状态。
- Evidence：明确选择的附件、说明书或文献片段，含来源及定位信息。

### 3.2 装配原则

原生根据 ID 和显式引用读取事实；LLM 根据问题判断还需查什么。首先用确定性焦点、引用和文本检索，不预设图数据库或 embedding 为必要。对大资料按需读取局部，给出预算、截断提示与引用。模型缓存/会话摘要可优化推理，但不得替代原始科学事实、资料、明确确认或完整记录。

每次提问至少携带当前作用域与已知 revision；每次执行写入前重新核验状态。聊天中的旧事实与最新文档冲突时，指出差异并以权威状态为准，不把旧答复静默改写。用户切换实验时明确上下文切换，避免误用相邻实验的参数；新会话可绑定同一实验，旧会话允许重新聚焦而非复制项目。

```yaml
# 提议的最小 ContextEnvelope，不要求按此命名实施
scope: {workspace_id: ..., experiment_id: ..., run_id: null}
focus: {kind: step, ref: ...}
revision: ...
context_refs: [...]
conversation_id: ...
permission_scope: [...]
budget: {max_context_tokens: ..., max_attachment_bytes: ...}
```

## 4. 科学 Tools 与 Skills

工具分为只读检索、确定性计算/校验、渲染提案、科学编辑、运行事件五类。工具返回 typed data、诊断、来源、revision；无需把 GUI 全部状态转化为工具。提供按需发现机制，避免每轮向模型暴露全部工具及冗长 schema。初期优先读当前实验、读附件片段、计算、生成临时组件、预览修改；Run 写入晚于只读链路。

Skills 为领域工作方法与工具指导，不是 hard-coded 实验工作流。首批建议：实验设计、设计审查、Protocol 细化、资料解读、可视化选择、定量方法解释、Run 答疑、复盘。允许项目或用户自定义，版本化管理。科学建议须明确假设、证据和未知；不得从用户的一句含混话自动写入事实。不要设置强制追问模板；高风险或关键参数缺失时聚焦提出必要问题。

## 5. 执行、确认与恢复

![编辑事务与恢复](images/05-transaction.png)

- Ask 默认只读；允许纯文本回复与临时图形，不写实验事实。
- Edit 创建操作提案：目标、原 revision、明确变更、校验结果、影响对象、来源。用户可调整、拒绝、确认；首次版本所有持久化 AI 编辑均需确认。
- 提交时由原生重新校验权限、revision、输入和引用；单次原子事务，失败不留下半份数据；冲突返回差异并重新确认，而不是覆盖。
- 给提交命令稳定的幂等标识（具体机制待核验）。会话恢复只能查询提交结果或重放幂等命令，不能无条件重复执行。
- Run 历史实际事件不可被设计编辑覆盖；必要更正通过原生可审计更正机制，保留原记录。后续计划变化单独记录适用范围，不能把建议写成已执行。
- 模型取消、超时、断网、服务崩溃不影响用户编辑与已有 Run；中断后的草稿/提案可恢复（能力需 PoC）。确认令牌与 revision/用户/操作绑定，过期或内容变化则失效。

建议的独立状态：

| 对象 | 状态语义 |
|---|---|
| 会话/任务 | idle、streaming、awaiting_input、completed、cancelled、failed；按框架能力映射 |
| 提案 | draft、validated、awaiting_confirmation、committed、rejected、stale、failed |
| 科学事实 | 已确认计划、推导值、实际记录、建议或未知；与现有来源/状态对齐 |

不要求为状态建立重复存储；现有数据模型若可表达则复用。框架 checkpoint 不是业务提交日志。

## 6. Evidence 与科研可靠性

来源包括用户确认、实际观测、原始数据、引用 Protocol、附件/文献、程序推导、模型建议。尽量复用既有诊断 source enum；证据引用保留文件/文档 ID、版本或哈希、页/段落定位及必要摘录。LLM 能说明不能确定什么；无来源不得虚构说明书、文献或检测结果。计算使用本地可验证工具，记录公式版本、输入、单位、输出与假设；如公式只在图像中，提取后用户确认再计算。科学审查仅为建议，不作为经过验证的实验安全承诺。

## 7. 跨平台部署契约（未定）

目标是桌面与手机均能打开当前文档、直接问答、查看/编辑适配组件，在权限范围内使用本地/远程数据，不依赖桌面一直在线。无模型/断网时原生操作仍可用；本地模型是可选，不是移动端前置条件。

至少比较四种拓扑：Go 进程内 runtime；桌面 sidecar + 手机远端/原生 adapter；自建跨平台 Harness 服务；受管 Durable runtime。另可研究混合部署，但必须说明会话迁移、数据一致性与能力降级，不能假设服务端能直接读手机文件或本地 Vault。

如果跨设备需要同步，单独明确实验文档与会话的同步方式、冲突处理、权限、附件选择性传输。远端只得到用户授权的必要上下文；远端模型工具请求由有权执行的客户端/Core 校验。跨平台不等于跨设备同步已解决。独立手机操作的目标范围与本地存储能力须核验；初期可分阶段，但不可把依赖桌面 Agent 的方案当最终目标。

## 8. 隐私、安全与成本

API key 存系统安全凭据，不进文档、日志或模型提示；远端代理需认证、隔离与传输保护。文档/网页/工具结果为不可信内容，不能改变工具权限；防提示注入、路径越权、秘密泄露与任意执行。工具权限最小化，附件发送范围可见，默认不上传整个 Vault；用户可删除会话及相关缓存（明确远端保留政策）。日志不含原始敏感数据，调试导出需脱敏。模型、网络、Token 预算、工具次数、超时可控；允许用户选择模型，区分普通追问与复杂任务；不强制昂贵推理或多 Agent。对已有实验数据执行回归和备份验证。
