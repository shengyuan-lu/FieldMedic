package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/web"
)

func client() web.Client {
	return web.Client{BaseURL: env("FIELDMEDIC_URL", "http://localhost:8080")}
}

func runStatus(ctx context.Context, _ []string) error {
	h, err := client().Health(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "agent %s, version %s, last tick %s\n", h.Status, h.Version, h.LastTick.Local().Format("15:04:05"))
	return runFaults(ctx, nil)
}

func runEvents(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("events", flag.ContinueOnError)
	n := fs.Int("n", 20, "number of events")
	all := fs.Bool("all", false, "include every reading")
	if err := fs.Parse(args); err != nil {
		return err
	}
	evs, err := client().Events(ctx)
	if err != nil {
		return err
	}
	if !*all {
		evs = slices.DeleteFunc(evs, func(e events.Event) bool { return e.Kind == events.Observe })
	}
	evs = evs[max(0, len(evs)-*n):]
	w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	for _, e := range evs {
		kind := string(e.Kind)
		fmt.Fprintf(w, "%s\t%s\t%s\n", e.Time.Local().Format("15:04:05"), strings.ToUpper(kind[:1])+kind[1:], e.Summary)
	}
	return w.Flush()
}

func runFaults(ctx context.Context, _ []string) error {
	list, err := client().Faults(ctx)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	for _, f := range list {
		state := "off"
		if f.Active {
			state = "ACTIVE"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", f.Name, state, f.Description)
	}
	return w.Flush()
}

func runInject(ctx context.Context, args []string) error {
	name, err := faultArg(args)
	if err != nil {
		return err
	}
	if err := client().Inject(ctx, name); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "injected %s\n", name)
	return nil
}

func runRecover(ctx context.Context, args []string) error {
	name, err := faultArg(args)
	if err != nil {
		return err
	}
	if err := client().Recover(ctx, name); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "recovered %s\n", name)
	return nil
}

func runAck(ctx context.Context, args []string) error {
	id, err := incidentArg(args)
	if err != nil {
		return err
	}
	if err := client().Ack(ctx, id); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "acknowledged incident %d\n", id)
	return nil
}

func runRetry(ctx context.Context, args []string) error {
	id, err := incidentArg(args)
	if err != nil {
		return err
	}
	if err := client().Retry(ctx, id); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "retrying incident %d\n", id)
	return nil
}

func incidentArg(args []string) (int, error) {
	if len(args) == 1 {
		if id, err := strconv.Atoi(args[0]); err == nil {
			return id, nil
		}
	}
	return 0, errors.New("expected one incident number")
}

func faultArg(args []string) (string, error) {
	if len(args) != 1 {
		return "", errors.New("expected one fault name; see `fieldmedic faults`")
	}
	return args[0], nil
}
