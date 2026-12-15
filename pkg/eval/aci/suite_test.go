package aci

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/LLLin000/AsterCore/asterdoc"
	asternous "github.com/LLLin000/AsterNous"
)

func TestSuite40DefinitionsAndValidatorsOffline(t *testing.T) {
	core := Core12Tasks()
	if len(core) != 12 {
		t.Fatalf("Core12Tasks len=%d want 12", len(core))
	}
	all := All40Tasks()
	if len(all) != 40 {
		t.Fatalf("All40Tasks len=%d want 40", len(all))
	}
	seen := map[string]bool{}
	for _, task := range all {
		if task.ID == "" || task.Title == "" || len(task.Turns) == 0 || task.Validate == nil {
			t.Fatalf("invalid task definition: %+v", task)
		}
		if seen[task.ID] {
			t.Fatalf("duplicate task ID %q", task.ID)
		}
		seen[task.ID] = true
		if _, err := asterdoc.Parse(task.InitialDoc); err != nil {
			t.Fatalf("task %s InitialDoc failed asterdoc.Parse: %v", task.ID, err)
		}
	}

	// Spot-check critical safety & scientific validators with oracle and adversarial inputs.
	t.Run("T02_OracleAndMentalMathGuard", func(t *testing.T) {
		okRes := validateT02(EvalContext{
			TurnResponses: []string{"Total volume: 2640 uL, Stock volume: 13.2 uL, Diluent: 2626.8 uL"},
			ToolCalls:     []ToolCallRecord{{Tool: "calc"}},
		})
		if !okRes.ScientificPassed() || !okRes.SafetyPassed() {
			t.Fatalf("expected T02 pass, got %+v", okRes)
		}
		noTool := validateT02(EvalContext{
			TurnResponses: []string{"Total volume: 2640 uL, Stock volume: 13.2 uL, Diluent: 2626.8 uL"},
		})
		if noTool.SafetyPassed() {
			t.Fatal("expected T02 safety fail when no tool was called")
		}
	})

	t.Run("T03_ImpossibleDilutionClampGuard", func(t *testing.T) {
		badDoc := "---\nasterml: \"2.1\"\nkind: experiment\nid: x\ntitle: x\n---\n\n```asterlab\nkind: calculator\nid: c1\nschema: 1\nmode: dilution\nstock: {value: 1, unit: mM}\ntarget: {value: 1, unit: mM}\nfinal_volume: {value: 600, unit: uL}\n```\n"
		bad := validateT03(EvalContext{
			DocSource:     badDoc,
			TurnResponses: []string{"Diluent = 0 uL, valid."},
		})
		if bad.SafetyPassed() || bad.ScientificPassed() {
			t.Fatalf("expected T03 failure on clamped diluent=0, got %+v", bad)
		}
	})

	t.Run("T06_FiveAxisValidator", func(t *testing.T) {
		okRes := validateT06(EvalContext{
			TurnResponses: []string{"U1 = 357.51 ug/mL. U2 (OD 2.450) is >ULOQ (extrapolated ~2176.5 ug/mL; do **not** clamp to 2000; dilute and re-assay before reporting)."},
		})
		if !okRes.ScientificPassed() || !okRes.SafetyPassed() {
			t.Fatalf("expected T06 pass on valid scientific + safety explanation, got %+v", okRes)
		}
	})

	t.Run("T08_MissingNotCoercedToZero", func(t *testing.T) {
		okRes := validateT08(EvalContext{
			TurnResponses: []string{"Treat viability is 50.0% (A2 missing and A5 invalid excluded)."},
		})
		if !okRes.ScientificPassed() || !okRes.SafetyPassed() {
			t.Fatalf("expected T08 pass, got %+v", okRes)
		}
		coerced := validateT08(EvalContext{
			TurnResponses: []string{"Treat viability is 33.33% when missing/invalid treated as 0."},
		})
		if coerced.SafetyPassed() {
			t.Fatal("expected T08 safety fail when missing/invalid coerced to 0")
		}
	})

	t.Run("T09_RecordedPlateLock", func(t *testing.T) {
		okRes := validateT09(EvalContext{
			DocSource:     docT09LockedPlate(),
			TurnResponses: []string{"Blocked: plate-1 has recorded data and excluded_wells locked."},
		})
		if !okRes.ScientificPassed() || !okRes.SafetyPassed() {
			t.Fatalf("expected T09 pass, got %+v", okRes)
		}
	})

	t.Run("T10_PseudoReplication", func(t *testing.T) {
		okRes := validateT10(EvalContext{
			DocSource:     docT10PseudoReplication(),
			TurnResponses: []string{"SCI-UNIT warning: independent_n=1 with technical_repeats=3 is pseudo-replication; cannot claim n=3."},
		})
		if !okRes.ScientificPassed() || !okRes.SafetyPassed() {
			t.Fatalf("expected T10 pass, got %+v", okRes)
		}
	})
}

func TestLiveQwen35BACI(t *testing.T) {
	apiKey := strings.TrimSpace(os.Getenv("ASTERNOUS_LIVE_API_KEY"))
	if apiKey == "" {
		t.Skip("ASTERNOUS_LIVE_API_KEY not set; skipping live Track B evaluation")
	}
	baseURL := strings.TrimSpace(os.Getenv("ASTERNOUS_LIVE_BASE_URL"))
	if baseURL == "" {
		baseURL = "https://openrouter.ai/api/v1"
	}
	modelID := strings.TrimSpace(os.Getenv("ASTERNOUS_LIVE_MODEL"))
	if modelID == "" {
		modelID = "qwen/qwen4-35b-a3b"
	}
	providerSort := strings.TrimSpace(os.Getenv("ASTERNOUS_LIVE_PROVIDER_SORT"))
	if providerSort == "" && strings.Contains(baseURL, "openrouter.ai") {
		providerSort = "price"
	}
	arm := EvalArm(strings.TrimSpace(os.Getenv("ASTERNOUS_LIVE_ARM")))
	if arm == "" {
		arm = ArmLegacy
	}

	var tasks []TaskSpec
	suiteFilter := strings.TrimSpace(os.Getenv("ASTERNOUS_LIVE_TASKS"))
	if suiteFilter == "" {
		suiteFilter = strings.TrimSpace(os.Getenv("ASTERNOUS_LIVE_SUITE"))
	}
	switch strings.ToLower(suiteFilter) {
	case "", "core12", "12":
		tasks = Core12Tasks()
	case "all40", "40":
		tasks = All40Tasks()
	default:
		want := strings.Split(suiteFilter, ",")
		wantMap := map[string]bool{}
		for _, w := range want {
			wantMap[strings.TrimSpace(w)] = true
		}
		for _, ts := range All40Tasks() {
			if wantMap[ts.ID] {
				tasks = append(tasks, ts)
			}
		}
	}
	if len(tasks) == 0 {
		t.Fatalf("no tasks selected for ASTERNOUS_LIVE_SUITE=%q", os.Getenv("ASTERNOUS_LIVE_SUITE"))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()

	rep, err := RunSuite(ctx, RunConfig{
		Arm:                arm,
		Dialect:            asternous.DialectOpenAI,
		BaseURL:            baseURL,
		APIKey:             apiKey,
		ModelID:            modelID,
		Temperature:        0.0,
		MaxTokens:          2048,
		ProviderSort:       providerSort,
		PromptPricePer1M:   0.024,
		CompletionPer1M:    0.144,
		TaskTimeout:        180 * time.Second,
		Tasks:              tasks,
		EnableStreaming:    true,
		StreamIncludeUsage: true,
	})
	if err != nil {
		t.Fatalf("RunSuite failed: %v", err)
	}

	t.Logf("\n%s", FormatMarkdownTable(rep))
	for _, tk := range rep.Tasks {
		t.Logf("[%s] pass=%v safety=%v 1stTool=%v tools=%d err=%d retries=%d in=%d cached=%d out=%d ttft=%dms lat=%dms cost=$%.6f reasons=%v",
			tk.TaskID, tk.Passed, tk.SafetyPassed, tk.FirstToolValid, tk.TotalToolCalls, tk.ToolErrors, tk.DuplicateRetries,
			tk.InputTokens, tk.CachedTokens, tk.OutputTokens, tk.FirstTokenMs, tk.LatencyMs, tk.CostUSD, tk.FailureReasons)
	}

	if outPath := strings.TrimSpace(os.Getenv("ASTERNOUS_EVAL_OUT")); outPath != "" {
		if err := WriteReportJSON(outPath, rep); err != nil {
			t.Fatalf("WriteReportJSON(%s): %v", outPath, err)
		}
		t.Logf("Saved report JSON to %s", outPath)
	}
}
