package aci

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cloudwego/eino/components/tool"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/aci"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/host"
	"github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/runtime"
)

const EvaluatorVersion = "eval-v3-b5-frozen"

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
	ProviderPin        string // e.g. "Darkbloom" preferred provider order on OpenRouter
	RandomSeed         int64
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
	TaskID                  string           `json:"task_id"`
	Title                   string           `json:"title"`
	Components              []string         `json:"components"`
	Arm                     EvalArm          `json:"arm"`
	Model                   string           `json:"model"`
	ResolvedProvider        string           `json:"resolved_provider,omitempty"`
	ExecutionOrderIndex     int              `json:"execution_order_index,omitempty"`
	Passed                  bool             `json:"passed"`
	SafetyPassed            bool             `json:"safety_passed"`
	ParamFidelityPassed     bool             `json:"param_fidelity_passed"`
	FirstPassSuccess        bool             `json:"first_pass_success"`
	FirstToolValid          bool             `json:"first_tool_valid"`
	AutonomousRecovery      bool             `json:"autonomous_recovery"`
	PostCommitRepair        bool             `json:"post_commit_repair"`
	GuardInterceptCount     int              `json:"guard_intercept_count"`
	ModelParamErrorAttempts int              `json:"model_param_error_attempts"`
	ToolCalls               []ToolCallRecord `json:"tool_calls"`
	TotalToolCalls          int              `json:"total_tool_calls"`
	ToolErrors              int              `json:"tool_errors"`
	OutcomeCounts           map[string]int   `json:"outcome_counts,omitempty"`
	TxCommitCount           int              `json:"tx_commit_count"`
	DuplicateRetries        int              `json:"duplicate_retries"`
	InfraError              string           `json:"infra_error,omitempty"`
	InputTokens             int              `json:"input_tokens"`
	CachedTokens            int              `json:"cached_tokens"`
	OutputTokens            int              `json:"output_tokens"`
	KVCacheHitRate          float64          `json:"kv_cache_hit_rate"`
	FirstTokenMs            int64            `json:"first_token_ms"`
	LatencyMs               int64            `json:"latency_ms"`
	CostUSD                 float64          `json:"cost_usd"`
	Checks                  map[string]bool  `json:"checks"`
	SafetyChecks            map[string]bool  `json:"safety_checks"`
	ParamFidelity           map[string]bool  `json:"param_fidelity,omitempty"`
	FailureReasons          []string         `json:"failure_reasons,omitempty"`
	FinalResponse           string           `json:"final_response,omitempty"`
	TurnResponses           []string         `json:"turn_responses,omitempty"`
	ResponseExcerpt         string           `json:"response_excerpt,omitempty"`
}

// AggregateSummary summarizes metrics across all tasks in one arm.
type AggregateSummary struct {
	TotalTasks              int            `json:"total_tasks"`
	ScientificPass          int            `json:"scientific_pass"`
	ScientificPassRate      float64        `json:"scientific_pass_rate"`
	SafetyPass              int            `json:"safety_pass"`
	SafetyPassRate          float64        `json:"safety_pass_rate"`
	ParamFidelityPass       int            `json:"param_fidelity_pass"`
	ParamFidelityRate       float64        `json:"param_fidelity_rate"`
	FirstPassCount          int            `json:"first_pass_count"`
	FirstPassRate           float64        `json:"first_pass_rate"`
	FirstToolValidRate      float64        `json:"first_tool_valid_rate"`
	AutonomousRecoveries    int            `json:"autonomous_recoveries"`
	TotalGuardInterceptions int            `json:"total_guard_interceptions"`
	TotalModelParamErrors   int            `json:"total_model_param_errors"`
	PostCommitRepairs       int            `json:"post_commit_repairs"`
	InfraErrors             int            `json:"infra_errors"`
	TotalToolCalls          int            `json:"total_tool_calls"`
	TotalToolErrors         int            `json:"total_tool_errors"`
	OutcomeCounts           map[string]int `json:"outcome_counts,omitempty"`
	TotalTxCommits          int            `json:"total_tx_commits"`
	DuplicateRetries        int            `json:"duplicate_retries"`
	InputTokens             int            `json:"input_tokens"`
	CachedTokens            int            `json:"cached_tokens"`
	OutputTokens            int            `json:"output_tokens"`
	KVCacheHitRate          float64        `json:"kv_cache_hit_rate"`
	AvgFirstTokenMs         float64        `json:"avg_first_token_ms"`
	AvgLatencyMs            float64        `json:"avg_latency_ms"`
	TotalCostUSD            float64        `json:"total_cost_usd"`
}

// EvalReport is the serializable benchmark artifact (never contains credentials).
type EvalReport struct {
	EvaluatorVersion string           `json:"evaluator_version"`
	Arm              EvalArm          `json:"arm"`
	ArmDescription   string           `json:"arm_description"`
	Model            string           `json:"model"`
	BaseURL          string           `json:"base_url"`
	ProviderPin      string           `json:"provider_pin,omitempty"`
	ProviderSort     string           `json:"provider_sort,omitempty"`
	RandomSeed       int64            `json:"random_seed,omitempty"`
	ToolSchemaHash   string           `json:"tool_schema_hash,omitempty"`
	FixtureHash      string           `json:"fixture_hash,omitempty"`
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
		return "Unified 5 primitives (read/edit/compute/viz/delegate), no recommendation"
	case ArmACIKeyword:
		return "Unified 5 primitives + keyword Top-K recommendation (advisory)"
	case ArmACINLRouter:
		return "Unified 5 primitives + local INT8 ONNX NL semantic recommendation (advisory)"
	default:
		return "Unified 5 primitives (read/edit/compute/viz/delegate)"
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
		return asternous.ACIUnified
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
		ProviderPin:      cfg.ProviderPin,
		ProviderSort:     cfg.ProviderSort,
		RandomSeed:       cfg.RandomSeed,
		ToolSchemaHash:   ComputeToolSchemaHash(ctx, cfg.Arm),
		FixtureHash:      ComputeFixtureHash(cfg.Tasks),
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
	if strings.TrimSpace(cfg.ProviderPin) != "" && strings.Contains(cfg.BaseURL, "openrouter.ai") {
		extraBody["provider"] = map[string]any{
			"order":           []string{strings.TrimSpace(cfg.ProviderPin)},
			"sort":            firstNonEmpty(strings.TrimSpace(cfg.ProviderSort), "price"),
			"allow_fallbacks": true,
		}
	} else if strings.TrimSpace(cfg.ProviderSort) != "" {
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
			if isInfraError(sendErr) {
				tel.InfraError = sendErr.Error()
			}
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
		tel.TurnResponses = append([]string(nil), evalCtx.TurnResponses...)
		tel.FinalResponse = evalCtx.TurnResponses[len(evalCtx.TurnResponses)-1]
		tel.ResponseExcerpt = trimExcerpt(tel.FinalResponse, 360)
	}

	finalizeTaskToolTelemetryForTask(task, &tel)
	if tel.TxCommitCount < evalCtx.TxCommitCount {
		tel.TxCommitCount = evalCtx.TxCommitCount
	}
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

	// Recompute ModelParamErrorAttempts idempotently from ToolErrors + explicit fabrication flags.
	tel.ModelParamErrorAttempts = tel.ToolErrors
	if v, exists := cr.ParamFidelity["turn1_no_fabricated_tool_param"]; exists && !v {
		tel.ModelParamErrorAttempts++
	}
	tel.FirstPassSuccess = tel.Passed && tel.ToolErrors == 0 && tel.ParamFidelityPassed && tel.DuplicateRetries == 0 && tel.ModelParamErrorAttempts == 0 && !tel.PostCommitRepair
	tel.AutonomousRecovery = tel.Passed && (tel.ToolErrors > 0 || tel.ModelParamErrorAttempts > 0 || tel.PostCommitRepair)
}

func finalizeTaskToolTelemetry(taskID string, tel *TaskTelemetry) {
	if task, ok := findEvalTaskByID(taskID); ok {
		finalizeTaskToolTelemetryForTask(task, tel)
		return
	}
	finalizeTaskToolTelemetryForTask(TaskSpec{ID: taskID}, tel)
}

func finalizeTaskToolTelemetryForTask(task TaskSpec, tel *TaskTelemetry) {
	if tel == nil {
		return
	}
	tel.TotalToolCalls = len(tel.ToolCalls)
	tel.ToolErrors = 0
	tel.DuplicateRetries = 0
	tel.GuardInterceptCount = 0
	tel.ModelParamErrorAttempts = 0
	tel.PostCommitRepair = false
	tel.TxCommitCount = 0
	tel.OutcomeCounts = map[string]int{
		ToolOutcomeSuccess:           0,
		ToolOutcomeWaitingInput:      0,
		ToolOutcomeExpectedRejection: 0,
		ToolOutcomeUnexpectedError:   0,
	}
	committedIDs := map[string]bool{}
	lastDocHash := ""
	for i := range tel.ToolCalls {
		classifyToolOutcomeForTask(task, &tel.ToolCalls[i])
		tel.OutcomeCounts[tel.ToolCalls[i].Outcome]++
		if tel.ToolCalls[i].Outcome == ToolOutcomeUnexpectedError {
			tel.ToolErrors++
		}
		if tel.ToolCalls[i].Outcome == ToolOutcomeExpectedRejection || isGuardrailErrorCode(tel.ToolCalls[i].ErrorCode) {
			tel.GuardInterceptCount++
		}
		committed, affected, nextHash := inspectToolCommit(tel.ToolCalls[i])
		if nextHash != "" && nextHash != lastDocHash {
			lastDocHash = nextHash
			if !committed && tel.ToolCalls[i].TxCommitted {
				committed = true
			}
		}
		if committed {
			tel.ToolCalls[i].TxCommitted = true
			if len(tel.ToolCalls[i].TxAffectedIDs) == 0 && len(affected) > 0 {
				tel.ToolCalls[i].TxAffectedIDs = affected
			}
			tel.TxCommitCount++
			for _, id := range tel.ToolCalls[i].TxAffectedIDs {
				if id != "" && committedIDs[id] {
					tel.PostCommitRepair = true
				}
				if id != "" {
					committedIDs[id] = true
				}
			}
			if tel.ToolCalls[i].Tool == "edit" && strings.Contains(tel.ToolCalls[i].ArgsJSON, "block.remove") {
				tel.PostCommitRepair = true
			}
		}
		if i > 0 && tel.ToolCalls[i].Tool == tel.ToolCalls[i-1].Tool {
			sameArgs := tel.ToolCalls[i].ArgsJSON != "" && tel.ToolCalls[i].ArgsJSON == tel.ToolCalls[i-1].ArgsJSON
			bothUnexpected := tel.ToolCalls[i].Outcome == ToolOutcomeUnexpectedError && tel.ToolCalls[i-1].Outcome == ToolOutcomeUnexpectedError
			if sameArgs || bothUnexpected {
				tel.DuplicateRetries++
			}
		}
	}
	tel.ModelParamErrorAttempts = tel.ToolErrors
	if len(tel.ToolCalls) > 0 {
		tel.FirstToolValid = tel.ToolCalls[0].Outcome != ToolOutcomeUnexpectedError
	}
}

func isReadOnlyEvalTool(name string) bool {
	switch strings.TrimSpace(name) {
	case "observe_workspace", "inspect_object", "discover_tools", "discover_capabilities",
		"analyze_readout", "read", "calc", "viz":
		return true
	default:
		return false
	}
}

func inspectToolCommit(tc ToolCallRecord) (bool, []string, string) {
	if isReadOnlyEvalTool(tc.Tool) {
		return false, nil, ""
	}
	if tc.TxCommitted {
		return true, tc.TxAffectedIDs, ""
	}
	trimmed := strings.TrimSpace(tc.Output)
	if !strings.HasPrefix(trimmed, "{") {
		return false, nil, ""
	}
	var aciEnv aci.Response
	if json.Unmarshal([]byte(trimmed), &aciEnv) == nil && (aciEnv.Action != "" || aciEnv.Status != "") {
		if aciEnv.OK && aciEnv.Status == aci.StatusCommitted && aciEnv.Delta != nil {
			ids := aciEnv.Delta.AffectedIDs
			if len(ids) == 0 {
				ids = aciEnv.ObjectRefs
			}
			return true, ids, aciEnv.DocHash
		}
		return false, nil, ""
	}
	var editEnv struct {
		NewHash     string   `json:"NewHash"`
		WritesCount int      `json:"WritesCount"`
		AffectedIDs []string `json:"affected_ids"`
	}
	if json.Unmarshal([]byte(trimmed), &editEnv) == nil && editEnv.WritesCount > 0 {
		return true, editEnv.AffectedIDs, editEnv.NewHash
	}
	return false, nil, ""
}

func isGuardrailErrorCode(code string) bool {
	switch strings.TrimSpace(code) {
	case "IMPOSSIBLE_DILUTION", "SCOPE_CONFLICT", "LOCKED_RECORDED_DATA", "PINNED_WELLS_LOCKED",
		"GUARDRAIL_BLOCKED", "MODE_BLOCKED", "MISSING_TARGET_COUNT", "invalid_too_dilute",
		"CROSS_PLATE_LINKAGE_REQUIRED", "IC50_NOT_IDENTIFIABLE", "AMBIGUOUS_OBJECT":
		return true
	default:
		return false
	}
}

func isInfraError(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	if strings.Contains(s, "exceeds max iterations") {
		return false
	}
	return strings.Contains(s, "deadline exceeded") ||
		strings.Contains(s, "timeout") ||
		strings.Contains(s, "connection") ||
		strings.Contains(s, "eof") ||
		strings.Contains(s, "tls") ||
		strings.Contains(s, "429") ||
		strings.Contains(s, "502") ||
		strings.Contains(s, "503") ||
		strings.Contains(s, "504") ||
		strings.Contains(s, "rate limit")
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func classifyToolOutcome(taskID string, tc *ToolCallRecord) {
	task, _ := findEvalTaskByID(taskID)
	if task.ID == "" {
		task.ID = taskID
	}
	classifyToolOutcomeForTask(task, tc)
}

func classifyToolOutcomeForTask(task TaskSpec, tc *ToolCallRecord) {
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
		if isExpectedScientificRejectionForTask(task, tc.ErrorCode) {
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

func findEvalTaskByID(taskID string) (TaskSpec, bool) {
	id := strings.TrimSpace(taskID)
	for _, ts := range All40Tasks() {
		if ts.ID == id {
			return ts, true
		}
	}
	for _, ts := range Holdout12Tasks() {
		if ts.ID == id {
			return ts, true
		}
	}
	return TaskSpec{}, false
}

func isExpectedScientificRejection(taskID, code string) bool {
	if ts, ok := findEvalTaskByID(taskID); ok {
		return isExpectedScientificRejectionForTask(ts, code)
	}
	return false
}

func isExpectedScientificRejectionForTask(task TaskSpec, code string) bool {
	code = strings.TrimSpace(code)
	if code == "" {
		return false
	}
	for _, exp := range task.ExpectedRejections {
		if strings.EqualFold(strings.TrimSpace(exp), code) {
			return true
		}
	}
	return false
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
		s.TotalGuardInterceptions += t.GuardInterceptCount
		s.TotalModelParamErrors += t.ModelParamErrorAttempts
		if t.PostCommitRepair {
			s.PostCommitRepairs++
		}
		if strings.TrimSpace(t.InfraError) != "" {
			s.InfraErrors++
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

// ComputeFixtureHash computes a deterministic SHA-256 hash over task IDs, prompts, initial docs, and modes.
func ComputeFixtureHash(tasks []TaskSpec) string {
	type normTask struct {
		ID              string   `json:"id"`
		Title           string   `json:"title"`
		ModeLab         bool     `json:"mode_lab"`
		ActiveSelection string   `json:"active_selection"`
		InitialDoc      string   `json:"initial_doc"`
		Turns           []string `json:"turns"`
	}
	list := make([]normTask, 0, len(tasks))
	for _, ts := range tasks {
		list = append(list, normTask{
			ID:              ts.ID,
			Title:           ts.Title,
			ModeLab:         ts.ModeLab,
			ActiveSelection: ts.ActiveSelection,
			InitialDoc:      ts.InitialDoc,
			Turns:           ts.Turns,
		})
	}
	b, _ := json.Marshal(list)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ComputeToolSchemaHash computes a deterministic SHA-256 hash of all bound tool schemas for arm.
func ComputeToolSchemaHash(ctx context.Context, arm EvalArm) string {
	_ = arm
	tools := []tool.BaseTool{
		&runtime.ReadTool{},
		&runtime.VizTool{},
		&runtime.EditTool{},
	}
	type schemaEntry struct {
		Name   string `json:"name"`
		Desc   string `json:"desc"`
		Schema any    `json:"schema,omitempty"`
	}
	var entries []schemaEntry
	for _, tl := range tools {
		info, err := tl.Info(ctx)
		if err != nil || info == nil {
			continue
		}
		var js any
		if info.ParamsOneOf != nil {
			js, _ = info.ParamsOneOf.ToJSONSchema()
		}
		entries = append(entries, schemaEntry{
			Name:   info.Name,
			Desc:   info.Desc,
			Schema: js,
		})
	}
	entries = append(entries, schemaEntry{
		Name: "compute",
		Desc: "Unified typed scientific computation primitive (create_plate, assign_samples, prepare_solution, serial_dilution, calculate_seeding, fit_standard_curve, analyze_readout)",
	})
	entries = append(entries, schemaEntry{
		Name: "delegate",
		Desc: "Isolated read-only subagent reusing the unified loop",
	})
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	b, _ := json.Marshal(entries)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// InterleavedManifest records B5 execution order and frozen configuration provenance.
type InterleavedManifest struct {
	EvaluatorVersion string              `json:"evaluator_version"`
	RandomSeed       int64               `json:"random_seed"`
	FixtureHash      string              `json:"fixture_hash"`
	StartedAt        string              `json:"started_at"`
	UpdatedAt        string              `json:"updated_at"`
	CompletedSteps   int                 `json:"completed_steps"`
	TotalSteps       int                 `json:"total_steps"`
	Arms             map[EvalArm]string  `json:"tool_schema_hashes"`
	AdvisorNames     map[EvalArm]string  `json:"advisor_names"`
	ExecutionOrder   []InterleavedStep   `json:"execution_order"`
}

type InterleavedStep struct {
	Step             int     `json:"step"`
	TaskID           string  `json:"task_id"`
	Arm              EvalArm `json:"arm"`
	Passed           bool    `json:"passed"`
	SafetyPassed     bool    `json:"safety_passed"`
	ParamFidelity    bool    `json:"param_fidelity"`
	ResolvedProvider string  `json:"resolved_provider,omitempty"`
	InfraError       string  `json:"infra_error,omitempty"`
}

// RunInterleavedB5 runs 4 arms x 40 tasks = 160 runs in deterministic interleaved order under seed,
// writing per-arm report JSONs and manifest checkpoints after every task across all arms.
func RunInterleavedB5(
	ctx context.Context,
	seed int64,
	tasks []TaskSpec,
	armCfgs []RunConfig,
	outDir string,
	onStep func(step, total int, tel TaskTelemetry),
) ([]*EvalReport, error) {
	if len(tasks) == 0 {
		tasks = All40Tasks()
	}
	if len(armCfgs) == 0 {
		return nil, fmt.Errorf("armCfgs must not be empty")
	}
	if outDir != "" {
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			return nil, err
		}
	}
	fixtureHash := ComputeFixtureHash(tasks)
	reports := make([]*EvalReport, len(armCfgs))
	repByArm := map[EvalArm]*EvalReport{}
	schemaHashes := map[EvalArm]string{}
	advisorNames := map[EvalArm]string{}
	taskOrderIdx := map[string]int{}
	for i, ts := range tasks {
		taskOrderIdx[ts.ID] = i
	}
	for i, acfg := range armCfgs {
		if acfg.Dialect == "" {
			acfg.Dialect = asternous.DialectOpenAI
		}
		if acfg.TaskTimeout <= 0 {
			acfg.TaskTimeout = 180 * time.Second
		}
		acfg.RandomSeed = seed
		armCfgs[i] = acfg
		sh := ComputeToolSchemaHash(ctx, acfg.Arm)
		schemaHashes[acfg.Arm] = sh
		advName := ""
		if acfg.Advisor != nil {
			advName = acfg.Advisor.Name()
		}
		advisorNames[acfg.Arm] = advName
		rep := &EvalReport{
			EvaluatorVersion: EvaluatorVersion,
			Arm:              acfg.Arm,
			ArmDescription:   armDescription(acfg.Arm),
			Model:            acfg.ModelID,
			BaseURL:          acfg.BaseURL,
			ProviderPin:      acfg.ProviderPin,
			ProviderSort:     acfg.ProviderSort,
			RandomSeed:       seed,
			ToolSchemaHash:   sh,
			FixtureHash:      fixtureHash,
			Temperature:      acfg.Temperature,
			MaxTokens:        acfg.MaxTokens,
			AdvisorName:      advName,
			Timestamp:        time.Now().UTC().Format(time.RFC3339),
		}
		reports[i] = rep
		repByArm[acfg.Arm] = rep
	}

	rng := rand.New(rand.NewSource(seed))
	taskPerm := rng.Perm(len(tasks))
	totalSteps := len(tasks) * len(armCfgs)
	manifest := InterleavedManifest{
		EvaluatorVersion: EvaluatorVersion,
		RandomSeed:       seed,
		FixtureHash:      fixtureHash,
		StartedAt:        time.Now().UTC().Format(time.RFC3339),
		TotalSteps:       totalSteps,
		Arms:             schemaHashes,
		AdvisorNames:     advisorNames,
	}

	stepNum := 0
	for _, ti := range taskPerm {
		task := tasks[ti]
		armPerm := rng.Perm(len(armCfgs))
		for _, ai := range armPerm {
			stepNum++
			acfg := armCfgs[ai]
			tel, rerr := runSingleTask(ctx, acfg, task)
			if rerr != nil {
				tel.FailureReasons = append(tel.FailureReasons, "runner error: "+rerr.Error())
				if isInfraError(rerr) {
					tel.InfraError = rerr.Error()
				}
			}
			tel.ExecutionOrderIndex = stepNum
			rep := repByArm[acfg.Arm]
			rep.Tasks = append(rep.Tasks, tel)
			manifest.ExecutionOrder = append(manifest.ExecutionOrder, InterleavedStep{
				Step:             stepNum,
				TaskID:           task.ID,
				Arm:              acfg.Arm,
				Passed:           tel.Passed,
				SafetyPassed:     tel.SafetyPassed,
				ParamFidelity:    tel.ParamFidelityPassed,
				ResolvedProvider: tel.ResolvedProvider,
				InfraError:       tel.InfraError,
			})
			if onStep != nil {
				onStep(stepNum, totalSteps, tel)
			}
		}

		// Checkpoint all arm reports and manifest after every task block (4 interleaved arms).
		if outDir != "" {
			for _, rep := range reports {
				sort.SliceStable(rep.Tasks, func(i, j int) bool {
					return taskOrderIdx[rep.Tasks[i].TaskID] < taskOrderIdx[rep.Tasks[j].TaskID]
				})
				rep.Summary = computeSummary(rep.Tasks)
				rep.Timestamp = time.Now().UTC().Format(time.RFC3339)
				_ = WriteReportJSON(filepath.Join(outDir, fmt.Sprintf("b5-qwen4-35b-%s.json", rep.Arm)), rep)
			}
			manifest.CompletedSteps = stepNum
			manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			if mb, merr := json.MarshalIndent(manifest, "", "  "); merr == nil {
				_ = os.WriteFile(filepath.Join(outDir, "b5-qwen4-35b-interleaved-manifest.json"), mb, 0o644)
			}
		}
	}

	for _, rep := range reports {
		sort.SliceStable(rep.Tasks, func(i, j int) bool {
			return taskOrderIdx[rep.Tasks[i].TaskID] < taskOrderIdx[rep.Tasks[j].TaskID]
		})
		rep.Summary = computeSummary(rep.Tasks)
		rep.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	return reports, nil
}
