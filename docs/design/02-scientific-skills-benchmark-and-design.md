# AsterNous 科研 Skill 体系深度对比调研与极简核心设计

- **状态**: `调研定稿待评审 [设计提议]`
- **日期**: 2026-12-13
- **核心结论**: **Skill 只承载高价值科学方法论与工程无法硬编码的科研判断力；一切工具语法与确定性逻辑（AsterML 块格式、Hashline `edit`、`viz` 组装、`calc` 调用、`source://` 路由）全部收口进 Tool Schema 与原生核心，绝不写进 Skill。**

---

## 1. 先划清边界：哪些东西**不应该**做成 Skill？

对照 Anthropic *Unhobbling Agent Harnesses* 与 *Skill Authoring Best Practices*，AsterNous 必须守住三条红线：
1. **工具语法不进 Skill**：模型不需要一份“怎么调用 `asterml` / `asterviz` / `calc` / `source://`”的 Skill——这些属于 Tool Schema 描述、`asterviz://catalog` 和报错自解释，写进 Skill 只会浪费 Token 且在工具升级时迅速过时。
2. **具体实验 SOP 不硬编码进内核**：不能内置“免疫荧光 Skill / Western Blot Skill / CCK-8 Skill / PCR Skill”。具体实验方案千差万别，硬编码几十份 SOP 会造成触发冲突与知识过时；特定方向 SOP 留给用户放到 `<Vault>/.asterlab/skills/` 扩展。
3. **重型 Python 生物信息管线不进内置 Skill**：移动端（iOS/Android）无 Python/BioPython/RDKit 运行时，内置 Skill 必须 **100% 面向 Pure-Go 4 原语生态**。

---

## 2. 成熟科研 Skill 生态横向对比调研 `[已调研]`

| 项目 / 来源 | 优点（值得吸收） | 缺点 / 不适配 AsterNous 之处（必须规避） |
|---|---|---|
| **`K-Dense-AI/scientific-agent-skills`**<br>*(原 `claude-scientific-skills`)* | • **硬件/物理操作硬门禁**：仿真全部离线，涉及真实移液/加热/硬件动作必须人工确认；<br>• 对接 `Protocols.io`、`Benchling` 等标准数据源的严谨思维 | • **极度偏重桌面 Python 脚本与大型生信库**（`Opentrons`、`PyLabRobot`、`Scanpy`、`RDKit`），在 Pure-Go 移动端无法运行；<br>• Skill 数量庞大，不适合作为轻量客户端内置基座 |
| **Stanford `Biomni` Know-How Library** | • 把“领域老手的隐性判断树与排错经验”沉淀成结构化 **Know-How 文档**（何时选何种策略、常见实验陷阱），而不是泛泛而谈的教程 | • 与特定数百个 Python 工具和生信数据库强绑定，文档体量偏大，直接塞入上下文会导致 Attention Dilution |
| **`medsci-skills`**<br>*(本机 `~/.agents/skills/` 实测：`design-study`, `self-review`, `search-lit`, `check-reporting`)* | • **`design-study` 的 Reconstruction Gate**：先复述重构研究问题、分析单元与时间点，让用户确认后再深审，防止方向审偏；<br>• **`self-review` 的 Floor vs Ceiling 双目标**：先过确定性底线门禁（不造假/不漏对照/无泄漏），再做 **减法 Pass（Ceiling）**，防止方案被过度防御性废话淹没；<br>• **`search-lit` 的 Anti-Hallucination 铁律**：所有文献必须经 API 实查，绝不凭记忆编造引用 | • 偏重 **临床科研与论文写作/审稿**（含大量医学报告规范与 Python 脚本路径），不能直接照搬到以**湿实验设计 + 实时实验记录**为核心的 AsterLab 前台 |
| **Anthropic *Claude for Life Sciences* + `agentskills.io` 规范** | • **三级渐进披露（Progressive Disclosure）**：Level 1 仅加载 `~80 tokens` 元数据，Level 2 按需读 `< 500 行` 核心指令，Level 3 按需读 `references/`；<br>• **Degrees of Freedom（自由度匹配）**：高风险数值/合规校验收紧自由度，开放探索放宽自由度；<br>• **ProtocolQA 思维**：专门训练识别缺失对照、时间冲突、错误稀释度 | • 依赖官方特定连接器生态；若不加节制，团队容易写出超过 500 行的冗长 `SKILL.md` |
| **本机现有 `lab-notebook` Skill**<br>*(用户 `~/.omp/agent/managed-skills/lab-notebook/`)* | • 极度贴合真实湿实验：**5 大核心实验室参数诊断**（对象/分组体系/孔板复孔与边缘 PBS 防蒸发/T0 时间线/读数指标）+ 高信噪比结构化记录 | • 把 **SVG 绘图规范与 ASCII 排版细节** 耦合进了同一个 Skill，在 AsterNous 中应把“画图/排版”彻底交给 `viz` 原语 |

---

## 3. AsterNous 最佳实践：极简 4 核心基础设施 Skill + 三级渐进披露

吸收以上 5 家所长、删掉所有冗余后，AsterNous 内核仅内置 **4 个高度正交、极简高信噪比的核心科研 Skill**（采用 `agentskills.io` 标准目录结构，每份 `SKILL.md` 正文严格控制在 **40–70 行**）：

```text
pkg/skills/builtin/
├── scientific-principles/
│   └── SKILL.md          # 科研认识论底线、自由度控制、数值与引用红线
├── experimental-design/
│   ├── SKILL.md          # Reconstruction Gate + 湿实验 5 要素 + 对照/随机化/时间窗
│   └── references/
│       ├── microplate-layout-rules.md      # 孔板对称排布 & 24h+ 边缘 PBS 防蒸发
│       └── control-design-checklist.md     # 空白/溶剂/阴性/阳性/时间对照核查
├── evidence-verification/
│   └── SKILL.md          # Quote-before-Synthesis、撤稿/预印本标注、种属/货号核验
└── scientific-critique/
    └── SKILL.md          # Fatal vs Fixable 分级、最小可行修复、Floor-then-Ceiling 减法原则
```

### 3.1 为什么只需要这 4 个？（分工完全正交）

1. **`scientific-principles`（科学认识论与底线，最高优先级）**
   - 借鉴：Anthropic *Concise & Degrees of Freedom* + AsterLab 8 态设计认知。
   - 核心规则：区分 `ConfirmedFact` / `UserConstraint` / `AISuggestion` / `RejectedOption`；**禁止心算单位换算与体积配液（必须调 `calc`）**；禁止编造文献、DOI、RRID 或实验参数；绝不复推已记录的 `RejectedOption`；按任务脆弱度切换自由度（探索阶段发散对比，定稿/配液阶段严格收敛）。
2. **`experimental-design`（实验设计与缺失信息诊断）**
   - 借鉴：`medsci-skills/design-study`（Reconstruction Gate）+ 用户 `lab-notebook`（5 大核心参数）+ `Biomni`（决策树思维）。
   - 核心规则：信息稀疏时先做 **5 要素诊断**（实验对象与基线、分组与对照、孔板/载体与独立生物学复孔 `n`、T0 与跨天时间窗约束、终末读数指标），给出 1–2 组有明确取舍的候选设计，待用户拍板核心假设后再细化。按需读取 `references/` 中的孔板边缘效应与对照清单。
3. **`evidence-verification`（外部证据核查与防幻觉）**
   - 借鉴：`medsci-skills/search-lit` + PaperQA2 *Quote-before-Synthesis* + `K-Dense-AI` 权威源分级。
   - 核心规则：引用任何浓度、孵育时长、抗体稀释比或药敏 MIC 前，必须先通过 `read("source://...")` / `doi://` / `rrid://` / `pubchem://` 拉取实证，**先摘录逐字原文片段再综合结论**；显式标注 `retracted: true` 与 `is_preprint: true`；核验物种/宿主/应用（IF vs WB vs IHC）是否匹配，无公开全文时诚实要求用户提供说明书 PDF 或截图。
4. **`scientific-critique`（科学审查与方案挑错）**
   - 借鉴：LAB-Bench *ProtocolQA* + `medsci-skills/self-review`（Severity + Floor/Ceiling）。
   - 核心规则：审查任何实验方案时按 **Fatal（缺关键对照/量纲错误/时间窗不可行/混用生物学与技术重复）** vs **Fixable（余量不足/边缘蒸发风险/步骤顺序可优化）** 分级，优先提出**最小可行修复**；并在方案准确后做一次 **Ceiling 减法检查**，去掉冗余废话，保证实验人员拿去就能在实验台执行。

---

## 4. 下一步演进建议

- 将现有 [`pkg/skills/`](../../pkg/skills/registry.go) 从扁平 `*.md` 升级为对齐 `agentskills.io` 的 **目录包 + 三级渐进披露**（`skill://index` 只输出 4 个 Level 1 元数据；`skill://<name>` 加载 Level 2；`skill://<name>/references/<file>` 按需加载 Level 3；保留 `<Vault>/.asterlab/skills/<name>/SKILL.md` 课题组覆写）。
- 现有 `pkg/skills/builtin/` 中偏工具操作类的 `scientific-composition`、`quantitative-reasoning`、`run-assistance` 直接退场或并入 Tool Schema / 上述 4 个核心 Skill，彻底实现**高信噪比、零冗余**。
