package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/shengyuan-lu/fieldmedic/events"
	"github.com/shengyuan-lu/fieldmedic/llm"
)

// Which model to ask, and what an investigation's error says about the model.

// next is the model to start an investigation with: the fast one if it may be asked now.
func (d *Doctor) next(now time.Time) (string, bool) {
	if d.Fast != "" && !now.Before(d.downUntil[d.Fast]) {
		return d.Fast, true
	}
	return d.available(now, "")
}

// All is every model the Doctor may ask, each once.
func (d *Doctor) All() []string {
	if d.Fast == "" || slices.Contains(d.Models, d.Fast) {
		return d.Models
	}
	return append(slices.Clip(d.Models), d.Fast)
}

// available is the first model other than skip that may be asked now.
func (d *Doctor) available(now time.Time, skip string) (string, bool) {
	for _, m := range d.Models {
		if m != skip && !now.Before(d.downUntil[m]) {
			return m, true
		}
	}
	return "", false
}

// soonest is the model that will be back first, and when.
func (d *Doctor) soonest() (model string, at time.Time) {
	for _, m := range d.All() {
		if model == "" || d.downUntil[m].Before(at) {
			model, at = m, d.downUntil[m]
		}
	}
	return model, at
}

// failure sorts an investigation error into one of events.Failures.
func failure(err error) string {
	var api *llm.APIError
	var network *url.Error
	switch {
	case errors.As(err, &api) && api.Status == http.StatusTooManyRequests:
		return events.FailureRateLimited
	case errors.As(err, &api) && api.Garbled():
		return events.FailureMalformedReply
	case errors.As(err, &api):
		return events.FailureProvider
	case errors.Is(err, context.DeadlineExceeded):
		return events.FailureTimeout
	case errors.As(err, &network):
		return events.FailureNetwork
	case errors.Is(err, ErrNoDecision):
		return events.FailureNoDecision
	}
	return events.FailureOther
}

// modelDown reports whether the model couldn't be asked at all, and for how long to skip it.
func modelDown(err error) (time.Duration, bool) {
	var api *llm.APIError
	var network *url.Error
	switch {
	case errors.As(err, &api) && api.Status == http.StatusTooManyRequests:
		return cmp.Or(api.RetryAfter, time.Minute), true
	case errors.As(err, &api) && api.Status >= 500,
		errors.As(err, &network) && !errors.Is(err, context.DeadlineExceeded):
		return time.Minute, true
	}
	return 0, false
}

// downSummary says which model is out and what happens next.
func (d *Doctor) downSummary(model string, err error, wait time.Duration, now time.Time) string {
	limited := failure(err) == events.FailureRateLimited
	what := fmt.Sprintf("%s is rate limited for another %s", model, wait.Round(time.Second))
	if !limited {
		what = fmt.Sprintf("%s is unreachable (%v)", model, err)
	}
	if next, ok := d.next(now); ok {
		return what + "; continuing with " + next
	}
	next, at := d.soonest()
	in := at.Sub(now).Round(time.Second)
	switch {
	case next == model && limited:
		return "No model available: " + what
	case next == model:
		return fmt.Sprintf("No model available: %s; trying again in %s", what, in)
	}
	return fmt.Sprintf("No model available: %s; trying %s again in %s", what, next, in)
}

// failureSummary says why an investigation that reached the model ended without a decision.
func failureSummary(err error) string {
	switch failure(err) {
	case events.FailureMalformedReply:
		return "The model's reply was malformed: " + err.Error()
	case events.FailureNoDecision:
		return "The model reached no decision: " + err.Error()
	case events.FailureTimeout:
		return "The investigation timed out after " + InvestigateTimeout.String()
	case events.FailureProvider:
		return "The model API rejected the request, so check FieldMedic's model settings: " + err.Error()
	}
	return "The investigation failed: " + err.Error()
}
