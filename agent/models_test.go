package agent

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"testing"

	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/llm"
)

func TestFailureSummaries(t *testing.T) {
	for err, want := range map[error]string{
		&llm.APIError{Status: 400, Body: "tool_use_failed"}: "The model's reply was malformed: model API 400: tool_use_failed",
		fmt.Errorf("%w: 12 steps", ErrNoDecision):           "The model reached no decision: investigation budget exhausted: 12 steps",
		// A request cut off by the investigation's deadline is a timeout, not an outage.
		&url.Error{Op: "Post", URL: "x", Err: context.DeadlineExceeded}: "The investigation timed out after 2m0s",
		errors.New("odd"): "The investigation failed: odd",
	} {
		if _, down := modelDown(err); down {
			t.Errorf("%v: treated as the model being unreachable", err)
		}
		if got := failureSummary(err); got != want {
			t.Errorf("%v:\n got %s\nwant %s", err, got, want)
		}
	}
	if _, down := modelDown(&url.Error{Op: "Post", URL: "x", Err: errors.New("connection refused")}); !down {
		t.Error("a refused connection should count as the model being unreachable")
	}
}

func TestFailureReasons(t *testing.T) {
	for err, want := range map[error]string{
		&llm.APIError{Status: 429}:                                   events.FailureRateLimited,
		&llm.APIError{Status: 400, Body: "tool_use_failed"}:          events.FailureMalformedReply,
		&llm.APIError{Status: 503}:                                   events.FailureProvider,
		fmt.Errorf("chat: %w", context.DeadlineExceeded):             events.FailureTimeout,
		&url.Error{Op: "Post", URL: "x", Err: errors.New("refused")}: events.FailureNetwork,
		fmt.Errorf("%w: 12 steps", ErrNoDecision):                    events.FailureNoDecision,
		errors.New("odd"):                                            events.FailureOther,
	} {
		if got := failure(err); got != want {
			t.Errorf("%v: %s, want %s", err, got, want)
		}
	}
}
