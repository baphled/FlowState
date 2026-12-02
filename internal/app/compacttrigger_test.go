package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/baphled/flowstate/internal/provider"
	"github.com/baphled/flowstate/internal/skill"
	"github.com/baphled/flowstate/internal/store"
)

func intPtr(n int) *int { return &n }

// autoConfig is a loop whose window is 1000 tokens and whose reserve is 100, so the line is 900;
// keep_recent is one token, so the cut falls at the last turn.
func autoConfig(turns ...[]provider.StreamEvent) (ExecLoopConfig, *execLoopStreamer) {
	streamer := &execLoopStreamer{turns: turns}
	cfg := execLoopFixture(streamer)
	cfg.MaxTurns = 8
	cfg.Compaction = CompactionConfig{ContextWindow: intPtr(1000), Reserve: intPtr(100), KeepRecent: intPtr(1)}
	return cfg, streamer
}

// usedTurn is a turn that calls echo with a message of size bytes and reports a context of ctxTokens.
func usedTurn(id string, size int, ctxTokens int64) []provider.StreamEvent {
	args, _ := json.Marshal(map[string]string{"message": strings.Repeat("m", size)})
	call := provider.ToolCall{ID: id, Name: "echo", Arguments: args}
	finish := provider.StreamEvent{Kind: provider.StreamEventFinish, FinishReason: "stop",
		Usage: &provider.Usage{InputTokens: ctxTokens}}
	return []provider.StreamEvent{provText("turn " + id), provCall(call), finish}
}

func doneTurn() []provider.StreamEvent { return []provider.StreamEvent{provText("done"), provFinish()} }

func countOf(cfg ExecLoopConfig, typ string) int {
	n := 0
	for _, t := range eventTypes(cfg.Store, cfg.Session.ID) {
		if t == typ {
			n++
		}
	}
	return n
}

// summaryCalls counts the requests the summariser made.
func summaryCalls(reqs []*provider.ChatRequest) int {
	n := 0
	for _, r := range reqs {
		if r.Messages[0].Role == "system" && r.Messages[0].Content == compactSystemPrompt {
			n++
		}
	}
	return n
}

func indexOfType(cfg ExecLoopConfig, typ string, last bool) int {
	found := -1
	for i, t := range eventTypes(cfg.Store, cfg.Session.ID) {
		if t == typ && (last || found < 0) {
			found = i
		}
	}
	return found
}

var _ = Describe("The automatic compaction trigger", func() {
	var (
		cfg      ExecLoopConfig
		streamer *execLoopStreamer
		res      *ExecLoopResult
		err      error
	)
	run := func() { res, err = RunExecLoop(context.Background(), cfg) }

	Context("when the reported context crosses the compaction line", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), summaryTurn("the summary"), doneTurn())
			cfg.MaxTurns = 3
			run()
		})

		It("completes the run", func() { Expect(res.FinalContent).To(Equal("done")) })
		It("appends one auto compaction", func() { Expect(countOf(cfg, TypeContextCompacted)).To(Equal(1)) })
		It("records the reason auto", func() {
			events := eventsOf(cfg)
			Expect(payloadFieldText(events[indexOfType(cfg, TypeContextCompacted, false)].PayloadJSON, "reason")).
				To(Equal(CompactionReasonAuto))
		})
		It("compacts before the next assistant.message", func() {
			Expect(indexOfType(cfg, TypeContextCompacted, false)).To(BeNumerically("<", indexOfType(cfg, TypeAssistantMessage, true)))
		})
		It("sends the first message, the summary, in the next provider request", func() {
			Expect(streamer.reqs[3].Messages[0].Content).To(ContainSubstring("--- summary ---\nthe summary"))
		})
		It("does not count the compaction as a turn", func() { Expect(res.Turns).To(Equal(int64(3))) })
		It("writes no assistant.message for the compaction", func() {
			Expect(countOf(cfg, TypeAssistantMessage)).To(Equal(3))
		})
		It("rebuilds the history it continues with as the log rebuilds", func() {
			events := eventsOf(cfg)
			want, rerr := rebuildCompacted(events[:indexOfType(cfg, TypeContextCompacted, false)+1])
			if rerr != nil {
				panic(rerr)
			}
			Expect(streamer.reqs[3].Messages).To(Equal(want))
		})
	})

	Context("when the context stays under the line", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 200), doneTurn())
			run()
		})
		It("never compacts", func() { Expect(countOf(cfg, TypeContextCompacted)).To(BeZero()) })
	})

	Context("when the window is unknown", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 250000), doneTurn())
			cfg.Compaction.ContextWindow = nil
			run()
		})
		It("never calls the summariser", func() { Expect(summaryCalls(streamer.reqs)).To(BeZero()) })
		It("still finishes the run", func() { Expect(res.FinalContent).To(Equal("done")) })
	})

	Context("when compaction is disabled", func() {
		BeforeEach(func() {
			off := false
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), doneTurn())
			cfg.Compaction.Enabled = &off
			run()
		})
		It("never compacts", func() { Expect(summaryCalls(streamer.reqs)).To(BeZero()) })
	})

	Context("when MaxTokens is larger than the reserve", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 600), summaryTurn("s"), doneTurn())
			cfg.MaxTokens = 500
			run()
		})
		It("raises the reserve to it, so the line is 500", func() {
			Expect(countOf(cfg, TypeContextCompacted)).To(Equal(1))
		})
	})

	Context("when the window is not larger than the reserve", func() {
		BeforeEach(func() {
			cfg = seededTwoTurns()
			cfg.Compaction = CompactionConfig{ContextWindow: intPtr(8000), KeepRecent: intPtr(1)}
			streamer = &execLoopStreamer{turns: [][]provider.StreamEvent{summaryTurn("s")}}
			cfg.Streamer = streamer
			history := []provider.Message{}
			meter := &compactRun{hasBase: true, base: 7000}
			if berr := meter.before(context.Background(), &cfg, nil, &history); berr != nil {
				panic(berr)
			}
		})
		It("never calls the summariser with the default reserve", func() {
			Expect(summaryCalls(streamer.reqs)).To(BeZero())
		})
	})

	Context("when MaxTokens is larger than the window", func() {
		BeforeEach(func() {
			cfg = seededTwoTurns()
			cfg.MaxTokens = 5000
			streamer = &execLoopStreamer{turns: [][]provider.StreamEvent{summaryTurn("s")}}
			cfg.Streamer = streamer
			history := []provider.Message{}
			meter := &compactRun{hasBase: true, base: 900}
			if berr := meter.before(context.Background(), &cfg, nil, &history); berr != nil {
				panic(berr)
			}
		})
		It("never calls the summariser", func() { Expect(summaryCalls(streamer.reqs)).To(BeZero()) })
	})

	Context("when the window is just above the reserve", func() {
		var meter *compactRun
		BeforeEach(func() {
			cfg = seededTwoTurns()
			cfg.Compaction.ContextWindow = intPtr(101)
			streamer = &execLoopStreamer{turns: [][]provider.StreamEvent{summaryTurn("s")}}
			cfg.Streamer = streamer
			meter = &compactRun{hasBase: true, base: 950}
		})
		It("holds a compaction that stays above the 1 token line to the ceiling and writes nothing", func() {
			history := []provider.Message{}
			if berr := meter.before(context.Background(), &cfg, nil, &history); berr != nil {
				panic(berr)
			}
			Expect(countOf(cfg, TypeContextCompacted)).To(BeZero())
		})
		It("makes the summary call when the context is over the line", func() {
			history := []provider.Message{}
			if berr := meter.before(context.Background(), &cfg, nil, &history); berr != nil {
				panic(berr)
			}
			Expect(summaryCalls(streamer.reqs)).To(Equal(1))
		})
		It("makes no summary call when the context is at the line", func() {
			meter.base = 1
			history := []provider.Message{}
			if berr := meter.before(context.Background(), &cfg, nil, &history); berr != nil {
				panic(berr)
			}
			Expect(summaryCalls(streamer.reqs)).To(BeZero())
		})
	})

	Context("when the first over-the-line turn has no eligible cut", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 950), usedTurn("c2", 1, 960), doneTurn())
			cfg.Compaction.KeepRecent = intPtr(1000000)
			cfg.Pool, cfg.TurnBudget = NewBudgetPool(10), 1
			run()
		})
		It("gives the summary's pool unit back", func() {
			Expect(cfg.Pool.Remaining()).To(Equal(int64(10 - 3)))
		})
		It("never calls the summariser", func() { Expect(summaryCalls(streamer.reqs)).To(BeZero()) })
	})

	Context("when the lease is stolen during the summary call", func() {
		BeforeEach(func() {
			cfg, _ = autoConfig()
			hooked := &hookStreamer{execLoopStreamer: execLoopStreamer{turns: [][]provider.StreamEvent{
				usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), summaryTurn("s"), doneTurn()}}}
			stolen := false
			hooked.hook = func() {
				if stolen || len(hooked.reqs) != 2 {
					return
				}
				stolen = true
				stealTestLease(cfg, "thief")
			}
			cfg.Streamer = hooked
			run()
		})
		It("ends the run fenced", func() { Expect(err).To(MatchError(ErrExecLoopFenced)) })
		It("appends no compaction", func() { Expect(countOf(cfg, TypeContextCompacted)).To(BeZero()) })
	})

	Context("when a turn reports a small context but its tool results are large", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1200, 700), summaryTurn("s"), doneTurn())
			run()
		})
		It("adds the estimate of what was appended since", func() {
			Expect(countOf(cfg, TypeContextCompacted)).To(Equal(1))
		})
	})

	Context("when no turn reports usage", func() {
		BeforeEach(func() {
			quiet := func(id string, size int) []provider.StreamEvent {
				turn := usedTurn(id, size, 0)
				turn[2] = provFinish()
				return turn
			}
			cfg, streamer = autoConfig(quiet("c1", 1100), quiet("c2", 200), summaryTurn("s"), doneTurn())
			cfg.Compaction.ContextWindow = intPtr(3000)
			cfg.SystemPrompt = strings.Repeat("p", 9000)
			run()
		})
		It("estimates the whole history with the system prompt and the tool definitions", func() {
			Expect(countOf(cfg, TypeContextCompacted)).To(Equal(1))
		})
	})

	Context("when the listing block of the session's skills is part of its prompt", func() {
		BeforeEach(func() {
			quiet := func(id string, size int) []provider.StreamEvent {
				turn := usedTurn(id, size, 0)
				turn[2] = provFinish()
				return turn
			}
			cfg, streamer = autoConfig(quiet("c1", 1100), quiet("c2", 200), summaryTurn("s"), doneTurn())
			cfg.Compaction.ContextWindow = intPtr(3000)
			cfg.SystemPrompt = strings.Repeat("p", 3600)
			var big []skill.Skill
			for i := range 6 {
				big = append(big, skill.Skill{Name: fmt.Sprintf("big%d", i), Description: strings.Repeat("d", 1000)})
			}
			cfg.Offer = newSkillOffer(skillSet{loaded: big}, []string{"*"}, nil, false)
			run()
		})
		It("counts the block in the estimate, so the session compacts", func() {
			Expect(countOf(cfg, TypeContextCompacted)).To(Equal(1))
		})
	})

	Context("when a resumed session is already over the line", func() {
		BeforeEach(func() {
			cfg, _ = autoConfig(usedTurn("c1", 2000, 10), usedTurn("c2", 2000, 10), doneTurn())
			cfg.Compaction.ContextWindow = nil
			run()
			streamer = &execLoopStreamer{turns: [][]provider.StreamEvent{summaryTurn("resumed"), doneTurn()}}
			cfg.Streamer = streamer
			cfg.Compaction.ContextWindow = intPtr(1000)
			run()
		})
		It("compacts at the start of the run, before its first turn", func() {
			Expect(summaryCalls(streamer.reqs[:1])).To(Equal(1))
		})
		It("replays from the compaction", func() {
			Expect(streamer.reqs[1].Messages[0].Content).To(ContainSubstring("--- summary ---\nresumed"))
		})
	})

	Context("when the summary comes back empty", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), provFinishOnly(),
				usedTurn("c3", 1, 960), usedTurn("c4", 1, 970), doneTurn())
			run()
		})
		It("writes no compaction", func() { Expect(countOf(cfg, TypeContextCompacted)).To(BeZero()) })
		It("does not retry it on the later turns", func() { Expect(summaryCalls(streamer.reqs)).To(Equal(1)) })
		It("continues the run to its end", func() { Expect(res.FinalContent).To(Equal("done")) })
	})

	Context("when the summary leaves tokens_after above the line", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 950),
				summaryTurn(strings.Repeat("x", 4000)), doneTurn())
			run()
		})
		It("fails the compaction and writes nothing", func() { Expect(countOf(cfg, TypeContextCompacted)).To(BeZero()) })
		It("continues the run", func() { Expect(res.FinalContent).To(Equal("done")) })
	})

	Context("when the pool holds exactly the units of two turns and the summary", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), summaryTurn("s"), doneTurn())
			cfg.Pool, cfg.TurnBudget = NewBudgetPool(3), 1
			run()
		})
		It("spends the last unit on the summary", func() { Expect(countOf(cfg, TypeContextCompacted)).To(Equal(1)) })
		It("ends the next turn budget_exhausted", func() { Expect(err).To(MatchError(ErrExecLoopBudget)) })
	})

	Context("when the pool cannot cover the summary", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), summaryTurn("s"), doneTurn())
			cfg.Pool, cfg.TurnBudget = NewBudgetPool(2), 1
			run()
		})
		It("makes no summary call", func() { Expect(summaryCalls(streamer.reqs)).To(BeZero()) })
		It("writes no compaction", func() { Expect(countOf(cfg, TypeContextCompacted)).To(BeZero()) })
	})

	Context("when the run is cancelled during the summary call", func() {
		BeforeEach(func() {
			ctx, cancel := context.WithCancel(context.Background())
			DeferCleanup(cancel)
			cancelling := &cancelOnStream{execLoopStreamer: execLoopStreamer{turns: [][]provider.StreamEvent{
				usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), summaryTurn("s"), doneTurn()}}, n: 3, cancel: cancel}
			cfg, _ = autoConfig()
			cfg.Streamer = cancelling
			res, err = RunExecLoop(ctx, cfg)
		})
		It("ends the run cancelled", func() { Expect(err).To(MatchError(context.Canceled)) })
		It("appends no compaction", func() { Expect(countOf(cfg, TypeContextCompacted)).To(BeZero()) })
	})

	Context("when a compaction made the baseline stale", func() {
		It("takes the compaction's tokens_after as the baseline", func() {
			cfg = seededTwoTurns()
			cfg.Streamer = &execLoopStreamer{turns: [][]provider.StreamEvent{summaryTurn("s")}}
			meter := &compactRun{hasBase: true, base: 950}
			history := []provider.Message{}
			if berr := meter.before(context.Background(), &cfg, nil, &history); berr != nil {
				panic(berr)
			}
			events := eventsOf(cfg)
			Expect(float64(meter.size(history, 0))).To(Equal(payloadMap(events[len(events)-1].PayloadJSON)["tokens_after"]))
		})
	})
})

// seededTwoTurns is a loop whose log holds two finished tool turns and a final one, written with no
// window (so with no compaction), then given the window of autoConfig.
func seededTwoTurns() ExecLoopConfig {
	cfg, _ := autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 100), doneTurn())
	window := cfg.Compaction.ContextWindow
	cfg.Compaction.ContextWindow = nil
	if _, err := RunExecLoop(context.Background(), cfg); err != nil {
		panic(err)
	}
	cfg.Compaction.ContextWindow = window
	return cfg
}

func provFinishOnly() []provider.StreamEvent { return []provider.StreamEvent{provFinish()} }

var _ = Describe("Compact with a ceiling on tokens_after", func() {
	It("fails with context_too_large and writes nothing", func() {
		cfg := seededTwoTurns()
		_, cerr := Compact(context.Background(), cfg.Store, cfg.Session.ID, CompactOptions{
			Streamer: &execLoopStreamer{turns: [][]provider.StreamEvent{summaryTurn("s")}}, Model: "m", KeepRecent: 1,
			MaxTokensAfter: 1, Lease: execCompactLease(&cfg)})
		Expect(failureReason(cerr)).To(Equal(CompactReasonContextTooLarge))
	})
})

var _ = Describe("The automatic compaction of a delegated child", func() {
	var (
		f   *delegateFixture
		out DelegateResult
	)
	readTurn := func(id string, ctxTokens int64) []provider.StreamEvent {
		call := provider.ToolCall{ID: id, Name: "fs.read", Arguments: json.RawMessage(`{"path":"missing.txt"}`)}
		finish := provider.StreamEvent{Kind: provider.StreamEventFinish, FinishReason: "stop",
			Usage: &provider.Usage{InputTokens: ctxTokens}}
		return []provider.StreamEvent{provCall(call), finish}
	}

	BeforeEach(func() {
		f = newDelegateFixture(readTurn("r1", 100), readTurn("r2", 950), summaryTurn("child summary"), finishText("child done"))
		f.profile.MaxTurns, f.profile.ContextWindow = 4, 1000
		req := f.request()
		// The configured window is far larger: only the profile's window puts the child over its line.
		req.Compaction = CompactionConfig{ContextWindow: intPtr(100000000), Reserve: intPtr(100), KeepRecent: intPtr(1)}
		var err error
		out, err = RunDelegatedChild(context.Background(), req)
		if err != nil {
			panic(err)
		}
	})

	It("compacts the child by its profile's window", func() {
		Expect(f.events(out.ChildID, TypeContextCompacted)).To(HaveLen(1))
	})
	It("leaves the parent's log without a compaction", func() {
		Expect(f.events(f.parent.ID, TypeContextCompacted)).To(BeEmpty())
	})
	It("reports the child's provider turns without the compaction", func() { Expect(out.Turns).To(Equal(int64(3))) })
	It("charges the summary's unit to the child at settlement", func() {
		Expect(f.reservation(out.ChildID).Consumed).To(Equal(int64(4)))
	})
})

var _ = Describe("The window of a delegated child whose profile has none", func() {
	var (
		f   *delegateFixture
		out DelegateResult
	)
	BeforeEach(func() {
		readTurn := func(id string, ctxTokens int64) []provider.StreamEvent {
			call := provider.ToolCall{ID: id, Name: "fs.read", Arguments: json.RawMessage(`{"path":"missing.txt"}`)}
			finish := provider.StreamEvent{Kind: provider.StreamEventFinish, FinishReason: "stop",
				Usage: &provider.Usage{InputTokens: ctxTokens}}
			return []provider.StreamEvent{provCall(call), finish}
		}
		f = newDelegateFixture(readTurn("r1", 100), readTurn("r2", 950), summaryTurn("cfg summary"), finishText("done"))
		f.profile.MaxTurns = 4
		req := f.request()
		req.Compaction = CompactionConfig{ContextWindow: intPtr(1000), Reserve: intPtr(100), KeepRecent: intPtr(1)}
		var err error
		out, err = RunDelegatedChild(context.Background(), req)
		if err != nil {
			panic(err)
		}
	})
	It("compacts the child by compaction.context_window", func() {
		Expect(f.events(out.ChildID, TypeContextCompacted)).To(HaveLen(1))
	})
})

// failingSummary is a summary call that ends with a provider error.
func failingSummary() []provider.StreamEvent {
	return []provider.StreamEvent{{Kind: provider.StreamEventError, Err: errors.New("provider down")}}
}

var _ = Describe("The trigger's bounds and failure modes", func() {
	var (
		cfg      ExecLoopConfig
		streamer *execLoopStreamer
		res      *ExecLoopResult
	)
	run := func() {
		var err error
		if res, err = RunExecLoop(context.Background(), cfg); err != nil {
			panic(err)
		}
	}

	Context("when the window equals the reserve", func() {
		BeforeEach(func() {
			// The log holds turns to cut and the context is over 0, so a line of 0 would compact at once.
			cfg = seededTwoTurns()
			cfg.Compaction.ContextWindow = intPtr(100)
			streamer = &execLoopStreamer{turns: [][]provider.StreamEvent{summaryTurn("s")}}
			cfg.Streamer = streamer
			history := []provider.Message{}
			meter := &compactRun{hasBase: true, base: 950}
			if berr := meter.before(context.Background(), &cfg, nil, &history); berr != nil {
				panic(berr)
			}
		})
		It("has a line of 0 and never calls the summariser", func() { Expect(summaryCalls(streamer.reqs)).To(BeZero()) })
		It("reports no usable line", func() {
			_, ok := compactLimit(&cfg)
			Expect(ok).To(BeFalse())
		})
	})

	Context("when a known model leaves max_tokens unset", func() {
		BeforeEach(func() {
			cfg = seededTwoTurns()
			cfg.Session.Provider, cfg.Session.ModelID = "z.ai", "glm-5.3"
			cfg.Compaction.ContextWindow = intPtr(200000)
		})
		It("places the line a default output cap below the window", func() {
			limit, _ := compactLimit(&cfg)
			Expect(limit).To(Equal(200000 - 32768))
		})
	})

	Context("when a known model leaves max_tokens unset in a small window", func() {
		BeforeEach(func() {
			cfg = seededTwoTurns()
			cfg.Session.Provider, cfg.Session.ModelID = "z.ai", "glm-5.3"
			cfg.Compaction.ContextWindow, cfg.Compaction.Reserve = intPtr(4000), intPtr(1)
		})
		It("limits the defaulted output to a quarter of the window", func() {
			limit, _ := compactLimit(&cfg)
			Expect(limit).To(Equal(3000))
		})
	})

	DescribeTable("places the defaulted line at the window minus the larger of reserve and output",
		func(window, want int) {
			cfg = seededTwoTurns()
			cfg.Session.Provider, cfg.Session.ModelID = "z.ai", "glm-5.3"
			cfg.Compaction.ContextWindow, cfg.Compaction.Reserve = intPtr(window), nil
			limit, _ := compactLimit(&cfg)
			Expect(limit).To(Equal(want))
		},
		Entry("32000 keeps the reserve", 32000, 15616),
		Entry("128000 leaves room for the defaulted output", 128000, 96000),
	)

	Context("when a delegate child is configured under a parent with an explicit cap", func() {
		It("sends no cap of its own, so the child's model default applies", func() {
			req := &DelegateRequest{}
			run := &delegateRun{child: &store.Session{}, grant: 1}
			cfg, err := delegateLoopConfig(context.Background(), req, run, nil)
			if err != nil {
				panic(err)
			}
			Expect(cfg.MaxTokens).To(BeZero())
		})
	})

	Context("when a known model sets an explicit max_tokens", func() {
		BeforeEach(func() {
			cfg = seededTwoTurns()
			cfg.Session.Provider, cfg.Session.ModelID, cfg.MaxTokens = "z.ai", "glm-5.3", 60000
			cfg.Compaction.ContextWindow = intPtr(200000)
		})
		It("places the line the explicit value below the window, unlimited", func() {
			limit, _ := compactLimit(&cfg)
			Expect(limit).To(Equal(140000))
		})
	})

	Context("when a known model sets a negative max_tokens", func() {
		BeforeEach(func() {
			cfg = seededTwoTurns()
			cfg.Session.Provider, cfg.Session.ModelID, cfg.MaxTokens = "z.ai", "glm-5.3", -5
			cfg.Compaction.ContextWindow = intPtr(200000)
		})
		It("treats it as unset", func() {
			limit, _ := compactLimit(&cfg)
			Expect(limit).To(Equal(200000 - 32768))
		})
	})

	Context("when an unknown model leaves max_tokens unset with a small reserve", func() {
		BeforeEach(func() {
			cfg = seededTwoTurns()
			cfg.Session.Provider, cfg.Session.ModelID = "scripted", "scripted-model"
			cfg.Compaction.ContextWindow, cfg.Compaction.Reserve = intPtr(20000), intPtr(100)
		})
		It("uses the reserve alone", func() {
			limit, _ := compactLimit(&cfg)
			Expect(limit).To(Equal(19900))
		})
	})

	Context("when the summary call fails with a provider error", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), failingSummary(),
				usedTurn("c3", 1, 960), usedTurn("c4", 1, 970), doneTurn())
			run()
		})
		It("makes one summary call in the run", func() { Expect(summaryCalls(streamer.reqs)).To(Equal(1)) })
		It("appends no compaction", func() { Expect(countOf(cfg, TypeContextCompacted)).To(BeZero()) })
		It("continues the run to its end", func() { Expect(res.FinalContent).To(Equal("done")) })
	})

	Context("when the run compacts several times", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), summaryTurn("s1"),
				usedTurn("c3", 1, 950), summaryTurn("s2"), usedTurn("c4", 1, 950), summaryTurn("s3"), doneTurn())
			cfg.Pool, cfg.TurnBudget = NewBudgetPool(20), 1
			run()
		})
		It("draws one unit for each of the five turns and the three compactions", func() {
			Expect(cfg.Pool.Remaining()).To(Equal(int64(20 - 5 - 3)))
		})
		It("appends one event for each compaction", func() { Expect(countOf(cfg, TypeContextCompacted)).To(Equal(3)) })
	})

	Context("when every turn crosses a line that a cut can still reach", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), summaryTurn("s1"),
				usedTurn("c3", 1, 950), summaryTurn("s2"), usedTurn("c4", 1, 950), summaryTurn("s3"), doneTurn())
			cfg.MaxTurns = 5
			run()
		})
		It("compacts once before each request after the second turn: three times in five turns", func() {
			Expect(countOf(cfg, TypeContextCompacted)).To(Equal(3))
		})
		It("never makes more summary calls than turns", func() {
			Expect(summaryCalls(streamer.reqs)).To(BeNumerically("<=", res.Turns))
		})
	})

	Context("when a request follows an automatic compaction", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), summaryTurn("s"), doneTurn())
			run()
		})
		It("passes ChatRequest.Validate", func() { Expect(streamer.reqs[3].Validate()).To(Succeed()) })
	})
})

var _ = Describe("The automatic compaction of a nested delegated child", func() {
	var (
		f    *nestFixture
		lead string
		spec string
	)
	BeforeEach(func() {
		f = newNestFixture(0)
		read := func(id string, ctxTokens int64) []provider.StreamEvent {
			call := provider.ToolCall{ID: id, Name: "fs.read", Arguments: json.RawMessage(`{"path":"missing.txt"}`)}
			return usedCall(call, ctxTokens)
		}
		// The lead has no window and reports 950 tokens: it would cross the line were a window to leak.
		f.say("root", delegates(`{"agent":"lead","task":"plan it"}`), finishText("root done"))
		// The children play by request count, as a compaction rewrites the history they are sent.
		f.tool.cfg.Streamer = &seqStreamer{calls: map[string]int{}, seqs: map[string][][]provider.StreamEvent{
			"lead-body":         {usedCall(delegateCall(`{"agent":"specialist","task":"read it"}`), 950), finishText("lead summary")},
			"specialist-body":   {read("r1", 100), read("r2", 950), summaryTurn("s"), finishText("report")},
			compactSystemPrompt: {summaryTurn("s")},
		}}
		f.turnsOf("specialist", 4)
		f.setWindow("specialist", 1000)
		f.tool.cfg.Compaction = CompactionConfig{Reserve: intPtr(100), KeepRecent: intPtr(1)}
		must(f.runRoot(context.Background()))
		lead = f.childOf(f.parent.ID)
		spec = f.childOf(lead)
	})

	It("compacts the grandchild by its profile's window", func() {
		Expect(f.events(spec, TypeContextCompacted)).To(HaveLen(1))
	})
	It("leaves the child, which has no window, uncompacted", func() {
		Expect(f.events(lead, TypeContextCompacted)).To(BeEmpty())
	})
})

// setWindow gives the named profile a context_window.
func (f *nestFixture) setWindow(name string, window int) {
	for i := range f.tool.cfg.Profiles {
		if f.tool.cfg.Profiles[i].Name == name {
			f.tool.cfg.Profiles[i].ContextWindow = window
		}
	}
}

// overflowTurn is a request the provider refuses as over the context window.
func overflowTurn() []provider.StreamEvent {
	return []provider.StreamEvent{{Kind: provider.StreamEventError,
		Err: fmt.Errorf("fake: api error 400: %w", provider.ErrContextOverflow)}}
}

// lengthTurn is a text answer cut off at the token limit, with no tool calls.
func lengthTurn(text string) []provider.StreamEvent {
	return []provider.StreamEvent{provText(text), {Kind: provider.StreamEventFinish, FinishReason: provider.FinishLength}}
}

// typesOf keeps the event types of the log that are in want, in log order.
func typesOf(cfg ExecLoopConfig, want ...string) []string {
	keep := map[string]bool{}
	for _, w := range want {
		keep[w] = true
	}
	kept := []string{}
	for _, t := range eventTypes(cfg.Store, cfg.Session.ID) {
		if keep[t] {
			kept = append(kept, t)
		}
	}
	return kept
}

// payloadOfFirst is the payload field of the first event of a type.
func payloadOfFirst(cfg ExecLoopConfig, typ, field string) string {
	return payloadFieldText(eventsOf(cfg)[indexOfType(cfg, typ, false)].PayloadJSON, field)
}

// terminalOfFirst is the raw terminal field of the first event of a type.
func terminalOfFirst(cfg ExecLoopConfig, typ string) string {
	return payloadFieldRaw(eventsOf(cfg)[indexOfType(cfg, typ, false)].PayloadJSON, "terminal")
}

var _ = Describe("The reactive overflow net", func() {
	var (
		cfg      ExecLoopConfig
		streamer *execLoopStreamer
		res      *ExecLoopResult
		err      error
	)
	run := func() { res, err = RunExecLoop(context.Background(), cfg) }

	Context("when the provider refuses a request as over the window and the retry succeeds", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 100), overflowTurn(), summaryTurn("the summary"), doneTurn())
			cfg.Pool, cfg.TurnBudget = NewBudgetPool(6), 1
			run()
		})
		It("answers from the retry", func() { Expect(res.FinalContent).To(Equal("done")) })
		It("logs the marker, then the compaction, then the answer", func() {
			Expect(typesOf(cfg, "provider.error", TypeContextCompacted, TypeAssistantMessage)).To(Equal([]string{
				TypeAssistantMessage, TypeAssistantMessage, "provider.error", TypeContextCompacted, TypeAssistantMessage}))
		})
		It("writes the marker with the reason context_overflow", func() {
			Expect(payloadOfFirst(cfg, "provider.error", "reason")).To(Equal(ReasonContextOverflow))
		})
		It("writes the marker as non-terminal", func() { Expect(terminalOfFirst(cfg, "provider.error")).To(Equal("false")) })
		It("leaves the session active", func() { Expect(statusOf(cfg.Store, cfg.Session.ID)).To(Equal("active")) })
		It("records the compaction with the reason overflow", func() {
			Expect(payloadOfFirst(cfg, TypeContextCompacted, "reason")).To(Equal(CompactionReasonOverflow))
		})
		It("calls the summariser once", func() { Expect(summaryCalls(streamer.reqs)).To(Equal(1)) })
		It("makes the request twice", func() { Expect(streamer.reqs).To(HaveLen(5)) })
		It("sends the retry the compacted history", func() {
			Expect(streamer.reqs[4].Messages[0].Content).To(ContainSubstring("--- summary ---\nthe summary"))
		})
		It("reserves a second unit for the retry and one for the summary", func() {
			Expect(cfg.Pool.Remaining()).To(Equal(int64(1)))
		})
		It("counts the overflowing request as a turn in memory", func() { Expect(res.Turns).To(Equal(int64(4))) })
		It("writes an assistant.message for the answered requests only", func() {
			Expect(countOf(cfg, TypeAssistantMessage)).To(Equal(3))
		})
	})

	Context("when the retry would exceed max_turns", func() {
		BeforeEach(func() {
			cfg, _ = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 100), overflowTurn(), summaryTurn("s"), doneTurn())
			cfg.MaxTurns = 3
			run()
		})
		It("still completes the run", func() { Expect(res.FinalContent).To(Equal("done")) })
	})

	Context("when the retry overflows again", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 100), overflowTurn(), summaryTurn("s"),
				overflowTurn(), summaryTurn("s2"), doneTurn())
			run()
		})
		It("ends as a provider failure", func() { Expect(ErrorCode(err)).To(Equal(CodeProvider)) })
		It("keeps the overflow cause", func() { Expect(err).To(MatchError(provider.ErrContextOverflow)) })
		It("makes no third request", func() { Expect(streamer.reqs).To(HaveLen(5)) })
		It("calls the summariser once", func() { Expect(summaryCalls(streamer.reqs)).To(Equal(1)) })
		It("marks the session failed", func() { Expect(statusOf(cfg.Store, cfg.Session.ID)).To(Equal("failed")) })
		It("ends the log with a terminal provider.error", func() {
			Expect(payloadFieldRaw(lastPayload(cfg.Store, cfg.Session.ID), "terminal")).To(Equal("true"))
		})
	})

	Context("when there is no cut to compact", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(overflowTurn(), summaryTurn("s"), doneTurn())
			cfg.Pool, cfg.TurnBudget = NewBudgetPool(3), 1
			run()
		})
		It("ends as a provider failure", func() { Expect(ErrorCode(err)).To(Equal(CodeProvider)) })
		It("writes the marker and the terminal event", func() { Expect(countOf(cfg, "provider.error")).To(Equal(2)) })
		It("writes no compaction", func() { Expect(countOf(cfg, TypeContextCompacted)).To(BeZero()) })
		It("calls no summariser", func() { Expect(summaryCalls(streamer.reqs)).To(BeZero()) })
		It("gives the summary's unit back", func() { Expect(cfg.Pool.Remaining()).To(Equal(int64(2))) })
		It("marks the session failed", func() { Expect(statusOf(cfg.Store, cfg.Session.ID)).To(Equal("failed")) })
	})

	Context("when the pool cannot cover the summary", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 100), overflowTurn(), summaryTurn("s"), doneTurn())
			cfg.Pool, cfg.TurnBudget = NewBudgetPool(3), 1
			run()
		})
		It("ends as a provider failure", func() { Expect(ErrorCode(err)).To(Equal(CodeProvider)) })
		It("calls no summariser", func() { Expect(summaryCalls(streamer.reqs)).To(BeZero()) })
	})

	Context("when the window is unknown", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 100), overflowTurn(), summaryTurn("s"), doneTurn())
			cfg.Compaction.ContextWindow = nil
			run()
		})
		It("ends as a provider failure", func() { Expect(ErrorCode(err)).To(Equal(CodeProvider)) })
		It("never calls the summariser", func() { Expect(summaryCalls(streamer.reqs)).To(BeZero()) })
		It("writes only the terminal provider.error", func() { Expect(countOf(cfg, "provider.error")).To(Equal(1)) })
	})

	Context("when compaction is switched off", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 100), overflowTurn(), summaryTurn("s"), doneTurn())
			off := false
			cfg.Compaction.Enabled = &off
			run()
		})
		It("never calls the summariser", func() { Expect(summaryCalls(streamer.reqs)).To(BeZero()) })
	})

	Context("when the run is cancelled during the overflow compaction", func() {
		BeforeEach(func() {
			ctx, cancel := context.WithCancel(context.Background())
			DeferCleanup(cancel)
			cancelling := &cancelOnStream{execLoopStreamer: execLoopStreamer{turns: [][]provider.StreamEvent{
				usedTurn("c1", 1, 100), usedTurn("c2", 1, 100), overflowTurn(), summaryTurn("s"), doneTurn()}}, n: 4, cancel: cancel}
			cfg, _ = autoConfig()
			cfg.Streamer = cancelling
			res, err = RunExecLoop(ctx, cfg)
		})
		It("ends the run cancelled", func() { Expect(err).To(MatchError(context.Canceled)) })
		It("leaves the session active", func() { Expect(statusOf(cfg.Store, cfg.Session.ID)).To(Equal("active")) })
		It("appends no compaction", func() { Expect(countOf(cfg, TypeContextCompacted)).To(BeZero()) })
	})

	Context("when a crash left the marker without a compaction", func() {
		BeforeEach(func() {
			cfg, _ = autoConfig(doneTurn())
			mustAppendEvent(context.Background(), cfg.Store, cfg.Session.ID, "engine", "provider.error",
				map[string]any{"error": "x", "reason": ReasonContextOverflow, "terminal": false})
			run()
		})
		It("runs on as normal", func() { Expect(res.FinalContent).To(Equal("done")) })
	})

	Context("when a length finish with no calls follows a baseline over the line", func() {
		BeforeEach(func() {
			// The automatic compaction before request 3 returns no summary, so it fails and the
			// baseline stays over the line for request 4.
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), provFinishOnly(),
				lengthTurn("cut"), summaryTurn("the summary"), doneTurn())
			run()
		})
		It("answers from the retry", func() { Expect(res.FinalContent).To(Equal("done")) })
		It("compacts once with the reason overflow", func() {
			Expect(payloadOfFirst(cfg, TypeContextCompacted, "reason")).To(Equal(CompactionReasonOverflow))
		})
		It("counts one compaction", func() { Expect(countOf(cfg, TypeContextCompacted)).To(Equal(1)) })
		It("keeps the truncated assistant.message", func() { Expect(countOf(cfg, TypeAssistantMessage)).To(Equal(4)) })
		It("writes one non-terminal marker for the truncated turn", func() {
			Expect(countOf(cfg, "provider.error")).To(Equal(1))
		})
		It("names the marker's reason output_truncated", func() {
			Expect(payloadOfFirst(cfg, "provider.error", "reason")).To(Equal(ReasonOutputTruncated))
		})
		It("writes the marker as non-terminal", func() { Expect(terminalOfFirst(cfg, "provider.error")).To(Equal("false")) })
		It("counts the truncated request as a turn", func() { Expect(res.Turns).To(Equal(int64(4))) })
		It("makes the request again", func() { Expect(streamer.reqs).To(HaveLen(6)) })
	})

	Context("when the compaction retry after a length finish makes a tool call", func() {
		BeforeEach(func() {
			cfg, _ = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), provFinishOnly(),
				lengthTurn("cut"), summaryTurn("the summary"), usedTurn("c3", 1, 100), doneTurn())
			run()
		})
		It("drops the truncated message from a rebuild of the log", func() {
			Expect(rebuiltTexts(cfg)).NotTo(ContainElement("cut"))
		})
	})

	Context("when a length finish with no calls follows a baseline over the line and the compaction fails", func() {
		BeforeEach(func() {
			cfg, _ = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), provFinishOnly(),
				lengthTurn("cut"), provFinishOnly(), doneTurn())
			run()
		})
		It("fails the run with output_truncated", func() { Expect(err).To(MatchError(ErrOutputTruncated)) })
	})

	Context("when a length finish carries tool calls over the line", func() {
		BeforeEach(func() {
			call := lengthTurn("cut")
			call = append([]provider.StreamEvent{call[0], provCall(echoCall("c3"))}, call[1])
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), provFinishOnly(),
				call, summaryTurn("s"), doneTurn())
			run()
		})
		It("keeps the existing behaviour and calls no second summariser", func() {
			Expect(summaryCalls(streamer.reqs)).To(Equal(1))
		})
	})

	Context("when a length finish with no calls follows a baseline under the line", func() {
		BeforeEach(func() {
			cfg, streamer = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 100), lengthTurn("cut"), doneTurn())
			run()
		})
		It("answers from the escalation retry", func() { Expect(res.FinalContent).To(Equal("done")) })
		It("never calls the summariser", func() { Expect(summaryCalls(streamer.reqs)).To(BeZero()) })
	})
})

var _ = Describe("The automatic compaction's summariser (ADR-014 section 5)", func() {
	var (
		cfg     ExecLoopConfig
		head    *execLoopStreamer
		serving *execLoopStreamer
	)
	BeforeEach(func() {
		cfg, head = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), doneTurn())
		serving = &execLoopStreamer{turns: [][]provider.StreamEvent{summaryTurn("from the reader")}}
	})

	It("sends the summary to the reader's streamer and model", func() {
		cfg.Serving = func(context.Context) (provider.Streamer, string, bool) { return serving, "reader-model", true }
		_, err := RunExecLoop(context.Background(), cfg)
		Expect(err).NotTo(HaveOccurred())
		Expect(serving.reqs[0].Model).To(Equal("reader-model"))
	})

	It("keeps the summary off the loop's own streamer when the reader answers", func() {
		cfg.Serving = func(context.Context) (provider.Streamer, string, bool) { return serving, "", true }
		_, _ = RunExecLoop(context.Background(), cfg)
		Expect(summaryCalls(head.reqs)).To(BeZero())
	})

	It("uses the session's model when the reader names none", func() {
		cfg.Serving = func(context.Context) (provider.Streamer, string, bool) { return serving, "", true }
		_, _ = RunExecLoop(context.Background(), cfg)
		Expect(serving.reqs[0].Model).To(Equal(cfg.Session.ModelID))
	})

	It("does not fall back to the loop's streamer when the serving candidate does not resolve", func() {
		cfg.Serving = func(context.Context) (provider.Streamer, string, bool) { return nil, "", true }
		_, _ = RunExecLoop(context.Background(), cfg)
		Expect(summaryCalls(head.reqs)).To(BeZero())
	})

	It("continues the run, with no compaction, when the serving candidate does not resolve", func() {
		cfg.Serving = func(context.Context) (provider.Streamer, string, bool) { return nil, "", true }
		res, err := RunExecLoop(context.Background(), cfg)
		Expect(err == nil && res.FinalContent == "done" && countOf(cfg, TypeContextCompacted) == 0).To(BeTrue())
	})

	It("summarises on the loop's streamer when the reader says the run has no decorator", func() {
		cfg, head = autoConfig(usedTurn("c1", 1, 100), usedTurn("c2", 1, 950), summaryTurn("own"), doneTurn())
		cfg.Serving = func(context.Context) (provider.Streamer, string, bool) { return nil, "", false }
		_, _ = RunExecLoop(context.Background(), cfg)
		Expect(summaryCalls(head.reqs)).To(Equal(1))
	})

	Context("when the run is cancelled inside the serving candidate's summary call", func() {
		var err error
		BeforeEach(func() {
			ctx, cancel := context.WithCancel(context.Background())
			DeferCleanup(cancel)
			cancelling := &cancelOnStream{execLoopStreamer: execLoopStreamer{turns: [][]provider.StreamEvent{summaryTurn("s")}},
				n: 1, cancel: cancel}
			cfg.Serving = func(context.Context) (provider.Streamer, string, bool) { return cancelling, "", true }
			_, err = RunExecLoop(ctx, cfg)
		})

		It("ends the run cancelled", func() { Expect(err).To(MatchError(context.Canceled)) })
		It("appends no compaction", func() { Expect(countOf(cfg, TypeContextCompacted)).To(BeZero()) })
		It("appends no provider.error", func() { Expect(countOf(cfg, TypeProviderError)).To(BeZero()) })
	})
})
