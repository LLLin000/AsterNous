# AsterNous Provider Auth & Wire Reference（权威对接清单）

> 本文档为 `AsterNous/pkg/auth` 与 `AsterNous/pkg/model` 的**唯一权威供应商认证对照表**，全部协议细节均已对照 `can1357/oh-my-pi`（`packages/catalog/src/compat/rules/auth/*.kdl` + `packages/ai/src/registry/oauth/*.ts`）与 `yetone/magpie`（`internal/provider/*.go`）核实。
>
> **铁律**：严禁为不支持公开个人 OAuth 的供应商伪造登录入口；凡新增或修改供应商接入方式，必须同步更新本表与 [`pkg/auth/providers.go`](../pkg/auth/providers.go)。

---

## 一、全量 22 家供应商登录方式总表

| # | Provider ID | 分组 (`LoginGroup`) | 真实接入方式 (`AuthKind`) | 推理方言 (`Dialect`) | 推理基址 (`DefaultBaseURL`) | 环境变量 | 备注 / 关键认证细节 |
|---|---|---|---|---|---|---|---|
| 1 | `deepseek` | *(独立置顶)* | **API Key** (`api_key`) | `openai` | `https://api.deepseek.com/v1` | `DEEPSEEK_API_KEY` | 控制台：`https://platform.deepseek.com/api_keys` |
| 2 | `openai-codex` | `openai` (OpenAI) | **订阅登录 · OAuth PKCE + Device Code** (`oauth_pkce`) | **`openai-responses`** | `https://chatgpt.com/backend-api/codex` | — | 见 §2.1（白名单端口 `1455`/`1457`，JWT 提取 `chatgpt-account-id`） |
| 3 | `openai` | `openai` (OpenAI) | **API Key** (`api_key`) | `openai` | `https://api.openai.com/v1` | `OPENAI_API_KEY` | 控制台：`https://platform.openai.com/api-keys` |
| 4 | `anthropic-oauth` | `anthropic` (Anthropic) | **订阅登录 · OAuth PKCE + `code#state` / `sk-ant-oat` Setup Token** (`oauth_pkce`) | `anthropic` | `https://api.anthropic.com` | — | 见 §2.2（必须走 `Authorization: Bearer` + `anthropic-beta`，不可用 `x-api-key`） |
| 5 | `anthropic` | `anthropic` (Anthropic) | **API Key** (`api_key`) | `anthropic` | `https://api.anthropic.com` | `ANTHROPIC_API_KEY` | 控制台：`https://console.anthropic.com/settings/keys`；走标准 `x-api-key` |
| 6 | `github-copilot` | *(独立)* | **订阅登录 · RFC 8628 Device Code** (`device_code`) | `openai` | `https://api.githubcopilot.com` | `GITHUB_TOKEN`, `GH_TOKEN` | 见 §2.3（先拿 GitHub OAuth token，再换短期 Copilot 会话 token） |
| 7 | `gemini` | *(独立)* | **仅 API Key** (`api_key`) | `gemini` | `https://generativelanguage.googleapis.com/v1beta` | `GEMINI_API_KEY`, `GOOGLE_API_KEY` | **严禁放假 OAuth**（见 §3 说明）；控制台：`https://aistudio.google.com/apikey` |
| 8 | `kimi-code` | `kimi` (Kimi / Moonshot) | **订阅登录 · RFC 8628 Device Code** (`device_code`) | `openai` | `https://api.kimi.com/coding/v1` | `KIMI_CODE_API_KEY` | 见 §2.4（`auth.kimi.com` 设备码 + `X-Msh-*` 设备指纹头） |
| 9 | `kimi` | `kimi` (Kimi / Moonshot) | **API Key** (`api_key`) | `openai` | `https://api.moonshot.cn/v1` | `MOONSHOT_API_KEY`, `KIMI_API_KEY` | 控制台：`https://platform.moonshot.cn/console/api-keys` |
| 10 | `glm-coding` | `glm` (智谱 GLM / Z.ai) | **Coding Plan API Key** (`api_key`) | `openai` | `https://open.bigmodel.cn/api/coding/paas/v4` | `ZHIPU_API_KEY`, `GLM_API_KEY` | 智谱 Coding Plan 实际通过专属 API Key 鉴权；控制台：`https://open.bigmodel.cn/usercenter/apikeys` |
| 11 | `glm` | `glm` (智谱 GLM / Z.ai) | **API Key** (`api_key`) | `openai` | `https://open.bigmodel.cn/api/paas/v4` | `ZHIPU_API_KEY`, `GLM_API_KEY` | 标准智谱开放平台端点 |
| 12 | `alibaba-coding` | `alibaba` (阿里云百炼 / Qwen) | **Coding Plan API Key** (`api_key`) | `openai` | `https://coding.dashscope.aliyuncs.com/v1` | `DASHSCOPE_API_KEY` | 阿里云百炼 Coding Plan 专属端点；控制台：`https://bailian.console.aliyun.com/?apiKey=1` |
| 13 | `alibaba` | `alibaba` (阿里云百炼 / Qwen) | **API Key** (`api_key`) | `openai` | `https://dashscope.aliyuncs.com/compatible-mode/v1` | `DASHSCOPE_API_KEY` | 标准百炼 DashScope 兼容端点 |
| 14 | `volcengine` | *(独立)* | **API Key** (`api_key`) | `openai` | `https://ark.cn-beijing.volces.com/api/v3` | `VOLCENGINE_API_KEY`, `ARK_API_KEY` | 火山引擎方舟 Ark；控制台：`https://console.volcengine.com/ark/region:ark+cn-beijing/apiKey` |
| 15 | `siliconflow` | *(独立)* | **API Key** (`api_key`) | `openai` | `https://api.siliconflow.cn/v1` | `SILICONFLOW_API_KEY` | 硅基流动；控制台：`https://cloud.siliconflow.cn/account/ak` |
| 16 | `minimax` | *(独立)* | **API Key** (`api_key`) | `openai` | `https://api.minimaxi.com/v1` | `MINIMAX_API_KEY` | MiniMax 开放平台；控制台：`https://platform.minimaxi.com/user-center/basic-information/interface-key` |
| 17 | `openrouter` | *(独立)* | **免注册 PKCE 一键登录 + API Key 双支持** (`oauth_pkce`) | `openai` | `https://openrouter.ai/api/v1` | `OPENROUTER_API_KEY` | 见 §2.5（零 Client ID PKCE 直接换出持久 `sk-or-...` Key，也可直接粘贴 Key） |
| 18 | `xai` | *(独立)* | **API Key** (`api_key`) | `openai` | `https://api.x.ai/v1` | `XAI_API_KEY` | 控制台：`https://console.x.ai/` |
| 19 | `mistral` | *(独立)* | **API Key** (`api_key`) | `openai` | `https://api.mistral.ai/v1` | `MISTRAL_API_KEY` | 控制台：`https://console.mistral.ai/api-keys/` |
| 20 | `ollama` | *(独立)* | **本地无密自动探测** (`local`) | `openai` | `http://127.0.0.1:11434/v1` | — | 自动探测 `GET http://127.0.0.1:11434/api/tags` 列出本机已装模型 |
| 21 | `lmstudio` | *(独立)* | **本地无密自动探测** (`local`) | `openai` | `http://127.0.0.1:1234/v1` | — | 自动探测 `GET http://127.0.0.1:1234/v1/models` 列出本机模型 |
| 22 | `custom` | *(独立)* | **自定义兼容端点** (`custom`) | `openai` / `openai-responses` / `anthropic` / `gemini` | 用户填写 | — | 支持手动配置 `BaseURL` + `Dialect` + `ModelID` + 可选 `APIKey` |

---

## 二、5 家真实 OAuth / Device Code 协议细节

### 2.1 ChatGPT Plus/Pro (`openai-codex`)
- **Client ID**：`app_EMoamEEZ73f0CkXaXp7hrann`
- **浏览器 PKCE**：
  - Authorize：`https://auth.openai.com/oauth/authorize`
  - Scopes：`openid profile email offline_access api.connectors.read api.connectors.invoke`
  - 额外参数：`id_token_add_organizations=true`、`codex_cli_simplified_flow=true`、`originator=asterlab`
  - **严格回调白名单**：仅允许 `http://localhost:1455/auth/callback`（端口占用时回退 `1457`，随机端口会被 OpenAI 拒绝）
  - Token 交换与刷新：`POST https://auth.openai.com/oauth/token`（`application/x-www-form-urlencoded`）
- **Device Code 备选**：
  - 申请：`POST https://auth.openai.com/api/accounts/deviceauth/usercode`（JSON）
  - 验证页：`https://auth.openai.com/codex/device`
  - 轮询：`POST https://auth.openai.com/api/accounts/deviceauth/token`（JSON）
- **JWT 身份与推理头**：
  - 从 `access_token` / `id_token` 的 JWT claim `https://api.openai.com/auth` 解出 `chatgpt_account_id`，从 `https://api.openai.com/profile` 解出 `email`；
  - 推理必须发往 **`https://chatgpt.com/backend-api/codex/responses`**（`DialectOpenAIResponses`），并附带 `Authorization: Bearer <access>` 与 `chatgpt-account-id: <account_id>`。

### 2.2 Claude Pro/Max (`anthropic-oauth`)
- **Client ID**：`9d1c250a-e61b-44d9-88ed-5944d1962f5e`
- **浏览器 PKCE**：
  - Authorize：`https://claude.ai/oauth/authorize`（带 `code=true`）
  - Scopes：`org:create_api_key user:profile user:inference user:sessions:claude_code`
  - 回调：`http://127.0.0.1:54545/callback`
  - Token 交换：`POST https://api.anthropic.com/v1/oauth/token`（**JSON body**，必须携带 `state`）
  - Token 刷新：`POST https://platform.claude.com/v1/oauth/token`（**JSON body**）
- **手动兜底与 Setup Token**：
  - 支持直接粘贴浏览器回调 URL、页面显示的 `code#state`，或 `claude setup-token` 产出的 `sk-ant-oat...` 长效令牌。
- **推理头差异**：
  - OAuth 令牌（`sk-ant-oat...` 或 `X-Anthropic-Auth-Mode: bearer`）发往 `https://api.anthropic.com/v1/messages` 时，**必须**用 `Authorization: Bearer <token>` + `anthropic-beta: oauth-2025-04-20,claude-code-20250219`，**严禁**同时发 `x-api-key`。

### 2.3 GitHub Copilot (`github-copilot`)
- **Client ID**：`Ov23li8tweQw6odWQebz`（公网 `github.com` 最小权限 `read:user`，对齐 `omp` `github-copilot.ts`）
- **Device Code 流程**：
  - `POST https://github.com/login/device/code`（`User-Agent: copilot-developer-action/0.0.1`）→ `POST https://github.com/login/oauth/access_token`
- **二次换票与推理头**：
  - 用 GitHub OAuth token 调 `GET https://api.github.com/copilot_internal/v2/token` 换取短期 Copilot 会话 token 与 `endpoints.api`（默认 `https://api.githubcopilot.com`）；
  - 推理必须携带 `Editor-Version: vscode/1.99.0`、`Copilot-Integration-Id: vscode-chat`、`Openai-Intent: conversation-panel`。

### 2.4 Kimi Code (`kimi-code`)
- **Client ID**：`17e5f671-d194-4dfb-9706-5516cb48c098`
- **Device Code 流程**：
  - `POST https://auth.kimi.com/api/oauth/device_authorization` → `POST https://auth.kimi.com/api/oauth/token`
- **设备指纹与推理端点**：
  - 推理走 `https://api.kimi.com/coding/v1`，携带 `X-Msh-Platform`、`X-Msh-Device-Id`、`X-Msh-Device-Model`（持久化在本机配置目录）。

### 2.5 OpenRouter (`openrouter`)
- **零 Client ID PKCE**：
  - 跳转：`https://openrouter.ai/auth?callback_url=http://localhost:54549/callback&code_challenge=<S256>&code_challenge_method=S256`（不校验 `state`）
  - 换票：`POST https://openrouter.ai/api/v1/auth/keys`（JSON `{code, code_verifier, code_challenge_method: "S256"}`）→ 返回永久 `key`（`sk-or-...`），落盘按持久密钥管理，无需刷新；
  - 同时支持用户在登录框里直接粘贴 `sk-or-...`。

---

## 三、为什么 Google Gemini 不提供 OAuth 登录

1. **Gemini CLI / Code Assist OAuth**：正如 `yetone/magpie` `internal/provider/google.go` 记录，Google 已停止对个人账号开放免费 Gemini CLI OAuth，仅企业付费的 Code Assist Standard/Enterprise 绑定自有 GCP 项目可用；
2. **Google AI Ultra OAuth (`omp` `google-ai-ultra.ts`)**：依赖 Google 专门给 `stencil-omp` 项目开白名单的桌面端 OAuth Client ID + RFC 9449 DPoP 设备绑定证明，第三方应用无法直接复用；
3. **结论**：AsterLab 对 Google Gemini 统一采用官方、稳定、跨桌面与移动端的 **Gemini API Key**（`https://generativelanguage.googleapis.com/v1beta`，一键打开 AI Studio `https://aistudio.google.com/apikey` 获取）。

---

## 四、凭据持久化与解析优先级

- **存储位置**：`<configDir>/auth.enc.json`（默认 `~/.asterlab/auth.enc.json`，文件权限 `0600`），使用 **AES-256-GCM + HKDF-SHA256** 加密，未签名开发版与正式发行版重启均自动记住登录态。
- **5 级解析优先级**：`Runtime 覆盖` → `已存 OAuth（单飞提前 5 分钟自动刷新）` → `已存 API Key / Custom` → `环境变量（20 个）` → `本地无密（Ollama / LM Studio）`。
- **安全接管规则**：`/login` 成功时，仅在当前无激活可用模型（或用户主动选择切换）时自动采用该服务商默认模型，不粗暴覆盖用户正在用的模型。
