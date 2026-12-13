# AsterNous 接入指南（AsterLab MyGo 五端集成手册）

AsterNous 为 AsterLab（Windows / macOS / Linux / Android / iOS）提供 100% Pure-Go、零 CGO、零外部 Sidecar 的 Scientific Design Harness。

---

## 1. 最小接入示例（Go Embedder）

```go
ctx := context.Background()

rawModel, err := asternous.NewModel(asternous.ModelConfig{
	Dialect:           asternous.DialectOpenAI, // 或 DialectAnthropic / DialectGemini
	BaseURL:           endpoint,
	APIKey:            apiKey, // 从系统 Keychain/Keystore 读取
	Model:             modelID,
	EnablePromptCache: true,
	PromptCacheKey:    sessionID,
})
m := asternous.NewRetryingModel(rawModel, asternous.RetryConfig{})

doc, err := asternous.OpenLiveDocument(docPath)
sess, err := asternous.OpenSession(ctx, asternous.SessionConfig{
	VaultRoot: vaultRoot,
	SessionID: sessionID,
	DocID:     docID,
	Goal:      goal,
	Model:     m,
	Doc:       doc,
	Gate:      asternous.NewHarnessGate(vaultRoot, nil),
	Router: asternous.NewSourceRouter(asternous.SourceConfig{
		VaultRoot: vaultRoot,
		SpillDir:  filepath.Join(vaultRoot, ".asterlab", "cache", "spill"),
	}),
})
defer sess.Close()
```

---

## 2. 订阅实时事件流与 UI 审批门禁

1. 通过 `ch, unsub := sess.Harness.Bus.Subscribe(64)` 订阅 `control.HarnessEvent`（`TextDelta`、`ThinkingDelta`、`ToolResult`、`ApprovalRequired`、`ContextCompacted`、`DoomLoopTriggered`、`TurnCompleted`）。
2. 调用 `res, err := sess.Send(ctx, userText, focusStepID)`。
3. 当 `res.PendingApproval != nil` 时，向 UI 展示 `res.PendingApproval.DiffPreview`；用户确认后调用 `sess.RespondApproval(ctx, res.PendingApproval.InterruptID, approved)`。
4. 用户中途插话直接调 `sess.Steer(msg)`；取消当前轮调 `sess.Cancel()`；方案分叉与回退调 `sess.Branch(...)` / `sess.Rewind(...)`。

---

## 3. 持久化目录契约（与 `.asterlab/cache` 严格隔离）

| 路径 | 职责 | 可否清理 |
|---|---|---|
| `.asterlab/tx/wal.jsonl` | 两阶段文档写入 Intent WAL（幂等防重） | **禁止清理** |
| `.asterlab/sessions/<sid>.jsonl` | Append-Only JSONL Session Tree（分叉与回退） | **禁止清理** |
| `.asterlab/sessions/<cp_id>.chk` | Eino ADK 中断恢复磁盘检查点 | **禁止清理** |
| `.asterlab/workspaces/<doc_id>.json` | 8 态 Scientific Design Workspace 账本 | **禁止清理** |
| `.asterlab/traces/<sid>.jsonl` | 观测与缓存命中率 Trace | 可归档 |
| `.asterlab/cache/spill/` | `source://` 大文本溢出缓存 | **可安全清理** |

---

## 4. iOS / Android 构建说明

- **Android / 桌面端**：可直接交叉编译并引用 `github.com/LLLin000/AsterNous` 全部包（`CGO_ENABLED=0` 通过）。
- **iOS (`ios/arm64`)**：作为库包被 `mygo` 宿主应用引入 `./pkg/...`（与根目录 `asternous` 包）在 `CGO_ENABLED=0` 下零错误通过；不要对 `ios/arm64` 单独链接 `cmd/asternous` 独立 CLI 二进制。
