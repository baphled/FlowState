package zai

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/baphled/flowstate/internal/provider"
)

// zaiBalanceCode is the Z.ai business code "Insufficient balance or no resource package", a 429.
// It is ambiguous between a drained balance and a coding-plan key sent to the general endpoint,
// so the failure is quota but never persisted (ADR-014 section 2). 1302, the rate limit, needs
// no special case: a 429 is rate_limit unless a quota marker says otherwise.
const zaiBalanceCode = "1113"

// apiFailure types a non-2xx response: the APIError wrapped in a provider.Failure carrying the
// class its status and code evidence, and the Retry-After header. An overflow (see
// contextOverflow) wins over the status table.
func apiFailure(resp *http.Response, apiErr *APIError) error {
	class := provider.ClassForStatus(apiErr.Status)
	persist := true
	switch {
	case apiErr.contextOverflow():
		class = provider.ClassContextOverflow
	case apiErr.Status == http.StatusTooManyRequests && apiErr.Code == zaiBalanceCode:
		class, persist = provider.ClassQuota, false
	}
	f := provider.NewFailure(class, apiErr.Status, apiErr)
	f.Persist = f.Persist && persist
	f.RetryAfter = provider.ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
	return f
}

// transportFailure types err as transport when it carries net evidence (a connect error, a
// reset, a net timeout). A context error from the run is never transport, and an error with
// no net evidence is returned as it is: the adapter does not guess.
func transportFailure(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return provider.NewFailure(provider.ClassTransport, 0, err)
	}
	return err
}

// truncatedStream types a stream that hit EOF after content but before the [DONE] terminator
// as transport. It wraps ErrStreamEnded, so errors.Is still matches the anthropic route's
// sentinel.
func truncatedStream() error {
	return provider.NewFailure(provider.ClassTransport, 0,
		fmt.Errorf("zai: stream cut before the [DONE] terminator: %w", ErrStreamEnded))
}

// streamFailure types an in-stream Messages "error" event by its Anthropic type name (RECALLED
// from Anthropic's documented error types, unverified against the live API): overloaded_error
// is overloaded, rate_limit_error is rate_limit, authentication_error and permission_error are
// auth, invalid_request_error is invalid_request, api_error (an unspecified server fault) is
// transport; any other type is unclassified. The event has no HTTP status.
func streamFailure(typ string, err error) error {
	class := provider.ClassUnclassified
	switch typ {
	case "overloaded_error":
		class = provider.ClassOverloaded
	case "rate_limit_error":
		class = provider.ClassRateLimit
	case "authentication_error", "permission_error":
		class = provider.ClassAuth
	case "invalid_request_error":
		class = provider.ClassInvalidRequest
	case "api_error":
		class = provider.ClassTransport
	}
	return provider.NewFailure(class, 0, err)
}
