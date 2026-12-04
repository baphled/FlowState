package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/baphled/flowstate/internal/agent"
	"github.com/baphled/flowstate/internal/provider"
	"github.com/baphled/flowstate/internal/provider/anthropic"
	"github.com/baphled/flowstate/internal/providerhealth"
	"github.com/baphled/flowstate/internal/session"
	"github.com/baphled/flowstate/internal/store"
	"github.com/baphled/flowstate/internal/tool"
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
	onSleep    func() // runs inside the injected sleep, before it returns sleepErr
	now        time.Time
	rand       float64
	identity   FailoverCandidate
	keys       FailoverKeys
	missing    bool // the fallback provider no longer resolves
	state      *failoverState
	streamer   Streamer
	shared     CooldownStore // when set, the decorator's store instead of the spy
	tick       time.Duration // each clock read advances the clock by this much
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
	var cooldowns CooldownStore = r.store
	if r.shared != nil {
		cooldowns = r.shared
	}
	s, err := NewFailoverStreamer(r.head, FailoverRequest{
		Identity: r.identity, Keys: r.keys, Resolve: resolve,
	}, FailoverDeps{
		Now: func() time.Time {
			at := r.now
			r.now = r.now.Add(r.tick)
			return at
		},
		Rand:  func() float64 { return r.rand },
		Store: cooldowns,
		Sleep: func(_ context.Context, d time.Duration) error {
			r.log = append(r.log, "sleep")
			r.sleeps = append(r.sleeps, d)
			if r.onSleep != nil {
				r.onSleep()
			}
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
		r.missing, r.state.sticky, r.state.begun = true, 1, true // a later request of the run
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

	Context("three candidates cooling to the same instant", func() {
		const third = "anthropic/claude-opus-5"
		var r *failoverRig

		BeforeEach(func() {
			r = newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassQuota, 402)}, [][]provider.StreamEvent{serveOK()}, chainFallback, third)
			until := r.now.Add(time.Minute)
			for _, key := range []string{"z.ai/glm-5.3", chainFallback, third} {
				r.store.Mark(key, until)
			}
			r.stream(failoverCtx, closeReq)
		})

		It("starts on the first in chain order", func() {
			Expect(r.head.calls()).To(Equal(1))
		})

		It("hops to the second, not the last, after the head fails", func() {
			Expect(r.tail.reqs[0].Model).To(Equal("claude-sonnet-5-5"))
		})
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

const loopIdentity = "scripted/scripted-model"

// chainDigestOf is the digest of an ordered provider/model list, computed apart from the code.
func chainDigestOf(keys ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(keys, "\n")))
	return hex.EncodeToString(sum[:])
}

// logPayloads is the payload of every event of typ in a session's log, in order.
func logPayloads(st *store.Store, id, typ string) []map[string]any {
	var out []map[string]any
	for _, e := range must(st.Replay(context.Background(), id)) {
		if e.Type == typ {
			out = append(out, payloadMap(e.PayloadJSON))
		}
	}
	return out
}

// loopOn is an exec-loop config on a seeded session served by s, its log holding seeds first.
func loopOn(s Streamer, seeds ...failoverEvent) ExecLoopConfig {
	cfg := execLoopFixture(&execLoopStreamer{})
	cfg.Streamer = s
	for _, e := range seeds {
		mustAppendEvent(context.Background(), cfg.Store, cfg.Session.ID, session.ActorEngine, e.typ, e.payload)
	}
	return cfg
}

// loop is the rig's decorator driving the real loop on a session whose identity is scripted/scripted-model.
func (r *failoverRig) loop(seeds ...failoverEvent) ExecLoopConfig {
	r.identity = FailoverCandidate{Provider: "scripted", Model: "scripted-model"}
	r.build()
	return loopOn(r.streamer, seeds...)
}

// mustRunLoop runs the loop once and panics when it fails: a setup, not an expectation.
func mustRunLoop(cfg ExecLoopConfig) { check(runLoop(cfg)) }

// runLoop runs the loop once and returns its error.
func runLoop(cfg ExecLoopConfig) error {
	_, err := RunExecLoop(context.Background(), cfg)
	return err
}

// failoverTurnRun is one text-only turn on a seeded session.
type failoverTurnRun struct {
	st   *store.Store
	sess *store.Session
	err  error
}

// turnOn runs the text-only turn over s on a session whose log holds seeds first.
func turnOn(ctx context.Context, s Streamer, seeds ...failoverEvent) failoverTurnRun {
	st := newStore()
	sess := must(session.Create(context.Background(), st, "scripted", "scripted-model", session.DefaultHarness, "sha", "say hi"))
	for _, e := range seeds {
		mustAppendEvent(context.Background(), st, sess.ID, session.ActorEngine, e.typ, e.payload)
	}
	_, err := TurnWithOptions(ctx, st, sess, s, TurnOptions{})
	return failoverTurnRun{st: st, sess: sess, err: err}
}

// turn is the rig's decorator driving the text-only turn.
func (r *failoverRig) turn(seeds ...failoverEvent) failoverTurnRun {
	r.identity = FailoverCandidate{Provider: "scripted", Model: "scripted-model"}
	r.build()
	return turnOn(context.Background(), r.streamer, seeds...)
}

// served is a recorded switch of serving candidate, as a seed.
func served(to string) failoverEvent {
	return failoverEvent{TypeProviderFailover, map[string]any{"from": loopIdentity, "to": to, "reason": "rate_limit", "code": "429", "attempt": 4}}
}

// chained is a recorded chain digest, as a seed.
func chained(digest string) failoverEvent {
	return failoverEvent{TypeProviderChain, map[string]any{"sha256": digest, "pinned": false}}
}

// rateLimited fails every request of a candidate with a first-event 429.
func rateLimited() [][]provider.StreamEvent {
	return [][]provider.StreamEvent{failFirst(provider.ClassRateLimit, 429)}
}

func okScripts() [][]provider.StreamEvent { return [][]provider.StreamEvent{serveOK()} }

const secretText = "request failed: Authorization: Bearer sk-live-12345 key=sk-ant-api03-abc body={\"error\":\"overloaded\"}"

var secretFailure = []provider.StreamEvent{{Err: provider.NewFailure(provider.ClassRateLimit, 429, errors.New(secretText))}}

var _ = Describe("The failover events of the loop", func() {
	It("appends one provider.failover when the head fails with a 429 after its retries", func() {
		r := newFailoverRig(rateLimited(), okScripts(), chainFallback)
		cfg := r.loop()
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderFailover)).To(Equal([]map[string]any{{
			"from": loopIdentity, "to": chainFallback, "reason": "rate_limit", "code": "429", "attempt": float64(4)}}))
	})

	It("appends it before the first delta of the second candidate", func() {
		r := newFailoverRig(rateLimited(), okScripts(), chainFallback)
		cfg := r.loop()
		mustRunLoop(cfg)
		Expect(eventTypes(cfg.Store, cfg.Session.ID)).To(Equal([]string{"turn.start", TypeProviderChain, TypeProviderFailover,
			TypeAssistantDelta, TypeAssistantMessage}))
	})

	It("records the chain digest of a first run with a chain", func() {
		r := newFailoverRig(okScripts(), nil, chainFallback)
		cfg := r.loop()
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderChain)).To(Equal([]map[string]any{{
			"sha256": chainDigestOf(loopIdentity, chainFallback), "pinned": false}}))
	})

	It("does not append the chain again when its digest is the last recorded one", func() {
		r := newFailoverRig(okScripts(), nil, chainFallback)
		cfg := r.loop(chained(chainDigestOf(loopIdentity, chainFallback)))
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderChain)).To(HaveLen(1))
	})

	It("appends the chain when the digest changed on resume", func() {
		r := newFailoverRig(okScripts(), nil, chainFallback)
		cfg := r.loop(chained("old"))
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderChain)[1]["sha256"]).To(Equal(chainDigestOf(loopIdentity, chainFallback)))
	})

	It("writes neither type for tuning keys and no chain", func() {
		r := newFailoverRig(okScripts(), nil)
		cfg := r.loop()
		mustRunLoop(cfg)
		Expect(eventTypes(cfg.Store, cfg.Session.ID)).To(Equal([]string{"turn.start", TypeAssistantDelta, TypeAssistantMessage}))
	})

	It("leaves the log of a run with no failover key as it always was, byte for byte", func() {
		cfg := loopOn(&execLoopStreamer{turns: [][]provider.StreamEvent{serveOK()}})
		mustRunLoop(cfg)
		var lines []string
		for _, e := range must(cfg.Store.Replay(context.Background(), cfg.Session.ID)) {
			lines = append(lines, e.Type+" "+e.PayloadJSON)
		}
		Expect(lines).To(Equal([]string{`turn.start {"task":"do the thing"}`, `assistant.delta {"delta":"hi"}`,
			`assistant.message {"content":"hi"}`}))
	})

	It("starts a run whose head is cooling on the fallback, from the identity, with the reason cooling", func() {
		r := newFailoverRig(okScripts(), okScripts(), chainFallback)
		r.store.Mark(loopIdentity, r.now.Add(time.Minute))
		cfg := r.loop()
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderFailover)).To(Equal([]map[string]any{{
			"from": loopIdentity, "to": chainFallback, "reason": "cooling", "code": "", "attempt": float64(0)}}))
	})

	It("starts on the earliest expiry when every candidate is cooling", func() {
		r := newFailoverRig(okScripts(), okScripts(), chainFallback)
		r.store.Mark(loopIdentity, r.now.Add(10*time.Minute))
		r.store.Mark(chainFallback, r.now.Add(5*time.Minute))
		cfg := r.loop()
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderFailover)[0]["to"]).To(Equal(chainFallback))
	})

	It("writes no switch when the earliest expiry is the last recorded candidate", func() {
		r := newFailoverRig(okScripts(), okScripts(), chainFallback)
		r.store.Mark(loopIdentity, r.now.Add(5*time.Minute))
		r.store.Mark(chainFallback, r.now.Add(10*time.Minute))
		cfg := r.loop()
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderFailover)).To(BeEmpty())
	})

	It("takes the from of a start switch from the last recorded candidate, not the identity", func() {
		const third = "anthropic/claude-opus-5"
		r := newFailoverRig(okScripts(), okScripts(), chainFallback, third)
		r.store.Mark(loopIdentity, r.now.Add(time.Minute))
		cfg := r.loop(served(third))
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderFailover)[1]).To(Equal(map[string]any{
			"from": third, "to": chainFallback, "reason": "cooling", "code": "", "attempt": float64(0)}))
	})

	It("writes nothing when the start is the last recorded candidate", func() {
		r := newFailoverRig(okScripts(), okScripts(), chainFallback)
		r.store.Mark(loopIdentity, r.now.Add(time.Minute))
		cfg := r.loop(served(chainFallback))
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderFailover)).To(HaveLen(1))
	})

	It("writes a resume when a fallback served and the head is no longer cooling", func() {
		r := newFailoverRig(okScripts(), okScripts(), chainFallback)
		cfg := r.loop(served(chainFallback))
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderFailover)[1]).To(Equal(map[string]any{
			"from": chainFallback, "to": loopIdentity, "reason": "resume", "code": "", "attempt": float64(0)}))
	})

	It("writes a resume from a decorator whose config dropped the chain", func() {
		r := newFailoverRig(okScripts(), nil)
		cfg := r.loop(chained("old"), served(chainFallback))
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderFailover)[1]["reason"]).To(Equal("resume"))
	})

	It("writes nothing from a decorator whose config dropped the chain when the log holds none", func() {
		r := newFailoverRig(okScripts(), nil)
		cfg := r.loop(served(chainFallback))
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderFailover)).To(HaveLen(1))
	})

	It("writes the empty digest when the keys were dropped and the log holds a chain", func() {
		cfg := loopOn(&execLoopStreamer{turns: okScripts()}, chained("old"))
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderChain)[1]).To(Equal(map[string]any{"sha256": "", "pinned": false}))
	})

	It("writes the resume of a run with no keys when the last recorded candidate is not the identity", func() {
		cfg := loopOn(&execLoopStreamer{turns: okScripts()}, chained("old"), served(chainFallback))
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderFailover)[1]).To(Equal(map[string]any{
			"from": chainFallback, "to": loopIdentity, "reason": "resume", "code": "", "attempt": float64(0)}))
	})

	It("writes no resume when the dropped keys leave the identity as the last recorded candidate", func() {
		cfg := loopOn(&execLoopStreamer{turns: okScripts()}, chained("old"))
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderFailover)).To(BeEmpty())
	})

	It("writes nothing for dropped keys when the log holds no chain", func() {
		cfg := loopOn(&execLoopStreamer{turns: okScripts()}, served(chainFallback))
		mustRunLoop(cfg)
		Expect(eventTypes(cfg.Store, cfg.Session.ID)).To(Equal([]string{"turn.start", TypeProviderFailover, TypeAssistantDelta, TypeAssistantMessage}))
	})

	It("writes the empty digest only once", func() {
		cfg := loopOn(&execLoopStreamer{turns: okScripts()}, chained(""))
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderChain)).To(HaveLen(1))
	})

	DescribeTable("never switches after the first event of an attempt",
		func(first provider.StreamEvent) {
			r := newFailoverRig([][]provider.StreamEvent{{first, {Err: lateFailure}}}, okScripts(), chainFallback)
			cfg := r.loop()
			_ = runLoop(cfg)
			Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderFailover)).To(BeEmpty())
		},
		Entry("a delta", provider.StreamEvent{Content: "hi"}),
		Entry("a tool call", provider.StreamEvent{Kind: provider.StreamEventToolCall, ToolCall: &provider.ToolCall{ID: "c1", Name: "echo"}}),
		Entry("a finish", provider.StreamEvent{Kind: provider.StreamEventFinish, FinishReason: "stop"}),
	)

	It("delivers a tool call once", func() {
		r := newFailoverRig([][]provider.StreamEvent{callTurn(echoCall("c1")), finishText("done")}, nil, chainFallback)
		cfg := r.loop()
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, tool.TypeToolResult)).To(HaveLen(1))
	})

	It("lets a second request of the run see the first request's park", func() {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassAuth, 401)},
			[][]provider.StreamEvent{callTurn(echoCall("c1")), finishText("done")}, chainFallback)
		cfg := r.loop()
		mustRunLoop(cfg)
		Expect(r.head.calls()).To(Equal(1))
	})

	It("writes one switch for the two requests that park the head", func() {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassAuth, 401)},
			[][]provider.StreamEvent{callTurn(echoCall("c1")), finishText("done")}, chainFallback)
		cfg := r.loop()
		mustRunLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderFailover)).To(HaveLen(1))
	})

	It("does not show a second run the first run's park", func() {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassAuth, 401), serveOK()}, okScripts(), chainFallback)
		mustRunLoop(r.loop())
		mustRunLoop(loopOn(r.streamer))
		Expect(r.head.calls()).To(Equal(2))
	})

	It("writes the first run's switch to its own log only", func() {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassAuth, 401), serveOK()}, okScripts(), chainFallback)
		mustRunLoop(r.loop())
		other := loopOn(r.streamer)
		mustRunLoop(other)
		Expect(logPayloads(other.Store, other.Session.ID, TypeProviderFailover)).To(BeEmpty())
	})

	Describe("a delegated child", func() {
		// delegating runs a parent whose head is parked on its first request and which then delegates
		// through the real DelegateTool path; the child shares the parent's context.
		delegating := func() *failoverRig {
			f := newDelegateFixture()
			r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassAuth, 401), finishText("child done")},
				[][]provider.StreamEvent{callTurn(delegateCall(`{"agent":"reviewer","task":"look"}`)), finishText("parent done")}, chainFallback)
			r.identity = FailoverCandidate{Provider: "scripted", Model: "parent-model"}
			r.build()
			registry := tool.NewRegistry()
			check(registry.Register(NewDelegateTool(DelegateToolConfig{Store: f.st, Parent: f.parent, Streamer: r.streamer, Pool: f.pool,
				Workdir: f.workdir, Profiles: []agent.Profile{f.profile}})))
			lease, _ := acquireTestLease(f.st, "exec:"+f.parent.ID, "cli")
			_, err := RunExecLoop(context.Background(), ExecLoopConfig{Store: f.st, Session: f.parent, Streamer: r.streamer, Registry: registry,
				Allowlist: []string{"delegate"}, Pool: f.pool, TurnBudget: 1, Lease: lease, MaxTurns: 4})
			check(err)
			return r
		}

		It("makes its first request on its own head", func() {
			Expect(delegating().head.calls()).To(BeNumerically(">=", 2))
		})

		It("leaves the parent's park unchanged after the child returns", func() {
			Expect(delegating().head.calls()).To(Equal(2))
		})
	})

	Describe("a run that fails on every candidate", func() {
		// exhausted fails the head with a 429 and the fallback with a 503, one retry each, the clock ticking 7 ms a read.
		exhausted := func() (*failoverRig, ExecLoopConfig, error) {
			r := newFailoverRig(rateLimited(), [][]provider.StreamEvent{failFirst(provider.ClassOverloaded, 503)}, chainFallback)
			one := 1
			r.keys.Retries, r.tick = &one, 7*time.Millisecond
			cfg := r.loop()
			return r, cfg, runLoop(cfg)
		}

		It("is a provider_error", func() {
			_, _, err := exhausted()
			Expect(err).To(MatchError(ErrProvider))
		})

		It("lists every failed request on the terminal provider.error", func() {
			_, cfg, _ := exhausted()
			terminal := logPayloads(cfg.Store, cfg.Session.ID, TypeProviderError)[0]
			Expect(terminal["attempts"]).To(Equal([]any{
				map[string]any{"provider": "scripted", "model": "scripted-model", "class": "rate_limit", "code": "429", "attempt": float64(1), "duration_ms": float64(7)},
				map[string]any{"provider": "scripted", "model": "scripted-model", "class": "rate_limit", "code": "429", "attempt": float64(2), "duration_ms": float64(7)},
				map[string]any{"provider": "anthropic", "model": "claude-sonnet-5-5", "class": "overloaded", "code": "503", "attempt": float64(1), "duration_ms": float64(7)},
				map[string]any{"provider": "anthropic", "model": "claude-sonnet-5-5", "class": "overloaded", "code": "503", "attempt": float64(2), "duration_ms": float64(7)},
			}))
		})

		It("leaves the session failed", func() {
			_, cfg, _ := exhausted()
			Expect(statusOf(cfg.Store, cfg.Session.ID)).To(Equal("failed"))
		})
	})

	It("records the attempts of a retry-only run and writes no failover event", func() {
		r := newFailoverRig(rateLimited(), nil)
		one := 1
		r.keys.Retries = &one
		cfg := r.loop()
		_ = runLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderError)[0]["attempts"]).To(HaveLen(2))
	})

	It("writes no attempts on a terminal error that followed no failed request", func() {
		cfg := loopOn(&execLoopStreamer{turns: [][]provider.StreamEvent{{{Err: errors.New("boom")}}}})
		_ = runLoop(cfg)
		Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderError)[0]).NotTo(HaveKey("attempts"))
	})

	Describe("a provider failure whose text holds credentials", func() {
		// leaky fails the head and the fallback with the secret text, one retry each.
		leaky := func() ExecLoopConfig {
			r := newFailoverRig([][]provider.StreamEvent{secretFailure}, [][]provider.StreamEvent{secretFailure}, chainFallback)
			one := 1
			r.keys.Retries = &one
			cfg := r.loop()
			_ = runLoop(cfg)
			return cfg
		}
		leaks := func(v any) bool {
			raw, err := json.Marshal(v)
			check(err)
			return strings.Contains(string(raw), "sk-") || strings.Contains(string(raw), "Authorization") || strings.Contains(string(raw), "overloaded\\\"")
		}

		It("copies none of it into the provider.failover event", func() {
			cfg := leaky()
			Expect(leaks(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderFailover))).To(BeFalse())
		})

		It("copies none of it into the attempts", func() {
			cfg := leaky()
			Expect(leaks(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderError)[0]["attempts"])).To(BeFalse())
		})

		It("keeps only the named fields in each attempt", func() {
			cfg := leaky()
			Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderError)[0]["attempts"].([]any)[0].(map[string]any)).To(HaveLen(6))
		})

		It("keeps only the named fields in the failover event", func() {
			cfg := leaky()
			Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderFailover)[0]).To(HaveLen(5))
		})
	})
})

// switchingStreamer queues switches on the run's failover state as an adapter-side decorator would, around its
// deltas: push before the first, later before the third; arm, when set, makes the next store call of the run fail.
// release, when set, is closed once the run that asked for the stream has returned; a nil channel never fires.
type switchingStreamer struct {
	fakeStreamer
	push, later []FailoverSwitch
	arm         *failOnceCtx
	release     <-chan struct{}
}

func (s *switchingStreamer) Stream(ctx context.Context, _ *provider.ChatRequest) <-chan provider.StreamEvent {
	st := failoverStateFrom(ctx)
	for _, sw := range s.push {
		st.push(sw)
	}
	if s.arm != nil {
		s.arm.armed.Store(true)
	}
	out := make(chan provider.StreamEvent)
	go func() {
		defer close(out)
		// The first event goes out unconditionally; a later one waits for its reader or for the run to end, as an
		// adapter's send waits for the request's end. The run's own context cannot be that signal: arm makes it
		// read as done for as long as the run is live, and a stream that closed then would let the loop's decorator
		// consume the arm instead of the failing store call these specs are about.
		send := func(ev provider.StreamEvent) bool {
			select {
			case out <- ev:
				return true
			case <-s.release:
				return false
			}
		}
		out <- provider.StreamEvent{Content: "one"}
		if !send(provider.StreamEvent{Content: "two"}) { // received only once the first event has been handled
			return
		}
		for _, sw := range s.later {
			st.push(sw)
		}
		send(provider.StreamEvent{Content: "three"})
	}()
	return out
}

var oneSwitch = []FailoverSwitch{{From: loopIdentity, To: chainFallback, Reason: "rate_limit", Code: "429", Attempt: 4}}

var _ = Describe("The failover events of the text-only turn", func() {
	It("appends the switch before the first delta", func() {
		r := newFailoverRig(rateLimited(), okScripts(), chainFallback)
		run := r.turn()
		Expect(eventTypes(run.st, run.sess.ID)).To(Equal([]string{"turn.start", TypeUserMessage, TypeProviderChain, TypeProviderFailover,
			TypeAssistantDelta, TypeAssistantMessage, TypeTurnEnd}))
	})

	It("records the same switch the loop does", func() {
		r := newFailoverRig(rateLimited(), okScripts(), chainFallback)
		run := r.turn()
		Expect(logPayloads(run.st, run.sess.ID, TypeProviderFailover)).To(Equal([]map[string]any{{
			"from": loopIdentity, "to": chainFallback, "reason": "rate_limit", "code": "429", "attempt": float64(4)}}))
	})

	It("leaves a turn with no failover key as it always was", func() {
		run := turnOn(context.Background(), &fakeStreamer{events: []provider.StreamEvent{{Content: "hi"}}})
		Expect(eventTypes(run.st, run.sess.ID)).To(Equal([]string{"turn.start", TypeUserMessage, TypeAssistantDelta, TypeAssistantMessage, TypeTurnEnd}))
	})

	It("writes the empty digest of dropped keys through its own writer", func() {
		run := turnOn(context.Background(), &fakeStreamer{events: []provider.StreamEvent{{Content: "hi"}}}, chained("old"))
		Expect(logPayloads(run.st, run.sess.ID, TypeProviderChain)[1]).To(Equal(map[string]any{"sha256": "", "pinned": false}))
	})

	It("fails over out of a subscription head that is not signed in", func() {
		head := [][]provider.StreamEvent{{{Err: provider.NewFailure(provider.ClassAuth, 0, anthropic.ErrNotSignedIn)}}}
		r := newFailoverRig(head, okScripts(), chainFallback)
		run := r.turn()
		Expect(logPayloads(run.st, run.sess.ID, TypeProviderFailover)[0]["reason"]).To(Equal("auth"))
	})

	It("never persists the auth failure", func() {
		head := [][]provider.StreamEvent{{{Err: provider.NewFailure(provider.ClassAuth, 0, anthropic.ErrNotSignedIn)}}}
		r := newFailoverRig(head, okScripts(), chainFallback)
		r.turn()
		Expect(r.log).NotTo(ContainElement(HavePrefix("mark:")))
	})

	DescribeTable("never switches after the first event of its request",
		func(first provider.StreamEvent) {
			r := newFailoverRig([][]provider.StreamEvent{{first, {Err: lateFailure}}}, okScripts(), chainFallback)
			r.turn()
			Expect(r.tail.calls()).To(BeZero())
		},
		Entry("a delta", provider.StreamEvent{Content: "hi"}),
		Entry("a finish", provider.StreamEvent{Kind: provider.StreamEventFinish, FinishReason: "stop"}),
	)

	It("drains the queue once, before the first event", func() {
		s := &switchingStreamer{push: oneSwitch, later: []FailoverSwitch{{From: chainFallback, To: loopIdentity, Reason: "cooling"}}}
		run := turnOn(context.Background(), s, chained(""))
		Expect(logPayloads(run.st, run.sess.ID, TypeProviderFailover)).To(HaveLen(1))
	})

	Describe("when every candidate fails", func() {
		exhausted := func() failoverTurnRun {
			r := newFailoverRig(rateLimited(), [][]provider.StreamEvent{failFirst(provider.ClassOverloaded, 503)}, chainFallback)
			one := 1
			r.keys.Retries = &one
			return r.turn()
		}

		It("is a provider_error", func() {
			Expect(exhausted().err).To(MatchError(ErrProvider))
		})

		It("lists the attempts on the terminal provider.error", func() {
			run := exhausted()
			Expect(logPayloads(run.st, run.sess.ID, TypeProviderError)[0]["attempts"]).To(HaveLen(4))
		})
	})

	Describe("a failed provider.failover append", func() {
		// armed fails the append of the switch only: the failing call is the first store call after the stream starts.
		// The run abandons the stream after that call, so its release is closed once the run has returned.
		armed := func() failoverTurnRun {
			ctx := &failOnceCtx{Context: context.Background()}
			release := make(chan struct{})
			defer close(release)
			return turnOn(ctx, &switchingStreamer{push: oneSwitch, arm: ctx, release: release}, chained(""))
		}

		It("fails the turn as a provider failure", func() {
			Expect(armed().err).To(MatchError(ErrProvider))
		})

		It("keeps the append failure matchable", func() {
			Expect(armed().err).To(MatchError(context.Canceled))
		})

		It("leaves the session status unchanged", func() {
			run := armed()
			Expect(statusOf(run.st, run.sess.ID)).To(Equal("active"))
		})
	})
})

var _ = Describe("A failed provider.failover append in the loop", func() {
	// The run abandons the stream after its failing store call, so its release is closed once the run has returned.
	armed := func() (ExecLoopConfig, error) {
		ctx := &failOnceCtx{Context: context.Background()}
		release := make(chan struct{})
		defer close(release)
		cfg := loopOn(&switchingStreamer{push: oneSwitch, arm: ctx, release: release}, chained(""))
		_, err := RunExecLoop(ctx, cfg)
		return cfg, err
	}

	It("fails the run as a provider failure", func() {
		_, err := armed()
		Expect(err).To(MatchError(ErrProvider))
	})

	It("keeps the append failure matchable", func() {
		_, err := armed()
		Expect(err).To(MatchError(context.Canceled))
	})

	It("leaves the session status unchanged", func() {
		cfg, _ := armed()
		Expect(statusOf(cfg.Store, cfg.Session.ID)).To(Equal("active"))
	})
})

var _ = Describe("sleepContext", func() {
	It("returns nil for a zero duration on a live context", func() {
		Expect(sleepContext(context.Background(), 0)).To(Succeed())
	})

	It("returns the context's error at once for an hour on a cancelled context", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		done := make(chan error, 1)
		go func() { done <- sleepContext(ctx, time.Hour) }()
		Eventually(done).WithTimeout(5 * time.Second).WithPolling(10 * time.Millisecond).Should(Receive(MatchError(context.Canceled)))
	})
})

// childModelFake serves by the request's model: a model in fail gets the scripted failure on every request, any
// other model streams OK. It records the models it was asked for, and is safe for parallel children.
type childModelFake struct {
	mu     sync.Mutex
	fail   map[string][]provider.StreamEvent
	models []string
}

func (f *childModelFake) Name() string     { return "z.ai" }
func (f *childModelFake) Models() []string { return nil }
func (f *childModelFake) Chat(context.Context, *provider.ChatRequest) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{}, nil
}

func (f *childModelFake) Stream(_ context.Context, req *provider.ChatRequest) <-chan provider.StreamEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.models = append(f.models, req.Model)
	script, failing := f.fail[req.Model]
	if !failing {
		script = serveOK()
	}
	out := make(chan provider.StreamEvent, len(script))
	for _, e := range script {
		out <- e
	}
	close(out)
	return out
}

func (f *childModelFake) asked(model string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, m := range f.models {
		if m == model {
			n++
		}
	}
	return n
}

// siblings is one shared decorator over a head that fails by model, a fallback, and the memory store the
// children share. Each child runs on a state of its own, as RunExecLoop gives it.
type siblings struct {
	tail     *failoverFake
	byModel  *childModelFake
	store    *memoryCooldownStore
	streamer Streamer
}

func newSiblings(fail map[string][]provider.StreamEvent) *siblings {
	s := &siblings{
		byModel: &childModelFake{fail: fail},
		tail:    &failoverFake{name: "anthropic", scripts: okScripts()},
		store:   &memoryCooldownStore{expires: map[string]time.Time{}},
	}
	zero := 0
	streamer, err := NewFailoverStreamer(s.byModel, FailoverRequest{
		Identity: FailoverCandidate{Provider: "z.ai", Model: "glm-5.3"},
		Keys:     FailoverKeys{Chain: []string{chainFallback}, Retries: &zero},
		Resolve:  func(string) (provider.Provider, error) { return s.tail, nil },
	}, FailoverDeps{
		Now:   func() time.Time { return time.Unix(1_000_000, 0) },
		Sleep: func(context.Context, time.Duration) error { return nil },
		Rand:  func() float64 { return 0.5 },
		Store: s.store,
	})
	check(err)
	s.streamer = streamer
	return s
}

// request is one child's provider request on its own state.
func (s *siblings) request(state *failoverState, model string) {
	ctx := context.WithValue(context.Background(), failoverStateKey{}, state)
	for range s.streamer.Stream(ctx, &provider.ChatRequest{Model: model}) { //nolint:revive // the stream is read to its end
	}
}

// race runs one request per model in parallel, each on its own state, and returns when both are done.
func (s *siblings) race(models ...string) {
	var wg sync.WaitGroup
	for _, m := range models {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.request(&failoverState{}, m)
		}()
	}
	wg.Wait()
}

var _ = Describe("The failover cooldown key of a child", func() {
	// Each key assertion reads the store after the one request it names has returned: no spec relies on a
	// sibling's success to leave a key set or cleared.
	It("cools candidate 0 under the request's model", func() {
		s := newSiblings(map[string][]provider.StreamEvent{"m1": failFirst(provider.ClassRateLimit, 429)})
		s.request(&failoverState{}, "m1")
		Expect(s.store.Read(time.Unix(1_000_000, 0))).To(HaveKey("z.ai/m1"))
	})

	It("does not cool the chain's own head model for a child's request", func() {
		s := newSiblings(map[string][]provider.StreamEvent{"m1": failFirst(provider.ClassRateLimit, 429)})
		s.request(&failoverState{}, "m1")
		Expect(s.store.Read(time.Unix(1_000_000, 0))).NotTo(HaveKey("z.ai/glm-5.3"))
	})

	It("keeps a failed sibling's key when another model's request succeeds after it", func() {
		s := newSiblings(map[string][]provider.StreamEvent{"m1": failFirst(provider.ClassRateLimit, 429)})
		s.request(&failoverState{}, "m1")
		s.request(&failoverState{}, "m2")
		Expect(s.store.Read(time.Unix(1_000_000, 0))).To(HaveKey("z.ai/m1"))
	})

	It("leaves a sibling on another model of the same provider unparked", func() {
		s := newSiblings(map[string][]provider.StreamEvent{"m1": failFirst(provider.ClassRateLimit, 429)})
		s.race("m1", "m2")
		s.request(&failoverState{}, "m2")
		Expect(s.byModel.asked("m2")).To(Equal(2))
	})

	It("parks a sibling on the same model, as the key is the request's", func() {
		s := newSiblings(map[string][]provider.StreamEvent{"m1": failFirst(provider.ClassRateLimit, 429)})
		s.race("m1")
		s.request(&failoverState{}, "m1")
		Expect(s.byModel.asked("m1")).To(Equal(1))
	})

	It("shares a persistent quota across the provider's models", func() {
		s := newSiblings(map[string][]provider.StreamEvent{"m1": failFirst(provider.ClassQuota, 429)})
		s.request(&failoverState{}, "m1") // in order: a success of m2 beside it would clear the provider-wide mark
		s.request(&failoverState{}, "m2")
		Expect(s.byModel.asked("m2")).To(BeZero())
	})

	It("keeps the fallback's own model on a child's switch", func() {
		s := newSiblings(map[string][]provider.StreamEvent{"m1": failFirst(provider.ClassRateLimit, 429)})
		s.race("m1")
		Expect(s.tail.reqs[0].Model).To(Equal("claude-sonnet-5-5"))
	})

	It("keeps a sibling's state out of another child's switch queue", func() {
		s := newSiblings(map[string][]provider.StreamEvent{"m1": failFirst(provider.ClassRateLimit, 429)})
		other := &failoverState{}
		s.request(&failoverState{}, "m1")
		s.request(other, "m2")
		Expect(other.switches).To(BeEmpty())
	})
})

var _ = Describe("A cancel during retry backoff", func() {
	// cancelling is a rig whose injected sleep cancels the run's context, as the production sleep's context ending does.
	cancelling := func() (*failoverRig, context.Context) {
		r := newFailoverRig(rateLimited(), okScripts(), chainFallback)
		ctx, cancel := context.WithCancel(context.Background())
		r.onSleep, r.sleepErr = cancel, context.Canceled
		return r, ctx
	}

	Describe("on a loop run", func() {
		run := func() (*failoverRig, ExecLoopConfig, error) {
			r, ctx := cancelling()
			cfg := r.loop()
			_, err := RunExecLoop(ctx, cfg)
			return r, cfg, finishExecLoopState(ctx, cfg.Store, cfg.Session, err)
		}

		It("ends session_cancelled", func() {
			_, _, err := run()
			Expect(err).To(MatchError(ErrSessionCancelled))
		})

		It("is not a provider error", func() {
			_, _, err := run()
			Expect(errors.Is(err, ErrProvider)).To(BeFalse())
		})

		It("records no provider.error", func() {
			_, cfg, _ := run()
			Expect(eventTypes(cfg.Store, cfg.Session.ID)).NotTo(ContainElement(TypeProviderError))
		})

		It("marks the session cancelled", func() {
			_, cfg, _ := run()
			Expect(must(cfg.Store.GetSession(context.Background(), cfg.Session.ID)).Status).To(Equal("cancelled"))
		})

		It("clears no cooldown", func() {
			r, _, _ := run()
			Expect(r.store.Read(r.now)).To(HaveKey(loopIdentity))
		})

		It("makes no request to the fallback", func() {
			r, _, _ := run()
			Expect(r.tail.calls()).To(BeZero())
		})
	})

	Describe("on a text-only run", func() {
		run := func() (*failoverRig, failoverTurnRun) {
			r, ctx := cancelling()
			r.identity = FailoverCandidate{Provider: "scripted", Model: "scripted-model"}
			r.build()
			return r, turnOn(ctx, r.streamer)
		}

		It("ends session_cancelled", func() {
			_, t := run()
			Expect(t.err).To(MatchError(ErrSessionCancelled))
		})

		It("is not a provider error", func() {
			_, t := run()
			Expect(errors.Is(t.err, ErrProvider)).To(BeFalse())
		})

		It("clears no cooldown", func() {
			r, _ := run()
			Expect(r.store.Read(r.now)).To(HaveKey(loopIdentity))
		})
	})

	Describe("on a delegated child", func() {
		run := func() (*failoverRig, DelegateResult) {
			f := newDelegateFixture()
			r, ctx := cancelling()
			r.identity = FailoverCandidate{Provider: "scripted", Model: "parent-model"}
			r.build()
			req := f.request()
			req.Streamer = r.streamer
			res, err := RunDelegatedChild(ctx, req)
			check(err)
			return r, res
		}

		It("ends the child cancelled", func() {
			_, res := run()
			Expect(res.Status).To(Equal(DelegateStatusCancelled))
		})

		It("clears no cooldown", func() {
			r, _ := run()
			Expect(r.store.Read(r.now)).To(HaveKey("scripted/parent-model"))
		})
	})
})

var _ = Describe("A child whose profile replaces the model", func() {
	// childChain is a decorator whose head glm-5-turbo has a 200000 window and whose fallback glm-4.7 has 204800.
	childChain := func(compaction CompactionConfig) (*delegateFixture, DelegateRequest) {
		f := newDelegateFixture(finishText("child done"))
		zai := &failoverFake{name: "z.ai", scripts: okScripts()}
		streamer, err := NewFailoverStreamer(zai, FailoverRequest{
			Identity: FailoverCandidate{Provider: "z.ai", Model: "glm-5-turbo"},
			Keys:     FailoverKeys{Chain: []string{"z.ai/glm-4.7"}},
			Resolve:  func(string) (provider.Provider, error) { return zai, nil },
		}, FailoverDeps{Store: &memoryCooldownStore{expires: map[string]time.Time{}}})
		check(err)
		req := f.request()
		req.Streamer, req.Compaction = streamer, compaction
		return f, req
	}

	It("is refused config_invalid at child start when its window exceeds a fallback's", func() {
		_, req := childChain(CompactionConfig{})
		req.Profile.Model = "glm-5.2"
		_, err := RunDelegatedChild(context.Background(), req)
		Expect(errors.Is(err, ErrConfigInvalid)).To(BeTrue(), "got %v", err)
	})

	It("creates no child session when refused", func() {
		f, req := childChain(CompactionConfig{})
		req.Profile.Model = "glm-5.2"
		_, _ = RunDelegatedChild(context.Background(), req)
		Expect(must(f.st.ListSessions(context.Background(), ""))).To(HaveLen(1))
	})

	It("starts when the replaced model's window is not above the fallback's", func() {
		_, req := childChain(CompactionConfig{})
		req.Profile.Model = "glm-4.7"
		Expect(must(RunDelegatedChild(context.Background(), req)).Status).To(Equal(DelegateStatusCompleted))
	})

	It("starts when a configured window makes the comparison vacuous", func() {
		_, req := childChain(CompactionConfig{ContextWindow: intp(1000)})
		req.Profile.Model = "glm-5.2"
		Expect(must(RunDelegatedChild(context.Background(), req)).Status).To(Equal(DelegateStatusCompleted))
	})
})

var _ = Describe("The budget of a request that retries", func() {
	// pooled runs the loop on a pool of 2 units with one unit a request, over a head that fails twice then serves.
	pooled := func() *BudgetPool {
		r := newFailoverRig([][]provider.StreamEvent{failFirst(provider.ClassRateLimit, 429), failFirst(provider.ClassRateLimit, 429), serveOK()}, nil)
		cfg := r.loop()
		cfg.Pool, cfg.TurnBudget = NewBudgetPool(2), 1
		mustRunLoop(cfg)
		return cfg.Pool
	}

	It("reserves one unit for the request, not one per retry", func() {
		Expect(pooled().Remaining()).To(Equal(int64(1)))
	})
})

// flipCancelCtx reports Canceled once late is set, though its Done channel stays open: the run was cancelled after
// the decorator had read the failed attempt's first event and before it looked at the context.
type flipCancelCtx struct {
	context.Context
	late *atomic.Bool
}

func (c flipCancelCtx) Err() error {
	if c.late.Load() {
		return context.Canceled
	}
	return c.Context.Err()
}

// cancelOnFailure fails the request with a 429 and cancels the run at the same moment.
type cancelOnFailure struct{ late *atomic.Bool }

func (cancelOnFailure) Name() string     { return "z.ai" }
func (cancelOnFailure) Models() []string { return nil }
func (cancelOnFailure) Chat(context.Context, *provider.ChatRequest) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{}, nil
}

func (c cancelOnFailure) Stream(context.Context, *provider.ChatRequest) <-chan provider.StreamEvent {
	c.late.Store(true)
	return streamOf(failFirst(provider.ClassRateLimit, 429)...)
}

var _ = Describe("A run cancelled as its request fails", func() {
	It("delivers no provider error, so the loop ends it session_cancelled", func() {
		late := &atomic.Bool{}
		zero := 0
		s, err := NewFailoverStreamer(cancelOnFailure{late: late}, FailoverRequest{
			Identity: FailoverCandidate{Provider: "z.ai", Model: "glm-5.3"}, Keys: FailoverKeys{Retries: &zero},
		}, FailoverDeps{Store: &memoryCooldownStore{expires: map[string]time.Time{}}})
		check(err)
		var got []provider.StreamEvent
		for ev := range s.Stream(flipCancelCtx{Context: context.Background(), late: late}, &provider.ChatRequest{Model: "glm-5.3"}) {
			got = append(got, ev)
		}
		Expect(got).To(BeEmpty())
	})
})

// summaryRequests are the requests of reqs that are summarising calls.
func summaryRequests(reqs []provider.ChatRequest) []provider.ChatRequest {
	var out []provider.ChatRequest
	for _, r := range reqs {
		if len(r.Messages) > 0 && r.Messages[0].Content == compactSystemPrompt {
			out = append(out, r)
		}
	}
	return out
}

// compactingLoop is the rig's decorator driving a loop whose window is 1000 tokens and whose second turn reports a
// context over the line, so the third request is preceded by a compaction.
func (r *failoverRig) compactingLoop() ExecLoopConfig {
	return r.compacting(r.loop())
}

// compacting gives cfg the window of compactingLoop and the reader the run's constructor sets from its streamer.
func (r *failoverRig) compacting(cfg ExecLoopConfig) ExecLoopConfig {
	cfg.MaxTurns = 8
	cfg.Compaction = CompactionConfig{ContextWindow: intPtr(1000), Reserve: intPtr(100), KeepRecent: intPtr(1)}
	cfg.Serving = servingReaderOf(cfg.Streamer)
	return cfg
}

// summaryAfterTurns scripts a candidate: two tool turns, the summary, then the final answer.
func summaryAfterTurns(summary []provider.StreamEvent) [][]provider.StreamEvent {
	return [][]provider.StreamEvent{usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), summary, doneTurn()}
}

var _ = Describe("The compaction summary of a failed-over run (ADR-014 section 5)", func() {
	Describe("a run that failed over to the second candidate", func() {
		var r *failoverRig
		var cfg ExecLoopConfig
		BeforeEach(func() {
			r = newFailoverRig(rateLimited(), summaryAfterTurns(summaryTurn("the summary")), chainFallback)
			cfg = r.compactingLoop()
			mustRunLoop(cfg)
		})

		It("requests the summary from the second candidate's streamer", func() {
			Expect(summaryRequests(r.tail.reqs)).To(HaveLen(1))
		})
		It("sends the summary request with the second candidate's model", func() {
			Expect(summaryRequests(r.tail.reqs)[0].Model).To(Equal("claude-sonnet-5-5"))
		})
		It("does not ask the head for the summary", func() { Expect(summaryRequests(r.head.reqs)).To(BeEmpty()) })
		It("names the summarising model in context.compacted", func() {
			Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeContextCompacted)[0]["model"]).To(Equal("claude-sonnet-5-5"))
		})
		It("sends the summary through the undecorated streamer, so it neither retries nor marks a cooldown", func() {
			Expect(r.log).To(Equal([]string{"mark:scripted/scripted-model", "sleep", "sleep", "sleep"}))
		})
	})

	Describe("a run that failed over whose summariser then fails", func() {
		var r *failoverRig
		var cfg ExecLoopConfig
		BeforeEach(func() {
			r = newFailoverRig(rateLimited(), summaryAfterTurns(secretFailure), chainFallback)
			cfg = r.compactingLoop()
		})

		It("makes one summary call, with no retry (fails if the summary goes through the decorator)", func() {
			mustRunLoop(cfg)
			Expect(summaryRequests(r.tail.reqs)).To(HaveLen(1))
		})
		It("leaves the cooldown stores as the failed head left them", func() {
			mustRunLoop(cfg)
			Expect(r.log).To(Equal([]string{"mark:scripted/scripted-model", "sleep", "sleep", "sleep"}))
		})
		It("appends no second provider.failover", func() {
			mustRunLoop(cfg)
			Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderFailover)).To(HaveLen(1))
		})
		It("ends no run: the summariser's failure is not terminal", func() {
			Expect(runLoop(cfg)).To(Succeed())
		})
		It("appends no compaction", func() {
			mustRunLoop(cfg)
			Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeContextCompacted)).To(BeEmpty())
		})
		It("copies none of the failure text into the log", func() {
			mustRunLoop(cfg)
			var all []string
			for _, e := range must(cfg.Store.Replay(context.Background(), cfg.Session.ID)) {
				all = append(all, e.PayloadJSON)
			}
			Expect(strings.Join(all, "\n")).NotTo(ContainSubstring("sk-live-12345"))
		})
		It("stops the trigger for the rest of the run: one summary call only", func() {
			r.tail.scripts = append(summaryAfterTurns(secretFailure)[:3], usedTurn("c3", 1, 960), usedTurn("c4", 1, 970), doneTurn())
			mustRunLoop(cfg)
			Expect(summaryRequests(r.tail.reqs)).To(HaveLen(1))
		})
	})

	Describe("a keyed run that has not failed over, whose summary's first event is a 429", func() {
		var r *failoverRig
		var cfg ExecLoopConfig
		BeforeEach(func() {
			r = newFailoverRig(summaryAfterTurns(failFirst(provider.ClassRateLimit, 429)), nil, chainFallback)
			cfg = r.compactingLoop()
			mustRunLoop(cfg)
		})

		It("makes exactly one summary call to the head's undecorated streamer", func() {
			Expect(summaryRequests(r.head.reqs)).To(HaveLen(1))
		})
		It("retries nothing: the decorator's backoff never ran", func() { Expect(r.sleeps).To(BeEmpty()) })
		It("marks no cooldown", func() { Expect(r.log).To(BeEmpty()) })
		It("does not hop: no provider.failover and the fallback is not asked", func() {
			Expect(r.tail.calls()).To(BeZero())
		})
		It("appends no provider.failover", func() {
			Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeProviderFailover)).To(BeEmpty())
		})
	})

	Describe("a keyed run that has not failed over, whose summary succeeds", func() {
		It("records the head's own model in context.compacted", func() {
			r := newFailoverRig(summaryAfterTurns(summaryTurn("s")), nil, chainFallback)
			cfg := r.compactingLoop()
			mustRunLoop(cfg)
			Expect(logPayloads(cfg.Store, cfg.Session.ID, TypeContextCompacted)[0]["model"]).To(Equal("scripted-model"))
		})
	})

	Describe("a resumed run whose log last recorded the fallback", func() {
		It("starts at the head: the summary is requested from it", func() {
			r := newFailoverRig(summaryAfterTurns(summaryTurn("s")), okScripts(), chainFallback)
			cfg := r.compacting(r.loop(served(chainFallback)))
			mustRunLoop(cfg)
			Expect(summaryRequests(r.head.reqs)).To(HaveLen(1))
		})
	})

	Describe("the serving reader", func() {
		It("is nil for a streamer that is not the decorator", func() {
			Expect(servingReaderOf(&failoverFake{})).To(BeNil())
		})

		It("reads no cooldown and queues no switch", func() {
			r := newFailoverRig(okScripts(), okScripts(), chainFallback)
			r.build()
			state := &failoverState{}
			_, _, _ = servingReaderOf(r.streamer)(stateCtx(state))
			Expect(state.switches).To(BeEmpty())
		})

		It("yields no streamer for a serving candidate that no longer resolves", func() {
			r := newFailoverRig(okScripts(), okScripts(), chainFallback)
			r.missing = true
			r.build()
			state := &failoverState{sticky: 1}
			s, _, ok := servingReaderOf(r.streamer)(stateCtx(state))
			Expect(s == nil && ok).To(BeTrue())
		})

		It("yields no streamer for a sticky index outside the chain", func() {
			r := newFailoverRig(okScripts(), okScripts(), chainFallback)
			r.build()
			s, _, _ := servingReaderOf(r.streamer)(stateCtx(&failoverState{sticky: 9}))
			Expect(s).To(BeNil())
		})
	})
})

var _ = Describe("LastServing", func() {
	It("reads none from a log without a switch", func() {
		cfg := loopOn(&execLoopStreamer{})
		_, found, err := LastServing(context.Background(), cfg.Store, cfg.Session.ID)
		Expect(err == nil && !found).To(BeTrue())
	})

	It("reads the last recorded switch's candidate", func() {
		cfg := loopOn(&execLoopStreamer{}, served(chainFallback), served("openai/gpt-5"))
		cand, _, _ := LastServing(context.Background(), cfg.Store, cfg.Session.ID)
		Expect(cand).To(Equal(FailoverCandidate{Provider: "openai", Model: "gpt-5"}))
	})

	It("refuses a recorded value that is not provider/model", func() {
		cfg := loopOn(&execLoopStreamer{}, served("no-slash"))
		_, _, err := LastServing(context.Background(), cfg.Store, cfg.Session.ID)
		Expect(err).To(HaveOccurred())
	})
})
