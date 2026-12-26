package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/cloudwego/eino/schema"
	"github.com/dop251/goja"
)

// EvalPolicy controls platform differentiation for the eval primitive:
//   - Desktop (MobileMode=false): full native Python/R/Shell execution under
//     unified ApprovalMode, with automatic seamless fallback to embedded Pure-Go
//     ES6 JS (goja) when a bare desktop lacks Python.
//   - Mobile (MobileMode=true): lightweight embedded Pure-Go JS (goja) only;
//     no shell/subprocess execution, zero GPL virtual machines.
type EvalPolicy struct {
	MobileMode bool
	MaxTimeout time.Duration
	MaxOutput  int
}

// EvalArtifact describes a side-channel media or report file produced by eval
// (modeled on Tern/OMP tern-media.ts: returned by path, never base64-bloated).
type EvalArtifact struct {
	Path     string `json:"path"`
	RelPath  string `json:"rel_path"`
	Kind     string `json:"kind"` // image | svg | pdf | html | data
	SizeByte int64  `json:"size_bytes"`
}

// EvalResult is the structured JSON output returned by the eval tool.
type EvalResult struct {
	OK          bool           `json:"ok"`
	Runtime     string         `json:"runtime"`
	Fallback    bool           `json:"fallback,omitempty"`
	ExitCode    int            `json:"exit_code"`
	Stdout      string         `json:"stdout,omitempty"`
	Stderr      string         `json:"stderr,omitempty"`
	Value       string         `json:"value,omitempty"`
	Artifacts   []EvalArtifact `json:"artifacts,omitempty"`
	DurationMs  int64          `json:"duration_ms"`
}

type evalRequest struct {
	Code       string `json:"code"`
	Runtime    string `json:"runtime"`     // auto | python | r | shell | js
	TimeoutSec int    `json:"timeout_sec"` // default 30, max 120
	WorkDir    string `json:"work_dir"`
}

func evalToolInfo(policy EvalPolicy) *schema.ToolInfo {
	desc := "Execute scientific calculations, data analysis, CSV/plate processing, plotting (SVG/PNG), or standalone HTML interactive outputs. On desktop, runs native Python/R/Shell under ApprovalMode and falls back seamlessly to embedded pure-Go JavaScript when Python is unavailable. On mobile, runs embedded pure-Go ES6 JavaScript. Any PNG/SVG/PDF/HTML/CSV files saved in the working directory are returned in artifacts[] and auto-rendered inline in chat — do NOT re-embed them with Markdown ![](...) links."
	rtDesc := "Execution runtime: 'auto' (default: native python if installed, else embedded js) | 'python' | 'r' | 'shell' | 'js'"
	if policy.MobileMode {
		desc = "Execute lightweight scientific calculations, unit conversions, dilution math, and CSV/JSON data analysis in the embedded pure-Go ES6 JavaScript sandbox."
		rtDesc = "Execution runtime: 'js' (embedded pure-Go ES6 JavaScript sandbox)"
	}
	return &schema.ToolInfo{
		Name: "eval",
		Desc: desc,
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"code":        {Type: schema.String, Required: true, Desc: "Source code to run (print final results to stdout or return an expression value in JS)"},
			"runtime":     {Type: schema.String, Desc: rtDesc},
			"timeout_sec": {Type: schema.Integer, Desc: "Optional execution timeout in seconds (default 30, max 120)"},
			"work_dir":    {Type: schema.String, Desc: "Optional working directory relative to vault root"},
		}),
	}
}

func buildEvalTool(cfg HarnessConfig) LoopTool {
	policy := cfg.EvalPolicy
	if policy.MaxTimeout <= 0 {
		policy.MaxTimeout = 120 * time.Second
	}
	if policy.MaxOutput <= 0 {
		policy.MaxOutput = 16384
	}
	return LoopTool{
		Name:       "eval",
		Info:       evalToolInfo(policy),
		ReadOnly:   false,
		MutatesDoc: false,
		PrepareWrite: func(ctx context.Context, callID, argsJSON string) (*PendingWrite, error) {
			req, resolvedRT, usedFallback, err := parseAndResolveEval(argsJSON, policy)
			if err != nil {
				return nil, err
			}
			// Embedded pure-Go JS sandbox is memory/time-bounded and side-effect-free -> run immediately.
			if resolvedRT == "js" {
				out, runErr := runEmbeddedJS(ctx, req, cfg.VaultRoot, policy, usedFallback)
				if runErr != nil {
					if snippet := extractEvalStdoutSnippet("eval", out); snippet != "" {
						return nil, fmt.Errorf("%w\nstdout:\n%s", runErr, snippet)
					}
					return nil, runErr
				}
				return &PendingWrite{
					ToolName:      "eval",
					CallID:        callID,
					ArgsJSON:      argsJSON,
					URI:           "eval://js",
					BlockedOutput: out,
				}, nil
			}
			// Native desktop Python/R/Shell goes through unified ApprovalMode.
			preview := fmt.Sprintf("# eval (%s)\n%s", resolvedRT, req.Code)
			if len(preview) > 4000 {
				preview = preview[:4000] + "\n... (truncated)"
			}
			return &PendingWrite{
				ToolName:    "eval",
				CallID:      callID,
				ArgsJSON:    argsJSON,
				URI:         "eval://" + resolvedRT,
				DiffPreview: preview,
			}, nil
		},
		CommitWrite: func(ctx context.Context, pw *PendingWrite) (string, error) {
			req, resolvedRT, usedFallback, err := parseAndResolveEval(pw.ArgsJSON, policy)
			if err != nil {
				return "", err
			}
			if resolvedRT == "js" {
				return runEmbeddedJS(ctx, req, cfg.VaultRoot, policy, usedFallback)
			}
			return runNativeEval(ctx, req, resolvedRT, cfg.VaultRoot, policy)
		},
		DeclineWrite: func(_ context.Context, pw *PendingWrite) (string, error) {
			return `{"ok":false,"status":"declined","error":{"code":"DECLINED_BY_USER","message":"eval execution declined by user"}}`, nil
		},
	}
}

func parseAndResolveEval(argsJSON string, policy EvalPolicy) (evalRequest, string, bool, error) {
	var req evalRequest
	if err := json.Unmarshal([]byte(argsJSON), &req); err != nil {
		return req, "", false, codedErr("INVALID_ARGS", "malformed JSON arguments: "+err.Error(), `pass {"code":"...","runtime":"auto"}`)
	}
	if strings.TrimSpace(req.Code) == "" {
		return req, "", false, codedErr("INVALID_ARGS", "code is required", `pass {"code":"print(1+1)"}`)
	}
	if req.TimeoutSec <= 0 {
		req.TimeoutSec = 30
	}
	maxSec := int(policy.MaxTimeout.Seconds())
	if maxSec <= 0 {
		maxSec = 120
	}
	if req.TimeoutSec > maxSec {
		req.TimeoutSec = maxSec
	}

	rt := strings.ToLower(strings.TrimSpace(req.Runtime))
	if rt == "" {
		rt = "auto"
	}

	if policy.MobileMode {
		if rt == "auto" || rt == "js" || rt == "javascript" {
			return req, "js", rt == "auto", nil
		}
		return req, "", false, codedErr("MOBILE_EVAL_JS_ONLY", fmt.Sprintf("runtime %q is not available on mobile", rt), `rewrite the calculation in ES6 JavaScript and call eval with runtime="js"`)
	}

	switch rt {
	case "js", "javascript":
		return req, "js", false, nil
	case "python", "py":
		if findPythonBinary() != "" {
			return req, "python", false, nil
		}
		return req, "", false, codedErr("PYTHON_NOT_FOUND", "python3/python executable not found on PATH", `either install Python or rewrite the calculation in ES6 JavaScript using eval(runtime="js")`)
	case "r", "rscript":
		if _, err := exec.LookPath("Rscript"); err == nil {
			return req, "r", false, nil
		}
		return req, "", false, codedErr("RSCRIPT_NOT_FOUND", "Rscript executable not found on PATH", `use runtime="python" or runtime="js" instead`)
	case "shell", "sh", "bash":
		return req, "shell", false, nil
	case "auto":
		if findPythonBinary() != "" {
			return req, "python", false, nil
		}
		// Bare desktop with no Python: seamlessly fall back to embedded goja JS.
		return req, "js", true, nil
	default:
		return req, "", false, codedErr("INVALID_ARGS", fmt.Sprintf("unsupported eval runtime %q", rt), `use runtime: "auto" | "python" | "r" | "shell" | "js"`)
	}
}

func findPythonBinary() string {
	for _, cand := range []string{"python3", "python"} {
		if p, err := exec.LookPath(cand); err == nil && p != "" {
			return p
		}
	}
	return ""
}

func resolveEvalWorkDir(vaultRoot, rel string) (string, error) {
	base := strings.TrimSpace(vaultRoot)
	if base == "" {
		return os.TempDir(), nil
	}
	absBase, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(rel) == "" {
		return absBase, nil
	}
	target := filepath.Clean(filepath.Join(absBase, rel))
	if target != absBase && !strings.HasPrefix(target, absBase+string(os.PathSeparator)) {
		return "", codedErr("PATH_OUTSIDE_VAULT", "work_dir must stay inside vault root", "omit work_dir or pass a relative path inside the vault")
	}
	return target, nil
}

// runEmbeddedJS executes code in a pure-Go MIT goja ES6 sandbox with strict
// wall-clock timeout interruption and read-only vault file helper.
func runEmbeddedJS(ctx context.Context, req evalRequest, vaultRoot string, policy EvalPolicy, fallback bool) (string, error) {
	start := time.Now()
	vm := goja.New()
	var stdout bytes.Buffer

	_ = vm.Set("console", map[string]any{
		"log": func(call goja.FunctionCall) goja.Value {
			parts := make([]string, 0, len(call.Arguments))
			for _, arg := range call.Arguments {
				parts = append(parts, arg.String())
			}
			stdout.WriteString(strings.Join(parts, " "))
			stdout.WriteByte('\n')
			return goja.Undefined()
		},
	})
	_ = vm.Set("readVaultFile", func(rel string) string {
		if strings.TrimSpace(vaultRoot) == "" {
			panic(vm.NewGoError(fmt.Errorf("no vault configured")))
		}
		absBase, err := filepath.Abs(vaultRoot)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		target := filepath.Clean(filepath.Join(absBase, rel))
		if target != absBase && !strings.HasPrefix(target, absBase+string(os.PathSeparator)) {
			panic(vm.NewGoError(fmt.Errorf("path escapes vault root")))
		}
		b, err := os.ReadFile(target)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return string(b)
	})

	timeout := clampEmbeddedJSTimeout(req.TimeoutSec)
	done := make(chan struct{})
	var timedOut atomic.Bool
	go func() {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-done:
		case <-ctx.Done():
			vm.Interrupt("context canceled")
		case <-timer.C:
			timedOut.Store(true)
			vm.Interrupt("execution timeout exceeded")
		}
	}()

	val, err := vm.RunString(req.Code)
	close(done)

	res := EvalResult{
		OK:         err == nil,
		Runtime:    "js",
		Fallback:   fallback,
		Stdout:     truncateOutput(stdout.String(), policy.MaxOutput),
		DurationMs: time.Since(start).Milliseconds(),
	}
	if err != nil {
		res.ExitCode = 1
		res.Stderr = truncateOutput(err.Error(), policy.MaxOutput)
	} else if val != nil && !goja.IsUndefined(val) && !goja.IsNull(val) {
		res.Value = truncateOutput(val.String(), policy.MaxOutput)
	}
	b, _ := json.Marshal(res)
	if err != nil {
		if timedOut.Load() {
			return string(b), codedErr("EVAL_TIMEOUT", fmt.Sprintf("embedded JS execution timed out after %v", timeout), "increase timeout_sec (up to 120) or optimize loops/computation and retry")
		}
		return string(b), codedErr("EVAL_JS_ERROR", res.Stderr, "check JavaScript syntax or runtime exception and retry")
	}
	return string(b), nil
}

// runNativeEval executes Python, R, or Shell on desktop, capturing stdout/stderr
// and scanning for newly generated media/report artifacts (PNG/SVG/PDF/HTML/CSV)
// so they attach as side-channel path cards without base64 bloat.
func runNativeEval(ctx context.Context, req evalRequest, rt, vaultRoot string, policy EvalPolicy) (string, error) {
	workDir, err := resolveEvalWorkDir(vaultRoot, req.WorkDir)
	if err != nil {
		return "", err
	}
	beforeSnap := snapshotMediaFiles(workDir)

	runCtx, cancel := context.WithTimeout(ctx, time.Duration(req.TimeoutSec)*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	var tmpScript string
	switch rt {
	case "python":
		pyBin := findPythonBinary()
		cmd = exec.CommandContext(runCtx, pyBin, "-c", req.Code)
	case "r":
		f, ferr := os.CreateTemp("", "asternous-eval-*.R")
		if ferr != nil {
			return "", ferr
		}
		tmpScript = f.Name()
		_, _ = f.WriteString(req.Code)
		_ = f.Close()
		defer os.Remove(tmpScript)
		cmd = exec.CommandContext(runCtx, "Rscript", tmpScript)
	case "shell":
		if runtime.GOOS == "windows" {
			cmd = exec.CommandContext(runCtx, "powershell", "-NoProfile", "-Command", req.Code)
		} else {
			cmd = exec.CommandContext(runCtx, "sh", "-c", req.Code)
		}
	default:
		return "", codedErr("INVALID_ARGS", fmt.Sprintf("unsupported native runtime %q", rt), "use python, r, shell, or js")
	}
	cmd.Dir = workDir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	runErr := cmd.Run()
	exitCode := 0
	if runErr != nil {
		exitCode = 1
		if ee, ok := runErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		}
	}

	artifacts := detectNewMediaFiles(workDir, vaultRoot, beforeSnap)
	res := EvalResult{
		OK:         runErr == nil,
		Runtime:    rt,
		ExitCode:   exitCode,
		Stdout:     truncateOutput(stdout.String(), policy.MaxOutput),
		Stderr:     truncateOutput(stderr.String(), policy.MaxOutput),
		Artifacts:  artifacts,
		DurationMs: time.Since(start).Milliseconds(),
	}
	b, _ := json.Marshal(res)
	if runErr != nil {
		if runCtx.Err() == context.DeadlineExceeded {
			return string(b), codedErr("EVAL_TIMEOUT", fmt.Sprintf("%s execution timed out after %ds", rt, req.TimeoutSec), "increase timeout_sec (up to 120) or optimize the script and retry")
		}
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = runErr.Error()
		}
		return string(b), codedErr("EVAL_FAILED", msg, "inspect stderr, fix the script, and retry")
	}
	return string(b), nil
}

func truncateOutput(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	return s[:maxBytes] + "\n... [output truncated]"
}

func mediaKindByExt(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		return "image"
	case ".svg":
		return "svg"
	case ".pdf":
		return "pdf"
	case ".html", ".htm":
		return "html"
	case ".csv", ".tsv":
		return "data"
	default:
		return ""
	}
}

const evalMediaMaxDepth = 4

func clampEmbeddedJSTimeout(timeoutSec int) time.Duration {
	if timeoutSec <= 0 {
		return 15 * time.Second
	}
	timeout := time.Duration(timeoutSec) * time.Second
	if timeout > 30*time.Second {
		return 30 * time.Second
	}
	return timeout
}

type mediaFileSnap struct {
	ModTime time.Time
	Size    int64
}

func shouldSkipEvalMediaDir(name string) bool {
	if name == "" {
		return false
	}
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch strings.ToLower(name) {
	case ".git", "node_modules", ".asterlab", "tool_out":
		return true
	default:
		return false
	}
}

func walkEvalMediaFiles(rootDir string, maxDepth int, fn func(relKey, absPath, kind string, info os.FileInfo)) {
	if strings.TrimSpace(rootDir) == "" {
		return
	}
	cleanRoot := filepath.Clean(rootDir)
	_ = filepath.WalkDir(cleanRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if path == cleanRoot {
			return nil
		}
		rel, rerr := filepath.Rel(cleanRoot, path)
		if rerr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		name := d.Name()
		if d.IsDir() {
			if shouldSkipEvalMediaDir(name) {
				return filepath.SkipDir
			}
			depth := strings.Count(relSlash, "/") + 1
			if maxDepth > 0 && depth > maxDepth {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(name, ".") {
			return nil
		}
		kind := mediaKindByExt(name)
		if kind == "" {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return nil
		}
		fn(relSlash, path, kind, info)
		return nil
	})
}

func snapshotMediaFiles(dir string) map[string]mediaFileSnap {
	snap := map[string]mediaFileSnap{}
	walkEvalMediaFiles(dir, evalMediaMaxDepth, func(relKey, _ string, _ string, info os.FileInfo) {
		snap[relKey] = mediaFileSnap{
			ModTime: info.ModTime(),
			Size:    info.Size(),
		}
	})
	return snap
}

func detectNewMediaFiles(dir, vaultRoot string, before map[string]mediaFileSnap) []EvalArtifact {
	var out []EvalArtifact
	walkEvalMediaFiles(dir, evalMediaMaxDepth, func(relKey, absPath, kind string, info os.FileInfo) {
		prev, existed := before[relKey]
		if existed && !info.ModTime().After(prev.ModTime) && info.Size() == prev.Size {
			return
		}
		relPath := relKey
		if vaultRoot != "" {
			if absVault, err := filepath.Abs(vaultRoot); err == nil {
				if absFile, err := filepath.Abs(absPath); err == nil {
					if r, err := filepath.Rel(absVault, absFile); err == nil {
						relPath = filepath.ToSlash(r)
					}
				}
			}
		}
		out = append(out, EvalArtifact{
			Path:     absPath,
			RelPath:  relPath,
			Kind:     kind,
			SizeByte: info.Size(),
		})
	})
	sort.Slice(out, func(i, j int) bool { return out[i].RelPath < out[j].RelPath })
	return out
}
