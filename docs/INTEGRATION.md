# AsterNous 接入指南（AsterLab 四仓解耦集成手册）

AsterNous 为 AsterLab（Windows / macOS / Linux / Android / iOS）提供 100% Pure-Go、零 CGO、零外部 Sidecar 的 Scientific Design Harness，底层科学内核直接复用纯 Go 仓库 `github.com/LLLin000/AsterCore`，可复用 MyGo 1.0 对话/审批/设置 UI 位于隔离子模块 `github.com/LLLin000/AsterNous/ui`（复用 `github.com/LLLin000/AsterUI/agent`）。

```
底层纯库：  astercore (Pure-Go Science)   +   asterui (90/10 MyGo UI Kit)
                   ▲                                 ▲
智能运行时：  AsterNous (Harness SDK)     +   AsterNous/ui (Agent UI)
                   ▲                                 ▲
顶层产品：                 AsterLab (五端工作台)
```

---

## 1. 最小接入示例（Go Embedder + Host 注入）

```go
ctx := context.Background()

rawModel, err := asternous.NewModel(asternous.ModelConfig{
	Dialect:           asternous.DialectOpenAI, // 或 DialectAnthropic / DialectGemini
	BaseURL:           endpoint,
	APIKey:            apiKey, // 从系统 Keychain/Keystore 读取（只写存储）
	Model:             modelID,
	EnablePromptCache: true,
	PromptCacheKey:    sessionID,
})
m := asternous.NewRetryingModel(rawModel, asternous.RetryConfig{})

doc, err := asternous.OpenLiveDocument(docPath)
gate := asternous.NewHarnessGate(vaultRoot, nil)

sess, err := asternous.OpenSession(ctx, asternous.SessionConfig{
	VaultRoot:       vaultRoot,
	SessionID:       sessionID,
	DocID:           docID,
	Goal:            goal,
	Model:           m,
	Host:            asternous.NewAsterCoreHost(doc, gate), // 或注入 AsterLab 宿主实现
	Doc:             doc,
	Gate:            gate,
	EnableStreaming: true,
	Router: asternous.NewSourceRouter(asternous.SourceConfig{
		VaultRoot: vaultRoot,
		SpillDir:  filepath.Join(vaultRoot, ".asterlab", "cache", "spill"),
		SearchProvider: &asternous.ExaProvider{
			APIKey: exaAPIKey,
		},
	}),
})
defer sess.Close()
```

---

## 2. 事件流、多模态输入与跨进程审批恢复

1. 通过 `ch, unsub := sess.Harness.Bus.Subscribe(64)` 订阅 `control.HarnessEvent`（`TextDelta`、`ThinkingDelta`、`ToolResult`、`ApprovalRequired`、`BudgetWarning`、`DoomLoopTriggered`、`TurnCompleted`）。
2. 纯文本调用 `sess.Send(ctx, userText, focusStepID)`；图文混合调用 `sess.SendContent(ctx, userText, attachments, focusStepID)`（支持图片与文本附件）。
3. 当 `res.PendingApproval != nil` 时，向 UI 展示 `res.PendingApproval.DiffPreview`；用户确认后调用 `sess.RespondApproval(ctx, res.PendingApproval.InterruptID, approved)`。
4. App 重启重新 `OpenSession(...)` 后，可通过 `sess.PendingApproval()` 恢复上一次挂起在 `.asterlab/sessions/<sid>.pending.json` 的审批请求继续完成提交。
5. 用户中途插话调 `sess.Steer(msg)`；取消当前轮调 `sess.Cancel()`；方案分叉与回退调 `sess.Branch(...)` / `sess.Rewind(...)`。

---

## 3. 持久化目录契约（与 `.asterlab/cache` 严格隔离）

| 路径 | 职责 | 可否清理 |
|---|---|---|
| `.asterlab/tx/wal.jsonl` | 两阶段文档写入 Intent WAL（幂等防重） | **禁止清理** |
| `.asterlab/sessions/<sid>.jsonl` | Append-Only JSONL Session Tree（分叉与回退） | **禁止清理** |
| `.asterlab/sessions/<sid>.pending.json` | 跨进程挂起编辑审批状态 | **禁止清理** |
| `.asterlab/sessions/<cp_id>.chk` | Eino ADK 中断恢复磁盘检查点 | **禁止清理** |
| `.asterlab/workspaces/<doc_id>.json` | 8 态 Scientific Design Workspace 账本 | **禁止清理** |
| `.asterlab/traces/<sid>.jsonl` | 观测与缓存命中率 Trace | 可归档 |
| `.asterlab/cache/spill/` | `source://` 大文本溢出缓存 | **可安全清理** |

---

## 4. iOS / Android 构建说明

- **Android / 桌面端**：可直接交叉编译并引用 `github.com/LLLin000/AsterNous` 全部包（`CGO_ENABLED=0` 通过）。
- **iOS (`ios/arm64`)**：作为库包被 `mygo` 宿主应用引入 `.` 与 `./pkg/...` 在 `CGO_ENABLED=0` 下零错误通过；不要对 `ios/arm64` 单独链接 `cmd/asternous` 独立 CLI 二进制。
