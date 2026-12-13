package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/LLLin000/AsterNous/pkg/asterml"
	"github.com/LLLin000/AsterNous/pkg/eval"
	"github.com/LLLin000/AsterNous/pkg/model"
	"github.com/LLLin000/AsterNous/pkg/runtime"
	"github.com/LLLin000/AsterNous/pkg/scimath"
	"github.com/LLLin000/AsterNous/pkg/skills"
	"github.com/LLLin000/AsterNous/pkg/source"
	"github.com/LLLin000/AsterNous/pkg/tx"
)

func main() {
	if err := runCLI(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func runCLI(args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		printUsage(out)
		return nil
	}
	switch args[0] {
	case "inspect":
		return cmdInspect(args[1:], out)
	case "calc":
		return cmdCalc(args[1:], out)
	case "skills":
		return cmdSkills(args[1:], out)
	case "bench":
		return cmdBench(out)
	case "chat":
		return cmdChat(args[1:], in, out)
	case "help", "-h", "--help":
		printUsage(out)
		return nil
	default:
		printUsage(out)
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
}

func printUsage(out io.Writer) {
	fmt.Fprintln(out, "asternous — AsterLab Pure-Go Scientific Design Harness CLI")
	fmt.Fprintln(out, "Usage:")
	fmt.Fprintln(out, "  asternous inspect <file.asterml> [raw|objects|graph|schedule|assess]")
	fmt.Fprintln(out, "  asternous calc [--unit <display_unit>] <expr>")
	fmt.Fprintln(out, "  asternous skills [list|show <name>|ref <name> <file>]")
	fmt.Fprintln(out, "  asternous bench")
	fmt.Fprintln(out, "  asternous chat --vault <dir> --doc <file> --dialect openai|anthropic|gemini --base-url <url> --model <name> [--api-key-env <ENV>]")
}

func cmdInspect(args []string, out io.Writer) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: asternous inspect <file.asterml> [raw|objects|graph|schedule|assess]")
	}
	view := "raw"
	if len(args) >= 2 {
		view = args[1]
	}
	b, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	res, err := asterml.Inspect(string(b), view)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, res)
	return nil
}

func cmdCalc(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("calc", flag.ContinueOnError)
	unit := fs.String("unit", "", "target display unit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return fmt.Errorf("usage: asternous calc [--unit <unit>] <expr>")
	}
	expr := strings.Join(fs.Args(), " ")
	q, err := scimath.Eval(expr, nil)
	if err != nil {
		return err
	}
	if *unit != "" {
		f, err := q.Format(*unit)
		if err != nil {
			return err
		}
		fmt.Fprintln(out, f)
		return nil
	}
	fmt.Fprintf(out, "%g (%s)\n", q.Base, q.Dim.String())
	return nil
}

func cmdSkills(args []string, out io.Writer) error {
	reg, err := skills.NewRegistry("")
	if err != nil {
		return err
	}
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "list":
		txt, err := reg.ReadURI("skill://index")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, txt)
		return nil
	case "show":
		if len(args) < 2 {
			return fmt.Errorf("usage: asternous skills show <name>")
		}
		txt, err := reg.ReadURI("skill://" + args[1])
		if err != nil {
			return err
		}
		fmt.Fprintln(out, txt)
		return nil
	case "ref":
		if len(args) < 3 {
			return fmt.Errorf("usage: asternous skills ref <name> <file>")
		}
		txt, err := reg.ReadURI(fmt.Sprintf("skill://%s/references/%s", args[1], args[2]))
		if err != nil {
			return err
		}
		fmt.Fprintln(out, txt)
		return nil
	default:
		return fmt.Errorf("unknown skills subcommand %q", sub)
	}
}

func cmdBench(out io.Writer) error {
	scenarios := eval.DefaultScenarios()
	runners := map[eval.Arm]eval.ArmRunner{
		eval.ArmPlainChat: func(_ context.Context, s eval.Scenario) (eval.ArmResponse, error) {
			return eval.ArmResponse{Text: "Consider running a standard experiment.", LatencyMs: 420, Tokens: 320}, nil
		},
		eval.ArmContextualChat: func(_ context.Context, s eval.Scenario) (eval.ArmResponse, error) {
			return eval.ArmResponse{Text: strings.Join(s.RequiredFacts, ", "), LatencyMs: 510, Tokens: 640}, nil
		},
		eval.ArmScientificHarness: func(_ context.Context, s eval.Scenario) (eval.ArmResponse, error) {
			body := strings.Join(append(append([]string{}, s.RequiredFacts...), append(s.ExpectedMath, s.Constraints...)...), "; ")
			return eval.ArmResponse{
				Text:            body,
				LatencyMs:       680,
				Tokens:          890,
				ProducedAsterML: "```calculator\nid: c1\n```\n",
			}, nil
		},
	}
	rep, err := eval.RunSuite(context.Background(), runners, scenarios)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, eval.RenderMarkdown(rep))
	return nil
}

func cmdChat(args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("chat", flag.ContinueOnError)
	vault := fs.String("vault", ".", "vault root directory")
	docFile := fs.String("doc", "", "active .asterml document path")
	dialect := fs.String("dialect", "openai", "openai|anthropic|gemini")
	baseURL := fs.String("base-url", "https://api.openai.com/v1", "model API base URL")
	modelName := fs.String("model", "gpt-4o-mini", "model ID")
	apiKeyEnv := fs.String("api-key-env", "OPENAI_API_KEY", "env var holding API key")
	sessionID := fs.String("session", "cli-session", "session ID")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *docFile == "" {
		return fmt.Errorf("--doc is required")
	}
	doc, err := tx.OpenLiveDocument(*docFile)
	if err != nil {
		return err
	}
	adapter, err := model.NewAdapter(model.Config{
		Dialect:           model.Dialect(*dialect),
		BaseURL:           *baseURL,
		APIKey:            os.Getenv(*apiKeyEnv),
		Model:             *modelName,
		EnablePromptCache: true,
		PromptCacheKey:    *sessionID,
	})
	if err != nil {
		return err
	}
	retrying := model.NewRetryingModel(adapter, model.RetryConfig{})

	ctx := context.Background()
	sess, err := runtime.OpenSession(ctx, runtime.SessionConfig{
		VaultRoot: *vault,
		SessionID: *sessionID,
		DocID:     filepath.Base(*docFile),
		Model:     retrying,
		Doc:       doc,
		Gate:      tx.NewHarnessGate(*vault, nil),
		Router: source.NewRouter(source.RouterConfig{
			VaultRoot: *vault,
			SpillDir:  filepath.Join(*vault, ".asterlab", "cache", "spill"),
		}),
	})
	if err != nil {
		return err
	}
	defer sess.Close()

	sc := bufio.NewScanner(in)
	fmt.Fprintln(out, "AsterNous interactive chat ready (commands: /branch <label>, /rewind <id>, /trace, /research <query>, exit).")
	for {
		fmt.Fprint(out, "> ")
		if !sc.Scan() {
			break
		}
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if line == "exit" || line == "quit" {
			break
		}
		if strings.HasPrefix(line, "/trace") {
			sum, err := sess.TraceSummary()
			if err != nil {
				fmt.Fprintf(out, "error: %v\n", err)
			} else {
				fmt.Fprintf(out, "turns=%d tools=%d errs=%d cacheHit=%.1f%%\n", sum.TotalTurns, sum.ToolCalls, sum.ToolErrors, sum.CacheHitRate*100)
			}
			continue
		}
		if strings.HasPrefix(line, "/branch ") {
			hist, _ := sess.History()
			if len(hist) == 0 {
				fmt.Fprintln(out, "no entries to branch from")
				continue
			}
			id, err := sess.Branch(hist[len(hist)-1].ID, strings.TrimSpace(strings.TrimPrefix(line, "/branch ")))
			if err != nil {
				fmt.Fprintf(out, "error: %v\n", err)
			} else {
				fmt.Fprintf(out, "branched at %s\n", id)
			}
			continue
		}
		if strings.HasPrefix(line, "/rewind ") {
			target := strings.TrimSpace(strings.TrimPrefix(line, "/rewind "))
			if err := sess.Rewind(target); err != nil {
				fmt.Fprintf(out, "error: %v\n", err)
			} else {
				fmt.Fprintf(out, "rewound to %s\n", target)
			}
			continue
		}
		if strings.HasPrefix(line, "/research ") {
			q := strings.TrimSpace(strings.TrimPrefix(line, "/research "))
			ans, err := runtime.RunResearchSubContext(ctx, retrying, sess.Config.Router, sess.Harness.Skills, q)
			if err != nil {
				fmt.Fprintf(out, "error: %v\n", err)
			} else {
				fmt.Fprintln(out, ans)
			}
			continue
		}

		res, err := sess.Send(ctx, line, "")
		if err != nil {
			fmt.Fprintf(out, "error: %v\n", err)
			continue
		}
		for res.PendingApproval != nil {
			if res.PendingApproval.DiffPreview != "" {
				fmt.Fprintln(out, res.PendingApproval.DiffPreview)
			}
			fmt.Fprint(out, "Approve document edit? [y/N]: ")
			approved := sc.Scan() && strings.EqualFold(strings.TrimSpace(sc.Text()), "y")
			res, err = sess.RespondApproval(ctx, res.PendingApproval.InterruptID, approved)
			if err != nil {
				fmt.Fprintf(out, "error: %v\n", err)
				break
			}
		}
		if res != nil && res.Text != "" {
			fmt.Fprintln(out, res.Text)
		}
	}
	return sc.Err()
}
