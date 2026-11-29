package provider

import "time"

// Class is the closed set of provider failure classes an adapter may assign from evidence
// (ADR-014 D3). A refusal is a finish reason, not an error, so it has no class here.
type Class string

// The failure classes. An adapter that cannot evidence a class returns ClassUnclassified.
const (
	// ClassRateLimit is a 429 without a quota marker.
	ClassRateLimit Class = "rate_limit"
	// ClassQuota is a spent balance or plan (402, or a 429 whose code says so).
	ClassQuota Class = "quota"
	// ClassOverloaded is a server-side overload or fault (500, 502, 503, 504, 529).
	ClassOverloaded Class = "overloaded"
	// ClassTransport is a connect error, a reset, a net timeout, a 408 or a cut stream.
	ClassTransport Class = "transport"
	// ClassAuth is a rejected credential (401, 403, not signed in).
	ClassAuth Class = "auth"
	// ClassContextOverflow is the provider saying the prompt does not fit; see ErrContextOverflow.
	ClassContextOverflow Class = "context_overflow"
	// ClassInvalidRequest is a request the provider will never accept (400, 404, 422).
	ClassInvalidRequest Class = "invalid_request"
	// ClassUnclassified is a failure the adapter has no evidence to classify.
	ClassUnclassified Class = "unclassified"
)

// MaxRetryAfter bounds a parsed Retry-After so a hostile or broken header cannot park a
// candidate for longer than an hour.
const MaxRetryAfter = time.Hour

// Failure is a provider failure with the class its adapter evidenced. It wraps the adapter's
// own error, so errors.Is and errors.As of that error and of the sentinels it unwraps to
// (ErrContextOverflow, an adapter's ErrUnauthorized) keep working through it. Its text is the
// wrapped error's text: the adapter has already redacted any credential from that.
type Failure struct {
	// Class is the evidenced class.
	Class Class
	// Status is the HTTP status, or 0 when the route surfaced none (an in-stream error event).
	Status int
	// Persist says the class may be written to a shared cooldown; false means this run only.
	Persist bool
	// RetryAfter is the server-requested delay, never negative and at most MaxRetryAfter.
	RetryAfter time.Duration
	err        error
}
