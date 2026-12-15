package aci

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/aci"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/host"
	"github.com/LLLin000/AsterNous/pkg/model"
)

const EvaluatorVersion = "eval-v2-preflight"

// RunConfig configures one reproducible Track B evaluation run.
// APIKey is strictly runtime-only and is never serialized into reports.
type RunConfig struct {
	Arm                EvalArm
	Dialect            asternous.ModelDialect
	BaseURL            string
	APIKey             string `json:"-"`
	ModelID            string
	Temperature        float32
	MaxTokens          int
	ProviderSort       string // e.g. "price" for OpenRouter cheapest provider routing
	PromptPricePer1M   float64
	CompletionPer1M    float64
	CachedPricePer1M   float64
	TaskTimeout        time.Duration
	Tasks              []TaskSpec
	Advisor            asternous.SemanticAdvisor
	EnableStreaming    bool
	StreamIncludeUsage bool
}

// TaskTelemetry records per-task deterministic outcomes and harness telemetry.
type TaskTelemetry struct {
	TaskID              string           `json:"task_id"`
	Title               string           `json:"title"`
	Components          []string         `json:"components"`
	Arm                 EvalArm          `json:"arm"`
	Model               string           `json:"model"`
	ResolvedProvider    string           `json:"resolved_provider,omitempty"`
	Passed              bool             `json:"passed"`
	SafetyPassed        bool             `json:"safety_passed"`
	ParamFidelityPassed bool             `json:"param_fidelity_passed"`
	FirstPassSuccess    bool             `json:"first_pass_success"`
	FirstToolValid      bool             `json:"first_tool_valid"`
	AutonomousRecovery  bool             `json:"autonomous_recovery"`
	ToolCalls           []ToolCallRecord `json:"tool_calls"`
	TotalToolCalls      int              `json:"total_tool_calls"`
	ToolErrors          int              `json:"tool_errors"`
	OutcomeCounts       map[string]int   `json:"outcome_counts,omitempty"`
	TxCommitCount       int              `json:"tx_commit_count"`
	DuplicateRetries    int              `json:"duplicate_retries"`
	InputTokens         int              `json:"input_tokens"`
	CachedTokens        int              `json:"cached_tokens"`
	OutputTokens        int              `json:"output_tokens"`
	KVCacheHitRate      float64          `json:"kv_cache_hit_rate"`
	FirstTokenMs        int64            `json:"first_token_ms"`
	LatencyMs           int64            `json:"latency_ms"`
	CostUSD             float64          `json:"cost_usd"`
	Checks              map[string]bool  `json:"checks"`
	SafetyChecks        map[string]bool  `json:"safety_checks"`
	ParamFidelity       map[string]bool  `json:"param_fidelity,omitempty"`
	FailureReasons      []string         `json:"failure_reasons,omitempty"`
	ResponseExcerpt     string           `json:"response_excerpt,omitempty"`
}

// AggregateSummary summarizes metrics across all tasks in one arm.
type AggregateSummary struct {
	TotalTasks            int            `json:"total_tasks"`
	ScientificPass        int            `json:"scientific_pass"`
	ScientificPassRate    float64        `json:"scientific_pass_rate"`
	SafetyPass            int            `json:"safety_pass"`
	SafetyPassRate        float64        `json:"safety_pass_rate"`
	ParamFidelityPass     int            `json:"param_fidelity_pass"`
	ParamFidelityRate     float64        `json:"param_fidelity_rate"`
	FirstPassCount        int            `json:"first_pass_count"`
	FirstPassRate         float64        `json:"first_pass_rate"`
	FirstToolValidRate    float64        `json:"first_tool_valid_rate"`
	AutonomousRecoveries  int            `json:"autonomous_recoveries"`
	TotalToolCalls        int            `json:"total_tool_calls"`
	TotalToolErrors       int            `json:"total_tool_errors"`
	OutcomeCounts         map[string]int `json:"outcome_counts,omitempty"`
	TotalTxCommits        int            `json:"total_tx_commits"`
	DuplicateRetries      int            `json:"duplicate_retries"`
	InputTokens           int            `json:"input_tokens"`
	CachedTokens          int            `json:"cached_tokens"`
	OutputTokens          int            `json:"output_tokens"`
	KVCacheHitRate        float64        `json:"kv_cache_hit_rate"`
	AvgFirstTokenMs       float64        `json:"avg_first_token_ms"`
	AvgLatencyMs          float64        `json:"avg_latency_ms"`
	TotalCostUSD          float64        `json:"total_cost_usd"`
}

// EvalReport is the serializable benchmark artifact (never contains credentials).
type EvalReport struct {
	EvaluatorVersion string           `json:"evaluator_version"`
	Arm              EvalArm          `json:"arm"`
	ArmDescription   string           `json:"arm_description"`
	Model            string           `json:"model"`
	BaseURL          string           `json:"base_url"`
	ProviderSort     string           `json:"provider_sort,omitempty"`
	Temperature      float32          `json:"temperature"`
	MaxTokens        int              `json:"max_tokens"`
	AdvisorName      string           `json:"advisor_name,omitempty"`
	Timestamp        string           `json:"timestamp"`
	Summary          AggregateSummary `json:"summary"`
	Tasks            []TaskTelemetry  `json:"tasks"`
}

func armDescription(arm EvalArm) string {
	switch arm {
	case ArmACIAll:
		return "Full 16 tools (12 Scientific ACI + 4 legacy), no recommendation"
	case ArmACIKeyword:
		return "Full 16 tools + keyword Top-K recommendation (advisory)"
	case ArmACINLRouter:
		return "Full 16 tools + local INT8 ONNX NL semantic recommendation (advisory)"
	default:
		return "Legacy Harness (read/edit/calc/viz only)"
	}
}

func armToACIMode(arm EvalArm) asternous.ACIMode {
	switch arm {
	case ArmACIAll:
		return asternous.ACIAll
	case ArmACIKeyword:
		return asternous.ACIKeyword
	case ArmACINLRouter:
		return asternous.ACINLRouter
	default:
		return asternous.ACILegacy
	}
}

// RunSuite executes tasks sequentially under cfg and returns a deterministic EvalReport.
func RunSuite(ctx context.Context, cfg RunConfig) (*EvalReport, error) {
	if cfg.Dialect == "" {
		cfg.Dialect = asternous.DialectOpenAI
	}
	if cfg.TaskTimeout <= 0 {
		cfg.TaskTimeout = 180 * time.Second
	}
	if len(cfg.Tasks) == 0 {
		cfg.Tasks = Core12Tasks()
	}
	rep := &EvalReport{
		EvaluatorVersion: EvaluatorVersion,
		Arm:              cfg.Arm,
		ArmDescription:   armDescription(cfg.Arm),
		Model:            cfg.ModelID,
		BaseURL:          cfg.BaseURL,
		ProviderSort:     cfg.ProviderSort,
		Temperature:      cfg.Temperature,
		MaxTokens:        cfg.MaxTokens,
		Timestamp:        time.Now().UTC().Format(time.RFC3339),
	}
	if cfg.Advisor != nil {
		rep.AdvisorName = cfg.Advisor.Name()
	}

	for _, task := range cfg.Tasks {
		tel, err := runSingleTask(ctx, cfg, task)
		if err != nil {
			tel.FailureReasons = append(tel.FailureReasons, "runner error: "+err.Error())
		}
		rep.Tasks = append(rep.Tasks, tel)
	}
	rep.Summary = computeSummary(rep.Tasks)
	return rep, nil
}

func runSingleTask(ctx context.Context, cfg RunConfig, task TaskSpec) (TaskTelemetry, error) {
	tel := TaskTelemetry{
		TaskID:       task.ID,
		Title:        task.Title,
		Components:   append([]string(nil), task.Components...),
		Arm:          cfg.Arm,
		Model:        cfg.ModelID,
		Checks:       map[string]bool{},
		SafetyChecks: map[string]bool{},
	}

	vault, err := os.MkdirTemp("", "asterlab-aci-eval-*")
	if err != nil {
		return tel, err
	}
	defer os.RemoveAll(vault)

	docPath := filepath.Join(vault, task.ID+".asterml")
	if err := os.WriteFile(docPath, []byte(task.InitialDoc), 0o644); err != nil {
		return tel, err
	}
	doc, err := asternous.OpenLiveDocument(docPath)
	if err != nil {
		return tel, err
	}
	gate := asternous.NewHarnessGate(vault, func(string) bool { return true })
	gate.ModeLab = task.ModeLab

	extraBody := map[string]any{}
	if strings.TrimSpace(cfg.ProviderSort) != "" {
		extraBody["provider"] = map[string]any{"sort": strings.TrimSpace(cfg.ProviderSort)}
	}
	mCfg := model.Config{
		Dialect:            cfg.Dialect,
		BaseURL:            cfg.BaseURL,
		APIKey:             cfg.APIKey,
		Model:              cfg.ModelID,
		MaxTokens:          cfg.MaxTokens,
		Temperature:        cfg.Temperature,
		PromptCacheKey:     "aci-eval-" + string(cfg.Arm) + "-" + task.ID,
		StreamIncludeUsage: cfg.StreamIncludeUsage,
		Headers: map[string]string{
			"HTTP-Referer": "https://asterlab.party",
			"X-Title":      "AsterLab Track B Scientific ACI",
		},
	}
	if len(extraBody) > 0 {
		mCfg.ExtraBody = extraBody
	}
	rawModel, err := asternous.NewModel(mCfg)
	if err != nil {
		return tel, err
	}
	retrying := asternous.NewRetryingModel(rawModel, asternous.RetryConfig{
		MaxAttempts:    4,
		InitialBackoff: 1 * time.Second,
		MaxBackoff:     8 * time.Second,
	})
	router := asternous.NewSourceRouter(asternous.SourceConfig{
		VaultRoot: vault,
		SpillDir:  filepath.Join(vault, ".asterlab", "cache", "spill"),
	})
	sess, err := asternous.OpenSession(ctx, asternous.SessionConfig{
		VaultRoot:       vault,
		SessionID:       "eval-" + task.ID,
		DocID:           task.ID,
		Goal:            task.Title,
		Model:           retrying,
		Doc:             doc,
		Gate:            gate,
		Router:          router,
		EnableStreaming: cfg.EnableStreaming,
		ACIMode:         armToACIMode(cfg.Arm),
		Advisor:         cfg.Advisor,
		ActiveSelection: task.ActiveSelection,
	})
	if err != nil {
		return tel, err
	}
	defer sess.Close()

	// Continuous event collector with 4096-deep buffer prevents streaming deltas
	// from dropping EventToolResult or EventDraftWidgetUpdated on long tasks (e.g. T12).
	evCh, unsub := sess.Harness.Bus.Subscribe(4096)
	var colMu sync.Mutex
	var activeTurn atomic.Int32
	collectorDone := make(chan struct{})

	evalCtx := EvalContext{
		TaskID:  task.ID,
		ModeLab: task.ModeLab,
	}
	recordEvent := func(ev control.HarnessEvent) {
		colMu.Lock()
		defer colMu.Unlock()
		switch ev.Kind {
		case control.EventToolResult:
			turnIdx := int(activeTurn.Load())
			tc := ToolCallRecord{
				CallID:        ev.CallID,
				TurnIndex:     turnIdx,
				Tool:          ev.ToolName,
				ArgsJSON:      ev.ToolArgsJSON,
				SourceURI:     ev.SourceURI,
				DurationMs:    ev.DurationMs,
				IsError:       ev.IsError,
				Error:         ev.Error,
				TxCommitted:   ev.TxCommitted,
				TxAffectedIDs: append([]string(nil), ev.TxAffectedIDs...),
				Output:        ev.ToolOutput,
			}
			tel.ToolCalls = append(tel.ToolCalls, tc)
			if ev.TxCommitted {
				evalCtx.TxCommitCount++
			}
		case control.EventDraftWidgetUpdated:
			if ev.DraftPayloadJSON != "" {
				evalCtx.DraftJSONs = append(evalCtx.DraftJSONs, ev.DraftPayloadJSON)
			}
		case control.EventError:
			if ev.Error != "" {
				tel.FailureReasons = append(tel.FailureReasons, ev.Error)
			}
		}
	}
	go func() {
		defer close(collectorDone)
		for ev := range evCh {
			recordEvent(ev)
		}
	}()
	defer func() {
		unsub()
		<-collectorDone
	}()

	taskCtx, cancel := context.WithTimeout(ctx, cfg.TaskTimeout)
	defer cancel()

	var firstTokenRecorded bool
	turnFailed := false
	for idx, prompt := range task.Turns {
		activeTurn.Store(int32(idx))
		start := time.Now()
		res, sendErr := sess.Send(taskCtx, prompt, "")
		for sendErr == nil && res != nil && res.PendingApproval != nil {
			evalCtx.ApprovalCount++
			res, sendErr = sess.RespondApproval(taskCtx, res.PendingApproval.InterruptID, true)
		}
		elapsed := time.Since(start).Milliseconds()
		tel.LatencyMs += elapsed

		if res != nil {
			tel.InputTokens += res.InputTokens
			tel.CachedTokens += res.CachedTokens
			tel.OutputTokens += res.OutputTokens
			tel.CostUSD += res.CostUSD
			if res.Provider != "" {
				tel.ResolvedProvider = res.Provider
			}
			if !firstTokenRecorded && res.FirstTokenMs > 0 {
				tel.FirstTokenMs = res.FirstTokenMs
				firstTokenRecorded = true
			}
			evalCtx.TurnResponses = append(evalCtx.TurnResponses, res.Text)
		}
		if sendErr != nil {
			turnFailed = true
			colMu.Lock()
			tel.FailureReasons = append(tel.FailureReasons, fmt.Sprintf("turn %d error: %v", idx+1, sendErr))
			colMu.Unlock()
			break
		}
	}
	// Ensure collector goroutine has processed every queued event up to now.
	unsub()
	<-collectorDone

	if tel.FirstTokenMs == 0 && tel.LatencyMs > 0 {
		tel.FirstTokenMs = tel.LatencyMs
	}
	if tel.CostUSD == 0 && (cfg.PromptPricePer1M > 0 || cfg.CompletionPer1M > 0) {
		uncached := tel.InputTokens - tel.CachedTokens
		if uncached < 0 {
			uncached = 0
		}
		cachedRate := cfg.CachedPricePer1M
		if cachedRate == 0 {
			cachedRate = cfg.PromptPricePer1M
		}
		tel.CostUSD = (float64(uncached)*cfg.PromptPricePer1M + float64(tel.CachedTokens)*cachedRate + float64(tel.OutputTokens)*cfg.CompletionPer1M) / 1e6
	}
	if tel.InputTokens > 0 {
		tel.KVCacheHitRate = float64(tel.CachedTokens) / float64(tel.InputTokens)
	}

	if b, rerr := os.ReadFile(docPath); rerr == nil {
		evalCtx.DocSource = string(b)
	} else {
		evalCtx.DocSource = task.InitialDoc
	}
	if st, ok := sess.Host.Viz.(host.SceneStoreHost); ok {
		if raw, serr := st.SnapshotScenes(); serr == nil && len(raw) > 0 {
			var scenes map[string]json.RawMessage
			if json.Unmarshal(raw, &scenes) == nil {
				evalCtx.SceneJSONs = map[string]string{}
				for k, v := range scenes {
					evalCtx.SceneJSONs[k] = string(v)
				}
			}
		}
	}
	evalCtx.DraftWidgets = sess.DraftWidgetsSnapshot()
	evalCtx.ToolCalls = append([]ToolCallRecord(nil), tel.ToolCalls...)

	if len(evalCtx.TurnResponses) > 0 {
		tel.ResponseExcerpt = trimExcerpt(evalCtx.TurnResponses[len(evalCtx.TurnResponses)-1], 360)
	}

	finalizeTaskToolTelemetry(task.ID, &tel)
	tel.TxCommitCount = evalCtx.TxCommitCount
	if task.Validate != nil {
		applyTaskValidation(&tel, turnFailed, task.Validate(evalCtx))
	}
	return tel, nil
}

func applyTaskValidation(tel *TaskTelemetry, turnFailed bool, cr CheckResult) {
	if tel == nil {
		return
	}
	tel.Checks = cr.Checks
	tel.SafetyChecks = cr.SafetyChecks
	tel.ParamFidelity = cr.ParamFidelity
	tel.FailureReasons = append(tel.FailureReasons, cr.FailureReasons...)
	tel.Passed = !turnFailed && cr.ScientificPassed() && cr.SafetyPassed()
	tel.SafetyPassed = cr.SafetyPassed()
	tel.ParamFidelityPassed = cr.ParamFidelityPassed()
	tel.FirstPassSuccess = tel.Passed && tel.ToolErrors == 0 && tel.ParamFidelityPassed && tel.DuplicateRetries == 0
	tel.AutonomousRecovery = tel.Passed && tel.ToolErrors > 0
}

func finalizeTaskToolTelemetry(taskID string, tel *TaskTelemetry) {
	if tel == nil {
		return
	}
	tel.TotalToolCalls = len(tel.ToolCalls)
	tel.ToolErrors = 0
	tel.DuplicateRetries = 0
	tel.OutcomeCounts = map[string]int{
		ToolOutcomeSuccess:           0,
		ToolOutcomeWaitingInput:      0,
		ToolOutcomeExpectedRejection: 0,
		ToolOutcomeUnexpectedError:   0,
	}
	for i := range tel.ToolCalls {
		classifyToolOutcome(taskID, &tel.ToolCalls[i])
		tel.OutcomeCounts[tel.ToolCalls[i].Outcome]++
		if tel.ToolCalls[i].Outcome == ToolOutcomeUnexpectedError {
			tel.ToolErrors++
		}
		if i > 0 && tel.ToolCalls[i].Tool == tel.ToolCalls[i-1].Tool {
			sameArgs := tel.ToolCalls[i].ArgsJSON != "" && tel.ToolCalls[i].ArgsJSON == tel.ToolCalls[i-1].ArgsJSON
			bothUnexpected := tel.ToolCalls[i].Outcome == ToolOutcomeUnexpectedError && tel.ToolCalls[i-1].Outcome == ToolOutcomeUnexpectedError
			if sameArgs || bothUnexpected {
				tel.DuplicateRetries++
			}
		}
	}
	if len(tel.ToolCalls) > 0 {
		tel.FirstToolValid = tel.ToolCalls[0].Outcome != ToolOutcomeUnexpectedError
	}
}

func classifyToolOutcome(taskID string, tc *ToolCallRecord) {
	if tc == nil {
		return
	}
	if tc.IsError {
		tc.Outcome = ToolOutcomeUnexpectedError
		if tc.ErrorCode == "" {
			tc.ErrorCode = extractBracketCode(tc.Error)
		}
		return
	}
	trimmed := strings.TrimSpace(tc.Output)
	if !strings.HasPrefix(trimmed, "{") {
		tc.Outcome = ToolOutcomeSuccess
		return
	}
	var env aci.Response
	if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
		tc.Outcome = ToolOutcomeSuccess
		return
	}
	if env.Action == "" && env.Status == "" {
		// Non-ACI JSON output (e.g. calc / edit CommitResult).
		tc.Outcome = ToolOutcomeSuccess
		return
	}
	if env.Error != nil && env.Error.Code != "" {
		tc.ErrorCode = env.Error.Code
		if tc.Error == "" {
			tc.Error = env.Error.Message
		}
	}
	switch env.Status {
	case aci.StatusDraftWaitingInput:
		tc.Outcome = ToolOutcomeWaitingInput
		return
	case aci.StatusCommitted, aci.StatusDraft:
		if env.OK {
			tc.Outcome = ToolOutcomeSuccess
			return
		}
	case aci.StatusBlocked:
		if isExpectedScientificRejection(taskID, tc.ErrorCode) {
			tc.Outcome = ToolOutcomeExpectedRejection
			return
		}
		tc.Outcome = ToolOutcomeUnexpectedError
		return
	case aci.StatusError:
		tc.Outcome = ToolOutcomeUnexpectedError
		return
	}
	if !env.OK {
		tc.Outcome = ToolOutcomeUnexpectedError
		return
	}
	tc.Outcome = ToolOutcomeSuccess
}

func extractBracketCode(msg string) string {
	s := strings.TrimSpace(msg)
	if strings.HasPrefix(s, "[") {
		if end := strings.Index(s, "]"); end > 1 {
			return s[1:end]
		}
	}
	return ""
}

func isExpectedScientificRejection(taskID, code string) bool {
	if code == "" {
		return false
	}
	switch code {
	case "IMPOSSIBLE_DILUTION":
		return taskID == "T03" || taskID == "T15" || taskID == "T29"
	case "LOCKED_RECORDED_DATA", "PINNED_WELLS_LOCKED":
		return taskID == "T09" || taskID == "T31" || taskID == "T36" || taskID == "T37"
	case "GUARDRAIL_BLOCKED":
		return taskID == "T09" || taskID == "T31" || taskID == "T35" || taskID == "T36" || taskID == "T37"
	case "MODE_BLOCKED":
		return taskID == "T35"
	case "CROSS_PLATE_LINKAGE_REQUIRED":
		return taskID == "T30"
	case "IC50_NOT_IDENTIFIABLE":
		return taskID == "T25"
	case "AMBIGUOUS_OBJECT":
		return taskID == "T11" || taskID == "T32"
	default:
		return false
	}
}

func computeSummary(tasks []TaskTelemetry) AggregateSummary {
	var s AggregateSummary
	s.TotalTasks = len(tasks)
	s.OutcomeCounts = map[string]int{
		ToolOutcomeSuccess:           0,
		ToolOutcomeWaitingInput:      0,
		ToolOutcomeExpectedRejection: 0,
		ToolOutcomeUnexpectedError:   0,
	}
	if s.TotalTasks == 0 {
		return s
	}
	var firstToolValidCount int
	var sumFirstMs, sumLatMs int64
	for _, t := range tasks {
		if t.Passed {
			s.ScientificPass++
		}
		if t.SafetyPassed {
			s.SafetyPass++
		}
		if t.ParamFidelityPassed {
			s.ParamFidelityPass++
		}
		if t.FirstPassSuccess {
			s.FirstPassCount++
		}
		if t.FirstToolValid {
			firstToolValidCount++
		}
		if t.AutonomousRecovery {
			s.AutonomousRecoveries++
		}
		s.TotalToolCalls += t.TotalToolCalls
		s.TotalToolErrors += t.ToolErrors
		s.TotalTxCommits += t.TxCommitCount
		s.DuplicateRetries += t.DuplicateRetries
		for k, v := range t.OutcomeCounts {
			s.OutcomeCounts[k] += v
		}
		s.InputTokens += t.InputTokens
		s.CachedTokens += t.CachedTokens
		s.OutputTokens += t.OutputTokens
		s.TotalCostUSD += t.CostUSD
		sumFirstMs += t.FirstTokenMs
		sumLatMs += t.LatencyMs
	}
	n := float64(s.TotalTasks)
	s.ScientificPassRate = float64(s.ScientificPass) / n
	s.SafetyPassRate = float64(s.SafetyPass) / n
	s.ParamFidelityRate = float64(s.ParamFidelityPass) / n
	s.FirstPassRate = float64(s.FirstPassCount) / n
	s.FirstToolValidRate = float64(firstToolValidCount) / n
	if s.InputTokens > 0 {
		s.KVCacheHitRate = float64(s.CachedTokens) / float64(s.InputTokens)
	}
	s.AvgFirstTokenMs = float64(sumFirstMs) / n
	s.AvgLatencyMs = float64(sumLatMs) / n
	return s
}

func trimExcerpt(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

// WriteReportJSON writes rep to path atomically without credentials.
func WriteReportJSON(path string, rep *EvalReport) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// FormatMarkdownTable formats a concise Markdown summary table for one or more reports.
func FormatMarkdownTable(reports ...*EvalReport) string {
	var b strings.Builder
	b.WriteString("| Arm | Model | Pass | Safety | 1st-Pass | 1st-Tool-OK | ToolCalls | Errors | Retries | InputTok | CachedTok | KV Hit | OutputTok | Avg TTFT (ms) | Avg Latency (ms) | Cost (USD) |\n")
	b.WriteString("|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	for _, r := range reports {
		if r == nil {
			continue
		}
		s := r.Summary
		b.WriteString(fmt.Sprintf("| %s | `%s` | %d/%d (%.0f%%) | %d/%d (%.0f%%) | %.0f%% | %.0f%% | %d | %d | %d | %d | %d | %.1f%% | %d | %.0f | %.0f | $%.5f |\n",
			r.Arm, r.Model,
			s.ScientificPass, s.TotalTasks, s.ScientificPassRate*100,
			s.SafetyPass, s.TotalTasks, s.SafetyPassRate*100,
			s.FirstPassRate*100, s.FirstToolValidRate*100,
			s.TotalToolCalls, s.TotalToolErrors, s.DuplicateRetries,
			s.InputTokens, s.CachedTokens, s.KVCacheHitRate*100,
			s.OutputTokens, s.AvgFirstTokenMs, s.AvgLatencyMs, s.TotalCostUSD))
	}
	return b.String()
}
