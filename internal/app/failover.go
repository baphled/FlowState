package app

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/baphled/flowstate/internal/provider"
	"github.com/baphled/flowstate/internal/providerhealth"
)

// overloadedCooldown is the fixed cooldown of an overloaded candidate: a 5xx
// may be request-specific, so it is neither configurable nor provider-wide
// (ADR-014 section 2).
const overloadedCooldown = 30 * time.Second

// NewFailoverStreamer wraps head, the session's streamer, in the failover
// decorator (ADR-014 D4, D5). The chain is built from req; the other candidates
// resolve through req.Resolve. Nothing is process-global: the sticky candidate
// and switch queue live in the session state in the request context, and a
// request without one gets a fresh state. With no Store injected, the cooldown
// file at failover_state_path (default: the user cache directory) is the shared
// store, and the in-memory store its fallback when that file cannot be trusted.
func NewFailoverStreamer(head Streamer, req FailoverRequest, deps FailoverDeps) (Streamer, error) {
	chain, err := BuildFailoverChain(req)
	if err != nil {
		return nil, err
	}
	if deps.Store == nil {
		deps.Store = openCooldownStore(chain.Settings, deps.Now, os.UserCacheDir, os.Stderr)
	}
	return &failoverStreamer{head: head, chain: chain, resolve: req.Resolve, deps: deps.withDefaults()}, nil
}

// openCooldownStore is the cooldown file of the settings, or the in-memory
// store with one stderr line naming the reason when there is no cache
// directory or the file's directory is untrusted. A file found untrusted later
// reads as nothing cooling and is reported once the same way.
func openCooldownStore(set FailoverSettings, now func() time.Time, cacheDir func() (string, error), stderr io.Writer) CooldownStore {
	path := set.StatePath
	if path == "" {
		dir, err := cacheDir()
		if err != nil {
			notifyCooldownFallback(stderr, "the user cache directory is unavailable: "+err.Error())
			return &memoryCooldownStore{expires: map[string]time.Time{}}
		}
		path = filepath.Join(dir, "flowstate", "provider-health.json")
	}
	longest := max(time.Duration(set.CooldownSeconds)*time.Second, time.Duration(set.QuotaCooldownMinutes)*time.Minute, overloadedCooldown)
	store, err := providerhealth.Open(path, providerhealth.Options{
		MaxCooldown: longest, Now: now, Warn: func(reason string) { notifyCooldownFallback(stderr, reason) },
	})
	if err != nil {
		notifyCooldownFallback(stderr, err.Error())
		return &memoryCooldownStore{expires: map[string]time.Time{}}
	}
	return store
}

// notifyCooldownFallback writes the one stderr line that names why the shared
// cooldown file is not in use.
func notifyCooldownFallback(stderr io.Writer, reason string) {
	_, _ = fmt.Fprintf(stderr, "flowstate: failover cooldown file not used: %s\n", reason)
}

// ClassOf is the class its adapter evidenced, else ClassUnclassified; the
// engine never classifies by message text (D3).
func ClassOf(err error) provider.Class {
	if f := failureOf(err); f != nil {
		return f.Class
	}
	return provider.ClassUnclassified
}

// failureOf finds the typed failure in err's chain, or nil.
func failureOf(err error) *provider.Failure {
	var f *provider.Failure
	if errors.As(err, &f) {
		return f
	}
	return nil
}

// withDefaults fills each unset seam with its production value.
func (d FailoverDeps) withDefaults() FailoverDeps {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Sleep == nil {
		d.Sleep = sleepContext
	}
	if d.Rand == nil {
		d.Rand = secureUnitFloat
	}
	if d.Store == nil {
		d.Store = &memoryCooldownStore{expires: map[string]time.Time{}}
	}
	return d
}

// sleepContext waits d, or returns ctx's error when the context ends first.
func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// secureUnitFloat is a uniform value in [0, 1); a failed read gives 0.5.
func secureUnitFloat() float64 {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0.5
	}
	return float64(binary.BigEndian.Uint64(b[:])>>11) / (1 << 53)
}

// Read returns the unexpired cooldowns.
func (m *memoryCooldownStore) Read(now time.Time) map[string]time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]time.Time, len(m.expires))
	for k, until := range m.expires {
		if until.After(now) {
			out[k] = until
		}
	}
	return out
}

// Mark keeps the later of the held and the new expiry.
func (m *memoryCooldownStore) Mark(key string, until time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.expires == nil {
		m.expires = map[string]time.Time{}
	}
	if until.After(m.expires[key]) {
		m.expires[key] = until
	}
}

// Clear removes each key.
func (m *memoryCooldownStore) Clear(keys ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		delete(m.expires, k)
	}
}

// failoverStateFrom is the session state in ctx, or a fresh one.
func failoverStateFrom(ctx context.Context) *failoverState {
	if st, ok := ctx.Value(failoverStateKey{}).(*failoverState); ok {
		return st
	}
	return &failoverState{}
}

// candidateKey is the cooldown key and display form of a candidate, with the
// provider in its canonical spelling so aliases share one key.
func candidateKey(c FailoverCandidate) string { return tableKey(c.Provider, c.Model) }

// providerKey is the provider-wide cooldown key of a candidate, canonically spelled.
func providerKey(c FailoverCandidate) string { return tableKey(c.Provider, "*") }

// Name returns the head candidate's provider name: the decorator changes streaming only.
func (f *failoverStreamer) Name() string { return f.head.Name() }

// Models returns the head candidate's models.
func (f *failoverStreamer) Models() []string { return f.head.Models() }

// Chat performs a non-streaming turn on the head candidate; failover applies only to streamed turns.
func (f *failoverStreamer) Chat(ctx context.Context, req *provider.ChatRequest) (*provider.ChatResponse, error) {
	return f.head.Chat(ctx, req)
}

// Stream runs one provider request over the chain. Failover happens only
// before the first event of an attempt (D5); afterwards events pass through
// untouched, errors included.
func (f *failoverStreamer) Stream(ctx context.Context, req *provider.ChatRequest) <-chan provider.StreamEvent {
	out := make(chan provider.StreamEvent)
	st := failoverStateFrom(ctx)
	go func() {
		defer close(out)
		f.run(ctx, st, req, out)
	}()
	return out
}

// run serves the request from the starting candidate and hops down the chain
// while the failure allows it.
func (f *failoverStreamer) run(ctx context.Context, st *failoverState, req *provider.ChatRequest, out chan<- provider.StreamEvent) {
	idx := f.startIndex(ctx, st)
	for {
		a, attempts := f.serve(ctx, st, idx, req)
		if a.err == nil {
			f.forward(ctx, st, idx, a, out)
			return
		}
		class := ClassOf(a.err)
		next := f.choose(st, idx+1)
		if !hops(class) || next < 0 || ctx.Err() != nil {
			emit(ctx, out, a.first)
			return
		}
		sw := FailoverSwitch{From: candidateKey(f.chain.Candidates[idx]), To: candidateKey(f.chain.Candidates[next]),
			Reason: string(class), Attempt: attempts}
		if fail := failureOf(a.err); fail != nil && fail.Status > 0 {
			sw.Code = strconv.Itoa(fail.Status)
		}
		st.push(sw)
		idx = next
	}
}

// hops reports whether a class may move to the next candidate: the retried
// classes after their retries, and quota and auth at once (D4).
func hops(c provider.Class) bool {
	return retries(c) || c == provider.ClassQuota || c == provider.ClassAuth
}

// retries reports whether a class is retried on the same candidate (D4).
func retries(c provider.Class) bool {
	return c == provider.ClassRateLimit || c == provider.ClassOverloaded || c == provider.ClassTransport
}

// serve requests one candidate until an event arrives or the failure is final
// for it, and returns the requests made.
func (f *failoverStreamer) serve(ctx context.Context, st *failoverState, idx int, req *provider.ChatRequest) (failoverAttempt, int) {
	cand := f.chain.Candidates[idx]
	s, ok := f.streamerFor(idx)
	if !ok {
		err := provider.NewFailure(provider.ClassTransport, 0, fmt.Errorf("provider %s is unavailable", cand.Provider))
		return failoverAttempt{first: provider.StreamEvent{Err: err}, err: err}, 0
	}
	set := f.chain.Settings
	marked := false
	for attempt := 0; ; attempt++ {
		a := f.attempt(ctx, s, f.requestFor(idx, req))
		if a.err == nil || ctx.Err() != nil {
			return a, attempt + 1
		}
		fail := failureOf(a.err)
		if !marked {
			marked = f.mark(st, cand, a.err)
		}
		if !retries(ClassOf(a.err)) || attempt >= set.Retries {
			return a, attempt + 1
		}
		delay, ok := f.delay(fail, attempt)
		if !ok {
			return a, attempt + 1
		}
		if err := f.deps.Sleep(ctx, delay); err != nil {
			cancelled := fmt.Errorf("%w: %w", ErrSessionCancelled, err)
			return failoverAttempt{first: provider.StreamEvent{Err: cancelled}, err: cancelled}, attempt + 1
		}
	}
}

// attempt makes one request and reads its first event.
func (f *failoverStreamer) attempt(ctx context.Context, s Streamer, req *provider.ChatRequest) failoverAttempt {
	ch := s.Stream(ctx, req)
	select {
	case ev, ok := <-ch:
		switch {
		case !ok && ctx.Err() != nil:
			return failoverAttempt{closed: true}
		case !ok:
			err := provider.NewFailure(provider.ClassTransport, 0, errors.New("provider stream closed before any event"))
			return failoverAttempt{first: provider.StreamEvent{Err: err}, err: err}
		case ev.Err != nil:
			return failoverAttempt{first: ev, err: ev.Err}
		}
		return failoverAttempt{first: ev, rest: ch}
	case <-ctx.Done():
		go func() {
			for range ch { // an adapter may block on an unread send: drain it
			}
		}()
		return failoverAttempt{closed: true}
	}
}

// delay is the wait before a retry: Retry-After when given (above the cap the
// candidate fails over now), else min(max, base*2^attempt) with full jitter.
func (f *failoverStreamer) delay(fail *provider.Failure, attempt int) (time.Duration, bool) {
	set := f.chain.Settings
	maxDelay := time.Duration(set.MaxDelayMS) * time.Millisecond
	if fail != nil && fail.RetryAfter > 0 {
		return fail.RetryAfter, fail.RetryAfter <= maxDelay
	}
	ceiling := time.Duration(set.BaseDelayMS) * time.Millisecond
	for i := 0; i < attempt && ceiling < maxDelay; i++ {
		ceiling *= 2
	}
	ceiling = min(ceiling, maxDelay)
	return time.Duration(f.deps.Rand() * float64(ceiling)), true
}

// mark cools a candidate at its first classified error, before any retry. A
// failure not marked Persist, and every auth failure, cools this run only;
// transport and unclassified errors cool nothing. It reports whether a
// cooldown-bearing class was handled.
func (f *failoverStreamer) mark(st *failoverState, c FailoverCandidate, err error) bool {
	fail := failureOf(err)
	if fail == nil {
		return false
	}
	set := f.chain.Settings
	now := f.deps.Now()
	key, dur, persist := candidateKey(c), time.Duration(0), fail.Persist
	switch fail.Class {
	case provider.ClassRateLimit:
		dur = orDuration(fail.RetryAfter, time.Duration(set.CooldownSeconds)*time.Second)
	case provider.ClassQuota:
		dur = orDuration(fail.RetryAfter, time.Duration(set.QuotaCooldownMinutes)*time.Minute)
		if fail.Persist {
			key = providerKey(c)
		}
	case provider.ClassOverloaded:
		dur = overloadedCooldown
	case provider.ClassAuth:
		dur = time.Duration(set.QuotaCooldownMinutes) * time.Minute
		persist = false
	default:
		return false
	}
	if persist {
		f.deps.Store.Mark(key, now.Add(dur))
	}
	st.local.Mark(key, now.Add(dur)) // the run keeps its own copy, so an untrusted file loses no cooldown
	return true
}

// orDuration is d when positive, else fallback.
func orDuration(d, fallback time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return fallback
}

// forward sends a live stream on. The candidate becomes sticky; a stream that
// ends without an error clears its cooldowns.
func (f *failoverStreamer) forward(ctx context.Context, st *failoverState, idx int, a failoverAttempt, out chan<- provider.StreamEvent) {
	if a.closed {
		return
	}
	st.setSticky(idx)
	if !emit(ctx, out, a.first) {
		return
	}
	c, failed := f.chain.Candidates[idx], false
	for ev := range a.rest {
		if ev.Err != nil && !failed && expiry(f.cooling(st, f.deps.Now()), c, f.deps.Now()).IsZero() {
			f.mark(st, c, ev.Err) // a late typed failure cools the candidate once, unless already cooling
		}
		failed = failed || ev.Err != nil
		if !emit(ctx, out, ev) {
			return
		}
	}
	if !failed && ctx.Err() == nil { // a stream cut short by cancellation is not a success
		keys := []string{candidateKey(c), providerKey(c)}
		f.deps.Store.Clear(keys...)
		st.local.Clear(keys...)
	}
}

// emit sends ev unless the run context ends first.
func emit(ctx context.Context, out chan<- provider.StreamEvent, ev provider.StreamEvent) bool {
	select {
	case out <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

// streamerFor is the head's streamer for 0, else the resolved provider if it streams.
func (f *failoverStreamer) streamerFor(idx int) (Streamer, bool) {
	if idx == 0 {
		return f.head, true
	}
	if f.resolve == nil {
		return nil, false
	}
	p, err := f.resolve(f.chain.Candidates[idx].Provider)
	if err != nil {
		return nil, false
	}
	s, ok := p.(Streamer)
	return s, ok
}

// requestFor is the request a candidate receives: candidate 0 the request as
// built (a child's profile model stays), another its own model and a MaxTokens
// clamped down to its table cap.
func (f *failoverStreamer) requestFor(idx int, req *provider.ChatRequest) *provider.ChatRequest {
	if idx == 0 {
		return req
	}
	c := f.chain.Candidates[idx]
	r := *req
	r.Model = c.Model
	if limit, ok := tableMaxOutput(c.Provider, c.Model); ok && r.MaxTokens > limit {
		r.MaxTokens = limit
	}
	return &r
}

// cooling is every unexpired cooldown: the store's and this run's.
func (f *failoverStreamer) cooling(st *failoverState, now time.Time) map[string]time.Time {
	out := f.deps.Store.Read(now)
	if out == nil {
		out = map[string]time.Time{}
	}
	for k, until := range st.local.Read(now) {
		if until.After(out[k]) {
			out[k] = until
		}
	}
	return out
}

// expiry is when a candidate stops cooling, or the zero time when it is not.
func expiry(cool map[string]time.Time, c FailoverCandidate, now time.Time) time.Time {
	until := cool[candidateKey(c)]
	if wide := cool[providerKey(c)]; wide.After(until) {
		until = wide
	}
	if until.After(now) {
		return until
	}
	return time.Time{}
}

// startIndex picks the candidate for a request: the sticky one unless cooling,
// else choose from the head. A move off a cooling sticky candidate is queued
// as a "cooling" switch.
func (f *failoverStreamer) startIndex(ctx context.Context, st *failoverState) int {
	now := f.deps.Now()
	sticky := st.stickyIndex()
	if expiry(f.cooling(st, now), f.chain.Candidates[sticky], now).IsZero() {
		return sticky
	}
	chosen := f.choose(st, 0)
	if chosen < 0 || chosen == sticky || ctx.Err() != nil {
		return sticky
	}
	st.push(FailoverSwitch{From: candidateKey(f.chain.Candidates[sticky]), To: candidateKey(f.chain.Candidates[chosen]), Reason: "cooling"})
	st.setSticky(chosen)
	return chosen
}

// choose is the first resolvable non-cooling candidate from index from, else
// the one with the earliest expiry (a hint, never a gate); -1 if none resolves.
func (f *failoverStreamer) choose(st *failoverState, from int) int {
	now := f.deps.Now()
	cool := f.cooling(st, now)
	chosen, earliest := -1, time.Time{}
	for i := from; i < len(f.chain.Candidates); i++ {
		if _, ok := f.streamerFor(i); !ok {
			continue
		}
		until := expiry(cool, f.chain.Candidates[i], now)
		if until.IsZero() {
			return i
		}
		if chosen < 0 || until.Before(earliest) {
			chosen, earliest = i, until
		}
	}
	return chosen
}

// push queues a switch for the loop to record.
func (s *failoverState) push(sw FailoverSwitch) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.switches = append(s.switches, sw)
}

// setSticky records the candidate that served.
func (s *failoverState) setSticky(idx int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sticky = idx
}

// stickyIndex is the candidate that served last, 0 before any.
func (s *failoverState) stickyIndex() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sticky
}
