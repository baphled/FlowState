package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/baphled/flowstate/internal/provider"
	"github.com/baphled/flowstate/internal/providerhealth"
)

// failoverFake is a scripted streamer: each Stream call plays the next script
// (the last one repeats) and records the request it was sent.
type failoverFake struct {
	mu      sync.Mutex
	name    string
	scripts [][]provider.StreamEvent
	reqs    []provider.ChatRequest
	ch      chan provider.StreamEvent // when set, Stream returns it as is
	// holdLast makes the last script play from a goroutine that closes the
	// channel only once the request context is done, as an adapter does on cancel.
	holdLast bool
}

func (f *failoverFake) Name() string     { return f.name }
func (f *failoverFake) Models() []string { return nil }
func (f *failoverFake) Chat(context.Context, *provider.ChatRequest) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{}, nil
}

func (f *failoverFake) Stream(ctx context.Context, req *provider.ChatRequest) <-chan provider.StreamEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ch != nil {
		return f.ch
	}
	n := min(len(f.reqs), len(f.scripts)-1)
	f.reqs = append(f.reqs, *req)
	if f.holdLast && n == len(f.scripts)-1 {
		held := make(chan provider.StreamEvent)
		go func(events []provider.StreamEvent) {
			defer close(held)
			for _, e := range events {
				select {
				case held <- e:
				case <-ctx.Done():
					return
				}
			}
			<-ctx.Done()
		}(f.scripts[n])
		return held
	}
	out := make(chan provider.StreamEvent, len(f.scripts[n]))
	for _, e := range f.scripts[n] {
		out <- e
	}
	close(out)
	return out
}

func (f *failoverFake) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

// failFirst is a script whose only event is a typed failure.
func failFirst(class provider.Class, status int) []provider.StreamEvent {
	return []provider.StreamEvent{{Err: provider.NewFailure(class, status, errors.New("boom"))}}
}

// serveOK is a script that streams one delta and finishes.
func serveOK() []provider.StreamEvent {
	return []provider.StreamEvent{{Content: "hi"}, {Kind: provider.StreamEventFinish, FinishReason: "stop"}}
}

// failoverRig wires a decorator over fakes with a recording clock, jitter source and store.
type failoverRig struct {
	head, tail *failoverFake
	store      *failoverSpyStore
	sleeps     []time.Duration
	log        []string
	sleepErr   error
	now        time.Time
	rand       float64
	identity   FailoverCandidate
	keys       FailoverKeys
	missing    bool // the fallback provider no longer resolves
	state      *failoverState
	streamer   Streamer
	shared     CooldownStore // when set, the decorator's store instead of the spy
}

// failoverSpyStore is a memory store that logs each Mark in the rig's order log.
type failoverSpyStore struct {
	memoryCooldownStore
	rig *failoverRig
}

func (s *failoverSpyStore) Mark(key string, until time.Time) {
	s.rig.log = append(s.rig.log, "mark:"+key)
	s.memoryCooldownStore.Mark(key, until)
}

func newFailoverRig(headScripts, tailScripts [][]provider.StreamEvent, chain ...string) *failoverRig {
	r := &failoverRig{
		head:     &failoverFake{name: "z.ai", scripts: headScripts},
		tail:     &failoverFake{name: "anthropic", scripts: tailScripts},
		now:      time.Unix(1_000_000, 0),
		rand:     0.5,
		identity: FailoverCandidate{Provider: "z.ai", Model: "glm-5.3"},
		state:    &failoverState{},
	}
	r.store = &failoverSpyStore{memoryCooldownStore: memoryCooldownStore{expires: map[string]time.Time{}}, rig: r}
	retries, base, ceiling := 3, 100, 150
	r.keys = FailoverKeys{Chain: chain, Retries: &retries, BaseDelayMS: &base, MaxDelayMS: &ceiling}
	return r
}

// build creates the decorator from the rig's current keys.
func (r *failoverRig) build() {
	resolve := func(name string) (provider.Provider, error) {
		if name == "anthropic" && !r.missing {
			return r.tail, nil
		}
		return nil, errors.New("unknown provider " + name)
	}
	var store CooldownStore = r.store
	if r.shared != nil {
		store = r.shared
	}
	s, err := NewFailoverStreamer(r.head, FailoverRequest{
		Identity: r.identity, Keys: r.keys, Resolve: resolve,
	}, FailoverDeps{
		Now:   func() time.Time { return r.now },
		Rand:  func() float64 { return r.rand },
		Store: store,
		Sleep: func(_ context.Context, d time.Duration) error {
			r.log = append(r.log, "sleep")
			r.sleeps = append(r.sleeps, d)
			return r.sleepErr
		},
	})
	if err != nil {
		panic(err)
	}
	r.streamer = s
}

// stream runs one request and collects every event.
func (r *failoverRig) stream(ctx context.Context, req provider.ChatRequest) []provider.StreamEvent {
	if r.streamer == nil {
		r.build()
	}
	ctx = context.WithValue(ctx, failoverStateKey{}, r.state)
	var got []provider.StreamEvent
	for ev := range r.streamer.Stream(ctx, &req) {
		got = append(got, ev)
	}
	return got
}

func lastErr(evs []provider.StreamEvent) error {
	if len(evs) == 0 {
		return nil
	}
	return evs[len(evs)-1].Err
}

const chainFallback = "anthropic/claude-sonnet-5-5"

var (
	failoverCtx    = context.Background()
	retryReq       = provider.ChatRequest{Model: "glm-5.3", MaxTokens: 1000}
	closeReq       = provider.ChatRequest{Model: "glm-5.3"}
	hopReq         = provider.ChatRequest{Model: "glm-5.3", MaxTokens: 100000}
	lateFailure    = provider.NewFailure(provider.ClassRateLimit, 429, errors.New("late"))
	zeroEventClose = [][]provider.StreamEvent{{}}
	cooldownNow    = time.Unix(100, 0)
)

var _ = Describe("The failover decorator retry", func() {

	Context("two 429s then success", func() {
		var r *failoverRig
		var got []provider.StreamEvent
		BeforeEach(func() {
			r = newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassRateLimit, 429), failFirst(provider.ClassRateLimit, 429), serveOK()}, nil)
			wide := 1000
			r.keys.MaxDelayMS = &wide
			got = r.stream(failoverCtx, retryReq)
		})
		It("makes three requests", func() { Expect(r.head.calls()).To(Equal(3)) })
		It("streams the third attempt's events", func() { Expect(got).To(HaveLen(2)) })
		It("delivers no error", func() { Expect(lastErr(got)).NotTo(HaveOccurred()) })
		It("jitters the first delay below base", func() { Expect(r.sleeps[0]).To(Equal(50 * time.Millisecond)) })
		It("doubles the ceiling for the second delay", func() { Expect(r.sleeps[1]).To(Equal(100 * time.Millisecond)) })
		It("marks the cooldown before the first retry", func() { Expect(r.log[0]).To(Equal("mark:z.ai/glm-5.3")) })
		It("clears the candidate's cooldown after the success", func() {
			Expect(r.store.Read(r.now)).To(BeEmpty())
		})
	})

	It("never delays beyond the cap", func() {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassRateLimit, 429)}, nil)
		r.rand = 0.999999
		r.stream(failoverCtx, retryReq)
		Expect(r.sleeps).To(HaveEach(BeNumerically("<=", 150*time.Millisecond)))
	})

	It("caps the third ceiling at max, not base*2^n", func() {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassRateLimit, 429)}, nil)
		r.stream(failoverCtx, retryReq)
		Expect(r.sleeps[2]).To(Equal(75 * time.Millisecond))
	})

	It("does not retry with failover_retries 0", func() {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassRateLimit, 429)}, nil)
		zero := 0
		r.keys.Retries = &zero
		r.stream(failoverCtx, retryReq)
		Expect(r.head.calls()).To(Equal(1))
	})

	It("waits a Retry-After within the cap", func() {
		f := provider.NewFailure(provider.ClassRateLimit, 429, errors.New("slow"))
		f.RetryAfter = 120 * time.Millisecond
		r := newFailoverRig([][]provider.StreamEvent{{{Err: f}}, serveOK()}, nil)
		r.stream(failoverCtx, retryReq)
		Expect(r.sleeps).To(Equal([]time.Duration{120 * time.Millisecond}))
	})

	It("does not sleep a Retry-After over the cap", func() {
		f := provider.NewFailure(provider.ClassRateLimit, 429, errors.New("slow"))
		f.RetryAfter = 151 * time.Millisecond
		r := newFailoverRig([][]provider.StreamEvent{{{Err: f}}}, nil)
		r.stream(failoverCtx, retryReq)
		Expect(r.sleeps).To(BeEmpty())
	})

	It("fails over at once on a Retry-After over the cap", func() {
		f := provider.NewFailure(provider.ClassRateLimit, 429, errors.New("slow"))
		f.RetryAfter = time.Hour
		r := newFailoverRig([][]provider.StreamEvent{{{Err: f}}}, [][]provider.StreamEvent{serveOK()}, chainFallback)
		r.stream(failoverCtx, retryReq)
		Expect(r.tail.calls()).To(Equal(1))
	})

	Context("cancel during backoff", func() {
		var r *failoverRig
		var got []provider.StreamEvent
		BeforeEach(func() {
			r = newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassRateLimit, 429), serveOK()}, nil)
			r.sleepErr = context.Canceled
			got = r.stream(failoverCtx, retryReq)
		})
		It("ends as session_cancelled", func() { Expect(lastErr(got)).To(MatchError(ErrSessionCancelled)) })
		It("makes no further request", func() { Expect(r.head.calls()).To(Equal(1)) })
	})

	DescribeTable("makes one request, with no retry and no hop, on a terminal error",
		func(script []provider.StreamEvent) {
			r := newFailoverRig([][]provider.StreamEvent{script}, [][]provider.StreamEvent{serveOK()}, chainFallback)
			r.stream(failoverCtx, retryReq)
			Expect(r.head.calls() + r.tail.calls()).To(Equal(1))
		},
		Entry("unclassified", failFirst(provider.ClassUnclassified, 409)),
		Entry("context_overflow", failFirst(provider.ClassContextOverflow, 400)),
		Entry("invalid_request", failFirst(provider.ClassInvalidRequest, 400)),
		Entry("an untyped error", []provider.StreamEvent{{Err: errors.New("429 rate limit exceeded")}}),
	)
})

var _ = Describe("The failover decorator zero-event close", func() {

	It("is a transport failure with a live context", func() {
		r := newFailoverRig(zeroEventClose, nil)
		zero := 0
		r.keys.Retries = &zero
		Expect(ClassOf(lastErr(r.stream(failoverCtx, closeReq)))).To(Equal(provider.ClassTransport))
	})

	It("is not an error when the run context is done", func() {
		r := newFailoverRig(zeroEventClose, nil)
		done, cancel := context.WithCancel(failoverCtx)
		cancel()
		Expect(lastErr(r.stream(done, closeReq))).NotTo(HaveOccurred())
	})

	It("is not cooled: transport is never marked", func() {
		r := newFailoverRig(zeroEventClose, nil)
		r.stream(failoverCtx, closeReq)
		Expect(r.log).NotTo(ContainElement(HavePrefix("mark:")))
	})
})

var _ = Describe("The failover decorator review fixes", func() {
	const second = "anthropic/claude-opus-5"

	It("reports an unresolvable sticky fallback as an error, not a panic", func() {
		r := newFailoverRig([][]provider.StreamEvent{serveOK()}, nil, chainFallback)
		r.missing, r.state.sticky = true, 1
		Expect(ClassOf(lastErr(r.stream(failoverCtx, closeReq)))).To(Equal(provider.ClassTransport))
	})

	It("drains a stream abandoned on cancellation", func() {
		r := newFailoverRig(nil, nil)
		r.head.ch = make(chan provider.StreamEvent)
		DeferCleanup(func() { close(r.head.ch) })
		done, cancel := context.WithCancel(failoverCtx)
		cancel()
		r.stream(done, closeReq)
		Eventually(r.head.ch).WithTimeout(time.Second).WithPolling(10 * time.Millisecond).Should(BeSent(provider.StreamEvent{Content: "x"}))
	})
	It("hops to the earliest expiry when every later candidate is cooling", func() {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassQuota, 402)}, [][]provider.StreamEvent{serveOK()}, chainFallback, second)
		r.store.Mark(chainFallback, r.now.Add(10*time.Minute))
		r.store.Mark(second, r.now.Add(time.Minute))
		r.stream(failoverCtx, hopReq)
		Expect(r.tail.reqs[0].Model).To(Equal("claude-opus-5"))
	})

	It("still cools a candidate whose transport failure came first", func() {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassTransport, 0), failFirst(provider.ClassRateLimit, 429)}, nil)
		r.stream(failoverCtx, closeReq)
		Expect(r.store.Read(r.now)).To(HaveKey("z.ai/glm-5.3"))
	})

	It("cools a candidate on a typed failure after its first delta", func() {
		r := newFailoverRig([][]provider.StreamEvent{{{Content: "x"}, {Err: lateFailure}}}, nil)
		r.stream(failoverCtx, closeReq)
		Expect(r.store.Read(r.now)).To(HaveKey("z.ai/glm-5.3"))
	})
})

var _ = Describe("The failover decorator hop", func() {

	DescribeTable("fails over at once on quota and auth, without a retry",
		func(class provider.Class) {
			r := newFailoverRig([][]provider.StreamEvent{failFirst(class, 402)}, [][]provider.StreamEvent{serveOK()}, chainFallback)
			r.stream(failoverCtx, hopReq)
			Expect(r.head.calls()).To(Equal(1))
		},
		Entry("quota", provider.ClassQuota),
		Entry("auth", provider.ClassAuth),
	)

	It("serves from the fallback after a hop", func() {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassQuota, 402)}, [][]provider.StreamEvent{serveOK()}, chainFallback)
		Expect(r.stream(failoverCtx, hopReq)).To(HaveLen(2))
	})

	It("sends the fallback its own model", func() {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassQuota, 402)}, [][]provider.StreamEvent{serveOK()}, chainFallback)
		r.stream(failoverCtx, hopReq)
		Expect(r.tail.reqs[0].Model).To(Equal("claude-sonnet-5-5"))
	})

	It("clamps the fallback's MaxTokens to its table cap", func() {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassQuota, 402)}, [][]provider.StreamEvent{serveOK()}, chainFallback)
		r.stream(failoverCtx, hopReq)
		Expect(r.tail.reqs[0].MaxTokens).To(Equal(int64(DefaultOutputCap)))
	})

	It("keeps the request's own model on the head, as a child's profile model", func() {
		r := newFailoverRig([][]provider.StreamEvent{serveOK()}, nil, chainFallback)
		r.stream(failoverCtx, provider.ChatRequest{Model: "child-profile-model", MaxTokens: 7})
		Expect(r.head.reqs[0].Model).To(Equal("child-profile-model"))
	})

	It("returns the last typed error unchanged when every candidate fails", func() {
		last := provider.NewFailure(provider.ClassQuota, 402, errors.New("tail spent"))
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassQuota, 402)}, [][]provider.StreamEvent{{{Err: last}}}, chainFallback)
		Expect(lastErr(r.stream(failoverCtx, hopReq))).To(BeIdenticalTo(last))
	})

	It("queues the switch with from, to, reason, code and attempt", func() {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassRateLimit, 429)}, [][]provider.StreamEvent{serveOK()}, chainFallback)
		r.stream(failoverCtx, hopReq)
		Expect(r.state.switches).To(Equal([]FailoverSwitch{{From: "z.ai/glm-5.3", To: chainFallback, Reason: "rate_limit", Code: "429", Attempt: 4}}))
	})

	It("stays on the serving candidate for the next request", func() {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassQuota, 402)}, [][]provider.StreamEvent{serveOK()}, chainFallback)
		r.stream(failoverCtx, hopReq)
		r.stream(failoverCtx, hopReq)
		Expect(r.head.calls()).To(Equal(1))
	})

	It("keeps one session's switch off another session's queue", func() {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassQuota, 402)}, [][]provider.StreamEvent{serveOK()}, chainFallback)
		r.stream(failoverCtx, hopReq)
		other := &failoverState{}
		r.state = other
		r.stream(failoverCtx, hopReq)
		Expect(other.switches).To(HaveLen(1))
	})
})

var _ = Describe("The failover decorator after the first event", func() {

	DescribeTable("is terminal, with no retry and no hop",
		func(first provider.StreamEvent) {
			r := newFailoverRig([][]provider.StreamEvent{{first, {Err: lateFailure}}}, [][]provider.StreamEvent{serveOK()}, chainFallback)
			r.stream(failoverCtx, closeReq)
			Expect(r.head.calls() + r.tail.calls()).To(Equal(1))
		},
		Entry("a delta", provider.StreamEvent{Content: "x"}),
		Entry("a tool call", provider.StreamEvent{Kind: provider.StreamEventToolCall, ToolCall: &provider.ToolCall{ID: "1", Name: "t"}}),
		Entry("a finish event", provider.StreamEvent{Kind: provider.StreamEventFinish, FinishReason: "stop"}),
	)

	It("delivers the late error unchanged", func() {
		r := newFailoverRig([][]provider.StreamEvent{{{Content: "x"}, {Err: lateFailure}}}, nil)
		Expect(lastErr(r.stream(failoverCtx, closeReq))).To(BeIdenticalTo(lateFailure))
	})

	It("does not clear a cooldown after a stream that errored", func() {
		r := newFailoverRig([][]provider.StreamEvent{{{Content: "x"}, {Err: lateFailure}}}, nil)
		r.store.Mark("z.ai/glm-5.3", r.now.Add(time.Minute))
		r.stream(failoverCtx, closeReq)
		Expect(r.store.Read(r.now)).To(HaveKey("z.ai/glm-5.3"))
	})
})

var _ = Describe("The failover decorator cooldowns", func() {
	stateless := func(class provider.Class, mutate func(*provider.Failure)) *failoverRig {
		f := provider.NewFailure(class, 429, errors.New("x"))
		mutate(f)
		r := newFailoverRig([][]provider.StreamEvent{{{Err: f}}}, nil)
		zero := 0
		r.keys.Retries = &zero
		r.stream(failoverCtx, closeReq)
		return r
	}
	noop := func(*provider.Failure) {}

	It("cools a rate limit for failover_cooldown_seconds", func() {
		r := stateless(provider.ClassRateLimit, noop)
		Expect(r.store.Read(r.now)["z.ai/glm-5.3"]).To(Equal(r.now.Add(300 * time.Second)))
	})

	It("cools quota provider-wide for the quota minutes", func() {
		r := stateless(provider.ClassQuota, noop)
		Expect(r.store.Read(r.now)["z.ai/*"]).To(Equal(r.now.Add(60 * time.Minute)))
	})

	It("keeps a non-persistent quota out of the store", func() {
		r := stateless(provider.ClassQuota, func(f *provider.Failure) { f.Persist = false })
		Expect(r.store.Read(r.now)).To(BeEmpty())
	})

	It("cools an overload for a fixed 30 seconds, the candidate only", func() {
		r := stateless(provider.ClassOverloaded, noop)
		Expect(r.store.Read(r.now)).To(Equal(map[string]time.Time{"z.ai/glm-5.3": r.now.Add(30 * time.Second)}))
	})

	It("never writes an auth failure to the store", func() {
		r := stateless(provider.ClassAuth, func(f *provider.Failure) { f.Persist = true })
		Expect(r.store.Read(r.now)).To(BeEmpty())
	})

	It("starts on the first non-cooling candidate when the sticky one is cooling", func() {
		r := newFailoverRig([][]provider.StreamEvent{serveOK()}, [][]provider.StreamEvent{serveOK()}, chainFallback)
		r.store.Mark("z.ai/glm-5.3", r.now.Add(time.Minute))
		r.stream(failoverCtx, closeReq)
		Expect(r.tail.calls()).To(Equal(1))
	})

	It("queues a cooling switch when it moves off a cooling sticky candidate", func() {
		r := newFailoverRig([][]provider.StreamEvent{serveOK()}, [][]provider.StreamEvent{serveOK()}, chainFallback)
		r.store.Mark("z.ai/*", r.now.Add(time.Minute))
		r.stream(failoverCtx, closeReq)
		Expect(r.state.switches).To(Equal([]FailoverSwitch{{From: "z.ai/glm-5.3", To: chainFallback, Reason: "cooling"}}))
	})

	It("tries the earliest expiry when every candidate is cooling", func() {
		r := newFailoverRig([][]provider.StreamEvent{serveOK()}, [][]provider.StreamEvent{serveOK()}, chainFallback)
		r.store.Mark("z.ai/glm-5.3", r.now.Add(10*time.Minute))
		r.store.Mark("anthropic/*", r.now.Add(time.Minute))
		r.stream(failoverCtx, closeReq)
		Expect(r.tail.calls()).To(Equal(1))
	})

	It("reads the store again for every request", func() {
		r := newFailoverRig([][]provider.StreamEvent{serveOK()}, [][]provider.StreamEvent{serveOK()}, chainFallback)
		r.stream(failoverCtx, closeReq)
		r.store.Mark("z.ai/glm-5.3", r.now.Add(time.Minute))
		r.stream(failoverCtx, closeReq)
		Expect(r.tail.calls()).To(Equal(1))
	})

	It("keeps an auth failure out of the next request of the same run", func() {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassAuth, 401), serveOK()}, [][]provider.StreamEvent{serveOK()}, chainFallback)
		r.stream(failoverCtx, closeReq)
		r.stream(failoverCtx, closeReq)
		Expect(r.head.calls()).To(Equal(1))
	})
})

var _ = Describe("ClassOf", func() {
	It("reads the class of a typed failure", func() {
		Expect(ClassOf(provider.NewFailure(provider.ClassAuth, 401, errors.New("x")))).To(Equal(provider.ClassAuth))
	})
	It("gives an untyped error no class, whatever its text", func() {
		Expect(ClassOf(errors.New("429 rate limit"))).To(Equal(provider.ClassUnclassified))
	})
})

var _ = Describe("NewFailoverStreamer", func() {
	It("refuses a chain the builder refuses", func() {
		zero := 0
		_, err := NewFailoverStreamer(&failoverFake{}, FailoverRequest{
			Identity: FailoverCandidate{Provider: "z.ai", Model: "m"}, Keys: FailoverKeys{Chain: []string{"bad"}, Retries: &zero},
		}, FailoverDeps{})
		Expect(err).To(MatchError(ErrConfigInvalid))
	})
})

var _ = Describe("The in-memory cooldown store", func() {
	var s *memoryCooldownStore
	BeforeEach(func() { s = &memoryCooldownStore{expires: map[string]time.Time{}} })

	It("keeps the later expiry", func() {
		s.Mark("k", cooldownNow.Add(time.Minute))
		s.Mark("k", cooldownNow.Add(time.Second))
		Expect(s.Read(cooldownNow)["k"]).To(Equal(cooldownNow.Add(time.Minute)))
	})
	It("drops an expired entry on read", func() {
		s.Mark("k", cooldownNow.Add(-time.Second))
		Expect(s.Read(cooldownNow)).To(BeEmpty())
	})
})

var _ = Describe("The failover decorator follow-up fixes", func() {
	const headKey = "z.ai/glm-5.3"
	nonPersistent := func() *provider.Failure {
		f := provider.NewFailure(provider.ClassRateLimit, 429, errors.New("boom"))
		f.Persist = false
		return f
	}

	It("keeps a cooldown when the retry's stream ends only because the run was cancelled", func() {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassRateLimit, 429), {{Content: "hi"}}}, nil)
		r.head.holdLast = true
		ctx, cancel := context.WithCancel(context.WithValue(context.Background(), failoverStateKey{}, r.state))
		DeferCleanup(cancel)
		r.build()
		out := r.streamer.Stream(ctx, &retryReq)
		awaitEvent(out) // the retry's delta has arrived before the run is cancelled
		cancel()
		for range out {
		}
		Expect(r.store.Read(r.now)).To(HaveKey(headKey))
	})

	It("clears the run-local cooldown after a successful retry", func() {
		r := newFailoverRig([][]provider.StreamEvent{{{Err: nonPersistent()}}, serveOK()}, nil)
		r.stream(failoverCtx, retryReq)
		Expect(r.state.local.Read(r.now)).To(BeEmpty())
	})

	It("keeps the run-local cooldown after a retry that fails after its first delta", func() {
		r := newFailoverRig([][]provider.StreamEvent{{{Err: nonPersistent()}}, {{Content: "x"}, {Err: lateFailure}}}, nil)
		r.stream(failoverCtx, retryReq)
		Expect(r.state.local.Read(r.now)).To(HaveKey(headKey))
	})

	Context("a head spelled zai", func() {
		zaiRig := func(head [][]provider.StreamEvent, chain ...string) *failoverRig {
			r := newFailoverRig(head, [][]provider.StreamEvent{serveOK()}, chain...)
			r.identity = FailoverCandidate{Provider: "zai", Model: "glm-5.3"}
			return r
		}

		It("writes a candidate cooldown under the z.ai key", func() {
			r := zaiRig([][]provider.StreamEvent{failFirst(provider.ClassRateLimit, 429)})
			zero := 0
			r.keys.Retries = &zero
			r.stream(failoverCtx, closeReq)
			Expect(r.store.Read(r.now)).To(HaveKey(headKey))
		})

		It("writes a persistent quota cooldown under z.ai/*", func() {
			r := zaiRig([][]provider.StreamEvent{failFirst(provider.ClassQuota, 429)})
			zero := 0
			r.keys.Retries = &zero
			r.stream(failoverCtx, closeReq)
			Expect(r.store.Read(r.now)).To(HaveKey("z.ai/*"))
		})

		It("starts on the fallback while z.ai/glm-5.3 is cooling", func() {
			r := zaiRig([][]provider.StreamEvent{serveOK()}, chainFallback)
			r.store.Mark(headKey, r.now.Add(time.Minute))
			r.stream(failoverCtx, closeReq)
			Expect(r.tail.calls()).To(Equal(1))
		})

		It("clears the z.ai cooldown after a success", func() {
			r := zaiRig([][]provider.StreamEvent{serveOK()})
			r.store.Mark(headKey, r.now.Add(time.Minute))
			r.stream(failoverCtx, closeReq)
			Expect(r.store.Read(r.now)).To(BeEmpty())
		})

		It("starts on the fallback while z.ai/* is cooling", func() {
			r := zaiRig([][]provider.StreamEvent{serveOK()}, chainFallback)
			r.store.Mark("z.ai/*", r.now.Add(time.Minute))
			r.stream(failoverCtx, closeReq)
			Expect(r.tail.calls()).To(Equal(1))
		})

		It("clears the provider-wide cooldown after a success", func() {
			r := zaiRig([][]provider.StreamEvent{serveOK()})
			r.store.Mark("z.ai/*", r.now.Add(time.Minute))
			r.stream(failoverCtx, closeReq)
			Expect(r.store.Read(r.now)).To(BeEmpty())
		})
	})
})

// mustDo panics on a setup error, so a broken fixture is not read as a failed spec.
func mustDo(err error) {
	if err != nil {
		panic(err)
	}
}

// awaitEvent waits, bounded, for the next event on ch; a stream that stops
// delivering fails the spec by panic instead of hanging it.
func awaitEvent(ch <-chan provider.StreamEvent) {
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		panic("no stream event within 5s")
	}
}

// underAFile is a state path whose directory is a regular file, which no
// platform can trust as a directory.
func underAFile() string {
	file := filepath.Join(GinkgoT().TempDir(), "plain")
	mustDo(os.WriteFile(file, nil, 0o600))
	return filepath.Join(file, "state.json")
}

// deafStore is a shared store that remembers nothing, as an untrusted file would.
type deafStore struct{}

func (deafStore) Read(time.Time) map[string]time.Time { return nil }
func (deafStore) Mark(string, time.Time)              {}
func (deafStore) Clear(...string)                     {}

// fileRig is a rig whose shared store is the cooldown file in a fresh directory.
func fileRig(head, tail [][]provider.StreamEvent, chain ...string) (*failoverRig, string) {
	r := newFailoverRig(head, tail, chain...)
	path := filepath.Join(GinkgoT().TempDir(), "provider-health.json")
	r.shared = openFileStore(path, r.now)
	return r, path
}

func openFileStore(path string, now time.Time) *providerhealth.Store {
	s, err := providerhealth.Open(path, providerhealth.Options{MaxCooldown: time.Hour, Now: func() time.Time { return now }})
	if err != nil {
		panic(err)
	}
	return s
}

var _ CooldownStore = (*providerhealth.Store)(nil) // the adapter satisfies the port structurally

var _ = Describe("The failover decorator over the cooldown file", func() {
	zero := func(r *failoverRig) *failoverRig {
		none := 0
		r.keys.Retries = &none
		return r
	}
	secret := func() *provider.Failure {
		return provider.NewFailure(provider.ClassRateLimit, 429, errors.New("sk-secret-message"))
	}

	It("skips a candidate another run marked in the file", func() {
		r, path := fileRig([][]provider.StreamEvent{serveOK()}, [][]provider.StreamEvent{serveOK()}, chainFallback)
		openFileStore(path, r.now).Mark("z.ai/glm-5.3", r.now.Add(time.Minute))
		r.stream(failoverCtx, closeReq)
		Expect(r.head.calls()).To(BeZero())
	})

	It("proceeds on a corrupt file", func() {
		r, path := fileRig([][]provider.StreamEvent{serveOK()}, nil)
		mustDo(os.WriteFile(path, []byte(`{"z.ai/glm-5.3": `), 0o600))
		r.stream(failoverCtx, closeReq)
		Expect(r.head.calls()).To(Equal(1))
	})

	It("reads the file again for every request and leaves a sticky candidate that became cooling", func() {
		r, path := fileRig([][]provider.StreamEvent{serveOK()}, [][]provider.StreamEvent{serveOK()}, chainFallback)
		r.stream(failoverCtx, closeReq)
		openFileStore(path, r.now).Mark("z.ai/glm-5.3", r.now.Add(time.Minute))
		r.stream(failoverCtx, closeReq)
		Expect(r.tail.calls()).To(Equal(1))
	})

	It("holds the candidate and its expiry only", func() {
		r, path := fileRig([][]provider.StreamEvent{{{Err: secret()}}}, nil)
		zero(r).stream(failoverCtx, closeReq)
		Expect(openFileStore(path, r.now).Read(r.now)).To(Equal(map[string]time.Time{"z.ai/glm-5.3": r.now.Add(300 * time.Second)}))
	})

	It("clears the candidate from the file after a success", func() {
		r, path := fileRig([][]provider.StreamEvent{failFirst(provider.ClassRateLimit, 429), serveOK()}, nil)
		r.stream(failoverCtx, retryReq)
		Expect(openFileStore(path, r.now).Read(r.now)).To(BeEmpty())
	})

	It("clears the provider-wide entry from the file after a success", func() {
		r, path := fileRig([][]provider.StreamEvent{serveOK()}, nil)
		openFileStore(path, r.now).Mark("z.ai/*", r.now.Add(time.Minute))
		r.stream(failoverCtx, closeReq)
		Expect(openFileStore(path, r.now).Read(r.now)).To(BeEmpty())
	})

	It("writes a 5xx cooldown for the candidate only, for 30 seconds", func() {
		r, path := fileRig([][]provider.StreamEvent{failFirst(provider.ClassOverloaded, 529)}, nil)
		zero(r).stream(failoverCtx, closeReq)
		Expect(openFileStore(path, r.now).Read(r.now)).To(Equal(map[string]time.Time{"z.ai/glm-5.3": r.now.Add(30 * time.Second)}))
	})

	It("writes nothing for a quota error that is not persistent", func() {
		f := provider.NewFailure(provider.ClassQuota, 429, errors.New("x"))
		f.Persist = false
		r, path := fileRig([][]provider.StreamEvent{{{Err: f}}}, nil)
		zero(r).stream(failoverCtx, closeReq)
		Expect(openFileStore(path, r.now).Read(r.now)).To(BeEmpty())
	})

	It("never writes an auth failure", func() {
		r, path := fileRig([][]provider.StreamEvent{failFirst(provider.ClassAuth, 401)}, nil)
		zero(r).stream(failoverCtx, closeReq)
		Expect(openFileStore(path, r.now).Read(r.now)).To(BeEmpty())
	})

	It("keeps the cooldown for the run when the shared store remembers nothing", func() {
		r := zero(newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassRateLimit, 429)}, nil))
		r.shared = deafStore{}
		r.stream(failoverCtx, closeReq)
		Expect(r.state.local.Read(r.now)).To(HaveKey("z.ai/glm-5.3"))
	})
})

var _ = Describe("The cooldown store choice", func() {
	set := func(path string) FailoverSettings {
		return FailoverSettings{CooldownSeconds: 300, QuotaCooldownMinutes: 60, StatePath: path}
	}
	noCache := func() (string, error) { return "", errors.New("$HOME is not defined") }
	failIfAsked := func() (string, error) { panic("the cache directory was consulted despite failover_state_path") }

	It("uses the file at failover_state_path", func() {
		path := filepath.Join(GinkgoT().TempDir(), "state.json")
		openCooldownStore(set(path), nil, failIfAsked, &bytes.Buffer{}).Mark("a/b", time.Now().Add(time.Minute))
		Expect(path).To(BeAnExistingFile())
	})

	It("defaults to provider-health.json under flowstate in the user cache directory", func() {
		cache := GinkgoT().TempDir()
		openCooldownStore(set(""), nil, func() (string, error) { return cache, nil }, &bytes.Buffer{}).Mark("a/b", time.Now().Add(time.Minute))
		Expect(filepath.Join(cache, "flowstate", "provider-health.json")).To(BeAnExistingFile())
	})

	It("falls back to the in-memory store when there is no cache directory", func() {
		Expect(openCooldownStore(set(""), nil, noCache, &bytes.Buffer{})).To(BeAssignableToTypeOf(&memoryCooldownStore{}))
	})

	It("names the reason on stderr when there is no cache directory", func() {
		var stderr bytes.Buffer
		openCooldownStore(set(""), nil, noCache, &stderr)
		Expect(stderr.String()).To(Equal("flowstate: failover cooldown file not used: the user cache directory is unavailable: $HOME is not defined\n"))
	})

	It("falls back to the in-memory store when the directory is untrusted", func() {
		Expect(openCooldownStore(set(underAFile()), nil, failIfAsked, &bytes.Buffer{})).To(BeAssignableToTypeOf(&memoryCooldownStore{}))
	})

	It("names an untrusted directory on stderr", func() {
		var stderr bytes.Buffer
		openCooldownStore(set(underAFile()), nil, failIfAsked, &stderr)
		Expect(stderr.String()).To(ContainSubstring("the directory is not a directory"))
	})

	It("clamps a far-future entry to the longest configured cooldown", func() {
		path := filepath.Join(GinkgoT().TempDir(), "s.json")
		far := cooldownNow.Add(1000 * time.Hour).UnixMilli()
		mustDo(os.WriteFile(path, []byte(`{"a/b":`+strconv.FormatInt(far, 10)+`}`), 0o600))
		s := openCooldownStore(set(path), func() time.Time { return cooldownNow }, failIfAsked, &bytes.Buffer{})
		Expect(s.Read(cooldownNow)["a/b"]).To(Equal(cooldownNow.Add(60 * time.Minute)))
	})
})
