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

const (
	// TypeProviderFailover is the event of one switch of serving candidate.
	TypeProviderFailover = "provider.failover"
	// TypeProviderChain is the event of a changed chain digest.
	TypeProviderChain = "provider.chain"
)

// failoverState is the per-run sticky candidate, run-only cooldowns and switch
// queue. The zero value is a usable fresh state. last is the candidate the log
// last recorded as serving ("" is the session identity) and emit is whether
// the run writes failover events; begun is set by the run's first request.
type failoverState struct {
	mu       sync.Mutex
	sticky   int
	local    memoryCooldownStore
	switches []FailoverSwitch
	tries    []failoverTry // failed requests of the request in flight, until drained
	reported []failoverTry // failed requests of the last drained request
	last     string
	emit     bool
	begun    bool
}

// failoverTry is one failed request of a candidate: provider, model, class,
// the HTTP status as text, its number within the candidate and its duration.
// It carries no message, header or body (REQ-FAILOVER-11).
type failoverTry struct {
	Provider, Model, Class, Code string
	Attempt                      int
	DurationMS                   int64
}

// failoverPlan is what a decorator tells the loop about its chain: whether the
// config named a chain, the chain's digest and whether the run is pinned.
type failoverPlan struct {
	Configured, Pinned bool
	Digest             string
}

// failoverPlanner is implemented by the decorator, so the loop learns the chain
// from the Streamer it was given and no config plumbing is needed.
type failoverPlanner interface{ plan() failoverPlan }

// failoverRecord is what a log says about failover: whether a provider.chain
// exists, the last digest and the last serving candidate ("" when none).
type failoverRecord struct {
	chainSeen    bool
	digest, last string
}

// failoverEvent is one event a run appends before its first request.
type failoverEvent struct {
	typ     string
	payload map[string]any
}

// ServedCandidate is one candidate's share of a failed-over session, derived
// from the log: the assistant turns it served and their reported usage.
type ServedCandidate struct {
	// Candidate is provider/model.
	Candidate string
	// Turns counts the assistant.message events the candidate served.
	Turns int64
	// Usage sums the usage those turns reported.
	Usage UsageTotals
}

// failoverStreamer is the decorator: a Streamer that retries and hops over the
// chain before the first event of an attempt.
type failoverStreamer struct {
	head    Streamer
	chain   FailoverChain
	resolve ProviderResolver
	deps    FailoverDeps
	// configured is true when the config named a failover_chain.
	configured bool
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
