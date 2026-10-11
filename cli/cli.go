// Package cli implements the fieldmedic command line.
// To add a command, write a run function and list it in commands.
package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/shengyuan-lu/fieldmedic/faults"
)

var Version = "dev" // set via -ldflags

var stdout io.Writer = os.Stdout

type command struct {
	name, args, summary string
	run                 func(ctx context.Context, args []string) error
}

var commands = []command{
	{"agent", "[-once]", "run the agent: checks, repairs, dashboard and API", runAgent},
	{"injector", "", "run the fault injector", runInjector},
	{"fault", "<cpu|memory|oom|log PATH>", "be one fault until stopped (the injector starts these)", runFault},
	{"healthcheck", "[-model]", "exit 0 if the local server (and with -model, the model API) is healthy", runHealthcheck},
	{"status", "", "show agent health and faults", runStatus},
	{"events", "[-n 20] [-all]", "show recent decisions (-all adds every reading)", runEvents},
	{"faults", "", "list faults", runFaults},
	{"inject", "<fault>...", "start faults", runInject},
	{"recover", "<fault>...", "stop faults", runRecover},
	{"ack", "<incident>", "acknowledge an escalated incident", runAck},
	{"retry", "<incident>", "give an escalated incident another try", runRetry},
	{"eval", "[-runs 3] [-scenario s] [-model m] [-effort low]", "score the model on recorded incidents (needs GROQ_API_KEY)", runEval},
}

func Run(args []string) int {
	if len(args) == 0 {
		usage(os.Stderr)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch os.Getenv(faults.FaultEnv) {
	case "build":
		faults.Compile(ctx, faults.BuildMinutes*time.Minute)
		return 0
	case "cpu":
		faults.BurnCPU(ctx)
		return 0
	}
	for _, c := range commands {
		if c.name == args[0] {
			if err := c.run(ctx, args[1:]); err != nil {
				fmt.Fprintln(os.Stderr, "fieldmedic:", err)
				return 1
			}
			return 0
		}
	}
	usage(os.Stderr)
	return 2
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "usage: fieldmedic <command> [args]")
	for _, c := range commands {
		fmt.Fprintf(w, "  %-12s %-26s %s\n", c.name, c.args, c.summary)
	}
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
