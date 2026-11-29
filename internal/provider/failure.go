package provider

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

// NewFailure wraps err in a Failure of the given class and status. Persist defaults to true for
// the classes whose cooldown may outlive the run (rate_limit, quota, overloaded); the adapter
// clears it when its evidence is ambiguous.
func NewFailure(class Class, status int, err error) *Failure {
	persist := class == ClassRateLimit || class == ClassQuota || class == ClassOverloaded
	return &Failure{Class: class, Status: status, Persist: persist, err: err}
}

// Error is the wrapped error's text.
func (f *Failure) Error() string { return f.err.Error() }

// Unwrap exposes the adapter's own error.
func (f *Failure) Unwrap() error { return f.err }

// Rewrap returns a copy of f that wraps err instead, for an adapter that renames or redacts the
// error of the client it composes.
func (f *Failure) Rewrap(err error) *Failure {
	c := *f
	c.err = err
	return &c
}

// ClassForStatus is the class of an HTTP status with no further evidence; a status the ADR
// gives no class (409, 405, 501, ...) is ClassUnclassified. Callers apply provider codes
// (a quota marker, an overflow body) before or after this.
func ClassForStatus(status int) Class {
	switch status {
	case 400, 404, 413, 422:
		return ClassInvalidRequest
	case 401, 403:
		return ClassAuth
	case 402:
		return ClassQuota
	case 408:
		return ClassTransport
	case 429:
		return ClassRateLimit
	case 500, 502, 503, 504, 529:
		return ClassOverloaded
	}
	return ClassUnclassified
}

// ParseRetryAfter reads a Retry-After header value, in seconds or as an HTTP-date relative to
// now. A missing, malformed, negative or past value is 0; a value above MaxRetryAfter is
// clamped to it.
func ParseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if secs, err := strconv.ParseInt(value, 10, 64); err == nil {
		return clampRetryAfter(secs, time.Second)
	} else if errors.Is(err, strconv.ErrRange) && value[0] != '-' {
		return MaxRetryAfter
	}
	for _, layout := range httpDateLayouts {
		if at, err := time.Parse(layout, value); err == nil {
			return clampRetryAfter(int64(at.Sub(now)), 1)
		}
	}
	return 0
}

// httpDateLayouts are the three HTTP-date formats of RFC 9110 (IMF-fixdate, RFC 850, asctime).
var httpDateLayouts = []string{
	"Mon, 02 Jan 2006 15:04:05 GMT", "Monday, 02-Jan-06 15:04:05 GMT", "Mon Jan _2 15:04:05 2006",
}

// clampRetryAfter converts n units to a Duration within [0, MaxRetryAfter] without overflow.
func clampRetryAfter(n int64, unit time.Duration) time.Duration {
	if n <= 0 {
		return 0
	}
	if n > int64(MaxRetryAfter/unit) {
		return MaxRetryAfter
	}
	return time.Duration(n) * unit
}
