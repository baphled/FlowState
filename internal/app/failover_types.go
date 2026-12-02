package app

import (
	"context"
	"sync"
	"time"

	"github.com/baphled/flowstate/internal/provider"
)

// CooldownStore is the consumer-owned cooldown port (ADR-014 D6), in
// standard-library types so an adapter satisfies it structurally. Keys are
// "provider/model" or "provider/*". It is a hint: no method can fail a run.
type CooldownStore interface {
	// Read returns the unexpired cooldowns at now, as key to expiry.
	Read(now time.Time) map[string]time.Time
	// Mark cools key until the later of until and any expiry already held.
	Mark(key string, until time.Time)
	// Clear removes the cooldown of each key.
	Clear(keys ...string)
}

// FailoverDeps are the decorator's seams; a zero field takes its production
// value. Specs inject every one (ADR-014 D13).
type FailoverDeps struct {
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error // waits d or returns ctx's error
	Rand  func() float64                                   // uniform in [0, 1): the jitter source
	Store CooldownStore
}

// FailoverSwitch is one switch the decorator queued for the loop to record
// (ADR-014 section 5; packet 4 drains it). From and To are provider/model, Reason
// is the class or "cooling", Code the HTTP status as text (or "") and Attempt
// the requests already made against From this turn.
type FailoverSwitch struct {
	From, To, Reason, Code string
	Attempt                int
}

// failoverStateKey keys a session's failoverState in a request context.
type failoverStateKey struct{}

// failoverState is the per-session sticky candidate, run-only cooldowns and switch queue.
type failoverState struct {
	mu       sync.Mutex
	sticky   int
	local    memoryCooldownStore
	switches []FailoverSwitch
}

// failoverStreamer is the decorator: a Streamer that retries and hops over the
// chain before the first event of an attempt.
type failoverStreamer struct {
	head    Streamer
	chain   FailoverChain
	resolve ProviderResolver
	deps    FailoverDeps
}

// failoverAttempt is one request's outcome: the stream to forward (first is
// already read) or the failure before any event.
type failoverAttempt struct {
	first  provider.StreamEvent
	rest   <-chan provider.StreamEvent
	err    error
	closed bool
}

// memoryCooldownStore is the in-process store, live until packet 3c.
type memoryCooldownStore struct {
	mu      sync.Mutex
	expires map[string]time.Time
}
