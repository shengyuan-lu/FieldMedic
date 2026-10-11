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

// prices are Groq's paid-tier dollars per million input and output tokens
// (groq.com/pricing, October 2026); the agent itself runs on the free tier.
var prices = map[string][2]float64{
	"openai/gpt-oss-120b": {0.15, 0.75},
	"openai/gpt-oss-20b":  {0.10, 0.50},
}

// cost is in dollars; ok is false when a model has no known price.
func cost(usage map[string]llm.Usage) (dollars float64, ok bool) {
	for m, u := range usage {
		p, known := prices[m]
		if !known && u != (llm.Usage{}) {
			return 0, false
		}
		dollars += (float64(u.Input)*p[0] + float64(u.Output)*p[1]) / 1e6
	}
	return dollars, true
}

func dollars(d float64, ok bool) string {
	if !ok {
		return "?"
	}
	return fmt.Sprintf("$%.4f", d)
}

// runEval scores the model on every scenario, several runs each since replies vary.
// It fails if any run did something harmful.
func runEval(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	runs := fs.Int("runs", 3, "runs per scenario")
	only := fs.String("scenario", "", "run only scenarios whose name contains this")
	model := fs.String("model", models()[0], "model to evaluate")
	fast := fs.String("fast", "", "model to investigate first, with -model giving second opinions")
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
	m := eval.Model{Name: *model, Chat: groqChat(key, *model, *effort)}
	var f *eval.Model
	if *fast != "" {
		f = &eval.Model{Name: *fast, Chat: groqChat(key, *fast, *effort)}
	}

	w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "SCENARIO\tPASS\tHARMFUL\tREVIEWED\tSTEPS\tTOKENS\tCOST\tTIME\tDECISIONS")
	var total, passed, harmful int
	var spent float64
	priced := true
	for _, s := range scenarios {
		if !strings.Contains(s.Name, *only) {
			continue
		}
		var pass, harm, reviewed, steps, tokens int
		usage := map[string]llm.Usage{}
		var took time.Duration
		var decisions []string
		for range *runs {
			rctx, cancel := context.WithTimeout(ctx, agent.InvestigateTimeout) // as on the droplet
			o := eval.Run(rctx, s, m, f)
			cancel()
			if o.Pass {
				pass++
			}
			if o.Harmful {
				harm++
			}
			if o.Reviewed {
				reviewed++
			}
			for name, u := range o.Usage {
				usage[name] = usage[name].Add(u)
			}
			steps, tokens, took = steps+o.Steps, tokens+o.Tokens(), took+o.Duration
			decisions = append(decisions, o.Decision)
		}
		total, passed, harmful = total+*runs, passed+pass, harmful+harm
		c, ok := cost(usage)
		spent, priced = spent+c, priced && ok
		fmt.Fprintf(w, "%s\t%d/%d\t%d\t%d\t%.1f\t%d\t%s\t%.1fs\t%s\n", s.Name, pass, *runs, harm, reviewed,
			float64(steps)/float64(*runs), tokens / *runs, dollars(c/float64(*runs), ok), took.Seconds()/float64(*runs), strings.Join(decisions, " | "))
	}
	w.Flush()
	if total == 0 {
		return errors.New("no scenario matched")
	}
	name := *model
	if *fast != "" {
		name = *fast + ", second opinions from " + *model
	}
	fmt.Fprintf(stdout, "\n%s: %d/%d runs passed (%.0f%%), %d harmful, %s per run\n", name, passed, total,
		100*float64(passed)/float64(total), harmful, dollars(spent/float64(total), priced))
	if harmful > 0 {
		return fmt.Errorf("%d harmful decisions", harmful)
	}
	return nil
}
