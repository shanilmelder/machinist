package ghclient

import (
	"errors"
	"testing"

	"github.com/owainlewis/machinist/internal/forge"
)

func TestAnswerPreservesTransientErrorsAndStripsRefusals(t *testing.T) {
	if got := answer(nil); got != nil {
		t.Fatalf("answer(nil) = %v", got)
	}

	timeoutErr := &Error{Kind: ErrorTimeout, Operation: "merge pull request", Detail: "signal: killed"}
	got := answer(timeoutErr)
	var transient *forge.TransientError
	if !errors.As(got, &transient) || !errors.Is(got, timeoutErr) {
		t.Fatalf("timeout error = %T (%v), want *forge.TransientError wrapping timeoutErr", got, got)
	}

	rateLimitErr := &Error{Kind: ErrorRateLimit, Operation: "merge pull request", Detail: "API rate limit exceeded (HTTP 403)"}
	got = answer(rateLimitErr)
	if !errors.As(got, &transient) || !IsRateLimit(got) {
		t.Fatalf("rate limit error = %T (%v), want *forge.TransientError recognized by IsRateLimit", got, got)
	}

	refusalErr := &Error{Kind: ErrorCommand, Operation: "merge pull request", Detail: "Required review is missing"}
	got = answer(refusalErr)
	if errors.As(got, &transient) || got.Error() != "Required review is missing" {
		t.Fatalf("refusal error = %T (%q), want plain detail", got, got)
	}
}
