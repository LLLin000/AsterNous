# R5 · Native Tools First、统一 `source://` 读取格式与科研网站避坑架构

- **状态**: `[设计提议]`（工具架构与安全边界为设计提议；第 5 节 `knowledge-probe` 已实测 `[已测试]`）
- **日期**: 2026-12-13
- **核心定位**: **科研领域的 OMP（Native Tools First + Unified `source://` Read + Provider Abstraction + First-class AsterML/AsterViz）**，而非装满重型 MCP Server 的聊天软件。

---

## 1. 核心架构决策：为什么用 Native Tools First + 统一 `source://`

1. **Pure-Go 进程内调用优先（No Sidecar by Default）**：
   - 将原本一个 Go 函数或一次 HTTP 请求就能完成的检索、解析、计算与文档读写直接内建在 Pure-Go Harness 中，**不默认启动 Node.js / Python / Chromium 外部进程**，保证 Windows/macOS/Linux/Android/iOS 五端同构运行。
- **搜索与读取统一收口为 `source://` 格式**：
  - **Query URI 与结果句柄同构**：无论是本地文档、科学对象图、网页、文献、抗体 RRID 还是搜索本身，全部收敛到统一的 **`SourceRecord`（`source://<id>`）** 信封结构：
    - 搜索入口支持 Query URI（`source://search/lit?q=...`、`source://search/web?q=...`、`source://search/vault?q=...`），同时允许 `read` 附带可选结构化参数 `query`（防止 LLM 手拼复杂 PubMed 布尔表达式或中文时 URL 编码出错），底层 **100% 路由到同一个 `source://` Router**，返回缓存句柄 `source://s-001` 及其子条目引用（`doi://`、`pmid://`、`pmc://`、`rrid://`、`pubchem://`、`https://`、`vault://`、`asset://`、`asterml://`、`workspace://`）。
   - **大结果溢出自动落盘**：网页、PDF 说明书与论文全文绝不整篇塞入上下文，而是落盘至会话证据缓存并分配 `source://ref-xxx`，首轮只返回结构化元数据 + 有界摘录/章节目录；模型通过 `read("source://ref-xxx", section="methods")` 或 `page="3-5"` 按需精读，彻底解决上下文膨胀与 citation drift。

### 统一 `SourceRecord` 结构 `[设计提议]`

```json
{
  "source_id": "source://ref-001",
  "uri": "pmc://PMC7096075",
  "kind": "jats_xml | paper_meta | web_article | pdf_doc | reagent_rrid | compound_pubchem | search_results | vault_doc | asset",
  "trust": "authoritative_local | untrusted_external",
  "fetched_at": "2026-12-13T03:00:00Z",
  "sha256": "...",
  "title": "...",
  "metadata": {
    "doi": "10.xxxx/...",
    "pmid": "...",
    "pmcid": "PMC...",
    "retracted": false,
    "peer_reviewed": true,
    "title_match": "match | mismatch | unavailable"
  },
  "sections": [{"id": "methods", "title": "Materials and Methods", "byte_len": 4200}],
  "excerpt": "...",
  "byte_len": 4200
}
```

### OMP 风格 4 个正交原语 + Harness Gate 解耦（拒绝 MCP 式领域 RPC 堆砌）

借鉴 OMP 将工具收敛为极少数正交原语（`read` / `edit` / `bash` 等）的设计哲学，Scientific Harness **不把 `asterml_inspect`、`asterml_propose`、`design_state` 暴露成一堆类 MCP 的领域 RPC**，而是收敛为 **4 个正交核心原语**（可选附带 `write` 用于新建文件/工作区笔记），治理与审批职责彻底下沉到 **Harness Gate / Runtime 中间件**：

| # | 原语 | 职责与底层映射 | 正交边界说明 |
|---|---|---|---|
| 1 | `read(uri, options?)` | **唯一观测与检索入口**（合并原 `read` + `search` + `asterml_inspect` + `workspace` 读取） | 统一路由 `vault://`、`asterml://current/{raw,graph,objects,schedule,assess}`、`workspace://current`、`source://search/{lit,web,vault}?q=...`（支持可选 `query` 结构化参数）、`doi://`、`pmid://`、`pmc://`、`rrid://`、`pubchem://`、`https://`、`asset://`、`asterviz://catalog`、`skill://`、`source://ref-xxx`，以及按需惰性加载的 `mcp://` |
| 2 | `edit(uri, edits[])`<br>*(+ `write(uri, content)`)* | **纯正外科手术式文档编辑**（聚焦编辑工艺本身，取代 `asterml_propose`） | 针对 `.asterml` 混合文档采用**双模态精准锚点**：① Markdown 散文/步骤/观察使用 OMP 风格 **hashline 锚点**（`line:hash`，如 `42:a7f3`），行号漂移立即快速失败；② 结构化 fenced 块（`plate`、`group_table`、`calculator`、`param_table`、`timer`、`data_table`）使用 **稳定 `target_id` 局部 Patch**（底层翻译为 `astercmd`），并自动经 `asterdoc.Parse` 校验。<br>**治理完全解耦**：预览 diff、`ExpectedHash` 冲突拦截、`ModeLab` 写保护、用户确认（`ApprovalRequestFunc` / `WithGraphInterrupt`）与两阶段 Intent WAL 全部由 **Harness Gate** 在执行前透明拦截，不泄漏为 `*_propose` 工具 |
| 3 | `calc(expr, vars)` | **科学领域等价的确定性求值器**（等价于 Coding Agent 在移动端安全替代 `bash`/`eval`） | 调用 Quantity-Aware `scimath` 与 `astercore`，接受带单位 `{value, unit}` 变量或 `@plate`/`@data_table` 引用，执行量纲代数与统计计算，绝不在移动端依赖 shell/sidecar |
| 4 | `viz(action, payload)` | **AsterViz v2 声明式动态画布原语**（非一堆 `render_plate` RPC） | 支持 `compose`（声明 `inputs` + `derived` 量纲表达式 + 14 受约束原语）、局部 `patch` 与无损 `compile_to` `.asterml` |

> **外部 MCP 原则**：默认 **0 个 MCP Schema** 进入系统提示词；仅当用户显式配置外部/远端 MCP 时，经 `read("mcp://...")` 懒加载按需发现。
> **与现有 [`internal/state/deeplink.go`](../prototypes/mygo-run/internal/state/deeplink.go) 的边界**：OS 级深度链接继续保留 `asterlab://open|run|pantry`，内部 Harness 资源路由使用 `source://` / `vault://` / `asterml://` / `asterviz://` / `workspace://` 等虚拟协议，两者共享校验逻辑，不互相冲突。

---

## 2. 成熟开源实现借鉴矩阵（“抄作业清单”）

| 参考源 | 借鉴要点 |
|---|---|
| **`can1357/oh-my-pi`** (`packages/coding-agent/src/web/`, `src/internal-urls/`) | 多 Search Provider 降级链（Exa 首选，按凭据自动路由）、统一 `read` Scheme 路由、大输出溢出缓存、外部 MCP 惰性生命周期管理 |
| **`genomoncology/biomcp`**（Rust 单二进制） | 极简 `search` + `get` 文法、工具层先压成高信噪比紧凑 Markdown 投影再喂给模型 |
| **`Future-House/paper-qa`**（PaperQA2） | 撤稿检测 + **Quote-before-Synthesis**（先抽逐字原文片段再综合结论，防止 citation drift） |
| **`biocontext-ai/knowledgebase-mcp`** | **SciCrunch / Antibody Registry RRID API**（抗体宿主/克隆/厂商）与 **PubChem PUG REST**（精确 `MW` / CAS，直接喂给 `scimath`） |
| **本机 [`fetch_oa.py`](file:///C:/Users/Lin/.agents/skills/fulltext-retrieval/fetch_oa.py) & [`check_doi_record_match.py`](file:///C:/Users/Lin/.agents/skills/search-lit/scripts/check_doi_record_match.py)** | 6 级 OA 全文瀑布流（arXiv → Unpaywall → PMC 3 级 → OpenAlex → Crossref → Landing）；`%PDF-` 魔数 + `>= 10KB` 校验；Crossref `type` 容器拦截与 JATS 标签清洗后标题相似度核验 |
| **Pure-Go 提取库** | `markusmobius/go-trafilatura/v2`（100% Pure-Go 网页正文提取） + Go 标准库 `encoding/xml`（直接解析 Europe PMC JATS XML） |

---

## 3. 科研网站与学术 API 的 12 个真实大坑及 Go 工程防线

1. **PMC 网页端 PDF 的 JS PoW 挑战**：直连 `/pmc/articles/PMC.../pdf/` 常被 JS 拦截。**解法**：优先拉 Europe PMC REST `/{PMCID}/fullTextXML`（无 JS、且能直接按 `<sec>` 抽 `Methods`）；次选 `europepmc.org/backend/ptpmcrender.fcgi?accid=...&blobtype=pdf`；再选 `oa.fcgi`（`ftp://` 转 `https://`）。
2. **HTTP 200 的“假 PDF”**：Unpaywall/出版商链接遇付费墙或 Cloudflare 常返回 `200 OK` + HTML。**解法**：强制校验 `%PDF-` 魔数与 `len >= 10KB`，并用首页文本与预期标题核对（`title_match`）。
3. **DOI 指向“增刊/会议卷宗容器”**：模糊匹配得到的 DOI 常指向 `journal-issue` 或 `proceedings`。**解法**：Crossref `type` 必须落在文章类型白名单内，否则标 `DOI_IS_CONTAINER`。
4. **PubMed `efetch` XML 结构化摘要坑**：首段 `<AbstractText>` 常无 `Label` 属性，且内嵌 `<i>`/`<sup>`/`<sub>`。**解法**：`encoding/xml.Decoder` 逐 Token 拼装，保留分段标签与上下标语义。
5. **NCBI 限速与库隔离**：无 Key 限 **3 req/s**（有 Key 10 req/s），缺 `tool`/`email` 易被封；`db=pubmed` 与 `db=pmc` 隔离。**解法**：内置令牌桶限速 + 固定 `tool`/`email` + 官方 `idconv/v1.0` 转换 `PMID/DOI ↔ PMCID`。
6. **Europe PMC 同步滞后与预印本混排**：新论文滞后数天，且结果混有 bioRxiv/medRxiv。**解法**：并行查 PubMed 与 Europe PMC 去重，结果显式标出 `is_preprint` 与 `peer_reviewed`。
7. **OpenAlex `abstract_inverted_index`**：不返回明文摘要而返回词位置倒排索引。**解法**：Go 端 15 行重建还原摘要，请求带 `mailto=` 进入 Polite Pool。
8. **Unpaywall 假邮箱 422 与外链腐烂**：`example.com` 直接 422；OA 链接会随时间失效。**解法**：要求真实配置邮箱或跳过，仅缓存校验落盘后的 `source://` 快照，不把第三方链接当永久证据。
9. **撤稿与勘误隐形污染**：仅查标题摘要会误用已撤稿文献。**解法**：检查 Crossref `update-to` / `is-retracted-by` 与 PubMed `PublicationType`，在 `SourceRecord` 显式标红 `retracted: true`。
10. **bioRxiv / medRxiv 多版本**：同研究存在 v1/v2 及转正后正式期刊 DOI。**解法**：记录版本号与 `published` 正式 DOI 映射。
11. **抗体/试剂厂商反爬（Abcam/CST/Thermo/Sigma）**：直接抓产品页常遇 403/Cloudflare 或动态 JS PDF 链接，且并购常改货号。**解法**：**先查 SciCrunch RRID + PubChem + Exa**，遇付费/反爬直接引导用户拖入或拍照 PDF，绝不在端侧内嵌无头浏览器。
12. **Pure-Go PDF 提取遇多栏表格 & 中文缺失 `ToUnicode` CMap 乱码**：厂商说明书多为双栏紧凑表；中文 PDF 缺 `ToUnicode` 或用 `Identity-H` 复合字体时，轻量 Pure-Go PDF 库会吐乱码或无字。**解法**：文献优先 JATS XML；本地 PDF 先过 Pure-Go 提取 + **乱码/私用区比例探针**，不达标或含图表公式时自动路由到**按页转图 → 多模态视觉（VLM）提取 + 用户确认**。

---

## 4. 安全与持久化边界 `[设计提议]`

1. **SSRF 与路径越权硬拦截**：鉴于 `mygo.json` 启用了 iOS `NSAllowsLocalNetworking: true`，`https://` Handler **必须在 `net.Dialer` 层校验解析后的 IP，硬拒绝环回（`127.0.0.0/8`、`::1`）、RFC1918 私网与链路本地（`169.254.0.0/16`）地址**；`vault://` / `asset://` 校验 `filepath.EvalSymlinks` 严格落在 `VaultRoot` 内。
2. **Intent WAL（解决 R5.1 崩溃窗口与 Cache 清理丢幂等）**：
   - 将幂等账本迁出 `.asterlab/cache/`，移入受保护目录 `.asterlab/tx/wal.jsonl`；
   - 提交采用两阶段：**先追加 `pending` 意图记录（含 `idempotency_key`、`expected_hash`、`next_hash`）→ `WriteFileAtomic` 写 `.asterml` → 追加 `committed` 记录**。重启恢复时对照磁盘实际哈希，彻底消除写后崩溃重复执行风险。

---

## 5. 隔离实测记录（`research/poc/knowledge-probe`，`[已测试]`）

在隔离 Go 模块 [`research/poc/knowledge-probe/`](./poc/knowledge-probe/source.go) 中完成离线单元测试与 7 个真实科研端点的在线探测，并验证 `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build ./...` **退出码 0 通过**（完整原始日志见 [`research/evidence/knowledge-probe.txt`](./evidence/knowledge-probe.txt)）。

| 测试项 | URI | 实测耗时 | 状态 & 实测返回要点 |
|---|---|---|---|
| **离线防坑单元测试** | — | `< 0.01s` | `[已测试]` 覆盖 OpenAlex 倒排索引重建、Crossref 容器 DOI (`journal-issue`) 拒绝与 `update-to` 撤稿识别、PubMed 无标签首段 + `<sup>` 保留、JATS XML 章节抽取、HTTP 200 假 PDF 拦截、乱码探针、SSRF `127.0.0.1` 阻断、`source://` 分页回读 |
| **文献搜索** | `source://search/lit?q=Staphylococcus+aureus+biofilm+vancomycin` | `1.92s` | `[已测试]` 返回 `source://s-001`（5 条命中，正确区分 `MED` `peer_reviewed:true` 与 `PPR` `is_preprint:true`，并自动分配 `pmc://` / `doi://`）。**实测发现新细节**：Europe PMC JSON 标题偶含转义标签 `&lt;i&gt;`（后续正式实现需做 HTML entity + tag 清洗） |
| **Europe PMC 全文** | `pmc://PMC7096075` | `3.81s` | `[已测试]` 零 JS 挑战直接拉取 `42,589` bytes JATS XML 并切分为 **12 个结构化章节**（`source://ref-001`） |
| **PubMed + IDConv** | `pmid://32015508` | `4.71s` | `[已测试]` `efetch` XML 保留 `^1-3` 上标，且自动经 `idconv` 关联到 `pmcid: PMC7094943`（`source://ref-002`） |
| **DOI 聚合** | `doi://10.1038/s41586-020-2012-7` | `3.44s` | `[已测试]` Crossref 核验 `type: journal-article`、`retracted: false` + OpenAlex 倒排索引重建摘要 + `pmcid: PMC7095418`（`source://ref-003`） |
| **抗体 RRID** | `rrid://AB_90755` | `1.97s` | `[已测试]` SciCrunch Resolver 直接返回 `"Anti-Tyrosine Hydroxylase Antibody"`（`4,901` bytes JSON，`source://ref-004`） |
| **化合物 MW** | `pubchem://vancomycin` | `1.77s` | `[已测试]` PubChem PUG REST 直接返回 `CID: 14969`、`C66H75Cl2N9O24`、`MolecularWeight: 1449.2` g/mol（`source://ref-005`） |
| **网页正文提取** | `https://arriveguidelines.org/arrive-guidelines/study-design/1b/explanation` | `1.38s` | `[已测试]` `go-trafilatura/v2` 提取 `3,837` bytes 干净正文（`source://ref-006`）；**工程注意**：`go-trafilatura/v2` 会引入 `wasilibs/go-re2` + `tetratelabs/wazero`（虽为 Pure Go，但会增加二进制体积，需在正式接入前对比 `go-readability` 的体积差） |
