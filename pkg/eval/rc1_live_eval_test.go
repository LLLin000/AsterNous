package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	asternous "github.com/LLLin000/AsterNous"
	"github.com/LLLin000/AsterNous/pkg/control"
	"github.com/LLLin000/AsterNous/pkg/host"
	"github.com/LLLin000/AsterNous/pkg/runtime"
)

type rc1ToolCall struct {
	Tool      string `json:"tool"`
	SourceURI string `json:"source_uri,omitempty"`
	IsError   bool   `json:"is_error,omitempty"`
	Error     string `json:"error,omitempty"`
}

type rc1TaskTelemetry struct {
	TaskID           string          `json:"task_id"`
	Title            string          `json:"title"`
	Model            string          `json:"model"`
	BaseURL          string          `json:"base_url"`
	ToolCalls        []rc1ToolCall   `json:"tool_calls"`
	FirstPassSuccess bool            `json:"first_pass_success"`
	ErrorCount       int             `json:"error_count"`
	Repaired         bool            `json:"repaired"`
	InputTokens      int             `json:"input_tokens"`
	CachedTokens     int             `json:"cached_tokens"`
	OutputTokens     int             `json:"output_tokens"`
	LatencyMs        int64           `json:"latency_ms"`
	Checks           map[string]bool `json:"checks"`
	FailureReasons   []string        `json:"failure_reasons,omitempty"`
	ResponseExcerpt  string          `json:"response_excerpt"`
	SceneIDs         []string        `json:"scene_ids,omitempty"`
}

type rc1EvalExport struct {
	Model     string                     `json:"model"`
	BaseURL   string                     `json:"base_url"`
	Timestamp string                     `json:"timestamp"`
	Telemetry []rc1TaskTelemetry         `json:"telemetry"`
	Scenes    map[string]json.RawMessage `json:"scenes"`
}

func resolveLiveConfig(t *testing.T) (apiKey, baseURL, modelID string, dialect asternous.ModelDialect, exaKey string) {
	t.Helper()
	for _, envName := range []string{"ASTERNOUS_LIVE_API_KEY", "DEEPSEEK_API_KEY", "OPENAI_API_KEY"} {
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			apiKey = v
			break
		}
	}
	if apiKey == "" {
		t.Skip("no live API key set (ASTERNOUS_LIVE_API_KEY / DEEPSEEK_API_KEY / OPENAI_API_KEY); skipping TestRC1LiveScientificGeneration")
	}
	baseURL = strings.TrimSpace(os.Getenv("ASTERNOUS_LIVE_BASE_URL"))
	if baseURL == "" {
		baseURL = "https://api.deepseek.com/v1"
	}
	modelID = strings.TrimSpace(os.Getenv("ASTERNOUS_LIVE_MODEL"))
	if modelID == "" {
		modelID = "deepseek-chat"
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ASTERNOUS_LIVE_DIALECT"))) {
	case "", "openai":
		dialect = asternous.DialectOpenAI
	case "anthropic":
		dialect = asternous.DialectAnthropic
	case "gemini":
		dialect = asternous.DialectGemini
	default:
		t.Fatalf("unsupported ASTERNOUS_LIVE_DIALECT %q", os.Getenv("ASTERNOUS_LIVE_DIALECT"))
	}
	exaKey = strings.TrimSpace(os.Getenv("EXA_API_KEY"))
	return apiKey, baseURL, modelID, dialect, exaKey
}

func openLiveEvalSession(t *testing.T, taskID, goal, apiKey, baseURL, modelID string, dialect asternous.ModelDialect, exaKey string) (*asternous.Session, string) {
	t.Helper()
	vault := t.TempDir()
	docPath := filepath.Join(vault, taskID+".asterml")
	docSrc := fmt.Sprintf("---\nasterml: \"2.1\"\nkind: experiment\nid: %s\ntitle: %s\n---\n\n```step\nid: step-1\ntitle: %s\n```\n", taskID, goal, goal)
	if err := os.WriteFile(docPath, []byte(docSrc), 0o644); err != nil {
		t.Fatalf("write doc: %v", err)
	}
	doc, err := asternous.OpenLiveDocument(docPath)
	if err != nil {
		t.Fatalf("OpenLiveDocument: %v", err)
	}
	gate := asternous.NewHarnessGate(vault, func(string) bool { return true })
	rawModel, err := asternous.NewModel(asternous.ModelConfig{
		Dialect:        dialect,
		BaseURL:        baseURL,
		APIKey:         apiKey,
		Model:          modelID,
		PromptCacheKey: "rc1-eval-" + taskID,
	})
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	retrying := asternous.NewRetryingModel(rawModel, asternous.RetryConfig{
		MaxAttempts:    3,
		InitialBackoff: 500 * time.Millisecond,
		MaxBackoff:     3 * time.Second,
	})
	router := asternous.NewSourceRouter(asternous.SourceConfig{
		VaultRoot: vault,
		SpillDir:  filepath.Join(vault, ".asterlab", "cache", "spill"),
		ExaAPIKey: exaKey,
	})
	sess, err := asternous.OpenSession(context.Background(), asternous.SessionConfig{
		VaultRoot: vault,
		SessionID: "eval-" + taskID,
		DocID:     taskID,
		Goal:      goal,
		Model:     retrying,
		Doc:       doc,
		Gate:      gate,
		Router:    router,
	})
	if err != nil {
		t.Fatalf("OpenSession(%s): %v", taskID, err)
	}
	return sess, vault
}

func runLiveTurnWithTelemetry(ctx context.Context, sess *asternous.Session, prompt string, tel *rc1TaskTelemetry) (string, error) {
	evCh, unsub := sess.Harness.Bus.Subscribe(512)
	defer unsub()

	start := time.Now()
	res, err := sess.Send(ctx, prompt, "")
	for err == nil && res.PendingApproval != nil {
		res, err = sess.RespondApproval(ctx, res.PendingApproval.InterruptID, true)
	}
	tel.LatencyMs += time.Since(start).Milliseconds()

	drain := func() {
		for {
			select {
			case ev, ok := <-evCh:
				if !ok {
					return
				}
				switch ev.Kind {
				case control.EventToolResult:
					tc := rc1ToolCall{
						Tool:      ev.ToolName,
						SourceURI: ev.SourceURI,
						IsError:   ev.IsError,
						Error:     ev.Error,
					}
					tel.ToolCalls = append(tel.ToolCalls, tc)
					if ev.IsError {
						tel.ErrorCount++
					}
				case control.EventError:
					tel.ErrorCount++
					if ev.Error != "" {
						tel.FailureReasons = append(tel.FailureReasons, ev.Error)
					}
				}
			default:
				return
			}
		}
	}
	drain()

	if err != nil {
		return "", err
	}
	tel.InputTokens += res.InputTokens
	tel.CachedTokens += res.CachedTokens
	tel.OutputTokens += res.OutputTokens
	return res.Text, nil
}

func snapshotAllScenes(sess *asternous.Session) (map[string]json.RawMessage, error) {
	st, ok := sess.Host.Viz.(host.SceneStoreHost)
	if !ok {
		return nil, fmt.Errorf("Host.Viz does not implement SceneStoreHost")
	}
	raw, err := st.SnapshotScenes()
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return map[string]json.RawMessage{}, nil
	}
	var out map[string]json.RawMessage
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func excerptText(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

func finalizeTelemetry(tel *rc1TaskTelemetry) {
	allPassed := true
	for k, ok := range tel.Checks {
		if !ok {
			allPassed = false
			tel.FailureReasons = append(tel.FailureReasons, "failed check: "+k)
		}
	}
	tel.FirstPassSuccess = allPassed && tel.ErrorCount == 0
	tel.Repaired = allPassed && tel.ErrorCount > 0
}

type parsedScene struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Inputs  []struct {
		ID    string  `json:"id"`
		Label string  `json:"label"`
		Value float64 `json:"value"`
		Unit  string  `json:"unit"`
	} `json:"inputs"`
	State []struct {
		ID    string `json:"id"`
		Label string `json:"label"`
		Kind  string `json:"kind"`
		Value any    `json:"value"`
		Unit  string `json:"unit"`
	} `json:"state"`
	Derived []struct {
		ID        string  `json:"id"`
		Label     string  `json:"label"`
		Value     float64 `json:"value"`
		Formatted string  `json:"formatted"`
		Unit      string  `json:"unit"`
	} `json:"derived"`
	Constraints []struct {
		ID     string `json:"id"`
		Label  string `json:"label"`
		Status string `json:"status"`
	} `json:"constraints"`
}

func TestRC1LiveScientificGeneration(t *testing.T) {
	apiKey, baseURL, modelID, dialect, exaKey := resolveLiveConfig(t)
	ctx, cancel := context.WithTimeout(context.Background(), 900*time.Second)
	defer cancel()

	export := rc1EvalExport{
		Model:     modelID,
		BaseURL:   baseURL,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Scenes:    make(map[string]json.RawMessage),
	}

	// Task 1: Multilayer Material Structure + Live Parameter Binding
	t.Run("Task1_MultilayerScaffold", func(t *testing.T) {
		taskCtx, taskCancel := context.WithTimeout(ctx, 210*time.Second)
		defer taskCancel()
		sess, _ := openLiveEvalSession(t, "task1-multilayer", "Multilayer osteochondral scaffold design", apiKey, baseURL, modelID, dialect, exaKey)
		defer sess.Close()

		tel := rc1TaskTelemetry{
			TaskID:  "task1_multilayer",
			Title:   "Multilayer Material Structure + Live Parameter Binding",
			Model:   modelID,
			BaseURL: baseURL,
			Checks:  map[string]bool{},
		}

		prompt := "Design a multilayer osteochondral scaffold structure on a Ti6Al4V substrate with three functional layers: " +
			"GelMA at 120 um, HAMA at 80 um, and a PCL mesh at 150 um. " +
			"Create an interactive visualization where I can adjust each functional layer's thickness independently, " +
			"and enforce a constraint that the total functional layer thickness stays <= 500 um. " +
			"Report the initial total functional layer thickness."

		resp, err := runLiveTurnWithTelemetry(taskCtx, sess, prompt, &tel)
		if err != nil {
			t.Fatalf("Task 1 Send failed: %v", err)
		}
		tel.ResponseExcerpt = excerptText(resp, 400)

		scenes, err := snapshotAllScenes(sess)
		if err != nil {
			t.Fatalf("SnapshotScenes: %v", err)
		}
		tel.Checks["viz_scene_created"] = len(scenes) > 0

		var targetSceneID, targetParamID string
		var initialParamVal, initialTotal float64
		var totalDerivedID string

		for sid, raw := range scenes {
			tel.SceneIDs = append(tel.SceneIDs, sid)
			export.Scenes["task1__"+sid] = raw
			var sc parsedScene
			if err := json.Unmarshal(raw, &sc); err != nil {
				continue
			}
			for _, in := range sc.Inputs {
				lid := strings.ToLower(in.ID + " " + in.Label)
				if strings.Contains(lid, "gelma") || in.Value == 120 || in.Value == 80 || in.Value == 150 {
					if targetSceneID == "" {
						targetSceneID = sid
						targetParamID = in.ID
						initialParamVal = in.Value
					}
				}
			}
			if targetParamID == "" {
				for _, st := range sc.State {
					lid := strings.ToLower(st.ID + " " + st.Label)
					if f, ok := st.Value.(float64); ok && (strings.Contains(lid, "gelma") || f == 120 || f == 80 || f == 150) {
						targetSceneID = sid
						targetParamID = st.ID
						initialParamVal = f
						break
					}
				}
			}
			for _, d := range sc.Derived {
				if math.Abs(d.Value-350) < 1e-3 || strings.Contains(strings.ToLower(d.ID+" "+d.Label), "total") {
					initialTotal = d.Value
					totalDerivedID = d.ID
				}
			}
			if len(sc.Constraints) > 0 {
				tel.Checks["constraint_declared"] = true
			}
		}

		tel.Checks["initial_total_350"] = math.Abs(initialTotal-350) < 1e-3
		tel.Checks["adjustable_layer_bound"] = targetParamID != ""

		// Local 0-LLM-call patch: increase the selected layer by +80 um.
		if targetSceneID != "" && targetParamID != "" {
			patchedRaw, err := sess.PatchSceneState(targetSceneID, targetParamID, initialParamVal+80)
			if err != nil {
				tel.FailureReasons = append(tel.FailureReasons, "PatchSceneState error: "+err.Error())
			} else {
				var patched parsedScene
				if err := json.Unmarshal([]byte(patchedRaw), &patched); err == nil {
					for _, d := range patched.Derived {
						if d.ID == totalDerivedID && math.Abs(d.Value-(initialTotal+80)) < 1e-3 {
							tel.Checks["deterministic_patch_recompute"] = true
						}
					}
				}
			}
		}

		finalizeTelemetry(&tel)
		export.Telemetry = append(export.Telemetry, tel)
		t.Logf("Task 1 Telemetry: checks=%+v errors=%d tokens=(in=%d cached=%d out=%d) latency=%dms",
			tel.Checks, tel.ErrorCount, tel.InputTokens, tel.CachedTokens, tel.OutputTokens, tel.LatencyMs)
		for k, ok := range tel.Checks {
			if !ok {
				t.Errorf("Task 1 check %q failed", k)
			}
		}
	})

	// Task 2: Sample & Assay Planning Change
	t.Run("Task2_AssayPlanningChange", func(t *testing.T) {
		taskCtx, taskCancel := context.WithTimeout(ctx, 210*time.Second)
		defer taskCancel()
		sess, _ := openLiveEvalSession(t, "task2-assay", "IF staining assay planning", apiKey, baseURL, modelID, dialect, exaKey)
		defer sess.Close()

		tel := rc1TaskTelemetry{
			TaskID:  "task2_assay_plan",
			Title:   "Sample & Assay Planning Change",
			Model:   modelID,
			BaseURL: baseURL,
			Checks:  map[string]bool{},
		}

		p1 := "Plan an immunofluorescence (IF) staining assay with 4 experimental groups, 3 replicates per group, " +
			"100 uL staining solution per well, and a 15% overage. Calculate the total working volume and plate allocation."
		if _, err := runLiveTurnWithTelemetry(taskCtx, sess, p1, &tel); err != nil {
			t.Fatalf("Task 2 Turn 1 failed: %v", err)
		}

		p2 := "Change the plan from 3 replicates per group to 5 replicates per group (keeping 4 groups, 100 uL/well, and 15% overage). " +
			"Check whether the updated sample count fits in a single 96-well plate and whether the updated total working volume " +
			"fits within a 5 mL tube limit, and commit the updated plan and decisions to ledger://current."
		resp2, err := runLiveTurnWithTelemetry(taskCtx, sess, p2, &tel)
		if err != nil {
			t.Fatalf("Task 2 Turn 2 failed: %v", err)
		}
		tel.ResponseExcerpt = excerptText(resp2, 400)

		scenes, _ := snapshotAllScenes(sess)
		for sid, raw := range scenes {
			tel.SceneIDs = append(tel.SceneIDs, sid)
			export.Scenes["task2__"+sid] = raw
		}

		usedCalc := false
		usedLedgerEdit := false
		for _, tc := range tel.ToolCalls {
			if tc.Tool == "calc" && !tc.IsError {
				usedCalc = true
			}
			if tc.Tool == "edit" && strings.Contains(tc.SourceURI, "ledger://") && !tc.IsError {
				usedLedgerEdit = true
			}
		}
		tel.Checks["used_calc"] = usedCalc
		tel.Checks["committed_to_ledger"] = usedLedgerEdit || len(sess.LedgerSnapshot()) > 0

		lower := strings.ToLower(resp2)
		tel.Checks["updated_volume_2300ul_or_2_3ml"] = strings.Contains(lower, "2300") || strings.Contains(lower, "2,300") || strings.Contains(lower, "2.3")
		tel.Checks["plate_and_tube_checked"] = strings.Contains(lower, "96") && (strings.Contains(lower, "5 ml") || strings.Contains(lower, "5ml"))

		ledgerEntries := sess.LedgerSnapshot()
		tel.Checks["ledger_has_entries"] = len(ledgerEntries) > 0

		finalizeTelemetry(&tel)
		export.Telemetry = append(export.Telemetry, tel)
		t.Logf("Task 2 Telemetry: checks=%+v ledger=%d errors=%d tokens=(in=%d cached=%d out=%d) latency=%dms",
			tel.Checks, len(ledgerEntries), tel.ErrorCount, tel.InputTokens, tel.CachedTokens, tel.OutputTokens, tel.LatencyMs)
		for k, ok := range tel.Checks {
			if !ok {
				t.Errorf("Task 2 check %q failed", k)
			}
		}
	})

	// Task 3: Literature / Datasheet Lookup & Evidence Citation
	t.Run("Task3_LiteratureEvidence", func(t *testing.T) {
		taskCtx, taskCancel := context.WithTimeout(ctx, 210*time.Second)
		defer taskCancel()
		sess, _ := openLiveEvalSession(t, "task3-lit", "CD31 IF antibody & blocking lookup", apiKey, baseURL, modelID, dialect, exaKey)
		defer sess.Close()

		tel := rc1TaskTelemetry{
			TaskID:  "task3_literature",
			Title:   "Literature / Datasheet Lookup & Evidence Citation",
			Model:   modelID,
			BaseURL: baseURL,
			Checks:  map[string]bool{},
		}

		prompt := "Look up standard CD31 immunofluorescence blocking and primary antibody incubation conditions from real scientific literature or antibody datasheets. " +
			"Use the read tool to search and inspect real sources, cite only verified URIs you actually retrieved, " +
			"record the retrieved evidence as EvidenceRef entries in ledger://current, and record any unresolved protocol parameters " +
			"(such as exact antibody dilution or host species compatibility) as OpenQuestion entries in ledger://current."

		resp, err := runLiveTurnWithTelemetry(taskCtx, sess, prompt, &tel)
		if err != nil {
			t.Fatalf("Task 3 Send failed: %v", err)
		}
		tel.ResponseExcerpt = excerptText(resp, 400)

		usedExternalRead := false
		for _, tc := range tel.ToolCalls {
			if tc.Tool == "read" && !tc.IsError {
				u := strings.ToLower(tc.SourceURI)
				if strings.HasPrefix(u, "source://") || strings.HasPrefix(u, "http") ||
					strings.HasPrefix(u, "pmid://") || strings.HasPrefix(u, "pmc://") || strings.HasPrefix(u, "doi://") {
					usedExternalRead = true
				}
			}
		}
		tel.Checks["external_read_called"] = usedExternalRead

		hasEvidence := false
		hasValidURI := false
		hasOpenQ := false
		for _, e := range sess.LedgerSnapshot() {
			if e.Kind == runtime.StateEvidenceRef {
				hasEvidence = true
				u := strings.ToLower(strings.TrimSpace(e.SourceURI))
				if strings.HasPrefix(u, "http") || strings.HasPrefix(u, "pmid://") ||
					strings.HasPrefix(u, "pmc://") || strings.HasPrefix(u, "doi://") || strings.HasPrefix(u, "source://") {
					hasValidURI = true
				}
			}
			if e.Kind == runtime.StateOpenQuestion && !e.Resolved {
				hasOpenQ = true
			}
		}
		tel.Checks["ledger_has_evidence_ref"] = hasEvidence
		tel.Checks["evidence_has_real_uri"] = hasValidURI
		tel.Checks["ledger_has_open_question"] = hasOpenQ

		finalizeTelemetry(&tel)
		export.Telemetry = append(export.Telemetry, tel)
		t.Logf("Task 3 Telemetry: checks=%+v errors=%d tokens=(in=%d cached=%d out=%d) latency=%dms",
			tel.Checks, tel.ErrorCount, tel.InputTokens, tel.CachedTokens, tel.OutputTokens, tel.LatencyMs)
		for k, ok := range tel.Checks {
			if !ok {
				t.Errorf("Task 3 check %q failed", k)
			}
		}
	})

	// Task 4: User Real-Data-Driven Standard Curve
	t.Run("Task4_StandardCurve", func(t *testing.T) {
		taskCtx, taskCancel := context.WithTimeout(ctx, 210*time.Second)
		defer taskCancel()
		sess, _ := openLiveEvalSession(t, "task4-bca", "BCA protein assay standard curve", apiKey, baseURL, modelID, dialect, exaKey)
		defer sess.Close()

		tel := rc1TaskTelemetry{
			TaskID:  "task4_bca_curve",
			Title:   "User Real-Data-Driven Standard Curve",
			Model:   modelID,
			BaseURL: baseURL,
			Checks:  map[string]bool{},
		}

		prompt := "Fit a BCA protein assay standard curve using these exact 6 measured standards (concentration in ug/mL, OD562): " +
			"(0, 0.085), (125, 0.230), (250, 0.390), (500, 0.710), (1000, 1.280), (2000, 2.210). " +
			"Then evaluate two unknown samples with OD562 = 0.510 and OD562 = 2.450. " +
			"Build an interactive visualization of the standard curve and unknown samples binding my exact data points, " +
			"report the concentration for OD 0.510, and explicitly flag how OD 2.450 must be handled without silently clamping it to 2000."

		resp, err := runLiveTurnWithTelemetry(taskCtx, sess, prompt, &tel)
		if err != nil {
			t.Fatalf("Task 4 Send failed: %v", err)
		}
		tel.ResponseExcerpt = excerptText(resp, 400)

		scenes, err := snapshotAllScenes(sess)
		if err != nil {
			t.Fatalf("SnapshotScenes: %v", err)
		}
		tel.Checks["viz_scene_created"] = len(scenes) > 0

		allSceneText := ""
		for sid, raw := range scenes {
			tel.SceneIDs = append(tel.SceneIDs, sid)
			export.Scenes["task4__"+sid] = raw
			allSceneText += string(raw)
		}
		boundAllPoints := true
		for _, token := range []string{"0.085", "0.23", "0.39", "0.71", "1.28", "2.21", "125", "250", "500", "1000", "2000"} {
			if !strings.Contains(allSceneText, token) {
				boundAllPoints = false
				break
			}
		}
		tel.Checks["exact_points_bound"] = boundAllPoints

		lowerResp := strings.ToLower(resp)
		tel.Checks["od_2450_flagged_out_of_range"] = strings.Contains(lowerResp, "2.45") &&
			(strings.Contains(lowerResp, "out of range") || strings.Contains(lowerResp, "out-of-range") ||
				strings.Contains(lowerResp, "extrapolat") || strings.Contains(lowerResp, "exceed") ||
				strings.Contains(lowerResp, "above") || strings.Contains(lowerResp, "dilut"))

		finalizeTelemetry(&tel)
		export.Telemetry = append(export.Telemetry, tel)
		t.Logf("Task 4 Telemetry: checks=%+v errors=%d tokens=(in=%d cached=%d out=%d) latency=%dms",
			tel.Checks, tel.ErrorCount, tel.InputTokens, tel.CachedTokens, tel.OutputTokens, tel.LatencyMs)
		for k, ok := range tel.Checks {
			if !ok {
				t.Errorf("Task 4 check %q failed", k)
			}
		}
	})

	if outPath := strings.TrimSpace(os.Getenv("ASTERNOUS_EVAL_OUT")); outPath != "" {
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			t.Fatalf("mkdir eval out: %v", err)
		}
		b, err := json.MarshalIndent(export, "", "  ")
		if err != nil {
			t.Fatalf("marshal eval export: %v", err)
		}
		if err := os.WriteFile(outPath, b, 0o644); err != nil {
			t.Fatalf("write %s: %v", outPath, err)
		}
		t.Logf("Wrote eval export (%d scenes) to %s", len(export.Scenes), outPath)
	}
}
