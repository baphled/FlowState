package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/baphled/flowstate/internal/provider"
	"github.com/baphled/flowstate/internal/providerhealth"
	"github.com/baphled/flowstate/internal/session"
	"github.com/baphled/flowstate/internal/store"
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
	return &failoverStreamer{head: head, chain: chain, resolve: req.Resolve, deps: deps.withDefaults(),
		configured: len(req.Keys.Chain) > 0}, nil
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
	fileStore, err := providerhealth.Open(path, providerhealth.Options{
		MaxCooldown: longest, Now: now, Warn: func(reason string) { notifyCooldownFallback(stderr, reason) },
	})
	if err != nil {
		notifyCooldownFallback(stderr, err.Error())
		return &memoryCooldownStore{expires: map[string]time.Time{}}
	}
	return fileStore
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

// attachFailoverState gives ctx a new state for one run, replacing any state it
// already holds: a delegated child runs on its parent's context, and sharing
// the parent's sticky candidate, run-local cooldowns and switch queue would be
// wrong (ADR-014 D10). last is the candidate the log last recorded as serving.
func attachFailoverState(ctx context.Context, last string, emit bool) (context.Context, *failoverState) {
	st := &failoverState{last: last, emit: emit}
	return context.WithValue(ctx, failoverStateKey{}, st), st
}

// plan is the decorator's chain as the loop records it: the digest is the
// SHA-256 of the ordered provider/model list, newline separated.
func (f *failoverStreamer) plan() failoverPlan {
	keys := make([]string, len(f.chain.Candidates))
	for i, c := range f.chain.Candidates {
		keys[i] = candidateKey(c)
	}
	sum := sha256.Sum256([]byte(strings.Join(keys, "\n")))
	return failoverPlan{Configured: f.configured, Pinned: f.chain.Pinned, Digest: hex.EncodeToString(sum[:])}
}

// readFailoverRecord reads the chain digest and the serving candidate a log last recorded.
func readFailoverRecord(events []store.RecordedEvent) failoverRecord {
	var rec failoverRecord
	for _, e := range events {
		switch e.Type {
		case TypeProviderChain:
			rec.chainSeen, rec.digest = true, payloadFieldText(e.PayloadJSON, "sha256")
		case TypeProviderFailover:
			rec.last = payloadFieldText(e.PayloadJSON, "to")
		}
	}
	return rec
}

// startFailover attaches the run's one failover state to ctx and returns the
// events the run appends before its first request (ADR-014 sections 1 and 5):
// provider.chain when the digest differs from the last recorded one, written
// only for a config with a chain or a log that holds one, and, for a run with
// no decorator, the resume event when the last serving candidate is not the
// identity. A decorator's own start rule queues its resume or cooling switch.
func startFailover(ctx context.Context, s Streamer, identity FailoverCandidate, events []store.RecordedEvent) (context.Context, []failoverEvent) {
	rec, plan := readFailoverRecord(events), failoverPlan{}
	planner, decorated := s.(failoverPlanner)
	if decorated {
		plan = planner.plan()
	}
	idKey, emit := candidateKey(identity), plan.Configured || rec.chainSeen
	last := rec.last
	if last == "" {
		last = idKey
	}
	var out []failoverEvent
	digest, pinned := "", false
	if plan.Configured {
		digest, pinned = plan.Digest, plan.Pinned
	}
	if emit && digest != rec.digest {
		out = append(out, failoverEvent{TypeProviderChain, map[string]any{"sha256": digest, "pinned": pinned}})
	}
	if !decorated && rec.chainSeen && last != idKey {
		out = append(out, failoverEvent{TypeProviderFailover, switchPayload(FailoverSwitch{From: last, To: idKey, Reason: "resume"})})
		last = idKey
	}
	ctx, _ = attachFailoverState(ctx, last, emit)
	return ctx, out
}

// switchPayload is the provider.failover payload: keys and class only, never a message.
func switchPayload(sw FailoverSwitch) map[string]any {
	return map[string]any{"from": sw.From, "to": sw.To, "reason": sw.Reason, "code": sw.Code, "attempt": sw.Attempt}
}

// appendFailoverEvents appends a run's failover events. A failed append fails
// the run as a provider failure, as failExecTurn does, with the status unchanged.
func appendFailoverEvents(ctx context.Context, w EventWriter, events []failoverEvent) error {
	for _, e := range events {
		if _, err := w.Append(ctx, session.ActorEngine, e.typ, e.payload); err != nil {
			return fmt.Errorf("%w: record %s: %w", ErrProvider, e.typ, err)
		}
	}
	return nil
}

// record drains the switch queue once, before the first event or error of a
// request is consumed (ADR-014 section 5): each queued switch is appended as a
// provider.failover when the run writes failover events, and the failed
// requests of the request are kept for the terminal provider.error.
func (s *failoverState) record(ctx context.Context, w EventWriter) error {
	s.mu.Lock()
	switches, tries := s.switches, s.tries
	s.switches, s.tries, s.reported = nil, nil, tries
	s.mu.Unlock()
	if !s.emit {
		return nil
	}
	events := make([]failoverEvent, len(switches))
	for i, sw := range switches {
		events[i] = failoverEvent{TypeProviderFailover, switchPayload(sw)}
	}
	return appendFailoverEvents(ctx, w, events)
}

// attemptsPayload is the attempts list of the terminal provider.error: the
// failed requests of the last drained request, or nil when there were none, so
// a run that never failed a request writes the payload it always did.
func (s *failoverState) attemptsPayload() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.reported) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(s.reported))
	for _, t := range s.reported {
		out = append(out, map[string]any{"provider": t.Provider, "model": t.Model, "class": t.Class, "code": t.Code,
			"attempt": t.Attempt, "duration_ms": t.DurationMS})
	}
	return out
}

// addTry keeps one failed request for the next drain.
func (s *failoverState) addTry(t failoverTry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tries = append(s.tries, t)
}

// begin reports whether this is the run's first request, and marks it begun.
func (s *failoverState) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	first := !s.begun
	s.begun = true
	return first
}

// lastServing is the candidate the log last recorded as serving, else fallback.
func (s *failoverState) lastServing(fallback string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last == "" {
		return fallback
	}
	return s.last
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
	cands := f.candidatesFor(req)
	idx := f.startIndex(ctx, st, cands)
	for {
		a, attempts := f.serve(ctx, st, cands, idx, req)
		if a.err == nil {
			f.forward(ctx, st, cands[idx], idx, a, out)
			return
		}
		if ctx.Err() != nil { // a cancelled run delivers no error: the loop ends it session_cancelled, not provider_error
			return
		}
		class := ClassOf(a.err)
		next := f.choose(st, cands, idx+1)
		if !hops(class) || next < 0 {
			emit(ctx, out, a.first)
			return
		}
		sw := FailoverSwitch{From: candidateKey(cands[idx]), To: candidateKey(cands[next]),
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
func (f *failoverStreamer) serve(ctx context.Context, st *failoverState, cands []FailoverCandidate, idx int,
	req *provider.ChatRequest) (failoverAttempt, int) {
	cand := cands[idx]
	s, ok := f.streamerFor(idx)
	if !ok {
		err := provider.NewFailure(provider.ClassTransport, 0, fmt.Errorf("provider %s is unavailable", cand.Provider))
		return failoverAttempt{first: provider.StreamEvent{Err: err}, err: err}, 0
	}
	set := f.chain.Settings
	marked := false
	for attempt := 0; ; attempt++ {
		began := f.deps.Now()
		a := f.attempt(ctx, s, f.requestFor(idx, req))
		if a.err == nil || ctx.Err() != nil {
			return a, attempt + 1
		}
		fail := failureOf(a.err)
		st.addTry(f.tryOf(cand, a.err, attempt+1, f.deps.Now().Sub(began)))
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

// tryOf describes one failed request without its message, headers or body.
func (f *failoverStreamer) tryOf(c FailoverCandidate, err error, attempt int, took time.Duration) failoverTry {
	t := failoverTry{Provider: c.Provider, Model: c.Model, Class: string(ClassOf(err)), Attempt: attempt, DurationMS: took.Milliseconds()}
	if fail := failureOf(err); fail != nil && fail.Status > 0 {
		t.Code = strconv.Itoa(fail.Status)
	}
	return t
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
func (f *failoverStreamer) forward(ctx context.Context, st *failoverState, c FailoverCandidate, idx int, a failoverAttempt,
	out chan<- provider.StreamEvent) {
	if a.closed {
		return
	}
	st.setSticky(idx)
	if !emit(ctx, out, a.first) {
		return
	}
	failed := false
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

// servingReaderOf is the decorator's ServingReader, or nil for a streamer that is not the decorator (a run with no
// failover key). The reader belongs to the shared decorator and holds nothing of the run: it reads the run's state
// from the context at each call.
func servingReaderOf(s Streamer) ServingReader {
	f, ok := s.(*failoverStreamer)
	if !ok {
		return nil
	}
	return f.serving
}

// serving is the run's serving candidate as the context's failover state holds it now: the head's undecorated
// streamer and the request's own model ("") before any switch, else the sticky fallback's resolved provider and
// model. It marks and clears no cooldown and queues no switch.
func (f *failoverStreamer) serving(ctx context.Context) (Streamer, string, bool) {
	idx := failoverStateFrom(ctx).stickyIndex()
	if idx <= 0 {
		return f.head, "", true
	}
	if idx >= len(f.chain.Candidates) {
		return nil, "", true
	}
	s, ok := f.streamerFor(idx)
	if !ok {
		return nil, "", true
	}
	return s, f.chain.Candidates[idx].Model, true
}

// LastServing is the candidate the session's log last recorded as serving (the `to` of its last provider.failover),
// and false when the log holds none. A recorded value that is not provider/model is an error.
func LastServing(ctx context.Context, st *Store, sessionID string) (FailoverCandidate, bool, error) {
	events, err := st.Replay(ctx, sessionID)
	if err != nil {
		return FailoverCandidate{}, false, err
	}
	last := readFailoverRecord(events).last
	if last == "" {
		return FailoverCandidate{}, false, nil
	}
	name, model, ok := strings.Cut(last, "/")
	if !ok || name == "" || model == "" {
		return FailoverCandidate{}, false, fmt.Errorf("the recorded serving candidate is not provider/model")
	}
	return FailoverCandidate{Provider: name, Model: model}, true, nil
}

// candidatesFor is the chain as one request sees it: candidate 0 on the request's
// model, which is the child's profile model for a delegated child (the decorator is
// shared and never mutated, FO3b), so its cooldown key is tableKey(provider, request
// model) while its provider-wide key stays tableKey(provider, "*"). The fallbacks keep
// their own models. A request without a model keeps the chain's head.
func (f *failoverStreamer) candidatesFor(req *provider.ChatRequest) []FailoverCandidate {
	cands := slices.Clone(f.chain.Candidates)
	if req.Model != "" {
		cands[0].Model = req.Model
	}
	return cands
}

// checkChildFailover re-checks the window rule (D12) at child start for the model a
// child's profile replaces candidate 0 with: the head's window is then the replaced
// model's, and a fallback below it is config_invalid for this child. A streamer that
// is not the decorator, a pinned run and a one-candidate chain have nothing to check.
func checkChildFailover(s Streamer, model string, profileWindow int, compaction CompactionConfig) error {
	f, ok := s.(*failoverStreamer)
	if !ok || f.chain.Pinned || len(f.chain.Candidates) < 2 {
		return nil
	}
	cands := f.candidatesFor(&provider.ChatRequest{Model: model})
	if err := checkFailoverWindows(FailoverRequest{Compaction: compaction, ProfileWindow: profileWindow}, cands); err != nil {
		return fmt.Errorf("child model %s: %w", model, err)
	}
	return nil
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

// startIndex picks the candidate for a request. The run's first request
// applies the start rule (ADR-014 section 5): the first non-cooling candidate,
// else the one expiring first, and a start that differs from the candidate the
// log last recorded queues a switch from it, "cooling" when the head is cooling
// and "resume" otherwise. Later requests keep the sticky candidate unless it
// cools; the move off it is queued as a "cooling" switch.
func (f *failoverStreamer) startIndex(ctx context.Context, st *failoverState, cands []FailoverCandidate) int {
	now := f.deps.Now()
	first, sticky, cool := st.begin(), st.stickyIndex(), f.cooling(st, now)
	if !first && expiry(cool, cands[sticky], now).IsZero() {
		return sticky
	}
	chosen := f.choose(st, cands, 0)
	if chosen < 0 || ctx.Err() != nil {
		return sticky
	}
	from, reason := candidateKey(cands[sticky]), "cooling"
	if first {
		from = st.lastServing(candidateKey(cands[0]))
		if expiry(cool, cands[0], now).IsZero() {
			reason = "resume"
		}
	}
	st.setSticky(chosen)
	if to := candidateKey(cands[chosen]); to != from {
		st.push(FailoverSwitch{From: from, To: to, Reason: reason})
	}
	return chosen
}

// choose is the first resolvable non-cooling candidate from index from, else
// the one with the earliest expiry (a hint, never a gate); -1 if none resolves.
func (f *failoverStreamer) choose(st *failoverState, cands []FailoverCandidate, from int) int {
	now := f.deps.Now()
	cool := f.cooling(st, now)
	chosen, earliest := -1, time.Time{}
	for i := from; i < len(cands); i++ {
		if _, ok := f.streamerFor(i); !ok {
			continue
		}
		until := expiry(cool, cands[i], now)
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
