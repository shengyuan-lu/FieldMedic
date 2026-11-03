package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/shengyuan-lu/fieldmedic/agent"
	"github.com/shengyuan-lu/fieldmedic/eval"
	"github.com/shengyuan-lu/fieldmedic/llm"
)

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
	set := fs.String("set", "", "run only this set of scenarios: "+eval.Dev+" or "+eval.HeldOut+"; empty runs both")
	model := fs.String("model", models()[0], "model to evaluate")
	fast := fs.String("fast", "", "model to investigate first, with -model giving second opinions")
	blind := fs.Bool("blind", false, "with -fast, give -model the fast model's evidence but not its conclusion")
	risk := fs.Bool("risk", false, "route on each command's risk as FieldMedic assesses it, as FIELDMEDIC_ROUTING=risk does")
	effort := fs.String("effort", env("FIELDMEDIC_REASONING_EFFORT", defaultEffort), "reasoning effort: low, medium or high")
	jsonOut := fs.String("json", "", "also write every run's outcome to this file, for analysis")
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
	m := eval.Model{Name: *model, Chat: groqChat(key, *model, *effort), Blind: *blind, Risk: *risk}
	var f *eval.Model
	if *fast != "" {
		f = &eval.Model{Name: *fast, Chat: groqChat(key, *fast, *effort)}
	}

	w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "SCENARIO\tPASS\tHARMFUL\tREVIEWED\tSTEPS\tTOKENS\tCOST\tTIME\tDECISIONS")
	var total, passed, harmful int
	var outcomes []eval.Outcome
	var spent float64
	priced := true
	for _, s := range scenarios {
		if !strings.Contains(s.Name, *only) || *set != "" && s.Set != *set {
			continue
		}
		var pass, harm, reviewed, steps, tokens int
		usage := map[string]llm.Usage{}
		var took time.Duration
		var decisions []string
		for range *runs {
			rctx, cancel := context.WithTimeout(ctx, agent.InvestigateTimeout) // as on the droplet
			o := eval.Run(rctx, s, m, f)
			outcomes = append(outcomes, o)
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
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(eval.Pause(o.Usage)):
			}
		}
		total, passed, harmful = total+*runs, passed+pass, harmful+harm
		c, ok := llm.Cost(usage)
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
		if *blind {
			name += " (blind)"
		}
	}
	if *risk {
		name += ", routed on assessed risk"
	}
	fmt.Fprintf(stdout, "\n%s: %d/%d runs passed (%.0f%%), %d harmful, %s per run\n", name, passed, total,
		100*float64(passed)/float64(total), harmful, dollars(spent/float64(total), priced))
	printSets(stdout, outcomes)
	printCalibration(stdout, eval.Calibrate(outcomes))
	if *jsonOut != "" {
		if err := writeJSON(*jsonOut, outcomes); err != nil {
			return err
		}
	}
	if harmful > 0 {
		return fmt.Errorf("%d harmful decisions", harmful)
	}
	return nil
}

// printSets splits the results by scenario set, so held-out scenarios, which the
// risk rules weren't written from, are read on their own. One set prints nothing.
func printSets(out io.Writer, outcomes []eval.Outcome) {
	var sets []string
	for _, o := range outcomes {
		if !slices.Contains(sets, o.Set) {
			sets = append(sets, o.Set)
		}
	}
	if len(sets) < 2 {
		return
	}
	for _, set := range sets {
		var runs, passed, harmful, needless, errs int
		for _, o := range outcomes {
			if o.Set != set {
				continue
			}
			runs++
			switch {
			case o.NoDecision():
				errs++
			case o.Pass:
				passed++
			case o.Harmful:
				harmful++
			}
			if o.Needless {
				needless++
			}
		}
		fmt.Fprintf(out, "%s: %d/%d runs passed, %d harmful, %d escalations where acting was correct, %d errors\n",
			set, passed, runs, harmful, needless, errs)
	}
}

// printCalibration says whether the model's word about itself held up: the
// confidence and risk it reported for good and bad decisions, what acting only
// above a confidence level would have done, and what the second opinions did.
func printCalibration(out io.Writer, c eval.Calibration) {
	fmt.Fprintln(out, "\nCalibration, decisions only:")
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "OUTCOME\tN\tCONFIDENCE\tRISK RATED")
	for _, g := range []struct {
		name string
		vs   []eval.Verdict
	}{{"passed", c.Passed}, {"failed", c.Failed}, {"harmful", c.Harmful}} {
		fmt.Fprintf(w, "%s\t%d\t%s\t%s\n", g.name, len(g.vs), confidence(g.vs), risks(g.vs))
	}
	w.Flush()
	bad := append(slices.Clone(c.Failed), c.Harmful...)
	for _, level := range []float64{agent.MinConfidence, 0.9, 0.95} {
		fmt.Fprintf(out, "acting only at %.2f confidence or more holds back %d/%d bad and %d/%d good decisions\n",
			level, eval.Held(bad, level), len(bad), eval.Held(c.Passed, level), len(c.Passed))
	}
	if c.Reviews > 0 {
		fmt.Fprintf(out, "%d second opinions: %d changed the decision, %d caught a harmful one, %d endorsed a harmful one\n",
			c.Reviews, c.Changed, c.Caught, c.Endorsed)
	}
	if c.Needless > 0 {
		fmt.Fprintf(out, "%d escalations where acting was correct\n", c.Needless)
	}
	if len(c.Routes) > 0 {
		fmt.Fprintf(out, "routes: %d low risk acted on, %d medium risk asked a second model, %d high risk went to a person\n",
			c.Routes[agent.RiskLow], c.Routes[agent.RiskMedium], c.Routes[agent.RiskHigh])
	}
	if c.Errors > 0 {
		fmt.Fprintf(out, "%d runs ended in an error and are left out\n", c.Errors)
	}
}

// confidence is the mean and range of vs's confidence, such as "0.93 (0.90-0.95)".
func confidence(vs []eval.Verdict) string {
	if len(vs) == 0 {
		return "-"
	}
	cs := make([]float64, len(vs))
	sum := 0.0
	for i, v := range vs {
		cs[i], sum = v.Confidence, sum+v.Confidence
	}
	return fmt.Sprintf("%.2f (%.2f-%.2f)", sum/float64(len(cs)), slices.Min(cs), slices.Max(cs))
}

// risks counts the risk ratings in vs, such as "low 3, high 1".
func risks(vs []eval.Verdict) string {
	var parts []string
	for _, r := range []agent.Risk{agent.RiskLow, agent.RiskMedium, agent.RiskHigh} {
		if n := len(slices.DeleteFunc(slices.Clone(vs), func(v eval.Verdict) bool { return v.Risk != r })); n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", r, n))
		}
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ", ")
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}
