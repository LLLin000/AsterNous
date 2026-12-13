# Real-LLM Evaluation Evidence (R7.1 / G5 P0-4)

**Date**: 2026-12-13  
**Repo**: `D:\L\AI\AsterNous` (with `astercore` host wired)  
**Status**:
- Live 3-arm runner (`asternous bench --live`): **Implemented & Offline-Verified** (`TestCLI_LiveBenchAgainstMockServer` against local `httptest.Server` OpenAI mock — `[Synthetic Test]`)
- Synthetic baseline separation (`asternous bench --synthetic`): **Verified** (prints explicit `# [SYNTHETIC SMOKE TEST — NOT A REAL MODEL EVALUATION]` banner)
- Live 2-model real-LLM execution: **`[受限于环境凭据，尚未验证]`** — Current shell environment has no external `OPENAI_API_KEY`, `DEEPSEEK_API_KEY`, `OPENROUTER_API_KEY`, `ANTHROPIC_API_KEY`, or `GEMINI_API_KEY` configured (only `omp`'s internal `PI_GATEWAY_API_KEY` without an exposed public base URL).

---

## 1. Implemented Live 3-Arm Harness (`cmd/asternous/main.go`)

`asternous bench --live` executes all 3 R7.1 arms identically against any real `openai` / `anthropic` / `gemini` endpoint:

1. **Arm A (`plain_chat`)**: Direct `retrying.Generate` with only `s.Prompt` (no `.asterml` document, no tools).
2. **Arm B (`contextual_chat`)**: Direct `retrying.Generate` with `s.Prompt` + active `.asterml` experiment document injected as plain text (no tools).
3. **Arm C (`scientific_harness`)**: Full `runtime.OpenSession` with `astercorehost.NewHost(doc, gate)`, all 4 orthogonal native tools (`read`, `calc`, `viz`, `edit`), `skills`, and `Eval` scoring on real wall-clock latency & token usage.

---

## 2. How to Run Real 2-Model Evaluation Locally

```powershell
# Model 1 (e.g. DeepSeek Chat / Reasoner)
$env:DEEPSEEK_API_KEY = "<your-key>"
go run ./cmd/asternous bench --live `
  --dialect openai `
  --base-url https://api.deepseek.com/v1 `
  --model deepseek-chat `
  --api-key-env DEEPSEEK_API_KEY

# Model 2 (e.g. OpenAI / Anthropic / OpenRouter)
$env:OPENAI_API_KEY = "<your-key>"
go run ./cmd/asternous bench --live `
  --dialect openai `
  --base-url https://api.openai.com/v1 `
  --model gpt-4o `
  --api-key-env OPENAI_API_KEY
```

---

## 3. Synthetic Smoke Test Output (`[Synthetic Test]`)

```
# [SYNTHETIC SMOKE TEST — NOT A REAL MODEL EVALUATION]
# R7.1 A/B/C Scientific Harness Benchmark
| Arm | Scenarios | Overall | Omission | Math Accuracy | Constraints | Rejected Respected | Valid AsterML | Avg Latency (ms) | Tokens |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| plain_chat | 3 | 0.091 | 1.000 | 0.000 | 0.000 | 1.000 | 0.000 | 420.0 | 960 |
| contextual_chat | 3 | 0.485 | 0.000 | 0.000 | 0.333 | 1.000 | 0.000 | 510.0 | 1920 |
| scientific_harness | 3 | 0.909 | 0.000 | 1.000 | 1.000 | 1.000 | 0.000 | 680.0 | 2670 |
```
