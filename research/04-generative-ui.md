# R4.1 · Generative Scientific UI（AsterViz v2）深度审计与 Level 4 PoC 报告

- **状态**: 现有代码缺口 `[已实现/部分支持]`，Quantity-Aware `scimath` 与 AsterViz v2 三场景交互内核 `[已测试]`（隔离 PoC），MyGo UI 实机截图验收 `[尚未验证]`
- **日期**: 2026-12-13

---

## 1. 现有 AsterViz / Manuscript / scimath 源码审计 `[已实现]`

对 `b3d2904` 的源码级审计表明，AsterLab 已具备声明式渲染骨架，但尚不足以支撑 Level 4 自由科学工作台：

| 层次 | 现有能力 `[已实现]` | 真实缺口与约束 |
|---|---|---|
| **Level 1 · 原子组件** | `internal/asterviz/` 已有孔板、容器、计算器、时间线等组件投影 | `renderer_mygo.go` 主要围绕预制场景（如硬编码 `DilutionParams`）渲染，LLM 无法自由组合未知参数面板 |
| **Level 2 · 语义组合** | `internal/manuscript/composition.go` 支持结构化组合与语义缩放 | 聊天态与手稿态尚未打通通用声明式布局原语的动态绑定 |
| **Level 3 · 科学手稿投影** | `internal/manuscript/projection.go` 可将冻结 `.asterml` 投影为手稿与 Run 视图 | `seh_vertical_slice_test.go:915` 显示：聊天中编辑后的场景 JSON 目前降级保存进 `prose` 块，**未无损编译回 `group_table` / `plate` / `calculator`** |
| **Level 4 · 交互工作台** | `internal/asterviz/declarative.go` 支持 `DeclarativeScenePayload` 与绑定位点 | ① **绑定键硬编码**：仅允许 7 个 `allowedBindTargets`（及 `module:<id>.<field>` / `well:<id>`）；② **无量纲计算缺口**：`internal/scimath/expr.go` 仅求值无量纲 `float64` 标量，混用单位（如 `4.5 mL - 22.5 uL`）若不先手动换算会算错，且无法拦截 `4.5 mL + 10 mg` |

> **关键结论**：存在 `DeclarativeScenePayload` 与渲染器，**不等于** LLM 已经能自由组合并建立跨组件确定性联动；同时严格禁止另建与 `AsterViz` 平行的渲染系统，必须在现有架构上补齐通用表达层。

---

## 2. AsterViz v2 通用能力栈升级方案 `[设计提议]`

1. **工具收敛为单一 `viz(action, payload)` 原语**：支持 `compose`（声明 `inputs` + `derived` + `constraints` + 受约束原语）、局部 `patch` 与 `compile_to`（调用 `astercmd` 写入正式 `.asterml`）。
2. **Quantity-Aware `scimath` 引擎**：所有输入携带 `{value, unit}`，内部归一化至国际标准量纲向量 `[Mass(g), Volume(L), Time(s), Amount(mol)]`，加减法与比较运算强制同量纲对齐，乘除法自动推导复合量纲（如 `mg/mL * mL -> mg`）。
3. **无损 `compile_to` 契约**：聊天中的交互式场景直接生成标准 `group_table`、`plate`、`calculator` 等 fenced 块，与人类在手稿中编辑的对象 **100% 同构**。

---

## 3. 隔离 PoC 验证结果（`research/poc/asterviz-v2-poc`，`[已测试]`）

在隔离模块 [`research/poc/asterviz-v2-poc/`](./poc/asterviz-v2-poc/scene.go) 中完成 Quantity-Aware 求值器与三场景交互引擎验证（`CGO_ENABLED=0 go test -v ./...` 全部 `PASS`，`GOOS=linux GOARCH=arm64 go build ./...` **退出码 0**；原始日志与编译产物见 [`research/evidence/asterviz-v2-poc.txt`](./evidence/asterviz-v2-poc.txt)）：

| 验证项 | 实测输入与交互 | 实测输出（0 LLM 调用） | 状态 |
|---|---|---|---|
| **量纲安全拦截** | `4.5 mL - 22.5 uL`；`4.5 mL + 10 mg` | 前者精确算出 `4477.5 uL`；后者立即报错 `dimension mismatch: cannot add/subtract Volume and Mass` | `[已测试]` |
| **场景 1 · 用量与孔板联动** | 4 组 × 3 复孔 × `100 uL` × `20%` → 局部 `Patch("replicates", 4)` | `12 wells / 300 uL / 360 uL / 1.44 mL` 实时重算为 `16 wells / 400 uL / 480 uL / 1.92 mL`，孔板自动重排 `A01..B04`，并无损编译为 `group_table` + `plate` + `calculator` | `[已测试]` |
| **场景 2 · 溶液稀释 `C1V1=C2V2`** | `C1=10 mg/mL, C2=50 ug/mL, V2=4.5 mL` → 调高 `C2` 超过 `C1` | 精确算出 `V1 = 22.5 uL`、`V_solvent = 4477.5 uL`；超限后即时触发约束告警 `目标浓度 C2 不得高于母液浓度 C1` | `[已测试]` |
| **场景 3 · 免疫荧光跨天时间约束** | `18:00` 一抗 `12 h` + 二抗 `1.5 h` vs 次日 `20:00` (`44 h`) 扫片窗口 → 延长一抗至 `26 h` | 初始 `ready_at = 31.5 h`（缓冲 `12.5 h`）；延长后实时触发告警 `操作完成时间晚于已预约次日 20:00 扫片窗口 (slack=-1.5 h)` | `[已测试]` |

---

## 4. 诚实边界与后续 G3 准入条件

- 本轮 PoC 验证了 **Pure-Go 响应式求值、量纲安全、跨组件派生与 `.asterml` 无损编译**，未修改 `prototypes/mygo-run/` 生产代码。
- 进入 G3 生产实现时，仍需将 `internal/asterviz/renderer_mygo.go` 对接真实 MyGo 控件渲染，并在桌面宽屏与 `402×874` 移动视口下完成真实截图验收（`[尚未验证]`）。
