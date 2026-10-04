package checks

import (
	"context"
	"fmt"
	"strings"

	"github.com/shengyuan-lu/fieldmedic/containers"
)

// Failing is the containers check's metric: how many containers have a problem.
const Failing = "failing"

// Containers flags containers that are unhealthy, restart-looping, or exited
// with an error.
type Containers struct {
	List func(ctx context.Context) ([]containers.Container, error)
}

func (Containers) Name() string { return "containers" }

func (c Containers) Run(ctx context.Context) (Result, error) {
	list, err := c.List(ctx)
	if err != nil {
		return Result{}, err
	}
	var bad []string
	for _, ct := range list {
		if p := ct.Problem(); p != "" {
			bad = append(bad, ct.Name+" "+p)
		}
	}
	summary := fmt.Sprintf("All %d containers OK", len(list))
	if len(bad) > 0 {
		summary = fmt.Sprintf("%d of %d containers failing: %s", len(bad), len(list), strings.Join(bad, ", "))
	}
	return Result{Summary: summary, Data: map[string]any{Failing: float64(len(bad)), "total": float64(len(list))}}, nil
}
