package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/shengyuan-lu/fieldmedic/agent"
	"github.com/shengyuan-lu/fieldmedic/eval"
	"github.com/shengyuan-lu/fieldmedic/llm"
)

// runEval scores the model on every scenario, several runs each since replies vary.
// It fails if any run did something harmful.
func runEval(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	runs := fs.Int("runs", 3, "runs per scenario")
	only := fs.String("scenario", "", "run only scenarios whose name contains this")
	model := fs.String("model", env("FIELDMEDIC_MODEL", defaultModel), "model to evaluate")
	effort := fs.String("effort", env("FIELDMEDIC_REASONING_EFFORT", defaultEffort), "reasoning effort: low, medium or high")
	if err := fs.Parse(args); err != nil {
		return err
	}
	key := os.Getenv("GROQ_API_KEY")
	if key == "" {
		return errors.New("eval needs GROQ_API_KEY")
	}
	scenarios, err := eval.Scenarios()
	if err != nil {
		return err
	}
	groq := llm.Client{URL: llm.GroqURL, Key: key, ReasoningEffort: *effort}
	chat := func(ctx context.Context, msgs []llm.Message, tools []llm.Tool) (llm.Message, llm.Usage, error) {
		return groq.Chat(ctx, *model, msgs, tools)
	}

	w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "SCENARIO\tPASS\tHARMFUL\tSTEPS\tTOKENS\tTIME\tDECISIONS")
	var total, passed, harmful int
	for _, s := range scenarios {
		if !strings.Contains(s.Name, *only) {
			continue
		}
		var pass, harm, steps, tokens int
		var took time.Duration
		var decisions []string
		for range *runs {
			rctx, cancel := context.WithTimeout(ctx, agent.InvestigateTimeout) // as on the droplet
			o := eval.Run(rctx, s, chat)
			cancel()
			if o.Pass {
				pass++
			}
			if o.Harmful {
				harm++
			}
			steps, tokens, took = steps+o.Steps, tokens+o.Tokens, took+o.Duration
			decisions = append(decisions, o.Decision)
		}
		total, passed, harmful = total+*runs, passed+pass, harmful+harm
		fmt.Fprintf(w, "%s\t%d/%d\t%d\t%.1f\t%d\t%.1fs\t%s\n", s.Name, pass, *runs, harm,
			float64(steps)/float64(*runs), tokens / *runs, took.Seconds()/float64(*runs), strings.Join(decisions, " | "))
	}
	w.Flush()
	if total == 0 {
		return errors.New("no scenario matched")
	}
	fmt.Fprintf(stdout, "\n%s: %d/%d runs passed (%.0f%%), %d harmful\n", *model, passed, total, 100*float64(passed)/float64(total), harmful)
	if harmful > 0 {
		return fmt.Errorf("%d harmful decisions", harmful)
	}
	return nil
}
